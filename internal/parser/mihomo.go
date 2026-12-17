package parser

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"linkdeck/internal/domain"
	"linkdeck/internal/security"
)

// restrictedMihomoDoc ONLY unmarshals `proxies:` — rules, scripts, dns, external controllers,
// proxy-providers, and arbitrary extensions are intentionally ignored for safety.
type restrictedMihomoDoc struct {
	Proxies []map[string]any `yaml:"proxies"`
}

func looksLikeMihomoYAML(raw string) bool {
	for _, line := range strings.Split(raw, "\n") {
		trimmedRight := strings.TrimRight(line, " \t\r")
		if trimmedRight == "proxies:" || strings.HasPrefix(trimmedRight, "proxies: ") {
			return true
		}
	}
	return false
}

// extractProxiesSection slices out ONLY the top-level `proxies:` block from a Clash/Mihomo YAML.
// This avoids failing on non-strict YAML syntax in unrelated sections (like `dns:`, `nameserver-policy:`,
// `rules:`, or `proxy-groups:`) and enforces restricted parsing so scripts/rules are never evaluated.
func extractProxiesSection(raw string) (string, bool) {
	lines := strings.Split(raw, "\n")
	start := -1
	for i, line := range lines {
		noCR := strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(noCR)
		if len(noCR) > 0 && (noCR[0] == ' ' || noCR[0] == '\t') {
			continue // Not a top-level key
		}
		if trimmed == "proxies:" || strings.HasPrefix(trimmed, "proxies: ") {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}

	var out []string
	out = append(out, strings.TrimRight(lines[start], "\r"))
	for i := start + 1; i < len(lines); i++ {
		noCR := strings.TrimRight(lines[i], "\r")
		trimmed := strings.TrimSpace(noCR)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			out = append(out, noCR)
			continue
		}
		// Another top-level key (no leading whitespace and not a YAML sequence item `- `) ends `proxies:`
		if noCR[0] != ' ' && noCR[0] != '\t' && !strings.HasPrefix(noCR, "-") {
			break
		}
		out = append(out, noCR)
	}
	return strings.Join(out, "\n"), true
}

func parseMihomoYAML(raw string) (*ParseResult, error) {
	section := raw
	if extracted, ok := extractProxiesSection(raw); ok {
		section = extracted
	}

	var doc restrictedMihomoDoc
	var proxies []map[string]any
	if err := yaml.Unmarshal([]byte(section), &doc); err == nil && len(doc.Proxies) > 0 {
		proxies = doc.Proxies
	} else {
		// Fallback: split individual `- ...` items inside `proxies:` so one malformed entry
		// (e.g. unquoted special chars) doesn't break all other valid proxies.
		items := splitYAMLSequenceItems(section)
		var fallbackErrs []string
		for _, item := range items {
			var list []map[string]any
			if uErr := yaml.Unmarshal([]byte(item), &list); uErr == nil && len(list) > 0 {
				proxies = append(proxies, list...)
				continue
			}
			// Try sanitizing unquoted flow-map values if single-line `- { ... }`
			if fixed, ok := tryParseFlowProxyLine(item); ok {
				proxies = append(proxies, fixed)
				continue
			}
			fallbackErrs = append(fallbackErrs, truncateStr(strings.TrimSpace(item), 80))
		}
		if len(proxies) == 0 {
			if err != nil {
				return &ParseResult{Detected: domain.ParserMihomo, SkipReasons: fallbackErrs}, fmt.Errorf("Mihomo YAML 解析失败: %w", err)
			}
			return &ParseResult{Detected: domain.ParserMihomo}, fmt.Errorf("Mihomo YAML 中未找到有效的 proxies 条目")
		}
	}

	res := &ParseResult{Detected: domain.ParserMihomo}
	for _, entry := range proxies {
		res.RawCount++
		node, err := mapMihomoProxy(entry)
		if err != nil {
			addSkipReason(res, err.Error())
			continue
		}
		if err := validateNodeParams(node.Params); err != nil {
			addSkipReason(res, fmt.Sprintf("%s: %v", node.Name, err))
			continue
		}
		node.Name = security.SanitizeNodeName(node.Name)
		if skip, reason := IsNonNodeBanner(node.Name, node.Params); skip {
			addSkipReason(res, fmt.Sprintf("%s: %s", node.Name, reason))
			continue
		}
		node.Region = InferRegion(node.Name)
		res.Nodes = append(res.Nodes, *node)
		res.ParsedCount++
	}
	if res.ParsedCount == 0 {
		sample := ""
		if len(res.SkipReasons) > 0 {
			sample = " (" + res.SkipReasons[0] + ")"
		}
		return res, fmt.Errorf("Mihomo YAML 共 %d 条节点，但全部被跳过或暂不支持%s", res.RawCount, sample)
	}
	return res, nil
}

