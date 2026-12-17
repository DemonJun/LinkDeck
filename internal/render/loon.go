package render

import (
	"fmt"
	"strings"

	"linkdeck/internal/domain"
)

// renderLoon generates a Loon `[Remote Proxy]` list following Sub-Store's official `producers/loon.js`.
func renderLoon(scope domain.FeedScope, candidates []NodeCandidate, masked bool) (string, error) {
	if len(candidates) == 0 {
		if scope == domain.ScopeBase {
			return "", fmt.Errorf("base scope is empty for Loon; publishing blocked")
		}
		return fmt.Sprintf("# LinkDeck Loon Remote Proxy List (%s)\n# 无可用节点：禁止自动回落到普通组\n", scope), nil
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# LinkDeck Loon Remote Proxy List · scope=%s · count=%d\n", scope, len(candidates)))
	for _, c := range candidates {
		line, err := formatLoonNode(c, masked)
		if err != nil {
			return "", err
		}
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

func formatLoonNode(c NodeCandidate, masked bool) (string, error) {
	p := c.Params
	server := maskedServerOrReal(c, masked)

	switch p.Protocol {
	case domain.ProtoSS:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=Shadowsocks,%s,%d,%s,%q",
			c.OutputName, server, p.Port, p.Method, maskedSecretOrReal(p.Password, masked))
		if p.Plugin == "obfs" || p.Plugin == "obfs-local" || p.Plugin == "simple-obfs" {
			mode := p.PluginOpts["mode"]
			if mode == "" {
				mode = p.PluginOpts["obfs"]
			}
			if mode != "" {
				b.WriteString(",obfs-name=" + mode)
			}
			host := p.PluginOpts["host"]
			if host == "" {
				host = p.PluginOpts["obfs-host"]
			}
			if host != "" {
				b.WriteString(",obfs-host=" + host)
			}
		} else if p.Plugin == "shadow-tls" {
			if pw := p.PluginOpts["password"]; pw != "" {
				b.WriteString(",shadow-tls-password=" + maskedSecretOrReal(pw, masked))
				if host := p.PluginOpts["host"]; host != "" {
					b.WriteString(",shadow-tls-sni=" + host)
				}
				if ver := p.PluginOpts["version"]; ver != "" {
					b.WriteString(",shadow-tls-version=" + ver)
				}
			}
		}
		b.WriteString(",udp=true")
		return b.String(), nil

	case domain.ProtoTrojan:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=trojan,%s,%d,%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.Password, masked))
		isGrpc := p.Network == "grpc"
		isReality := p.RealityPK != ""
		appendLoonTransport(&b, p, false)
		if p.SkipCert {
			b.WriteString(",skip-cert-verify=true")
		}
		if !isGrpc && len(p.ALPN) > 0 {
			fmt.Fprintf(&b, ",alpn=%q", strings.Join(p.ALPN, ","))
		}
		appendLoonTLSIdentity(&b, p, isReality, isGrpc)
		b.WriteString(",udp=true")
		return b.String(), nil

	case domain.ProtoAnyTLS:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=anytls,%s,%d,%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.Password, masked))
		isReality := p.RealityPK != ""
		if p.SkipCert {
			b.WriteString(",skip-cert-verify=true")
		}
		if len(p.ALPN) > 0 {
			fmt.Fprintf(&b, ",alpn=%q", strings.Join(p.ALPN, ","))
		}
		appendLoonTLSIdentity(&b, p, isReality, false)
		b.WriteString(",udp=true")
		return b.String(), nil

	case domain.ProtoVMess:
		var b strings.Builder
		sec := formatLoonVMessSecurity(p.Method)
		fmt.Fprintf(&b, "%s=vmess,%s,%d,%s,%q",
			c.OutputName, server, p.Port, sec, maskedSecretOrReal(p.UUID, masked))
		isGrpc := p.Network == "grpc"
		isReality := p.RealityPK != ""
		appendLoonTransport(&b, p, true)
		if !isGrpc {
			fmt.Fprintf(&b, ",over-tls=%t", p.TLS)
		}
		if p.SkipCert {
			b.WriteString(",skip-cert-verify=true")
		}
		if !isGrpc && (p.TLS || isReality) && len(p.ALPN) > 0 {
			fmt.Fprintf(&b, ",alpn=%q", strings.Join(p.ALPN, ","))
		}
		if p.TLS || isReality {
			appendLoonTLSIdentity(&b, p, isReality, isGrpc)
		}
		fmt.Fprintf(&b, ",alterId=%d,udp=true", p.AlterID)
		return b.String(), nil

	case domain.ProtoVLESS:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=vless,%s,%d,%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.UUID, masked))
		isGrpc := p.Network == "grpc"
		isReality := p.RealityPK != ""
		appendLoonTransport(&b, p, true)
		if !isGrpc {
			fmt.Fprintf(&b, ",over-tls=%t", p.TLS || isReality)
		}
		if p.SkipCert {
			b.WriteString(",skip-cert-verify=true")
		}
		if !isGrpc && (p.TLS || isReality || p.Flow != "") && len(p.ALPN) > 0 {
			fmt.Fprintf(&b, ",alpn=%q", strings.Join(p.ALPN, ","))
		}
		if p.Flow != "" {
			b.WriteString(",flow=" + p.Flow)
		}
		if p.TLS || isReality {
			appendLoonTLSIdentity(&b, p, isReality, isGrpc)
		}
		b.WriteString(",udp=true")
		return b.String(), nil

	case domain.ProtoHysteria2:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=Hysteria2,%s,%d,%q",
			c.OutputName, server, p.Port, maskedSecretOrReal(p.Password, masked))
		if p.SNI != "" {
			b.WriteString(",tls-name=" + p.SNI)
		}
		if p.SkipCert {
			b.WriteString(",skip-cert-verify=true")
		}
		if len(p.ALPN) > 0 {
			fmt.Fprintf(&b, ",alpn=%q", strings.Join(p.ALPN, ","))
		}
		if p.ObfsPass != "" {
			obfsName := "salamander"
			if strings.EqualFold(p.Obfs, "gecko") {
				obfsName = "gecko"
			}
			fmt.Fprintf(&b, ",%s-password=%q", obfsName, maskedSecretOrReal(p.ObfsPass, masked))
		}
		return b.String(), nil

	case domain.ProtoSOCKS5:
		var b strings.Builder
		fmt.Fprintf(&b, "%s=socks5,%s,%d", c.OutputName, server, p.Port)
		if p.Username != "" || p.Password != "" {
			fmt.Fprintf(&b, ",%s,%q", p.Username, maskedSecretOrReal(p.Password, masked))
		}
		b.WriteString(",udp=true")
		return b.String(), nil

	default:
		return "", fmt.Errorf("loon renderer does not support protocol %s", p.Protocol)
	}
}

