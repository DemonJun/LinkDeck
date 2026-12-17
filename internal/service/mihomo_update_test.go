package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/store"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestMihomoUpdateVerifiedAtomicAndOverride(t *testing.T) {
	prefix, err := assetPrefix(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{DataDir: dir}
	u := NewMihomoUpdater(cfg, st)
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	_, _ = gz.Write([]byte("#!/bin/sh\necho Mihomo test\n"))
	_ = gz.Close()
	sum := sha256.Sum256(compressed.Bytes())
	digest := fmt.Sprintf("%x", sum)
	u.client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		if r.URL.Host == "api.github.com" {
			body = fmt.Sprintf(`{"tag_name":"v1","assets":[{"name":%q,"browser_download_url":"https://github.com/MetaCubeX/mihomo/releases/download/v1/test.gz","digest":"sha256:%s"}]}`, prefix+"v1.gz", digest)
		} else {
			body = compressed.String()
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	started := time.Now().Add(-time.Minute)
	u.SetRelayStartedAt(func() *time.Time { return &started })
	if err := u.Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !u.Status().RelayRestartRequired {
		t.Fatal("running relay requires restart")
	}
	started = time.Now().Add(time.Minute)
	if u.Status().RelayRestartRequired {
		t.Fatal("restarted relay incorrectly marked stale")
	}
	old, err := os.ReadFile(cfg.ManagedMihomoPath())
	if err != nil {
		t.Fatal(err)
	}
	if u.Status().CurrentVersion != "v1" {
		t.Fatal(u.Status())
	}
	if cfg.EffectiveMihomoBin() != cfg.ManagedMihomoPath() {
		t.Fatal("managed binary not selected")
	}
	// A later release with a bad checksum must never replace the working binary.
	u.mu.Lock()
	u.status.CurrentVersion = "old"
	u.mu.Unlock()
	digest = strings.Repeat("0", 64)
	if err := u.Update(context.Background()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum error, got %v", err)
	}
	now, _ := os.ReadFile(cfg.ManagedMihomoPath())
	if !bytes.Equal(old, now) {
		t.Fatal("failed update replaced binary")
	}
	if err := u.SetAuto(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if !NewMihomoUpdater(cfg, st).Status().AutoUpdate {
		t.Fatal("auto setting not persisted")
	}
}

func TestMihomoGitHubTokenEncryptedAndUsedForAPI(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, err := crypto.NewBox([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	u := NewMihomoUpdater(&config.Config{DataDir: t.TempDir()}, st, box)
	const token = "test-token-not-real"
	if err := u.SetGitHubToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	enc, err := st.GetMeta(ctx, "mihomo_github_token_enc")
	if err != nil || enc == "" || strings.Contains(enc, token) {
		t.Fatal("token not encrypted")
	}
	called := false
	u.client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		called = true
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing API authorization")
		}
		return &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}
	if err := u.Update(ctx); err == nil {
		t.Fatal("expected 403")
	}
	if !called {
		t.Fatal("API not called")
	}
	if err := u.SetGitHubToken(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if u.Status().HasGitHubToken {
		t.Fatal("token still configured")
	}
}

func TestMihomoUpdateProxyFailureDoesNotFallBack(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := NewMihomoUpdater(&config.Config{DataDir: t.TempDir()}, st)
	if err := u.SetProxyNode(ctx, "node-1"); err != nil {
		t.Fatal(err)
	}
	called := false
	u.client = &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		called = true
		return nil, errors.New("unexpected direct request")
	})}
	u.SetUpdateProxyResolver(func(context.Context, string) (*url.URL, error) { return nil, errors.New("relay offline") })
	if err := u.Update(ctx); err == nil || !strings.Contains(err.Error(), "relay offline") {
		t.Fatalf("expected relay error, got %v", err)
	}
	if called {
		t.Fatal("request must not fall back to direct")
	}
	if NewMihomoUpdater(&config.Config{DataDir: t.TempDir()}, st).Status().ProxyNodeID != "node-1" {
		t.Fatal("proxy selection not persisted")
	}
}

