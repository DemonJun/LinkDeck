package probe

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"linkdeck/internal/domain"
)

const maxProbeReadBytes = 64 * 1024

// CheckOutcome is the structured evaluation of a single probe target request.
type CheckOutcome struct {
	Status       domain.ProbeStatus
	LatencyMS    *int
	HTTPStatus   int
	ExitEvidence string
	ReasonCode   string
	ReasonDetail string
}

var chatGPTAllowedHosts = map[string]bool{
	"chatgpt.com":     true,
	"www.chatgpt.com": true,
}

var geminiGeoAllowedHosts = map[string]bool{
	"www.cloudflare.com": true,
	"cloudflare.com":     true,
}

// RunBaseCheck executes a lightweight HTTPS liveness probe (connectivitycheck.gstatic.com/generate_204).
// Only HTTP 204 counts as PASS.
func RunBaseCheck(ctx context.Context, client *http.Client, targetURL string) CheckOutcome {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return CheckOutcome{Status: domain.ProbeUnknown, ReasonCode: "BAD_REQUEST", ReasonDetail: "无效的基准目标 URL"}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")

	start := time.Now()
	resp, err := client.Do(req)
	elapsed := max(1, int(time.Since(start).Milliseconds()))
	if err != nil {
		return classifyTransportError(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusNoContent {
		return CheckOutcome{
			Status:       domain.ProbePass,
			LatencyMS:    &elapsed,
			HTTPStatus:   resp.StatusCode,
			ReasonCode:   "OK_204",
			ReasonDetail: fmt.Sprintf("HTTP 204 (%d ms)", elapsed),
		}
	}
	return CheckOutcome{
		Status:       domain.ProbeFail,
		LatencyMS:    &elapsed,
		HTTPStatus:   resp.StatusCode,
		ReasonCode:   fmt.Sprintf("UNEXPECTED_HTTP_%d", resp.StatusCode),
		ReasonDetail: fmt.Sprintf("节点连通性检测 HTTP %d，预期 204", resp.StatusCode),
	}
}

// RunChatGPTWebCheck requests https://chatgpt.com/cdn-cgi/trace via the node proxy,
// validates no Cloudflare challenge, parses ip/loc/colo, and checks SUPPORTED_COUNTRIES / COLO_COUNTRIES.
func RunChatGPTWebCheck(ctx context.Context, client *http.Client, targetURL string) CheckOutcome {
	return runTraceCheck(ctx, client, targetURL, chatGPTAllowedHosts, evaluateChatGPTTrace)
}

// RunGeminiWebCheck requests https://www.cloudflare.com/cdn-cgi/trace via the node proxy,
// validates exit IP and country code, and checks GEMINI_COUNTRIES (CN excluded for personal accounts).
func RunGeminiWebCheck(ctx context.Context, client *http.Client, targetURL string) CheckOutcome {
	return runTraceCheck(ctx, client, targetURL, geminiGeoAllowedHosts, evaluateGeminiGeoTrace)
}

const DefaultGeminiEmbedModel = "gemini-embedding-001"

// RunGeminiTwoStageCheck runs a 2-stage Gemini verification:
// Stage 1: lightweight geo-region check via Cloudflare trace (no API quota spent).
// Stage 2 (only when enabled && Stage 1 passes): real `gemini-embedding-001:embedContent` API call.
func RunGeminiTwoStageCheck(ctx context.Context, client *http.Client, traceURL string, gemCfg GeminiEmbedConfig) CheckOutcome {
	geoOut := RunGeminiWebCheck(ctx, client, traceURL)
	if !gemCfg.Enabled || strings.TrimSpace(gemCfg.APIKey) == "" {
		return geoOut
	}
	if geoOut.Status != domain.ProbePass {
		return geoOut
	}

	embedOut := RunGeminiEmbeddingCheck(ctx, client, gemCfg.APIKey, gemCfg.Model)
	if geoOut.ExitEvidence != "" {
		if embedOut.ExitEvidence != "" {
			embedOut.ExitEvidence = geoOut.ExitEvidence + " · " + embedOut.ExitEvidence
		} else {
			embedOut.ExitEvidence = geoOut.ExitEvidence
		}
	}
	return embedOut
}

// RunGeminiEmbeddingCheck verifies real Gemini API reachability and region eligibility by calling
// Google's `embedContent` endpoint for `gemini-embedding-001` through the node proxy.
// The API key is sent strictly via the `x-goog-api-key` header (never in the URL).
func RunGeminiEmbeddingCheck(ctx context.Context, baseClient *http.Client, apiKey, model string) CheckOutcome {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			ReasonCode:   "GEMINI_KEY_MISSING",
			ReasonDetail: "未配置 Gemini API Key",
		}
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = DefaultGeminiEmbedModel
	}
	model = strings.TrimPrefix(model, "models/")

	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:embedContent", url.PathEscape(model))
	reqBody, _ := json.Marshal(map[string]any{
		"model": "models/" + model,
		"content": map[string]any{
			"parts": []map[string]string{{"text": "ping"}},
		},
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return CheckOutcome{Status: domain.ProbeUnknown, ReasonCode: "BAD_REQUEST", ReasonDetail: "无效的 Gemini API 请求"}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	req.Header.Set("User-Agent", "LinkDeck-Probe/1.0")

	start := time.Now()
	resp, err := baseClient.Do(req)
	elapsed := max(1, int(time.Since(start).Milliseconds()))
	if err != nil {
		return classifyTransportError(err)
	}
	defer resp.Body.Close()

	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxProbeReadBytes))
	return evaluateGeminiEmbeddingResponse(resp.StatusCode, string(rawBody), model, elapsed)
}

