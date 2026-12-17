package parser

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	"linkdeck/internal/domain"
	"linkdeck/internal/security"
)

// ParsedNode is a single normalized node output from a subscription parser.
type ParsedNode struct {
	Name         string
	OriginalName string
	Region       string
	Params       domain.NodeParams
}

// ParseResult contains parsed nodes and detailed diagnostics for snapshot auditing.
type ParseResult struct {
	Nodes       []ParsedNode
	RawCount    int
	ParsedCount int
	Skipped     int
	SkipReasons []string
	Detected    domain.ParserType
}

// Userinfo holds parsed Subscription-Userinfo header fields (nil if not provided).
type Userinfo struct {
	UploadBytes   *int64
	DownloadBytes *int64
	TotalBytes    *int64
	ExpireAt      *time.Time
	Raw           string
}

// ParseUserinfo parses standard `Subscription-Userinfo: upload=...; download=...; total=...; expire=...`.
// Fields absent from the header remain nil (never fabricated as 0 or permanent).
func ParseUserinfo(header string) *Userinfo {
	raw := strings.TrimSpace(header)
	if raw == "" {
		return nil
	}
	u := &Userinfo{Raw: raw}
	foundAny := false
	for _, part := range strings.Split(raw, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			// Some panels emit float or scientific notation (e.g. 1.07e+11 or 1234.0)
			if f, fErr := strconv.ParseFloat(v, 64); fErr == nil && f >= 0 {
				n = int64(f)
			} else {
				continue
			}
		}
		switch k {
		case "upload":
			val := n
			u.UploadBytes = &val
			foundAny = true
		case "download":
			val := n
			u.DownloadBytes = &val
			foundAny = true
		case "total":
			val := n
			u.TotalBytes = &val
			foundAny = true
		case "expire":
			if n > 0 {
				t := time.Unix(n, 0).UTC()
				u.ExpireAt = &t
				foundAny = true
			}
		}
	}
	if !foundAny {
		return nil
	}
	return u
}

// Parse decodes raw subscription text using the configured parser (or auto-detection).
func Parse(raw string, kind domain.ParserType) (*ParseResult, error) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(raw, "\xef\xbb\xbf"))
	if trimmed == "" {
		return &ParseResult{Detected: kind}, fmt.Errorf("empty subscription payload")
	}

	switch kind {
	case domain.ParserMihomo:
		return parseMihomoYAML(trimmed)
	case domain.ParserSurge:
		return parseSurge(trimmed)
	case domain.ParserURI:
		return parseURIList(trimmed)
	case domain.ParserAuto, "":
		return autoParse(trimmed)
	default:
		return autoParse(trimmed)
	}
}

func autoParse(trimmed string) (*ParseResult, error) {
	// 1. Check Mihomo/Clash YAML (`proxies:` key)
	if looksLikeMihomoYAML(trimmed) {
		res, err := parseMihomoYAML(trimmed)
		if err == nil && res.ParsedCount > 0 {
			return res, nil
		}
		// Keep the real Mihomo YAML error instead of masking it with URI parse noise!
		if err != nil {
			return res, err
		}
	}
	// 2. Check Surge `[Proxy]` or Surge policy list lines
	if looksLikeSurge(trimmed) {
		res, err := parseSurge(trimmed)
		if err == nil && res.ParsedCount > 0 {
			return res, nil
		}
		if err != nil {
			return res, err
		}
	}
	// 3. Fallback to URI / Base64 URI list
	res, err := parseURIList(trimmed)
	if err == nil && res.ParsedCount > 0 {
		return res, nil
	}
	// 4. Try decoding Base64 into YAML or Surge if someone base64-encoded them
	if decoded, ok := tryDecodeBase64(trimmed); ok {
		if looksLikeMihomoYAML(decoded) {
			return parseMihomoYAML(decoded)
		}
		if looksLikeSurge(decoded) {
			return parseSurge(decoded)
		}
	}
	if err != nil {
		return res, err
	}
	return res, fmt.Errorf("no valid proxy nodes found in payload")
}