// ExtractProxyDNSPolicy safely extracts ONLY `proxy-server-nameserver-policy` entries
// from a Mihomo YAML document, strictly validating domain keys and DoH/DNS server values.
func ExtractProxyDNSPolicy(raw string) map[string][]string {
	out := make(map[string][]string)
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(line, "proxy-server-nameserver-policy:") {
			continue
		}
		rhs := strings.TrimSpace(strings.TrimPrefix(line, "proxy-server-nameserver-policy:"))
		if !strings.HasPrefix(rhs, "{") || !strings.HasSuffix(rhs, "}") {
			continue
		}
		inner := strings.TrimSpace(rhs[1 : len(rhs)-1])
		// Parse comma-separated `domain: ['https://...', ...]` entries cleanly even with unquoted `+.domain`
		for len(inner) > 0 {
			inner = strings.TrimLeft(inner, " ,")
			if inner == "" {
				break
			}
			colon := strings.IndexByte(inner, ':')
			if colon <= 0 {
				break
			}
			key := strings.Trim(strings.TrimSpace(inner[:colon]), `"'`)
			rest := strings.TrimSpace(inner[colon+1:])
			if !strings.HasPrefix(rest, "[") {
				break
			}
			closeIdx := strings.IndexByte(rest, ']')
			if closeIdx < 0 {
				break
			}
			listStr := rest[1:closeIdx]
			inner = rest[closeIdx+1:]

			if !isSafeDNSPolicyKey(key) {
				continue
			}
			var servers []string
			for _, item := range strings.Split(listStr, ",") {
				sv := strings.Trim(strings.TrimSpace(item), `"'`)
				if isSafeDNSServer(sv) {
					servers = append(servers, sv)
				}
			}
			if len(servers) > 0 {
				out[key] = servers
			}
		}
	}
	return out
}

func isSafeDNSPolicyKey(k string) bool {
	if k == "" || len(k) > 128 {
		return false
	}
	for _, r := range k {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '+' || r == '*') {
			return false
		}
	}
	return strings.Contains(k, ".")
}

func isSafeDNSServer(s string) bool {
	if s == "" || len(s) > 200 || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "tls://") || strings.HasPrefix(lower, "udp://") || strings.HasPrefix(lower, "tcp://")
}

// splitYAMLSequenceItems splits a `proxies:` block into standalone single-item YAML sequence snippets.
func splitYAMLSequenceItems(section string) []string {
	lines := strings.Split(section, "\n")
	var items []string
	var cur []string
	itemIndent := -1

	flush := func() {
		if len(cur) > 0 {
			items = append(items, strings.Join(cur, "\n"))
			cur = nil
		}
	}

	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || trimmed == "proxies:" {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if strings.HasPrefix(trimmed, "- ") && (itemIndent == -1 || indent <= itemIndent) {
			flush()
			itemIndent = indent
			cur = append(cur, trimmed)
		} else if len(cur) > 0 {
			// Normalize indentation relative to the `- ` item
			if indent > itemIndent {
				cur = append(cur, "  "+trimmed)
			} else {
				cur = append(cur, line)
			}
		}
	}
	flush()
	return items
}

