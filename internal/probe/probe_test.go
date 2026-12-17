package probe

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"linkdeck/internal/domain"
)

func TestEvaluateChatGPTTrace(t *testing.T) {
	// 1. Cloudflare challenge header MUST be UNKNOWN
	h := http.Header{}
	h.Set("cf-mitigated", "challenge")
	out := evaluateChatGPTTrace(200, h, "ip=1.2.3.4\nloc=US\ncolo=LAX\n", 120)
	if out.Status != domain.ProbeUnknown || out.ReasonCode != "CF_CHALLENGE" {
		t.Fatalf("expected UNKNOWN/CF_CHALLENGE, got %+v", out)
	}

	// 2. HTTP 429 MUST be UNKNOWN
	out429 := evaluateChatGPTTrace(429, http.Header{}, "Too Many Requests", 90)
	if out429.Status != domain.ProbeUnknown || out429.ReasonCode != "RATE_LIMITED_429" {
		t.Fatalf("expected UNKNOWN/RATE_LIMITED_429, got %+v", out429)
	}

	// 3. Supported exit loc (JP / NRT) -> PASS with ExitEvidence
	outOK := evaluateChatGPTTrace(200, http.Header{}, "fl=1\nip=203.0.113.10\nloc=JP\ncolo=NRT\n", 85)
	if outOK.Status != domain.ProbePass || outOK.ExitEvidence != "ip=203.0.113.10 loc=JP colo=NRT" {
		t.Fatalf("expected PASS for JP/NRT, got %+v", outOK)
	}

	// 4. Unsupported loc (HK) + unsupported colo (HKG) -> FAIL
	outHK := evaluateChatGPTTrace(200, http.Header{}, "ip=203.0.113.20\nloc=HK\ncolo=HKG\n", 50)
	if outHK.Status != domain.ProbeFail || outHK.ReasonCode != "REGION_UNSUPPORTED" {
		t.Fatalf("expected FAIL/REGION_UNSUPPORTED for HK/HKG, got %+v", outHK)
	}

	// 5. Unsupported loc (HK) but supported colo (SIN -> SG) -> PASS (matching SubStore/probe-subscriptions.py rule)
	outColoOK := evaluateChatGPTTrace(200, http.Header{}, "ip=203.0.113.21\nloc=HK\ncolo=SIN\n", 55)
	if outColoOK.Status != domain.ProbePass {
		t.Fatalf("expected PASS when colo country (SG) is supported, got %+v", outColoOK)
	}

	// 6. Unknown colo + unsupported loc -> UNKNOWN
	outUnkColo := evaluateChatGPTTrace(200, http.Header{}, "ip=203.0.113.22\nloc=CN\ncolo=ZZZ\n", 55)
	if outUnkColo.Status != domain.ProbeUnknown || outUnkColo.ReasonCode != "UNKNOWN_COLO" {
		t.Fatalf("expected UNKNOWN/UNKNOWN_COLO, got %+v", outUnkColo)
	}

	// 7. Duplicate key -> UNKNOWN
	outDup := evaluateChatGPTTrace(200, http.Header{}, "ip=203.0.113.10\nloc=US\nloc=JP\ncolo=LAX\n", 55)
	if outDup.Status != domain.ProbeUnknown {
		t.Fatalf("expected UNKNOWN for duplicate trace field, got %+v", outDup)
	}
}