func evaluateGeminiEmbeddingResponse(status int, body, model string, elapsed int) CheckOutcome {
	if status >= 200 && status < 300 {
		var parsed struct {
			Embedding struct {
				Values []float64 `json:"values"`
			} `json:"embedding"`
		}
		if err := json.Unmarshal([]byte(body), &parsed); err == nil && len(parsed.Embedding.Values) > 0 {
			return CheckOutcome{
				Status:       domain.ProbePass,
				LatencyMS:    &elapsed,
				HTTPStatus:   status,
				ExitEvidence: fmt.Sprintf("%s · %d维", model, len(parsed.Embedding.Values)),
				ReasonCode:   "GEMINI_EMBED_OK",
				ReasonDetail: fmt.Sprintf("%s Embedding 通过 (%d ms)", model, elapsed),
			}
		}
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ReasonCode:   "GEMINI_EMBED_EMPTY",
			ReasonDetail: "Gemini Embedding 响应缺少向量数据",
		}
	}

	var errResp struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(body), &errResp)
	errMsg := strings.TrimSpace(errResp.Error.Message)
	errStat := strings.ToUpper(strings.TrimSpace(errResp.Error.Status))
	lowerMsg := strings.ToLower(errMsg + " " + body)

	if status == http.StatusTooManyRequests || errStat == "RESOURCE_EXHAUSTED" {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ReasonCode:   "RATE_LIMITED_429",
			ReasonDetail: "Gemini API 触发限流 (429)，未计入失败",
		}
	}
	if status >= 500 {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ReasonCode:   fmt.Sprintf("UPSTREAM_%d", status),
			ReasonDetail: fmt.Sprintf("Gemini 服务端异常 HTTP %d", status),
		}
	}

	// Explicit region restriction -> node cannot use Gemini API (FAIL)
	if strings.Contains(lowerMsg, "location is not supported") ||
		strings.Contains(lowerMsg, "not available in your country") ||
		strings.Contains(lowerMsg, "region") && strings.Contains(lowerMsg, "not supported") {
		return CheckOutcome{
			Status:       domain.ProbeFail,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ReasonCode:   "GEMINI_REGION_UNSUPPORTED",
			ReasonDetail: "Gemini API 不支持当前节点出口地区",
		}
	}

	// Invalid/expired API key -> UNKNOWN so we never poison all nodes as FAIL
	if strings.Contains(lowerMsg, "api_key_invalid") ||
		strings.Contains(lowerMsg, "api key not valid") ||
		strings.Contains(lowerMsg, "api key expired") ||
		strings.Contains(lowerMsg, "invalid api key") {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ReasonCode:   "GEMINI_API_KEY_INVALID",
			ReasonDetail: "Gemini API Key 无效或已过期，未将节点误判为失败",
		}
	}

	detail := fmt.Sprintf("Gemini API 返回 HTTP %d", status)
	if errMsg != "" {
		detail += ": " + truncate(errMsg, 100)
	}
	return CheckOutcome{
		Status:       domain.ProbeFail,
		LatencyMS:    &elapsed,
		HTTPStatus:   status,
		ReasonCode:   fmt.Sprintf("GEMINI_HTTP_%d", status),
		ReasonDetail: detail,
	}
}