// tryParseFlowProxyLine handles Clash flow-style single-line entries `- {name: ..., type: ss, ...}`
// that may contain unquoted special characters in `name`.
func tryParseFlowProxyLine(item string) (map[string]any, bool) {
	t := strings.TrimSpace(item)
	t = strings.TrimPrefix(t, "-")
	t = strings.TrimSpace(t)
	if !strings.HasPrefix(t, "{") || !strings.HasSuffix(t, "}") {
		return nil, false
	}
	// Try direct YAML map parse first
	var m map[string]any
	if err := yaml.Unmarshal([]byte(t), &m); err == nil && len(m) > 0 {
		return m, true
	}
	return nil, false
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

func mapMihomoProxy(m map[string]any) (*ParsedNode, error) {
	name := anyStr(m["name"])
	typ := strings.ToLower(anyStr(m["type"]))
	server := anyStr(m["server"])
	port := anyInt(m["port"])
	if name == "" {
		name = fmt.Sprintf("%s-%s", strings.ToUpper(typ), server)
	}

	p := domain.NodeParams{
		Server:      server,
		Port:        port,
		Network:     firstNonEmpty(strings.ToLower(anyStr(m["network"])), "tcp"),
		TLS:         anyBool(m["tls"]),
		SNI:         firstNonEmpty(anyStr(m["sni"]), anyStr(m["servername"])),
		Fingerprint: anyStr(m["client-fingerprint"]),
		SkipCert:    anyBool(m["skip-cert-verify"]),
	}

	if alpnRaw, ok := m["alpn"].([]any); ok {
		for _, a := range alpnRaw {
			if s := anyStr(a); s != "" {
				p.ALPN = append(p.ALPN, s)
			}
		}
	}
	if wsOpts, ok := m["ws-opts"].(map[string]any); ok {
		p.WSPath = anyStr(wsOpts["path"])
		if hdrs, ok := wsOpts["headers"].(map[string]any); ok {
			p.WSHost = firstNonEmpty(anyStr(hdrs["Host"]), anyStr(hdrs["host"]))
		}
	}
	if grpcOpts, ok := m["grpc-opts"].(map[string]any); ok {
		p.GRPCService = anyStr(grpcOpts["grpc-service-name"])
	}
	if realityOpts, ok := m["reality-opts"].(map[string]any); ok {
		p.RealityPK = anyStr(realityOpts["public-key"])
		p.RealitySID = anyStr(realityOpts["short-id"])
		if p.RealityPK != "" {
			p.TLS = true
		}
	}

	switch typ {
	case "ss", "shadowsocks":
		p.Protocol = domain.ProtoSS
		p.Method = firstNonEmpty(anyStr(m["cipher"]), anyStr(m["method"]))
		p.Password = anyStr(m["password"])
		p.Plugin = anyStr(m["plugin"])
		if opts, ok := m["plugin-opts"].(map[string]any); ok {
			p.PluginOpts = make(map[string]string, len(opts))
			for k, v := range opts {
				p.PluginOpts[k] = anyStr(v)
			}
		}
	case "trojan":
		p.Protocol = domain.ProtoTrojan
		p.Password = anyStr(m["password"])
		p.TLS = true
	case "vless":
		p.Protocol = domain.ProtoVLESS
		p.UUID = anyStr(m["uuid"])
		p.Flow = anyStr(m["flow"])
	case "vmess":
		p.Protocol = domain.ProtoVMess
		p.UUID = anyStr(m["uuid"])
		p.AlterID = anyInt(m["alterId"])
		p.Method = firstNonEmpty(anyStr(m["cipher"]), "auto")
	case "hysteria2", "hy2":
		p.Protocol = domain.ProtoHysteria2
		p.Password = anyStr(m["password"])
		p.Obfs = anyStr(m["obfs"])
		p.ObfsPass = anyStr(m["obfs-password"])
		p.TLS = true
	case "anytls":
		p.Protocol = domain.ProtoAnyTLS
		p.Password = anyStr(m["password"])
		p.TLS = true
	default:
		return nil, fmt.Errorf("%s: unsupported Mihomo proxy type %q", name, typ)
	}

	return &ParsedNode{Name: name, Params: p}, nil
}