func appendLoonTransport(b *strings.Builder, p domain.NodeParams, explicitTCP bool) {
	switch p.Network {
	case "ws":
		b.WriteString(",transport=ws")
		if p.WSPath != "" {
			b.WriteString(",path=" + p.WSPath)
		}
		if p.WSHost != "" {
			b.WriteString(",host=" + p.WSHost)
		}
	case "grpc":
		b.WriteString(",transport=grpc")
		if p.GRPCService != "" {
			b.WriteString(",grpc-service-name=" + p.GRPCService)
		}
	default:
		if explicitTCP {
			b.WriteString(",transport=tcp")
		}
	}
}

func appendLoonTLSIdentity(b *strings.Builder, p domain.NodeParams, isReality, isGrpc bool) {
	if isReality {
		if p.SNI != "" {
			b.WriteString(",sni=" + p.SNI)
		}
		fmt.Fprintf(b, ",public-key=%q", p.RealityPK)
		if p.RealitySID != "" {
			b.WriteString(",short-id=" + p.RealitySID)
		}
		return
	}
	if p.SNI != "" {
		if isGrpc {
			b.WriteString(",sni=" + p.SNI)
		} else {
			b.WriteString(",tls-name=" + p.SNI)
		}
	}
}

func formatLoonVMessSecurity(method string) string {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "aes-128-gcm", "chacha20-poly1305", "none", "auto":
		return strings.ToLower(strings.TrimSpace(method))
	case "chacha20-ietf-poly1305":
		return "chacha20-poly1305"
	default:
		return "auto"
	}
}
