package probe

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"linkdeck/internal/domain"
)

// DefaultSpeedTestURLs provides a multi-CDN fallback chain that avoids Cloudflare 429 rate limits on shared proxy IPs.
var DefaultSpeedTestURLs = []string{
	"https://dl.google.com/chrome/mac/universal/stable/GGRO/googlechrome.dmg",
	"https://cachefly.cachefly.net/50mb.test",
	"https://download.cdn.mozilla.net/pub/firefox/releases/133.0/win64/en-US/Firefox%20Setup%20133.0.exe",
	"https://speed.cloudflare.com/__down?bytes=25000000",
}

// RunDownloadSpeedCheck streams from targetURL through the proxy-bound HTTP client,
// stopping cleanly as soon as EITHER maxBytes OR maxDuration (measured from first body byte) is reached.
func RunDownloadSpeedCheck(
	ctx context.Context,
	baseClient *http.Client,
	targetURL string,
	maxBytes int64,
	maxDuration time.Duration,
) domain.SpeedResult {
	now := time.Now().UTC()
	if maxBytes <= 0 {
		maxBytes = 25 * 1024 * 1024
	}
	if maxDuration <= 0 {
		maxDuration = 6 * time.Second
	}

	// Give connect + TLS handshake up to 6s plus download window
	reqCtx, cancel := context.WithTimeout(ctx, maxDuration+6*time.Second)
	defer cancel()

	// Clone client with expanded timeout so body read is bounded by our explicit transfer timer
	c := *baseClient
	c.Timeout = maxDuration + 6*time.Second

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return domain.SpeedResult{Status: "fail", ErrorDetail: "无效的测速地址", TestedAt: now}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Encoding", "identity") // Measure raw wire payload without gzip distortion
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", maxBytes-1))

	resp, err := c.Do(req)
	if err != nil {
		out := classifyTransportError(err)
		return domain.SpeedResult{Status: "fail", ErrorDetail: out.ReasonDetail, TestedAt: time.Now().UTC()}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.SpeedResult{
			Status:      "fail",
			ErrorDetail: fmt.Sprintf("测速端点返回 HTTP %d", resp.StatusCode),
			TestedAt:    time.Now().UTC(),
		}
	}
	if ct := strings.ToLower(resp.Header.Get("Content-Type")); strings.Contains(ct, "text/html") {
		return domain.SpeedResult{
			Status:      "fail",
			ErrorDetail: "测速端点返回 HTML 页面而非二进制载荷",
			TestedAt:    time.Now().UTC(),
		}
	}

	// Start body transfer timer once response headers arrive; enforce hard deadline after maxDuration
	start := time.Now()
	stopTimer := time.AfterFunc(maxDuration, func() {
		cancel()
	})
	defer stopTimer.Stop()

	buf := make([]byte, 32*1024)
	var totalBytes int64
	for totalBytes < maxBytes {
		remain := maxBytes - totalBytes
		toRead := buf
		if int64(len(toRead)) > remain {
			toRead = buf[:remain]
		}
		n, rErr := resp.Body.Read(toRead)
		if n > 0 {
			totalBytes += int64(n)
		}
		if rErr != nil {
			if rErr == io.EOF || reqCtx.Err() != nil {
				break
			}
			// If we already downloaded meaningful data (>= 256 KB) before peer reset, still compute speed; else fail
			if totalBytes < 256*1024 {
				return domain.SpeedResult{
					Status:      "fail",
					Bytes:       totalBytes,
					DurationMS:  max(1, int(time.Since(start).Milliseconds())),
					ErrorDetail: "测速传输中断: " + truncate(rErr.Error(), 90),
					TestedAt:    time.Now().UTC(),
				}
			}
			break
		}
	}

	elapsed := time.Since(start)
	if elapsed < 10*time.Millisecond {
		elapsed = 10 * time.Millisecond
	}
	if totalBytes == 0 {
		return domain.SpeedResult{
			Status:      "fail",
			DurationMS:  int(elapsed.Milliseconds()),
			ErrorDetail: "未收到测速响应数据",
			TestedAt:    time.Now().UTC(),
		}
	}

	secs := elapsed.Seconds()
	mbPerSec := float64(totalBytes) / (1024.0 * 1024.0) / secs
	megabits := (float64(totalBytes) * 8.0) / 1_000_000.0 / secs

	return domain.SpeedResult{
		Status:        "pass",
		Bytes:         totalBytes,
		DurationMS:    max(1, int(elapsed.Milliseconds())),
		SpeedMBps:     math.Round(mbPerSec*100) / 100,
		SpeedMegabits: math.Round(megabits*10) / 10,
		TestedAt:      time.Now().UTC(),
	}
}