type traceEvaluator func(status int, hdr http.Header, body string, elapsed int) CheckOutcome

func runTraceCheck(
	ctx context.Context,
	baseClient *http.Client,
	targetURL string,
	allowedHosts map[string]bool,
	eval traceEvaluator,
) CheckOutcome {
	c := *baseClient
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("REDIRECT_LIMIT")
		}
		host := strings.ToLower(req.URL.Hostname())
		if !allowedHosts[host] {
			return fmt.Errorf("REDIRECT_DISALLOWED:%s", host)
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return CheckOutcome{Status: domain.ProbeUnknown, ReasonCode: "BAD_REQUEST", ReasonDetail: "无效的探测目标 URL"}
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")

	start := time.Now()
	resp, err := c.Do(req)
	elapsed := max(1, int(time.Since(start).Milliseconds()))
	if err != nil {
		if strings.Contains(err.Error(), "REDIRECT_DISALLOWED:") {
			return CheckOutcome{
				Status:       domain.ProbeUnknown,
				ReasonCode:   "REDIRECT_UNAPPROVED",
				ReasonDetail: "重定向至未审批主机，无法确认路径与地区",
			}
		}
		return classifyTransportError(err)
	}
	defer resp.Body.Close()

	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxProbeReadBytes))
	return eval(resp.StatusCode, resp.Header, string(rawBody), elapsed)
}

func evaluateChatGPTTrace(status int, hdr http.Header, body string, elapsed int) CheckOutcome {
	if status == http.StatusTooManyRequests {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "RATE_LIMITED_429",
			ReasonDetail: "触发 429 限流，已退避且不计入通过",
		}
	}
	if strings.EqualFold(strings.TrimSpace(hdr.Get("cf-mitigated")), "challenge") {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "CF_CHALLENGE",
			ReasonDetail: "ChatGPT 请求命中 Cloudflare 挑战页，无法判定通过",
		}
	}
	if status < 200 || status >= 300 {
		return CheckOutcome{
			Status:       domain.ProbeFail,
			HTTPStatus:   status,
			ReasonCode:   fmt.Sprintf("HTTP_%d", status),
			ReasonDetail: fmt.Sprintf("ChatGPT trace 返回 HTTP %d", status),
		}
	}

	fields, err := parseTraceFields(body, "ip", "loc", "colo")
	if err != nil {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "TRACE_PARSE_ERROR",
			ReasonDetail: err.Error(),
		}
	}

	ipStr, loc, colo := fields["ip"], strings.ToUpper(fields["loc"]), strings.ToUpper(fields["colo"])
	if _, err := netip.ParseAddr(ipStr); err != nil || !isUpperLetters(loc, 2) || !isUpperLetters(colo, 3) {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "TRACE_INVALID_FIELDS",
			ReasonDetail: "ChatGPT trace 返回无效的 ip / loc / colo 字段",
		}
	}

	evidence := fmt.Sprintf("ip=%s loc=%s colo=%s", ipStr, loc, colo)
	coloCountry, hasColo := coloCountries[colo]

	if chatGPTCountries[loc] || (hasColo && chatGPTCountries[coloCountry]) {
		return CheckOutcome{
			Status:       domain.ProbePass,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ExitEvidence: evidence,
			ReasonCode:   "TRACE_SUPPORTED",
			ReasonDetail: fmt.Sprintf("loc=%s colo=%s (%d ms)", loc, colo, elapsed),
		}
	}
	if !hasColo {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ExitEvidence: evidence,
			ReasonCode:   "UNKNOWN_COLO",
			ReasonDetail: fmt.Sprintf("无法判定地区：loc=%s colo=%s (未知机房)", loc, colo),
		}
	}
	return CheckOutcome{
		Status:       domain.ProbeFail,
		HTTPStatus:   status,
		ExitEvidence: evidence,
		ReasonCode:   "REGION_UNSUPPORTED",
		ReasonDetail: fmt.Sprintf("地区不支持：loc=%s colo=%s (%s)", loc, colo, coloCountry),
	}
}

