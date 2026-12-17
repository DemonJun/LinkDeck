package parser

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"linkdeck/internal/domain"
	"linkdeck/internal/security"
)

func parseURIList(raw string) (*ParseResult, error) {
	content := raw
	if !strings.Contains(content, "://") {
		if decoded, ok := tryDecodeBase64(content); ok {
			content = decoded
		}
	}

	res := &ParseResult{Detected: domain.ParserURI}
	lines := strings.Split(content, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		if !strings.Contains(line, "://") {
			continue
		}
		res.RawCount++
		node, err := parseSingleURI(line)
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
		return res, fmt.Errorf("no valid URI nodes parsed")
	}
	return res, nil
}

func parseSingleURI(line string) (*ParsedNode, error) {
	lower := strings.ToLower(line)
	switch {
	case strings.HasPrefix(lower, "ss://"):
		return parseSSURI(line)
	case strings.HasPrefix(lower, "trojan://"):
		return parseTrojanURI(line)
	case strings.HasPrefix(lower, "vless://"):
		return parseVLESSURI(line)
	case strings.HasPrefix(lower, "vmess://"):
		return parseVMessURI(line)
	case strings.HasPrefix(lower, "hysteria2://"), strings.HasPrefix(lower, "hy2://"):
		return parseHysteria2URI(line)
	case strings.HasPrefix(lower, "anytls://"):
		return parseAnyTLSURI(line)
	default:
		scheme := strings.SplitN(line, "://", 2)[0]
		return nil, fmt.Errorf("unsupported URI scheme %q", scheme)
	}
}

func parseSSURI(line string) (*ParsedNode, error) {
	body := line[5:]
	name := ""
	if idx := strings.IndexByte(body, '#'); idx >= 0 {
		name, _ = url.QueryUnescape(body[idx+1:])
		body = body[:idx]
	}

	var pluginStr string
	if idx := strings.IndexByte(body, '?'); idx >= 0 {
		q, _ := url.ParseQuery(body[idx+1:])
		pluginStr = q.Get("plugin")
		body = body[:idx]
	}

	var method, password, server string
	var port int

	if strings.Contains(body, "@") {
		// SIP002: base64(method:password)@host:port OR method:password@host:port
		parts := strings.SplitN(body, "@", 2)
		userInfo := parts[0]
		hostPort := parts[1]

		if decoded, err := decodeB64Flexible(userInfo); err == nil && strings.Contains(decoded, ":") {
			userInfo = decoded
		} else if unesc, err := url.QueryUnescape(userInfo); err == nil {
			userInfo = unesc
		}
		mp := strings.SplitN(userInfo, ":", 2)
		if len(mp) != 2 {
			return nil, fmt.Errorf("invalid ss userinfo")
		}
		method, password = mp[0], mp[1]

		h, pStr, err := splitHostPortSafe(hostPort)
		if err != nil {
			return nil, fmt.Errorf("invalid ss host:port")
		}
		server = h
		port, err = strconv.Atoi(pStr)
		if err != nil {
			return nil, fmt.Errorf("invalid ss port")
		}
	} else {
		// Legacy base64(method:password@host:port)
		decoded, err := decodeB64Flexible(body)
		if err != nil {
			return nil, fmt.Errorf("invalid legacy ss base64")
		}
		atIdx := strings.LastIndexByte(decoded, '@')
		if atIdx < 0 {
			return nil, fmt.Errorf("invalid legacy ss format")
		}
		mp := strings.SplitN(decoded[:atIdx], ":", 2)
		if len(mp) != 2 {
			return nil, fmt.Errorf("invalid legacy ss credentials")
		}
		method, password = mp[0], mp[1]
		h, pStr, err := splitHostPortSafe(decoded[atIdx+1:])
		if err != nil {
			return nil, fmt.Errorf("invalid legacy ss host:port")
		}
		server = h
		port, err = strconv.Atoi(pStr)
		if err != nil {
			return nil, fmt.Errorf("invalid legacy ss port")
		}
	}

	if name == "" {
		name = fmt.Sprintf("SS-%s-%d", server, port)
	}
	params := domain.NodeParams{
		Protocol: domain.ProtoSS,
		Server:   server,
		Port:     port,
		Method:   method,
		Password: password,
	}
	if pluginStr != "" {
		parts := strings.Split(pluginStr, ";")
		params.Plugin = parts[0]
		if len(parts) > 1 {
			params.PluginOpts = make(map[string]string)
			for _, kv := range parts[1:] {
				p := strings.SplitN(kv, "=", 2)
				if len(p) == 2 {
					params.PluginOpts[p[0]] = p[1]
				}
			}
		}
	}
	return &ParsedNode{Name: name, Params: params}, nil
}

func parseTrojanURI(line string) (*ParsedNode, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid trojan URI")
	}
	password := u.User.Username()
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		port = 443
	}
	q := u.Query()
	name := u.Fragment
	if name == "" {
		name = fmt.Sprintf("Trojan-%s", u.Hostname())
	}
	params := domain.NodeParams{
		Protocol:    domain.ProtoTrojan,
		Server:      u.Hostname(),
		Port:        port,
		Password:    password,
		TLS:         true,
		SNI:         firstNonEmpty(q.Get("sni"), q.Get("peer")),
		Network:     firstNonEmpty(q.Get("type"), "tcp"),
		WSPath:      q.Get("path"),
		WSHost:      q.Get("host"),
		GRPCService: q.Get("serviceName"),
		Fingerprint: q.Get("fp"),
		SkipCert:    q.Get("allowInsecure") == "1" || q.Get("allowInsecure") == "true",
	}
	if alpn := q.Get("alpn"); alpn != "" {
		params.ALPN = strings.Split(alpn, ",")
	}
	return &ParsedNode{Name: name, Params: params}, nil
}