// RunDownloadSpeedWithFallback tries candidate speed-test CDN URLs in order so an endpoint-specific
// HTTP 429 or blocked exit route automatically fails over to another global CDN.
func RunDownloadSpeedWithFallback(
	ctx context.Context,
	baseClient *http.Client,
	urls []string,
	maxBytes int64,
	maxDuration time.Duration,
) domain.SpeedResult {
	if len(urls) == 0 {
		urls = DefaultSpeedTestURLs
	}
	var last domain.SpeedResult
	transportFails := 0
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		res := RunDownloadSpeedCheck(ctx, baseClient, u, maxBytes, maxDuration)
		if res.Status == "pass" {
			return res
		}
		last = res
		if !strings.HasPrefix(res.ErrorDetail, "测速端点返回") {
			transportFails++
			if transportFails >= 2 {
				break
			}
		}
	}
	if last.Status == "" {
		last = domain.SpeedResult{Status: "fail", ErrorDetail: "未配置可用测速端点", TestedAt: time.Now().UTC()}
	}
	return last
}

// SpeedProgressFn is called immediately after each node finishes its serial speed benchmark.
type SpeedProgressFn func(done, total int, res domain.SpeedResult)

// SpeedTestBatch executes download speed benchmarks STRICTLY SERIALLY (concurrency=1)
// through a single isolated Mihomo session so nodes never compete for local bandwidth.
func (e *ProbeExecutor) SpeedTestBatch(
	ctx context.Context,
	runID string,
	targets []NodeTarget,
	progress SpeedProgressFn,
) ([]domain.SpeedResult, error) {
	if len(targets) == 0 {
		return nil, nil
	}

	useMock := e.mockFn != nil || e.cfg.ProbeMode == "mock"
	var session TunnelSession
	if !useMock {
		runner, err := NewMihomoRunner(e.cfg.EffectiveMihomoBin(), e.cfg.ProbeTimeout, e.cfg.ProbeDoHServers...)
		if err != nil {
			return nil, fmt.Errorf("未安装系统管理的 Mihomo 内核: %w", err)
		}
		session, err = runner.StartSession(ctx, targets)
		if err != nil {
			return nil, err
		}
		defer session.Close()
	}

	results := make([]domain.SpeedResult, 0, len(targets))
	for i, tgt := range targets {
		if ctx.Err() != nil {
			break
		}
		var res domain.SpeedResult
		if useMock {
			mbps := 12.5
			res = domain.SpeedResult{
				Status:        "pass",
				Bytes:         e.cfg.SpeedTestMaxBytes,
				DurationMS:    2000,
				SpeedMBps:     mbps,
				SpeedMegabits: math.Round(mbps*8.3886*10) / 10,
				TestedAt:      time.Now().UTC(),
			}
		} else {
			client, err := session.ClientFor(tgt.Node.ID)
			if err != nil {
				res = domain.SpeedResult{
					Status:      "fail",
					ErrorDetail: err.Error(),
					TestedAt:    time.Now().UTC(),
				}
			} else {
				urls := e.cfg.SpeedTestURLs
				if len(urls) == 0 && strings.TrimSpace(e.cfg.SpeedTestURL) != "" {
					urls = []string{strings.TrimSpace(e.cfg.SpeedTestURL)}
				}
				res = RunDownloadSpeedWithFallback(ctx, client, urls, e.cfg.SpeedTestMaxBytes, e.cfg.SpeedTestDuration)
			}
		}
		res.RunID = runID
		res.NodeID = tgt.Node.ID
		res.NodeRevision = tgt.Node.Revision
		results = append(results, res)

		if progress != nil {
			progress(i+1, len(targets), res)
		}
	}
	return results, nil
}
