package render

import (
	"fmt"
	"strings"

	"linkdeck/internal/domain"
)

// renderSurge generates a Surge external policy list following Sub-Store's official `producers/surge.js`.
func renderSurge(scope domain.FeedScope, candidates []NodeCandidate, masked bool) (string, error) {
	if len(candidates) == 0 {
		if scope == domain.ScopeBase {
			return "", fmt.Errorf("base scope is empty for Surge; publishing blocked")
		}
		return fmt.Sprintf("# LinkDeck Surge External Policy List (%s)\n# 无可用节点：禁止自动回落到普通组，请由主配置显式 REJECT 保底\n", scope), nil
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# LinkDeck Surge External Policy List · scope=%s · count=%d\n", scope, len(candidates)))
	for _, c := range candidates {
		line, err := formatSurgeNode(c, masked)
		if err != nil {
			return "", err
		}
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

func formatSurgeNode(c NodeCandidate, masked bool) (string, error) {
	p := c.Params
	server := maskedServerOrReal(c, masked)

	switch p.Protocol {
	case domain.ProtoSS:
		cipher := p.Method
		if cipher == "" {
			cipher = "none"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s=ss,%s,%d,encrypt-method=%s,password=%q",
			c.OutputName, server, p.Port, cipher, maskedSecretOrReal(p.Password, masked))
		if p.Plugin == "obfs" || p.Plugin == "obfs-local" || p.Plugin == "simple-obfs" {
			mode := p.PluginOpts["mode"]
			if mode == "" {
				mode = p.PluginOpts["obfs"]
			}
			if mode != "" {
				b.WriteString(",obfs=" + mode)
			}
			host := p.PluginOpts["host"]
			if host == "" {
				host = p.PluginOpts["obfs-host"]
			}
			if host != "" {
				b.WriteString(",obfs-host=" + host)
			}
			if uri := p.PluginOpts["path"]; uri != "" {
				b.WriteString(",obfs-uri=" + uri)
			}
		} else if p.Plugin == "shadow-tls" {
			appendSurgeShadowTLS(&b, p, masked)
		}
		b.WriteString(",udp-relay=true")
		return b.String(), nil

	case domain.ProtoTrojan:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=trojan,%s,%d,password=%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.Password, masked))
		appendSurgeWSTransport(&b, p)
		b.WriteString(",tls=true")
		appendSurgeTLSParams(&b, p, true)
		return b.String(), nil

	case domain.ProtoVMess:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=vmess,%s,%d,username=%s",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.UUID, masked))
		if enc := formatSurgeVMessCipher(p.Method); enc != "" {
			b.WriteString(",encrypt-method=" + enc)
		}
		appendSurgeWSTransport(&b, p)
		fmt.Fprintf(&b, ",vmess-aead=%t", p.AlterID == 0)
		fmt.Fprintf(&b, ",tls=%t", p.TLS)
		if p.TLS {
			appendSurgeTLSParams(&b, p, true)
		}
		return b.String(), nil

	case domain.ProtoVLESS:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=vless,%s,%d,username=%s",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.UUID, masked))
		if p.Network == "ws" {
			appendSurgeWSTransport(&b, p)
		} else if p.Network == "grpc" {
			b.WriteString(",grpc=true")
			if p.GRPCService != "" {
				b.WriteString(",grpc-service-name=" + p.GRPCService)
			}
		}
		if p.Flow != "" {
			b.WriteString(",flow=" + p.Flow)
		}
		isReality := p.RealityPK != ""
		if isReality {
			b.WriteString(",reality-public-key=" + p.RealityPK)
			if p.RealitySID != "" {
				b.WriteString(",reality-short-id=" + p.RealitySID)
			}
		}
		tlsOn := p.TLS || isReality
		fmt.Fprintf(&b, ",tls=%t", tlsOn)
		if tlsOn {
			appendSurgeTLSParams(&b, p, true)
		}
		return b.String(), nil

	case domain.ProtoHysteria2:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=hysteria2,%s,%d,password=%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.Password, masked))
		if p.ObfsPass != "" {
			obfsField := "salamander-password"
			if strings.EqualFold(p.Obfs, "gecko") {
				obfsField = "gecko-password"
			}
			fmt.Fprintf(&b, ",%s=%q", obfsField, maskedSecretOrReal(p.ObfsPass, masked))
		}
		appendSurgeTLSParams(&b, p, false)
		return b.String(), nil

	case domain.ProtoAnyTLS:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=anytls,%s,%d,password=%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.Password, masked))
		appendSurgeTLSParams(&b, p, true)
		return b.String(), nil

	case domain.ProtoSOCKS5:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=socks5,%s,%d", c.OutputName, server, p.Port)
		if p.Username != "" {
			fmt.Fprintf(&b, ",username=%s", p.Username)
		}
		if p.Password != "" {
			fmt.Fprintf(&b, ",password=%q", maskedSecretOrReal(p.Password, masked))
		}
		b.WriteString(",udp-relay=true")
		return b.String(), nil

	default:
		return "", fmt.Errorf("surge renderer does not support protocol %s", p.Protocol)
	}
}

