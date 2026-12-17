package parser

import (
	"fmt"
	"strconv"
	"strings"

	"linkdeck/internal/domain"
	"linkdeck/internal/security"
)

func looksLikeSurge(raw string) bool {
	if strings.Contains(raw, "[Proxy]") {
		return true
	}
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") {
			continue
		}
		if strings.Contains(t, "=") {
			rhs := strings.TrimSpace(strings.SplitN(t, "=", 2)[1])
			lower := strings.ToLower(rhs)
			if strings.HasPrefix(lower, "ss,") || strings.HasPrefix(lower, "trojan,") ||
				strings.HasPrefix(lower, "vmess,") || strings.HasPrefix(lower, "hysteria2,") ||
				strings.HasPrefix(lower, "shadowsocks,") || strings.HasPrefix(lower, "anytls,") {
				return true
			}
		}
	}
	return false
}

func parseSurge(raw string) (*ParseResult, error) {
	res := &ParseResult{Detected: domain.ParserSurge}
	lines := strings.Split(raw, "\n")

	hasSectionHeader := strings.Contains(raw, "[Proxy]")
	inProxySection := !hasSectionHeader

	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") || strings.HasPrefix(t, "//") {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			inProxySection = strings.EqualFold(t, "[Proxy]")
			continue
		}
		if !inProxySection {
			continue
		}
		eqIdx := strings.IndexByte(t, '=')
		if eqIdx <= 0 {
			continue
		}
		name := strings.TrimSpace(t[:eqIdx])
		rhs := strings.TrimSpace(t[eqIdx+1:])
		if strings.EqualFold(rhs, "direct") || strings.EqualFold(rhs, "reject") || strings.EqualFold(rhs, "reject-tinygif") {
			continue
		}

		res.RawCount++
		node, err := parseSurgeProxyLine(name, rhs)
		if err != nil {
			addSkipReason(res, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if err := validateNodeParams(node.Params); err != nil {
			addSkipReason(res, fmt.Sprintf("%s: %v", name, err))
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
		return res, fmt.Errorf("no valid Surge proxy entries found")
	}
	return res, nil
}

func parseSurgeProxyLine(name, rhs string) (*ParsedNode, error) {
	parts := strings.Split(rhs, ",")
	if len(parts) < 3 {
		return nil, fmt.Errorf("incomplete Surge proxy definition")
	}
	typ := strings.ToLower(strings.TrimSpace(parts[0]))
	server := strings.TrimSpace(parts[1])
	port, err := strconv.Atoi(strings.TrimSpace(parts[2]))
	if err != nil {
		return nil, fmt.Errorf("invalid port")
	}

	kv := make(map[string]string)
	var positional []string
	for _, part := range parts[3:] {
		p := strings.TrimSpace(part)
		if idx := strings.IndexByte(p, '='); idx > 0 {
			k := strings.ToLower(strings.TrimSpace(p[:idx]))
			v := strings.Trim(strings.TrimSpace(p[idx+1:]), `"`)
			kv[k] = v
		} else if p != "" {
			positional = append(positional, strings.Trim(p, `"`))
		}
	}

	p := domain.NodeParams{
		Server:   server,
		Port:     port,
		SNI:      kv["sni"],
		SkipCert: kv["skip-cert-verify"] == "true",
		WSPath:   kv["ws-path"],
	}
	if kv["ws"] == "true" {
		p.Network = "ws"
	} else {
		p.Network = "tcp"
	}
	if hdr := kv["ws-headers"]; hdr != "" {
		if strings.HasPrefix(strings.ToLower(hdr), "host:") {
			p.WSHost = strings.TrimSpace(hdr[5:])
		}
	}

	switch typ {
	case "ss", "shadowsocks":
		p.Protocol = domain.ProtoSS
		p.Method = kv["encrypt-method"]
		p.Password = kv["password"]
		// Support Loon positional format: Shadowsocks, server, port, method, password
		if p.Method == "" && len(positional) >= 2 {
			p.Method = positional[0]
			p.Password = positional[1]
		}
	case "trojan":
		p.Protocol = domain.ProtoTrojan
		p.TLS = true
		p.Password = kv["password"]
		if p.Password == "" && len(positional) >= 1 {
			p.Password = positional[0]
		}
	case "vmess":
		p.Protocol = domain.ProtoVMess
		p.UUID = firstNonEmpty(kv["username"], kv["uuid"])
		p.TLS = kv["tls"] == "true"
		p.Method = firstNonEmpty(kv["encrypt-method"], "auto")
	case "hysteria2":
		p.Protocol = domain.ProtoHysteria2
		p.TLS = true
		p.Password = kv["password"]
	case "anytls":
		p.Protocol = domain.ProtoAnyTLS
		p.TLS = true
		p.Password = kv["password"]
		if p.Password == "" && len(positional) >= 1 {
			p.Password = positional[0]
		}
	default:
		return nil, fmt.Errorf("unsupported Surge proxy type %q", typ)
	}

	return &ParsedNode{Name: name, Params: p}, nil
}
