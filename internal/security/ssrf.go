package security

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	MaxFetchBodyBytes = 5 * 1024 * 1024 // 5 MB limit
	MaxRedirects      = 5
	DefaultFetchTime  = 15 * time.Second
)

// SafeFetcher fetches remote subscription URLs with strict SSRF protection:
// - Only http/https schemes allowed
// - Validates every resolved IP via Dialer.Control (blocks loopback, private, link-local, metadata, multicast)
// - Re-validates every HTTP redirect hop
// - Enforces body size, redirect count, and timeout limits
type SafeFetcher struct {
	client       *http.Client
	allowedHosts map[string]bool
}

// NewSafeFetcher creates an SSRF-protected fetcher with an optional private host allowlist.
func NewSafeFetcher(allowedPrivateHosts []string) *SafeFetcher {
	allowed := make(map[string]bool, len(allowedPrivateHosts))
	for _, h := range allowedPrivateHosts {
		allowed[strings.ToLower(strings.TrimSpace(h))] = true
	}

	dialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("invalid dial address: %w", err)
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("invalid resolved IP %q", host)
			}
			if isBlockedIP(ip) {
				return fmt.Errorf("ssrf blocked: destination IP %s is not public", ip.String())
			}
			return nil
		},
	}

	f := &SafeFetcher{allowedHosts: allowed}

	transport := &http.Transport{
		Proxy:                 nil, // Never silently inherit unknown proxy for SSRF-checked fetch
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if f.isExplicitlyAllowed(host) {
				plain := &net.Dialer{Timeout: 8 * time.Second}
				return plain.DialContext(ctx, network, addr)
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}

	f.client = &http.Client{
		Transport: transport,
		Timeout:   DefaultFetchTime,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= MaxRedirects {
				return fmt.Errorf("too many redirects (max %d)", MaxRedirects)
			}
			if err := f.ValidateURL(req.URL.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
	return f
}

// FetchResult holds the fetched subscription body and safe header metadata.
type FetchResult struct {
	Body         []byte
	Userinfo     string
	ContentType  string
	StatusCode   int
}

// ValidateURL checks scheme, host, and literal IP restrictions before fetching.
func (f *SafeFetcher) ValidateURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q: only http/https allowed", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return fmt.Errorf("URL host is empty")
	}
	if f.isExplicitlyAllowed(host) {
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("ssrf blocked: host %q is private/local", host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if isBlockedIP(ip) {
			return fmt.Errorf("ssrf blocked: literal IP %s is not allowed", host)
		}
	}
	return nil
}

// Fetch downloads a subscription URL enforcing SSRF, timeout, and size guards.
func (f *SafeFetcher) Fetch(ctx context.Context, rawURL string) (*FetchResult, error) {
	if err := f.ValidateURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request failed")
	}
	// Use Mihomo (Clash.Meta) official User-Agent so panels return Mihomo YAML + Subscription-Userinfo.
	req.Header.Set("User-Agent", "clash.meta/v1.19.10 mihomo")
	req.Header.Set("Accept", "*/*")

	// Capture Subscription-Userinfo from intermediate redirect responses too (some panels attach it on 302).
	var redirectUserinfo string
	clientCopy := *f.client
	origCheck := f.client.CheckRedirect
	clientCopy.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if r.Response != nil {
			if ui := strings.TrimSpace(r.Response.Header.Get("Subscription-Userinfo")); ui != "" {
				redirectUserinfo = ui
			}
		}
		return origCheck(r, via)
	}

	resp, err := clientCopy.Do(req)
	if err != nil {
		// Sanitize error so full URL with token/query never leaks into logs or DB.
		return nil, sanitizeFetchErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, MaxFetchBodyBytes+1)
	body, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read upstream body failed: %w", err)
	}
	if len(body) > MaxFetchBodyBytes {
		return nil, fmt.Errorf("upstream response exceeded %d MB limit", MaxFetchBodyBytes/(1024*1024))
	}

	userinfo := strings.TrimSpace(resp.Header.Get("Subscription-Userinfo"))
	if userinfo == "" {
		userinfo = redirectUserinfo
	}

	return &FetchResult{
		Body:        body,
		Userinfo:    userinfo,
		ContentType: resp.Header.Get("Content-Type"),
		StatusCode:  resp.StatusCode,
	}, nil
}

func (f *SafeFetcher) isExplicitlyAllowed(host string) bool {
	return f.allowedHosts[strings.ToLower(strings.TrimSpace(host))]
}

func isBlockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	// Block CGNAT 100.64.0.0/10 & cloud metadata 169.254.169.254 (already covered by LinkLocalUnicast)
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	if cgnat.Contains(ip) {
		return true
	}
	return false
}

// MaskURL returns only scheme + host (and masked path/query) so URLs with secrets are never displayed or logged.
func MaskURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return "无效地址"
	}
	host := u.Hostname()
	if u.Port() != "" {
		host += ":" + u.Port()
	}
	return host
}

// MaskServer masks part of a server hostname or IP for non-secret admin display.
func MaskServer(server string) string {
	s := strings.TrimSpace(server)
	if s == "" {
		return ""
	}
	if ip, err := netip.ParseAddr(s); err == nil {
		if ip.Is4() {
			parts := strings.Split(ip.String(), ".")
			if len(parts) == 4 {
				return parts[0] + "." + parts[1] + ".*.*"
			}
		}
		return ip.String()[:min(8, len(ip.String()))] + "::*"
	}
	parts := strings.Split(s, ".")
	if len(parts) >= 2 {
		lead := parts[0]
		if len(lead) > 3 {
			lead = lead[:2] + "***"
		} else {
			lead = "***"
		}
		return lead + "." + strings.Join(parts[1:], ".")
	}
	return "***"
}

func sanitizeFetchErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("fetch failed: %v", ue.Err)
	}
	return fmt.Errorf("fetch failed: %v", err)
}