func TestMihomoUpdateReportsMalformedRelease(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := NewMihomoUpdater(&config.Config{DataDir: t.TempDir()}, st)
	u.client = &http.Client{Transport: testTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"tag_name":`))}, nil
	})}
	if err := u.Update(context.Background()); err == nil || !strings.Contains(err.Error(), "解析 GitHub 发布信息失败") {
		t.Fatalf("expected release parsing error, got %v", err)
	}
}

func TestPreviewRequestsSingleRelease(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := NewMihomoUpdater(&config.Config{DataDir: t.TempDir()}, st)
	if err := u.SetChannel(context.Background(), "preview"); err != nil {
		t.Fatal(err)
	}
	called := false
	u.client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		called = true
		if r.URL.Path != "/repos/MetaCubeX/mihomo/releases/tags/Prerelease-Alpha" {
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"tag_name":"Prerelease-Alpha","assets":[]}`))}, nil
	})}
	_ = u.Update(context.Background())
	if !called {
		t.Fatal("release endpoint not called")
	}
}

func TestSelectMihomoAssetPrefersStandardAlpha(t *testing.T) {
	for _, tc := range []struct{ os, arch string }{{"darwin", "arm64"}, {"darwin", "amd64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		prefix, err := assetPrefix(tc.os, tc.arch)
		if err != nil {
			t.Fatal(err)
		}
		standard := "mihomo-" + tc.os + "-" + tc.arch + "-"
		if tc.arch == "amd64" {
			standard += "v1-"
		}
		standard += "alpha-148bb6b.gz"
		assets := []releaseAsset{{Name: prefix + "alpha-148bb6b-v8.gz"}, {Name: standard}, {Name: "mihomo-darwin-arm64-alpha-148bb6b.zip"}}
		got, err := selectMihomoAsset(assets, tc.os, tc.arch, "preview", "Prerelease-Alpha", prefix)
		if err != nil || got.Name != standard {
			t.Fatalf("%s/%s: got %v, %v", tc.os, tc.arch, got, err)
		}
	}
}

func TestSelectMihomoSmartAlpha(t *testing.T) {
	for _, arch := range []string{"arm64", "amd64"} {
		prefix, err := assetPrefix("darwin", arch)
		if err != nil {
			t.Fatal(err)
		}
		name := "mihomo-darwin-" + arch + "-"
		if arch == "amd64" {
			name += "compatible-"
		}
		name += "alpha-smart-8d4c8c7.gz"
		assets := []releaseAsset{{Name: prefix + "alpha-smart-8d4c8c7-v8.gz"}, {Name: name}}
		got, err := selectMihomoAsset(assets, "darwin", arch, "smart", "Prerelease-Alpha", prefix)
		if err != nil || got.Name != name {
			t.Fatalf("%s: got %v, %v", arch, got, err)
		}
	}
}

func TestSelectMihomoAssetReleaseVariants(t *testing.T) {
	for _, osName := range []string{"linux", "darwin"} {
		base := "mihomo-" + osName + "-amd64-"
		assets := []releaseAsset{
			{Name: base + "v1.19.35.gz"}, {Name: base + "v2-v1.19.35.gz"},
			{Name: base + "v1-go123-v1.19.35.gz"}, {Name: base + "compatible-v1.19.35.gz"},
			{Name: base + "v1-v1.19.35.gz"},
		}
		for _, tc := range []struct {
			assets []releaseAsset
			want   string
		}{
			{assets, base + "v1-v1.19.35.gz"},
			{assets[:4], base + "compatible-v1.19.35.gz"},
			{assets[:3], ""},
		} {
			got, err := selectMihomoAsset(tc.assets, osName, "amd64", "release", "v1.19.35", "")
			if tc.want == "" {
				if err == nil {
					t.Fatalf("%s: accepted unsafe variant: %v", osName, got)
				}
				continue
			}
			if err != nil || got.Name != tc.want {
				t.Fatalf("%s: got %v, %v; want %s", osName, got, err, tc.want)
			}
		}
	}
}

func TestSelectMihomoAssetRejectsAmbiguousAndWrongChannel(t *testing.T) {
	name := "mihomo-linux-amd64-v1-alpha-148bb6b.gz"
	for _, assets := range [][]releaseAsset{
		{{Name: name}, {Name: name}},
		{{Name: "mihomo-linux-amd64-v1-alpha-smart-148bb6b.gz"}},
		{{Name: "mihomo-linux-arm64-alpha-148bb6b.gz"}},
	} {
		if got, err := selectMihomoAsset(assets, "linux", "amd64", "preview", "Prerelease-Alpha", ""); err == nil {
			t.Fatalf("unexpected selection: %v", got)
		}
	}
}

func TestUpdateProgressWriter(t *testing.T) {
	var received int
	w := updateProgressWriter{update: func(n int) { received += n }}
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("world")); err != nil {
		t.Fatal(err)
	}
	if received != 10 {
		t.Fatalf("expected 10 bytes, got %d", received)
	}
}
