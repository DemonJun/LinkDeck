package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/probe"
	"linkdeck/internal/store"
)

const releaseURL = "https://api.github.com/repos/MetaCubeX/mihomo/releases/latest"
const maxAsset = 100 << 20
const maxReleaseResponse = 32 << 20

type MihomoUpdateStatus struct {
	CurrentVersion       string `json:"current_version"`
	LatestVersion        string `json:"latest_version"`
	AutoUpdate           bool   `json:"auto_update"`
	LastChecked          string `json:"last_checked"`
	LastError            string `json:"last_error"`
	Updating             bool   `json:"updating"`
	RelayRestartRequired bool   `json:"relay_restart_required"`
	Channel              string `json:"channel"`
	HasGitHubToken       bool   `json:"has_github_token"`
	ProxyNodeID          string `json:"proxy_node_id"`
	Phase                string `json:"phase"`
	DownloadedBytes      int64  `json:"downloaded_bytes"`
	TotalBytes           int64  `json:"total_bytes"`
}
type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}
type releaseInfo struct {
	Tag        string         `json:"tag_name"`
	Prerelease bool           `json:"prerelease"`
	Draft      bool           `json:"draft"`
	Assets     []releaseAsset `json:"assets"`
}
type MihomoUpdater struct {
	cfg            *config.Config
	box            *crypto.Box
	store          *store.Store
	client         *http.Client
	mu             sync.Mutex
	status         MihomoUpdateStatus
	url            string
	installedAt    time.Time
	relayStartedAt func() *time.Time
	proxyForNode   func(context.Context, string) (*url.URL, error)
}

func NewMihomoUpdater(cfg *config.Config, st *store.Store, boxes ...*crypto.Box) *MihomoUpdater {
	u := &MihomoUpdater{cfg: cfg, store: st, url: releaseURL, client: &http.Client{Timeout: 5 * time.Minute}}
	if len(boxes) > 0 {
		u.box = boxes[0]
	}
	if enc, err := st.GetMeta(context.Background(), "mihomo_github_token_enc"); err == nil {
		u.status.HasGitHubToken = enc != ""
	}
	ctx := context.Background()
	auto, _ := st.GetMeta(ctx, "mihomo_auto_update")
	u.status.AutoUpdate = auto == "true"
	u.status.Channel, _ = st.GetMeta(ctx, "mihomo_update_channel")
	u.status.ProxyNodeID, _ = st.GetMeta(ctx, "mihomo_update_proxy_node")
	if !validMihomoChannel(u.status.Channel) {
		u.status.Channel = "release"
	}
	u.status.CurrentVersion, _ = st.GetMeta(ctx, "mihomo_version")
	u.status.LatestVersion, _ = st.GetMeta(ctx, "mihomo_latest_version")
	u.status.LastChecked, _ = st.GetMeta(ctx, "mihomo_last_checked")
	u.status.LastError, _ = st.GetMeta(ctx, "mihomo_last_error")
	return u
}

// SetUpdateProxyResolver resolves a configured node to a currently running local proxy.
func (u *MihomoUpdater) SetUpdateProxyResolver(f func(context.Context, string) (*url.URL, error)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.proxyForNode = f
}

func (u *MihomoUpdater) SetProxyNode(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if len(id) > 128 {
		return errors.New("无效的中继节点")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.status.Updating {
		return errors.New("内核更新中，请稍后修改代理")
	}
	if err := u.store.SetMeta(ctx, "mihomo_update_proxy_node", id); err != nil {
		return err
	}
	u.status.ProxyNodeID = id
	return nil
}

// SetRelayStartedAt supplies the start time of the currently running relay, if any.
func (u *MihomoUpdater) SetRelayStartedAt(f func() *time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.relayStartedAt = f
}
func (u *MihomoUpdater) Status() MihomoUpdateStatus {
	u.mu.Lock()
	status := u.status
	installedAt := u.installedAt
	relay := u.relayStartedAt
	u.mu.Unlock()
	if relay != nil && !installedAt.IsZero() {
		if started := relay(); started != nil && started.Before(installedAt) {
			status.RelayRestartRequired = true
		}
	}
	// The stored release tag describes only the managed binary. Query the actual configured binary otherwise.
	bin, err := probe.FindMihomoBinary(u.cfg.EffectiveMihomoBin())
	if err != nil {
		status.CurrentVersion = ""
	} else if bin != u.cfg.ManagedMihomoPath() || status.CurrentVersion == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, bin, "-v").Output()
		if err == nil {
			status.CurrentVersion = strings.TrimSpace(string(out))
		} else {
			status.CurrentVersion = ""
		}
	}
	return status
}
func (u *MihomoUpdater) SetAuto(ctx context.Context, enabled bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.store.SetMeta(ctx, "mihomo_auto_update", fmt.Sprint(enabled)); err != nil {
		return err
	}
	u.status.AutoUpdate = enabled
	return nil
}