func TestEvaluateGeminiGeoTrace(t *testing.T) {
	// 1. Supported countries -> PASS with ExitEvidence
	for _, loc := range []string{"US", "JP", "SG", "TW"} {
		out := evaluateGeminiGeoTrace(200, http.Header{}, "ip=198.51.100.1\nloc="+loc+"\n", 60)
		if out.Status != domain.ProbePass {
			t.Fatalf("expected PASS for Gemini loc=%s, got %+v", loc, out)
		}
	}

	// 2. Unsupported regions (CN, HK, MO) -> FAIL
	for _, loc := range []string{"CN", "HK", "MO"} {
		out := evaluateGeminiGeoTrace(200, http.Header{}, "ip=198.51.100.2\nloc="+loc+"\n", 60)
		if out.Status != domain.ProbeFail || out.ReasonCode != "REGION_UNSUPPORTED" {
			t.Fatalf("expected FAIL/REGION_UNSUPPORTED for %s, got %+v", loc, out)
		}
	}

	// 3. Invalid loc=XX -> UNKNOWN
	outXX := evaluateGeminiGeoTrace(200, http.Header{}, "ip=198.51.100.3\nloc=XX\n", 60)
	if outXX.Status != domain.ProbeUnknown || outXX.ReasonCode != "GEO_INVALID_LOC" {
		t.Fatalf("expected UNKNOWN/GEO_INVALID_LOC for XX, got %+v", outXX)
	}

	// 4. Cloudflare challenge -> UNKNOWN
	h := http.Header{}
	h.Set("cf-mitigated", "challenge")
	outCF := evaluateGeminiGeoTrace(200, h, "ip=198.51.100.4\nloc=US\n", 60)
	if outCF.Status != domain.ProbeUnknown || outCF.ReasonCode != "CF_CHALLENGE" {
		t.Fatalf("expected UNKNOWN/CF_CHALLENGE, got %+v", outCF)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunDownloadSpeedCheckByteCap(t *testing.T) {
	payload := bytes.Repeat([]byte("A"), 4*1024*1024) // 4 MiB body
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{},
				Body:       io.NopCloser(bytes.NewReader(payload)),
			}, nil
		}),
	}

	// Enforce 2 MiB max cap -> must stop cleanly at 2 MiB and compute positive MB/s and Mbps
	res := RunDownloadSpeedCheck(context.Background(), client, "https://speed.example/test", 2*1024*1024, 3*time.Second)
	if res.Status != "pass" {
		t.Fatalf("expected pass, got %+v", res)
	}
	if res.Bytes != 2*1024*1024 {
		t.Fatalf("expected byte cap 2MiB, got %d", res.Bytes)
	}
	if res.SpeedMBps <= 0 || res.SpeedMegabits <= 0 {
		t.Fatalf("expected positive speeds, got %+v", res)
	}
}

func TestRunDownloadSpeedFallbackOn429(t *testing.T) {
	payload := bytes.Repeat([]byte("B"), 2*1024*1024)
	calls := 0
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return &http.Response{
					StatusCode: 429,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(bytes.NewBufferString("Too Many Requests")),
				}, nil
			}
			return &http.Response{
				StatusCode: 206,
				Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
				Body:       io.NopCloser(bytes.NewReader(payload)),
			}, nil
		}),
	}

	res := RunDownloadSpeedWithFallback(
		context.Background(),
		client,
		[]string{"https://cf.example/429", "https://cdn.example/ok"},
		1*1024*1024,
		3*time.Second,
	)
	if res.Status != "pass" {
		t.Fatalf("expected fallback pass, got %+v", res)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls (1 fallback), got %d", calls)
	}
	if res.Bytes != 1*1024*1024 {
		t.Fatalf("expected 1MiB cap, got %d", res.Bytes)
	}
}