func evaluateGeminiGeoTrace(status int, hdr http.Header, body string, elapsed int) CheckOutcome {
	if status == http.StatusTooManyRequests {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "RATE_LIMITED_429",
			ReasonDetail: "出口地区查询触发 429 限流",
		}
	}
	if strings.EqualFold(strings.TrimSpace(hdr.Get("cf-mitigated")), "challenge") {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "CF_CHALLENGE",
			ReasonDetail: "出口 IP 地区查询受到 Cloudflare 挑战",
		}
	}
	if status < 200 || status >= 300 {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   fmt.Sprintf("GEO_HTTP_%d", status),
			ReasonDetail: fmt.Sprintf("出口 IP 地区查询返回 HTTP %d", status),
		}
	}

	fields, err := parseTraceFields(body, "ip", "loc")
	if err != nil {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "GEO_PARSE_ERROR",
			ReasonDetail: err.Error(),
		}
	}

	ipStr, loc := fields["ip"], strings.ToUpper(fields["loc"])
	if _, err := netip.ParseAddr(ipStr); err != nil {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "GEO_INVALID_IP",
			ReasonDetail: "出口 IP 地区查询返回无效 IP",
		}
	}
	if !isUpperLetters(loc, 2) || loc == "XX" {
		return CheckOutcome{
			Status:       domain.ProbeUnknown,
			HTTPStatus:   status,
			ReasonCode:   "GEO_INVALID_LOC",
			ReasonDetail: "出口 IP 地区查询返回无效地区",
		}
	}

	evidence := fmt.Sprintf("ip=%s loc=%s", ipStr, loc)
	if geminiCountries[loc] {
		return CheckOutcome{
			Status:       domain.ProbePass,
			LatencyMS:    &elapsed,
			HTTPStatus:   status,
			ExitEvidence: evidence,
			ReasonCode:   "GEO_SUPPORTED",
			ReasonDetail: fmt.Sprintf("ip=%s loc=%s · 支持地区 (%d ms)", ipStr, loc, elapsed),
		}
	}
	return CheckOutcome{
		Status:       domain.ProbeFail,
		HTTPStatus:   status,
		ExitEvidence: evidence,
		ReasonCode:   "REGION_UNSUPPORTED",
		ReasonDetail: fmt.Sprintf("ip=%s loc=%s · 不在 Gemini 支持地区清单中", ipStr, loc),
	}
}

func parseTraceFields(body string, wanted ...string) (map[string]string, error) {
	wantSet := make(map[string]bool, len(wanted))
	for _, k := range wanted {
		wantSet[k] = true
	}
	fields := make(map[string]string, len(wanted))
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok || !wantSet[k] {
			continue
		}
		if _, dup := fields[k]; dup {
			return nil, fmt.Errorf("trace 返回重复字段 %s", k)
		}
		fields[k] = strings.TrimSpace(v)
	}
	return fields, nil
}

func isUpperLetters(s string, length int) bool {
	if len(s) != length {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

func classifyTransportError(err error) CheckOutcome {
	if errors.Is(err, context.DeadlineExceeded) {
		return CheckOutcome{Status: domain.ProbeFail, ReasonCode: "TIMEOUT", ReasonDetail: "隧道请求超时"}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return CheckOutcome{Status: domain.ProbeFail, ReasonCode: "TIMEOUT", ReasonDetail: "连接或读取超时"}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return CheckOutcome{Status: domain.ProbeFail, ReasonCode: "DNS_ERROR", ReasonDetail: "DNS 解析失败"}
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return CheckOutcome{Status: domain.ProbeFail, ReasonCode: "TLS_ERROR", ReasonDetail: "TLS 证书校验失败"}
	}
	msg := err.Error()
	if strings.Contains(strings.ToLower(msg), "tls") || strings.Contains(strings.ToLower(msg), "handshake") {
		return CheckOutcome{Status: domain.ProbeFail, ReasonCode: "TLS_ERROR", ReasonDetail: "TLS 握手失败"}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		msg = ue.Err.Error()
	}
	return CheckOutcome{Status: domain.ProbeFail, ReasonCode: "CONN_FAILED", ReasonDetail: "连接失败: " + truncate(msg, 120)}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