// SetGitHubToken encrypts the credential at rest; an empty value removes it.
func (u *MihomoUpdater) SetGitHubToken(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if strings.ContainsAny(token, "\r\n") {
		return errors.New("无效的 GitHub Token")
	}
	if u.box == nil {
		return errors.New("密钥存储不可用")
	}
	enc := ""
	if token != "" {
		var err error
		enc, err = u.box.EncryptString(token)
		if err != nil {
			return err
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.store.SetMeta(ctx, "mihomo_github_token_enc", enc); err != nil {
		return err
	}
	u.status.HasGitHubToken = enc != ""
	return nil
}

func validMihomoChannel(channel string) bool {
	return channel == "release" || channel == "preview" || channel == "smart"
}

func (u *MihomoUpdater) SetChannel(ctx context.Context, channel string) error {
	if !validMihomoChannel(channel) {
		return errors.New("无效的内核渠道")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.status.Updating {
		return errors.New("内核更新中，请稍后切换渠道")
	}
	if err := u.store.SetMeta(ctx, "mihomo_update_channel", channel); err != nil {
		return err
	}
	if err := u.store.SetMeta(ctx, "mihomo_latest_version", ""); err != nil {
		return err
	}
	if err := u.store.SetMeta(ctx, "mihomo_last_checked", ""); err != nil {
		return err
	}
	u.status.Channel = channel
	u.status.LatestVersion = ""
	u.status.LastChecked = ""
	return nil
}

func (u *MihomoUpdater) StartScheduler(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		s := u.Status()
		last, _ := time.Parse(time.RFC3339, s.LastChecked)
		if s.AutoUpdate && (last.IsZero() || time.Since(last) >= 24*time.Hour) {
			_ = u.Update(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type updateProgressWriter struct{ update func(int) }

func (w updateProgressWriter) Write(p []byte) (int, error) { w.update(len(p)); return len(p), nil }

func (u *MihomoUpdater) setPhase(phase string) {
	u.mu.Lock()
	u.status.Phase = phase
	u.mu.Unlock()
}

func (u *MihomoUpdater) Update(ctx context.Context) (err error) {
	u.mu.Lock()
	if u.status.Updating {
		u.mu.Unlock()
		return errors.New("update already in progress")
	}
	u.status.Updating = true
	u.status.Phase = "checking"
	u.status.DownloadedBytes = 0
	u.status.TotalBytes = 0
	channel := u.status.Channel
	proxyNodeID, proxyResolver := u.status.ProxyNodeID, u.proxyForNode
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.status.Updating = false
		if err != nil {
			u.status.Phase = "failed"
		} else {
			u.status.Phase = "complete"
		}
		u.status.LastChecked = time.Now().UTC().Format(time.RFC3339)
		u.status.LastError = ""
		if err != nil {
			u.status.LastError = err.Error()
		}
		persist := context.Background()
		_ = u.store.SetMeta(persist, "mihomo_last_checked", u.status.LastChecked)
		_ = u.store.SetMeta(persist, "mihomo_last_error", u.status.LastError)
		_ = u.store.SetMeta(persist, "mihomo_latest_version", u.status.LatestVersion)
		_ = u.store.SetMeta(persist, "mihomo_version", u.status.CurrentVersion)
	}()
	client := *u.client
	if proxyNodeID != "" {
		if proxyResolver == nil {
			return errors.New("中继代理不可用")
		}
		proxyURL, err := proxyResolver(ctx, proxyNodeID)
		if err != nil {
			return err
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = http.ProxyURL(proxyURL)
		client.Transport = transport
		defer transport.CloseIdleConnections()
	}
	target, e := assetPrefix(runtime.GOOS, runtime.GOARCH)
	if e != nil {
		return e
	}
	repo := "MetaCubeX/mihomo"
	endpoint := u.url
	if channel == "smart" {
		repo = "lux5am/mihomo-smart"
		endpoint = "https://api.github.com/repos/" + repo + "/releases/latest"
	}
	if channel == "preview" {
		endpoint = "https://api.github.com/repos/" + repo + "/releases/tags/Prerelease-Alpha"
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if e != nil {
		return e
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "LinkDeck-Mihomo-Updater")
	enc, e := u.store.GetMeta(ctx, "mihomo_github_token_enc")
	if e != nil {
		return e
	}
	if enc != "" {
		if u.box == nil {
			return errors.New("GitHub Token 解密不可用")
		}
		token, err := u.box.DecryptString(enc)
		if err != nil {
			return errors.New("GitHub Token 解密失败")
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	apiClient := client
	apiClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := apiClient.Do(req)
	if e != nil {
		return fmt.Errorf("请求 GitHub 发布信息失败: %w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release API HTTP %d", resp.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(resp.Body, maxReleaseResponse+1))
	if e != nil {
		return fmt.Errorf("读取 GitHub 发布信息失败: %w", e)
	}
	if len(body) > maxReleaseResponse {
		return errors.New("GitHub 发布信息超过大小上限")
	}
	var rel releaseInfo
	decoder := json.NewDecoder(bytes.NewReader(body))
	if e = decoder.Decode(&rel); e != nil {
		return fmt.Errorf("解析 GitHub 发布信息失败: %w", e)
	}
	if rel.Draft {
		return errors.New("发布版本不可用")
	}
	if rel.Tag == "" {
		return errors.New("release has no tag")
	}
	u.mu.Lock()
	u.status.LatestVersion = rel.Tag
	current := u.status.CurrentVersion
	u.mu.Unlock()
	installedChannel, _ := u.store.GetMeta(ctx, "mihomo_installed_channel")
	asset, err := selectMihomoAsset(rel.Assets, runtime.GOOS, runtime.GOARCH, channel, rel.Tag, target)
	if err != nil {
		return err
	}
	expected := strings.TrimPrefix(asset.Digest, "sha256:")
	if !strings.HasPrefix(asset.Digest, "sha256:") || len(expected) != 64 {
		return errors.New("release asset lacks a SHA-256 digest")
	}
	if _, e = hex.DecodeString(expected); e != nil {
		return errors.New("invalid SHA-256 digest")
	}
	installedDigest, _ := u.store.GetMeta(ctx, "mihomo_installed_digest")
	if current == rel.Tag && installedChannel == channel && strings.EqualFold(installedDigest, asset.Digest) {
		if _, e := os.Stat(u.cfg.ManagedMihomoPath()); e == nil {
			return nil
		}
	}
	// The release API supplies the URL; constrain its origin to the official release host.
	if !strings.HasPrefix(asset.URL, "https://github.com/"+repo+"/releases/download/") {
		return errors.New("unexpected release asset URL")
	}
	req, e = http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if e != nil {
		return e
	}
	req.Header.Set("User-Agent", "LinkDeck-Mihomo-Updater")
	resp, e = client.Do(req)
	if e != nil {
		return fmt.Errorf("请求内核文件失败: %w", e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("asset download HTTP %d", resp.StatusCode)
	}
	dir := filepath.Dir(u.cfg.ManagedMihomoPath())
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	compressed, e := os.CreateTemp(dir, ".mihomo-download-*")
	if e != nil {
		return e
	}
	defer os.Remove(compressed.Name())
	defer compressed.Close()
	u.mu.Lock()
	u.status.Phase = "downloading"
	u.status.TotalBytes = resp.ContentLength
	if u.status.TotalBytes < 0 {
		u.status.TotalBytes = 0
	}
	u.mu.Unlock()
	progress := updateProgressWriter{update: func(n int) {
		u.mu.Lock()
		u.status.DownloadedBytes += int64(n)
		u.mu.Unlock()
	}}
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(compressed, hash, progress), io.LimitReader(resp.Body, maxAsset+1))
	if e != nil {
		return fmt.Errorf("下载内核文件中断: %w", e)
	}
	if n > maxAsset {
		return errors.New("asset too large")
	}
	u.setPhase("verifying")
	if !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected) {
		return errors.New("release asset checksum mismatch")
	}
	if _, e = compressed.Seek(0, io.SeekStart); e != nil {
		return e
	}
	gz, e := gzip.NewReader(compressed)
	if e != nil {
		return fmt.Errorf("读取内核压缩文件失败: %w", e)
	}
	defer gz.Close()
	tmp, e := os.CreateTemp(dir, ".mihomo-install-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, e = io.Copy(tmp, io.LimitReader(gz, maxAsset+1))
	if e != nil {
		return fmt.Errorf("解压内核文件失败: %w", e)
	}
	if n > maxAsset {
		return errors.New("binary too large")
	}
	if e = tmp.Chmod(0755); e != nil {
		return e
	}
	if e = tmp.Sync(); e != nil {
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, e := exec.CommandContext(checkCtx, tmp.Name(), "-v").CombinedOutput()
	if e != nil {
		return fmt.Errorf("binary validation failed: %w", e)
	}
	if !strings.Contains(strings.ToLower(string(out)), "mihomo") {
		return errors.New("binary validation returned unexpected version output")
	}
	u.setPhase("installing")
	if e = os.Rename(tmp.Name(), u.cfg.ManagedMihomoPath()); e != nil {
		return e
	}
	u.mu.Lock()
	u.status.CurrentVersion = rel.Tag
	_ = u.store.SetMeta(ctx, "mihomo_installed_channel", channel)
	_ = u.store.SetMeta(ctx, "mihomo_installed_digest", asset.Digest)
	u.installedAt = time.Now()
	u.mu.Unlock()
	return nil
}

// selectMihomoAsset favors the standard platform alpha build, then the exact release tag.
func selectMihomoAsset(assets []releaseAsset, goos, arch, channel, tag, fallbackPrefix string) (*releaseAsset, error) {
	base := "mihomo-" + goos + "-" + arch + "-"
	alphaFormat := `alpha-[0-9a-f]+\.gz$`
	if channel == "smart" {
		alphaFormat = `alpha-smart-[0-9a-f]+\.gz$`
	}
	alpha := regexp.MustCompile("^" + regexp.QuoteMeta(base) + alphaFormat)
	var best *releaseAsset
	bestRank := 0
	ambiguous := false
	for i := range assets {
		a := &assets[i]
		name := strings.ToLower(a.Name)
		rank := 0
		switch {
		case alpha.MatchString(name):
			rank = 3
		case name == strings.ToLower(base+tag+".gz"), name == strings.ToLower(fallbackPrefix+tag+".gz"):
			rank = 2
		case strings.HasSuffix(name, ".gz") && (strings.HasPrefix(name, strings.ToLower(fallbackPrefix)) || (channel == "smart" && strings.HasPrefix(name, strings.Replace(strings.ToLower(fallbackPrefix), "mihomo-", "mihomo-smart-", 1)))):
			rank = 1
		}
		if rank > bestRank {
			best, bestRank, ambiguous = a, rank, false
		} else if rank > 0 && rank == bestRank {
			ambiguous = true
		}
	}
	if best == nil {
		return nil, fmt.Errorf("no compatible release asset for %s/%s", goos, arch)
	}
	if ambiguous {
		return nil, fmt.Errorf("找到多个 %s/%s 同优先级内核文件，无法确定应下载的版本", goos, arch)
	}
	return best, nil
}

func assetPrefix(goos, arch string) (string, error) {
	switch goos + "/" + arch {
	case "linux/amd64":
		return "mihomo-linux-amd64-compatible-", nil
	case "linux/arm64":
		return "mihomo-linux-arm64-", nil
	case "darwin/amd64":
		return "mihomo-darwin-amd64-", nil
	case "darwin/arm64":
		return "mihomo-darwin-arm64-", nil
	default:
		return "", fmt.Errorf("unsupported platform %s/%s", goos, arch)
	}
}