func parseVLESSURI(line string) (*ParsedNode, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid vless URI")
	}
	uuid := u.User.Username()
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		port = 443
	}
	q := u.Query()
	name := u.Fragment
	if name == "" {
		name = fmt.Sprintf("VLESS-%s", u.Hostname())
	}
	sec := strings.ToLower(q.Get("security"))
	params := domain.NodeParams{
		Protocol:    domain.ProtoVLESS,
		Server:      u.Hostname(),
		Port:        port,
		UUID:        uuid,
		Flow:        q.Get("flow"),
		Network:     firstNonEmpty(q.Get("type"), "tcp"),
		TLS:         sec == "tls" || sec == "reality",
		SNI:         q.Get("sni"),
		Fingerprint: q.Get("fp"),
		WSPath:      q.Get("path"),
		WSHost:      q.Get("host"),
		GRPCService: q.Get("serviceName"),
		RealityPK:   q.Get("pbk"),
		RealitySID:  q.Get("sid"),
		SkipCert:    q.Get("allowInsecure") == "1",
	}
	if alpn := q.Get("alpn"); alpn != "" {
		params.ALPN = strings.Split(alpn, ",")
	}
	return &ParsedNode{Name: name, Params: params}, nil
}

func parseVMessURI(line string) (*ParsedNode, error) {
	body := strings.TrimPrefix(line, "vmess://")
	body = strings.TrimPrefix(body, "VMESS://")
	decoded, err := decodeB64Flexible(body)
	if err != nil {
		return nil, fmt.Errorf("invalid vmess base64")
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(decoded), &raw); err != nil {
		return nil, fmt.Errorf("invalid vmess JSON")
	}
	server := anyStr(raw["add"])
	port := anyInt(raw["port"])
	uuid := anyStr(raw["id"])
	name := firstNonEmpty(anyStr(raw["ps"]), fmt.Sprintf("VMess-%s", server))
	tlsFlag := strings.EqualFold(anyStr(raw["tls"]), "tls")
	params := domain.NodeParams{
		Protocol: domain.ProtoVMess,
		Server:   server,
		Port:     port,
		UUID:     uuid,
		AlterID:  anyInt(raw["aid"]),
		Method:   firstNonEmpty(anyStr(raw["scy"]), "auto"),
		Network:  firstNonEmpty(anyStr(raw["net"]), "tcp"),
		TLS:      tlsFlag,
		SNI:      firstNonEmpty(anyStr(raw["sni"]), anyStr(raw["host"])),
		WSPath:   anyStr(raw["path"]),
		WSHost:   anyStr(raw["host"]),
	}
	return &ParsedNode{Name: name, Params: params}, nil
}

func parseHysteria2URI(line string) (*ParsedNode, error) {
	normalized := line
	if strings.HasPrefix(strings.ToLower(normalized), "hy2://") {
		normalized = "hysteria2://" + normalized[6:]
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("invalid hysteria2 URI")
	}
	password := u.User.Username()
	if p, ok := u.User.Password(); ok && p != "" {
		password = password + ":" + p
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		port = 443
	}
	q := u.Query()
	name := u.Fragment
	if name == "" {
		name = fmt.Sprintf("Hysteria2-%s", u.Hostname())
	}
	params := domain.NodeParams{
		Protocol: domain.ProtoHysteria2,
		Server:   u.Hostname(),
		Port:     port,
		Password: password,
		TLS:      true,
		SNI:      q.Get("sni"),
		Obfs:     q.Get("obfs"),
		ObfsPass: q.Get("obfs-password"),
		SkipCert: q.Get("insecure") == "1" || q.Get("insecure") == "true",
	}
	return &ParsedNode{Name: name, Params: params}, nil
}

func parseAnyTLSURI(line string) (*ParsedNode, error) {
	u, err := url.Parse(line)
	if err != nil {
		return nil, fmt.Errorf("invalid anytls URI")
	}
	password := u.User.Username()
	if p, ok := u.User.Password(); ok && p != "" {
		password = password + ":" + p
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		port = 443
	}
	q := u.Query()
	name := u.Fragment
	if name == "" {
		name = fmt.Sprintf("AnyTLS-%s", u.Hostname())
	}
	params := domain.NodeParams{
		Protocol:    domain.ProtoAnyTLS,
		Server:      u.Hostname(),
		Port:        port,
		Password:    password,
		TLS:         true,
		SNI:         firstNonEmpty(q.Get("sni"), q.Get("peer")),
		Fingerprint: q.Get("fp"),
		SkipCert:    q.Get("insecure") == "1" || q.Get("insecure") == "true" || q.Get("allowInsecure") == "1",
	}
	if alpn := q.Get("alpn"); alpn != "" {
		params.ALPN = strings.Split(alpn, ",")
	}
	return &ParsedNode{Name: name, Params: params}, nil
}

func decodeB64Flexible(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b), nil
		}
	}
	return "", fmt.Errorf("base64 decode failed")
}

func splitHostPortSafe(hp string) (string, string, error) {
	hp = strings.TrimSuffix(strings.TrimSpace(hp), "/")
	return net.SplitHostPort(hp)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func anyStr(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return strconv.FormatInt(int64(t), 10)
	case int:
		return strconv.Itoa(t)
	default:
		return fmt.Sprint(t)
	}
}

func anyInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int64:
		return int(t)
	case float64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(t))
		return n
	default:
		return 0
	}
}

func anyBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true") || t == "1"
	case int:
		return t != 0
	default:
		return false
	}
}
