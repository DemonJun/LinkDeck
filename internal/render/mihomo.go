package render

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"linkdeck/internal/domain"
)

// renderMihomo outputs a safe `proxies:` provider YAML document marshaled via yaml.v3.
func renderMihomo(scope domain.FeedScope, candidates []NodeCandidate, masked bool) (string, error) {
	if len(candidates) == 0 && scope == domain.ScopeBase {
		return "", fmt.Errorf("base scope is empty for Mihomo; publishing blocked")
	}

	proxies := make([]map[string]any, 0, len(candidates))
	for _, c := range candidates {
		p := c.Params
		m := map[string]any{
			"name":   c.OutputName,
			"server": maskedServerOrReal(c, masked),
			"port":   p.Port,
			"udp":    true,
		}
		switch p.Protocol {
		case domain.ProtoSS:
			m["type"] = "ss"
			m["cipher"] = p.Method
			m["password"] = maskedSecretOrReal(p.Password, masked)
			if p.Plugin != "" {
				m["plugin"] = p.Plugin
				if len(p.PluginOpts) > 0 {
					m["plugin-opts"] = p.PluginOpts
				}
			}
		case domain.ProtoTrojan:
			m["type"] = "trojan"
			m["password"] = maskedSecretOrReal(p.Password, masked)
			if p.SNI != "" {
				m["sni"] = p.SNI
			}
			if p.SkipCert {
				m["skip-cert-verify"] = true
			}
		case domain.ProtoVLESS:
			m["type"] = "vless"
			m["uuid"] = maskedSecretOrReal(p.UUID, masked)
			m["tls"] = p.TLS
			if p.Flow != "" {
				m["flow"] = p.Flow
			}
			if p.SNI != "" {
				m["servername"] = p.SNI
			}
			if p.Fingerprint != "" {
				m["client-fingerprint"] = p.Fingerprint
			}
			if p.SkipCert {
				m["skip-cert-verify"] = true
			}
			if p.RealityPK != "" {
				m["reality-opts"] = map[string]any{
					"public-key": p.RealityPK,
					"short-id":   p.RealitySID,
				}
			}
		case domain.ProtoVMess:
			m["type"] = "vmess"
			m["uuid"] = maskedSecretOrReal(p.UUID, masked)
			m["alterId"] = p.AlterID
			m["cipher"] = p.Method
			m["tls"] = p.TLS
			if p.SNI != "" {
				m["servername"] = p.SNI
			}
			if p.SkipCert {
				m["skip-cert-verify"] = true
			}
		case domain.ProtoHysteria2:
			m["type"] = "hysteria2"
			m["password"] = maskedSecretOrReal(p.Password, masked)
			if p.SNI != "" {
				m["sni"] = p.SNI
			}
			if p.Obfs != "" {
				m["obfs"] = p.Obfs
				m["obfs-password"] = maskedSecretOrReal(p.ObfsPass, masked)
			}
			if p.SkipCert {
				m["skip-cert-verify"] = true
			}
		case domain.ProtoAnyTLS:
			m["type"] = "anytls"
			m["password"] = maskedSecretOrReal(p.Password, masked)
			if p.SNI != "" {
				m["sni"] = p.SNI
			}
			if p.Fingerprint != "" {
				m["client-fingerprint"] = p.Fingerprint
			}
			if p.SkipCert {
				m["skip-cert-verify"] = true
			}
		case domain.ProtoSOCKS5:
			m["type"] = "socks5"
			if p.Username != "" {
				m["username"] = p.Username
			}
			if p.Password != "" {
				m["password"] = maskedSecretOrReal(p.Password, masked)
			}
		default:
			return "", fmt.Errorf("mihomo renderer does not support protocol %s", p.Protocol)
		}

		if p.Network == "ws" {
			m["network"] = "ws"
			wsOpts := map[string]any{"path": p.WSPath}
			if p.WSHost != "" {
				wsOpts["headers"] = map[string]any{"Host": p.WSHost}
			}
			m["ws-opts"] = wsOpts
		} else if p.Network == "grpc" && p.GRPCService != "" {
			m["network"] = "grpc"
			m["grpc-opts"] = map[string]any{"grpc-service-name": p.GRPCService}
		}
		if len(p.ALPN) > 0 {
			m["alpn"] = p.ALPN
		}
		proxies = append(proxies, m)
	}

	doc := map[string]any{"proxies": proxies}
	raw, err := yaml.Marshal(doc)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf("# LinkDeck Mihomo Provider · scope=%s · count=%d\n", scope, len(candidates))
	if masked {
		header += "# 凭据已遮掩预览\n"
	}
	return header + string(raw), nil
}