func validateNodeParams(p domain.NodeParams) error {
	if err := security.ValidateHost(p.Server); err != nil {
		return err
	}
	if err := security.ValidatePort(p.Port); err != nil {
		return err
	}
	for k, v := range map[string]string{
		"password":     p.Password,
		"uuid":         p.UUID,
		"method":       p.Method,
		"sni":          p.SNI,
		"ws_path":      p.WSPath,
		"ws_host":      p.WSHost,
		"grpc_service": p.GRPCService,
		"flow":         p.Flow,
		"obfs":         p.Obfs,
		"obfs_pass":    p.ObfsPass,
	} {
		if err := security.ValidateFieldNoControl(k, v); err != nil {
			return err
		}
	}
	switch p.Protocol {
	case domain.ProtoSS:
		if p.Method == "" || p.Password == "" {
			return fmt.Errorf("shadowsocks requires method and password")
		}
	case domain.ProtoTrojan:
		if p.Password == "" {
			return fmt.Errorf("trojan requires password")
		}
	case domain.ProtoVLESS, domain.ProtoVMess:
		if p.UUID == "" {
			return fmt.Errorf("%s requires uuid", p.Protocol)
		}
	case domain.ProtoHysteria2:
		if p.Password == "" {
			return fmt.Errorf("hysteria2 requires password")
		}
	case domain.ProtoAnyTLS:
		if p.Password == "" {
			return fmt.Errorf("anytls requires password")
		}
	default:
		return fmt.Errorf("unsupported protocol %q", p.Protocol)
	}
	return nil
}

// InferRegion guesses a 2-letter region code from node display name.
func InferRegion(name string) string {
	upper := strings.ToUpper(name)
	rules := []struct {
		code     string
		keywords []string
	}{
		{"HK", []string{"香港", "港湾", "HONG KONG", "HONGKONG", "🇭🇰", " HK", "HK-", "HK_", "[HK]", "HK "}},
		{"MO", []string{"澳门", "MACAU", "🇲🇴", "MO-", "MO_"}},
		{"JP", []string{"日本", "东京", "大阪", "TOKYO", "OSAKA", "JAPAN", "🇯🇵", " JP", "JP-", "JP_", "[JP]", "JP "}},
		{"SG", []string{"新加坡", "狮城", "樟宜", "SINGAPORE", "🇸🇬", " SG", "SG-", "SG_", "[SG]", "SG "}},
		{"US", []string{"美国", "洛杉矶", "硅谷", "西雅图", "西岸", "纽约", "美西", "美东", "UNITED STATES", "AMERICA", "🇺🇸", " US", "US-", "US_", "[US]", "US "}},
		{"TW", []string{"台湾", "台北", "彰化", "TAIWAN", "TAIPEI", "🇹🇼", " TW", "TW-", "TW_", "[TW]", "TW "}},
		{"KR", []string{"韩国", "首尔", "KOREA", "SEOUL", "🇰🇷", " KR", "KR-"}},
		{"UK", []string{"英国", "伦敦", "LONDON", "UNITED KINGDOM", "🇬🇧", " UK", "UK-"}},
		{"DE", []string{"德国", "法兰克福", "GERMANY", "FRANKFURT", "🇩🇪", " DE", "DE-"}},
		{"FR", []string{"法国", "巴黎", "FRANCE", "PARIS", "🇫🇷", " FR", "FR-"}},
		{"NL", []string{"荷兰", "阿姆斯特丹", "NETHERLANDS", "🇳🇱", " NL", "NL-"}},
		{"MY", []string{"马来西亚", "马来", "吉隆坡", "MALAYSIA", "🇲🇾", " MY", "MY-"}},
		{"IN", []string{"印度", "孟买", "INDIA", "MUMBAI", "🇮🇳", " IN", "IN-"}},
		{"LT", []string{"立陶宛", "LITHUANIA", "🇱🇹", " LT", "LT-"}},
		{"CA", []string{"加拿大", "多伦多", "CANADA", "🇨🇦", " CA", "CA-"}},
		{"AU", []string{"澳大利亚", "悉尼", "AUSTRALIA", "🇦🇺", " AU", "AU-"}},
	}
	for _, r := range rules {
		for _, kw := range r.keywords {
			if strings.Contains(upper, kw) {
				return r.code
			}
		}
	}
	return "OTHER"
}

func tryDecodeBase64(s string) (string, bool) {
	compact := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
	if len(compact) < 12 {
		return "", false
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(compact); err == nil && len(b) > 0 {
			text := string(b)
			if strings.Contains(text, "://") || strings.Contains(text, "proxies:") || strings.Contains(text, "[Proxy]") {
				return text, true
			}
		}
	}
	return "", false
}

func addSkipReason(res *ParseResult, reason string) {
	res.Skipped++
	if len(res.SkipReasons) < 20 {
		res.SkipReasons = append(res.SkipReasons, reason)
	}
}