func TestRunGeminiEmbeddingCheck(t *testing.T) {
	// 1. 200 OK with embedding values -> PASS and verify x-goog-api-key header + model URL
	okClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("x-goog-api-key") != "AIzaTestKey123456" {
				t.Fatalf("missing x-goog-api-key header")
			}
			if r.URL.RawQuery != "" {
				t.Fatalf("API key must NOT be passed in URL query: %s", r.URL.String())
			}
			if r.URL.Path != "/v1beta/models/gemini-embedding-001:embedContent" {
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"embedding":{"values":[0.1,-0.2,0.3]}}`)),
			}, nil
		}),
	}
	outOK := RunGeminiEmbeddingCheck(context.Background(), okClient, "AIzaTestKey123456", DefaultGeminiEmbedModel)
	if outOK.Status != domain.ProbePass || outOK.ReasonCode != "GEMINI_EMBED_OK" {
		t.Fatalf("expected PASS/GEMINI_EMBED_OK, got %+v", outOK)
	}

	// 2. 400 User location is not supported -> FAIL/GEMINI_REGION_UNSUPPORTED
	locClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 400,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`)),
			}, nil
		}),
	}
	outLoc := RunGeminiEmbeddingCheck(context.Background(), locClient, "AIzaTestKey123456", DefaultGeminiEmbedModel)
	if outLoc.Status != domain.ProbeFail || outLoc.ReasonCode != "GEMINI_REGION_UNSUPPORTED" {
		t.Fatalf("expected FAIL/GEMINI_REGION_UNSUPPORTED, got %+v", outLoc)
	}

	// 3. 400 API key not valid -> UNKNOWN (never poison nodes as FAIL)
	badKeyClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 400,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}`)),
			}, nil
		}),
	}
	outKey := RunGeminiEmbeddingCheck(context.Background(), badKeyClient, "bad-key", DefaultGeminiEmbedModel)
	if outKey.Status != domain.ProbeUnknown || outKey.ReasonCode != "GEMINI_API_KEY_INVALID" {
		t.Fatalf("expected UNKNOWN/GEMINI_API_KEY_INVALID, got %+v", outKey)
	}

	// 4. 429 Rate limited -> UNKNOWN/RATE_LIMITED_429
	rateClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: 429,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewBufferString(`{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}`)),
			}, nil
		}),
	}
	out429 := RunGeminiEmbeddingCheck(context.Background(), rateClient, "AIzaTestKey123456", DefaultGeminiEmbedModel)
	if out429.Status != domain.ProbeUnknown || out429.ReasonCode != "RATE_LIMITED_429" {
		t.Fatalf("expected UNKNOWN/RATE_LIMITED_429, got %+v", out429)
	}
}

func TestRunGeminiTwoStageSkipsEmbeddingOnUnsupportedRegion(t *testing.T) {
	embedCalls := 0
	hkClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Hostname() == "www.cloudflare.com" {
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Body:       io.NopCloser(bytes.NewBufferString("ip=1.2.3.4\nloc=HK\n")),
				}, nil
			}
			embedCalls++
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{},
				Body:       io.NopCloser(bytes.NewBufferString(`{"embedding":{"values":[0.1]}}`)),
			}, nil
		}),
	}
	gemCfg := GeminiEmbedConfig{Enabled: true, APIKey: "AIzaTestKey123456", Model: DefaultGeminiEmbedModel}
	outHK := RunGeminiTwoStageCheck(context.Background(), hkClient, "https://www.cloudflare.com/cdn-cgi/trace", gemCfg)
	if outHK.Status != domain.ProbeFail || outHK.ReasonCode != "REGION_UNSUPPORTED" {
		t.Fatalf("expected HK to fail in Stage 1, got %+v", outHK)
	}
	if embedCalls != 0 {
		t.Fatalf("expected 0 embedding calls for unsupported HK region, got %d", embedCalls)
	}

	// Supported JP region -> Stage 1 passes, Stage 2 runs embedding and merges ExitEvidence
	jpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Hostname() == "www.cloudflare.com" {
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{},
					Body:       io.NopCloser(bytes.NewBufferString("ip=5.6.7.8\nloc=JP\n")),
				}, nil
			}
			embedCalls++
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{},
				Body:       io.NopCloser(bytes.NewBufferString(`{"embedding":{"values":[0.1,0.2]}}`)),
			}, nil
		}),
	}
	outJP := RunGeminiTwoStageCheck(context.Background(), jpClient, "https://www.cloudflare.com/cdn-cgi/trace", gemCfg)
	if outJP.Status != domain.ProbePass || outJP.ReasonCode != "GEMINI_EMBED_OK" {
		t.Fatalf("expected JP to pass Stage 2 embedding, got %+v", outJP)
	}
	if embedCalls != 1 {
		t.Fatalf("expected exactly 1 embedding call for JP, got %d", embedCalls)
	}
	if outJP.ExitEvidence != "ip=5.6.7.8 loc=JP · gemini-embedding-001 · 2维" {
		t.Fatalf("expected merged ExitEvidence, got %q", outJP.ExitEvidence)
	}
}