func appendSurgeWSTransport(b *strings.Builder, p domain.NodeParams) {
	if p.Network != "ws" {
		return
	}
	b.WriteString(",ws=true")
	if p.WSPath != "" {
		b.WriteString(",ws-path=" + p.WSPath)
	}
	if p.WSHost != "" {
		fmt.Fprintf(b, ",ws-headers=%q", "Host:"+p.WSHost)
	}
}

func appendSurgeTLSParams(b *strings.Builder, p domain.NodeParams, allowClientFP bool) {
	if p.SNI != "" {
		fmt.Fprintf(b, ",sni=%q", p.SNI)
	}
	if len(p.ALPN) > 0 {
		fmt.Fprintf(b, ",alpn=%q", strings.Join(p.ALPN, ","))
	}
	if p.SkipCert {
		b.WriteString(",skip-cert-verify=true")
	}
	if allowClientFP && p.Fingerprint != "" {
		if fp := mapSurgeClientFingerprint(p.Fingerprint); fp != "" {
			b.WriteString(",client-fingerprint=" + fp)
		}
	}
}

// mapSurgeClientFingerprint follows Sub-Store's exact Surge 5 client-fingerprint mapping.
func mapSurgeClientFingerprint(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "auto", "none", "apple-26", "chromium-155":
		return v
	}
	v = strings.TrimPrefix(v, "hello")
	if idx := strings.IndexAny(v, "-_"); idx > 0 {
		v = v[:idx]
	}
	v = strings.TrimRight(v, "0123456789")
	switch v {
	case "chrome", "edge", "android", "qq":
		return "chromium-155"
	case "safari", "ios":
		return "apple-26"
	case "firefox", "golang", "random", "randomized", "randomizedalpn", "randomizednoalpn":
		return "auto"
	default:
		return ""
	}
}

func formatSurgeVMessCipher(method string) string {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "aes-128-gcm", "chacha20-ietf-poly1305", "auto", "none":
		return strings.ToLower(strings.TrimSpace(method))
	case "chacha20-poly1305":
		return "chacha20-ietf-poly1305"
	default:
		return "auto"
	}
}

func appendSurgeShadowTLS(b *strings.Builder, p domain.NodeParams, masked bool) {
	pw := p.PluginOpts["password"]
	if pw == "" {
		return
	}
	fmt.Fprintf(b, ",shadow-tls-password=%q", maskedSecretOrReal(pw, masked))
	if host := p.PluginOpts["host"]; host != "" {
		b.WriteString(",shadow-tls-sni=" + host)
	}
	if ver := p.PluginOpts["version"]; ver != "" {
		b.WriteString(",shadow-tls-version=" + ver)
	}
}
