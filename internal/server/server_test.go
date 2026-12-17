package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/domain"
	"linkdeck/internal/probe"
	"linkdeck/internal/security"
	"linkdeck/internal/server"
	"linkdeck/internal/service"
	"linkdeck/internal/store"
)

func setupTestHandler(t *testing.T) (http.Handler, *service.SyncService, *service.ProbeService, *store.Store) {
	t.Helper()
	cfg := &config.Config{
		RunnerID:           "Test-Runner-01",
		AddressFamily:      "ipv4",
		RuleVersion:        "web-v1",
		ProbeMode:          "mock",
		ProbeTimeout:       5 * time.Second,
		BaseProbeInterval:  15 * time.Minute,
		BaseProbeTTL:       45 * time.Minute,
		WebProbeInterval:   6 * time.Hour,
		WebProbeTTL:        12 * time.Hour,
		PerHostConcurrency: 2,
		DisableScheduler:   true,
	}

	box, err := crypto.NewBox([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authMgr := security.NewAuthManager("", box)
	exec := probe.NewProbeExecutor(cfg)
	syncSvc := service.NewSyncService(cfg, st, box, logger)
	probeSvc := service.NewProbeService(cfg, st, box, exec, logger)
	pubSvc := service.NewPublishService(cfg, st, box)
	relaySvc := service.NewRelayService(cfg, st, box, logger)

	memStatic := fstest.MapFS{
		"index.html":    &fstest.MapFile{Data: []byte("<html><body>LinkDeck SPA</body></html>")},
		"assets/app.js": &fstest.MapFile{Data: []byte("console.log('ok');")},
	}

	srv := server.New(server.Dependencies{
		Config:     cfg,
		Store:      st,
		Auth:       authMgr,
		SyncSvc:    syncSvc,
		ProbeSvc:   probeSvc,
		PublishSvc: pubSvc,
		RelaySvc:   relaySvc,
		StaticFS:   memStatic,
		Logger:     logger,
	})
	handler, err := srv.AdminHandler(true)
	if err != nil {
		t.Fatal(err)
	}
	return handler, syncSvc, probeSvc, st
}

func doReq(h http.Handler, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var r io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		r = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestEndToEndLifecycle(t *testing.T) {
	h, syncSvc, probeSvc, _ := setupTestHandler(t)
	ctx := context.Background()

	// 1. Static SPA routing served by Go server
	rec := doReq(h, http.MethodGet, "/publish", nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "LinkDeck SPA") {
		t.Fatalf("expected SPA fallback index.html, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Create source with SS + Trojan + VLESS nodes
	ssCred := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:pass-ss-01"))
	payload := "ss://" + ssCred + "@hk1.example.com:8388#香港 01\n" +
		"trojan://pass-tr-02@jp1.example.com:443?sni=jp1.example.com#日本 02\n" +
		"vless://11111111-2222-3333-4444-555555555555@us1.example.com:443?security=tls&sni=us1.example.com#美国 03\n"

	src, _, err := syncSvc.CreateSource(ctx, service.CreateSourceInput{
		Name:    "测试来源",
		Type:    domain.SourceTypeText,
		Parser:  domain.ParserURI,
		Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncSvc.SyncNowBlocking(ctx, src.ID, false); err != nil {
		t.Fatal(err)
	}

	// 3. Probe all nodes (mock passes all)
	count, err := probeSvc.ProbeNodesBlocking(ctx, nil)
	if err != nil || count == 0 {
		t.Fatalf("ProbeNodesBlocking failed: count=%d err=%v", count, err)
	}

	// 4. Preview candidates via HTTP API
	prevRec := doReq(h, http.MethodPost, "/api/feeds/preview", map[string]any{
		"format": "surge",
		"scope":  "gpt",
	}, nil)
	if prevRec.Code != 200 {
		t.Fatalf("preview failed: %d", prevRec.Code)
	}
	var prev service.PreviewResponse
	_ = json.NewDecoder(prevRec.Body).Decode(&prev)

	if !prev.Deliverable {
		t.Fatalf("expected deliverable preview, got block=%s", prev.BlockReason)
	}
	if prev.Counts[domain.FormatSurge][domain.ScopeGPT] != 3 || prev.Counts[domain.FormatMihomo][domain.ScopeGPT] != 3 {
		t.Fatalf("unexpected matrix counts: %+v", prev.Counts)
	}
	if strings.Contains(prev.MaskedPreview, "pass-ss-01") {
		t.Fatalf("masked preview leaked real secret!")
	}

	// 5. Reject stale candidate_hash with 409 Conflict
	badPub := doReq(h, http.MethodPost, "/api/feeds/publish", map[string]any{
		"candidate_hash": "outdated-hash",
	}, nil)
	if badPub.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for mismatched candidate_hash, got %d", badPub.Code)
	}

	// 6. Publish atomically with matching candidate_hash
	pubRec := doReq(h, http.MethodPost, "/api/feeds/publish", map[string]any{
		"candidate_hash": prev.CandidateHash,
		"note":           "initial test release",
	}, nil)
	if pubRec.Code != http.StatusCreated {
		t.Fatalf("publish failed: %d %s", pubRec.Code, pubRec.Body.String())
	}

	// 7. Create a device feed token
	tokRec := doReq(h, http.MethodPost, "/api/tokens", map[string]any{
		"name":            "MacBook Surge",
		"allowed_formats": []string{"surge", "mihomo"},
		"allowed_scopes":  []string{"base", "gpt", "gem"},
	}, nil)
	var tokOut struct {
		Secret string           `json:"secret"`
		Token  domain.FeedToken `json:"token"`
	}
	_ = json.NewDecoder(tokRec.Body).Decode(&tokOut)
	if tokOut.Secret == "" {
		t.Fatal("expected plaintext secret on token creation")
	}

	// 8. Pull Surge GPT feed + verify ETag / 304
	pullPath := "/s/" + tokOut.Secret + "/surge/gpt"
	r1 := doReq(h, http.MethodGet, pullPath, nil, nil)
	if r1.Code != 200 || !strings.Contains(r1.Body.String(), "pass-ss-01") {
		t.Fatalf("pull failed: %d %s", r1.Code, r1.Body.String())
	}
	etag := r1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header")
	}

	r2 := doReq(h, http.MethodGet, pullPath, nil, map[string]string{"If-None-Match": etag})
	if r2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", r2.Code)
	}

	// 9. Unauthorized format returns 403
	rForbid := doReq(h, http.MethodGet, "/s/"+tokOut.Secret+"/loon/gpt", nil, nil)
	if rForbid.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed format, got %d", rForbid.Code)
	}

	// 10. Live pull works for ai scope too (GPT + Gem)
	rAI := doReq(h, http.MethodGet, "/s/"+tokOut.Secret+"/surge/ai?sort=latency", nil, nil)
	if rAI.Code != http.StatusOK || !strings.Contains(rAI.Body.String(), "pass-ss-01") {
		t.Fatalf("expected live surge/ai pull to succeed, got %d %s", rAI.Code, rAI.Body.String())
	}

	// 11. Pause source -> live pull immediately excludes paused source's nodes (base returns 503, gpt excludes credentials)
	_ = doReq(h, http.MethodPost, "/api/sources/1/toggle", map[string]any{}, nil)
	rPausedBase := doReq(h, http.MethodGet, "/s/"+tokOut.Secret+"/surge/base", nil, nil)
	if rPausedBase.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 ServiceUnavailable for empty live base after pausing source, got %d", rPausedBase.Code)
	}
	rPausedGPT := doReq(h, http.MethodGet, pullPath, nil, nil)
	if rPausedGPT.Code != http.StatusOK || strings.Contains(rPausedGPT.Body.String(), "pass-ss-01") {
		t.Fatalf("expected paused source credentials to be immediately excluded, got %d %s", rPausedGPT.Code, rPausedGPT.Body.String())
	}
}

func TestRelayStickyBindingsAndDistIsolation(t *testing.T) {
	cfg := &config.Config{
		RunnerID:           "Test-Runner-01",
		AddressFamily:      "ipv4",
		RuleVersion:        "web-v1",
		ProbeMode:          "mock",
		ProbeTimeout:       5 * time.Second,
		BaseProbeInterval:  15 * time.Minute,
		BaseProbeTTL:       45 * time.Minute,
		WebProbeInterval:   6 * time.Hour,
		WebProbeTTL:        12 * time.Hour,
		PerHostConcurrency: 2,
		DisableScheduler:   true,
	}
	box, _ := crypto.NewBox([]byte("0123456789abcdef0123456789abcdef"))
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	authMgr := security.NewAuthManager("", box)
	exec := probe.NewProbeExecutor(cfg)
	syncSvc := service.NewSyncService(cfg, st, box, logger)
	probeSvc := service.NewProbeService(cfg, st, box, exec, logger)
	pubSvc := service.NewPublishService(cfg, st, box)
	relaySvc := service.NewRelayService(cfg, st, box, logger)

	srv := server.New(server.Dependencies{
		Config:     cfg,
		Store:      st,
		Auth:       authMgr,
		SyncSvc:    syncSvc,
		ProbeSvc:   probeSvc,
		PublishSvc: pubSvc,
		RelaySvc:   relaySvc,
		StaticFS:   fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>SPA</html>")}},
		Logger:     logger,
	})
	adminH, err := srv.AdminHandler(true)
	if err != nil {
		t.Fatal(err)
	}
	distH := srv.DistHandler()

	// Seed 2 alive nodes
	ctx := context.Background()
	ssCred := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:pass-ss-01"))
	payload := "ss://" + ssCred + "@hk1.example.com:8388#香港 01\n" +
		"trojan://pass-tr-02@jp1.example.com:443?sni=jp1.example.com#日本 02\n"
	src, _, err := syncSvc.CreateSource(ctx, service.CreateSourceInput{
		Name:    "LAN来源",
		Type:    domain.SourceTypeText,
		Parser:  domain.ParserURI,
		Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncSvc.SyncNowBlocking(ctx, src.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := probeSvc.ProbeNodesBlocking(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify sticky port allocation via /api/relay/status
	stRec := doReq(adminH, http.MethodGet, "/api/relay/status", nil, nil)
	if stRec.Code != 200 {
		t.Fatalf("relay status failed: %d %s", stRec.Code, stRec.Body.String())
	}
	var stOut domain.RelayStatus
	_ = json.NewDecoder(stRec.Body).Decode(&stOut)
	if len(stOut.Bindings) != 2 {
		t.Fatalf("expected 2 sticky bindings, got %d", len(stOut.Bindings))
	}
	if stOut.Bindings[0].Port != 20000 || stOut.Bindings[1].Port != 20001 {
		t.Fatalf("unexpected ports: %+v", stOut.Bindings)
	}

	// Verify DistHandler strictly blocks admin UI & APIs (for safe Caddy external exposure)
	for _, blocked := range []string{"/", "/relay", "/publish", "/healthz", "/api/dashboard", "/api/relay/status", "/api/sources"} {
		r := doReq(distH, http.MethodGet, blocked, nil, nil)
		if r.Code != http.StatusNotFound {
			t.Fatalf("DistHandler MUST block %s with 404, got %d", blocked, r.Code)
		}
	}

	// Verify DistHandler mounts both direct and relay pull routes (invalid token -> 401, not 404)
	for _, pull := range []string{"/s/badtoken/surge/base", "/s/badtoken/relay/surge/base", "/s/badtoken/relay/list/base", "/s/badtoken/relay/json/ai"} {
		r := doReq(distH, http.MethodGet, pull, nil, nil)
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("DistHandler expected 401 on %s, got %d", pull, r.Code)
		}
	}

	// Start relay (mock mode) + create token + verify capability-filtered JSON/HTTP/Surge pull on DistHandler
	startRec := doReq(adminH, http.MethodPost, "/api/relay/start", nil, nil)
	if startRec.Code != http.StatusOK {
		t.Fatalf("relay start failed: %d %s", startRec.Code, startRec.Body.String())
	}

	tokRec := doReq(adminH, http.MethodPost, "/api/tokens", map[string]any{
		"name":            "Relay Consumer",
		"allowed_formats": []string{"surge", "loon", "sing-box", "mihomo"},
		"allowed_scopes":  []string{"base", "gpt", "gem"},
	}, nil)
	var tokOut struct {
		Secret string `json:"secret"`
	}
	_ = json.NewDecoder(tokRec.Body).Decode(&tokOut)

	// 1. JSON capability list (ai = GPT + Gem) via DistHandler
	jsonRec := doReq(distH, http.MethodGet, "/s/"+tokOut.Secret+"/relay/json/ai?sort=latency", nil, nil)
	if jsonRec.Code != http.StatusOK {
		t.Fatalf("relay json/ai failed: %d %s", jsonRec.Code, jsonRec.Body.String())
	}
	var feed service.RelayFeedJSONPayload
	if err := json.NewDecoder(jsonRec.Body).Decode(&feed); err != nil {
		t.Fatalf("decode relay json failed: %v", err)
	}
	if feed.Scope != "ai" || feed.Count != 2 || len(feed.Nodes) != 2 {
		t.Fatalf("unexpected relay json/ai payload: %+v", feed)
	}
	if !strings.HasPrefix(feed.Nodes[0].SOCKS5, "socks5://") || !strings.HasPrefix(feed.Nodes[0].HTTP, "http://") {
		t.Fatalf("expected socks5 and http URLs in relay json: %+v", feed.Nodes[0])
	}

	// 2. HTTP list filtered by region=JP via DistHandler
	httpListRec := doReq(distH, http.MethodGet, "/s/"+tokOut.Secret+"/relay/http/gem?region=JP", nil, nil)
	if httpListRec.Code != http.StatusOK {
		t.Fatalf("relay http/gem failed: %d %s", httpListRec.Code, httpListRec.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(httpListRec.Body.String()), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "http://") {
		t.Fatalf("expected 1 JP http proxy line, got: %q", httpListRec.Body.String())
	}

	// 3. Global single subscription token auto-create, pull, and rotate
	g1Rec := doReq(adminH, http.MethodGet, "/api/tokens/global", nil, nil)
	if g1Rec.Code != http.StatusOK {
		t.Fatalf("get global token failed: %d %s", g1Rec.Code, g1Rec.Body.String())
	}
	var g1, g2, g3 struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(g1Rec.Body).Decode(&g1)
	g2Rec := doReq(adminH, http.MethodGet, "/api/tokens/global", nil, nil)
	_ = json.NewDecoder(g2Rec.Body).Decode(&g2)
	if g1.Token == "" || g1.Token != g2.Token {
		t.Fatalf("expected stable global token, got %q vs %q", g1.Token, g2.Token)
	}
	if r := doReq(distH, http.MethodGet, "/s/"+g1.Token+"/surge/base", nil, nil); r.Code != http.StatusOK {
		t.Fatalf("global token direct pull failed: %d", r.Code)
	}
	rotRec := doReq(adminH, http.MethodPost, "/api/tokens/global/rotate", nil, nil)
	_ = json.NewDecoder(rotRec.Body).Decode(&g3)
	if g3.Token == "" || g3.Token == g1.Token {
		t.Fatalf("expected rotated global token, got %q", g3.Token)
	}
	if r := doReq(distH, http.MethodGet, "/s/"+g1.Token+"/surge/base", nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected old global token to be revoked (401), got %d", r.Code)
	}
	if r := doReq(distH, http.MethodGet, "/s/"+g3.Token+"/relay/json/base", nil, nil); r.Code != http.StatusOK {
		t.Fatalf("new global token relay pull failed: %d", r.Code)
	}
}
