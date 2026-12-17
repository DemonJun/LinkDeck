package render

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"linkdeck/internal/domain"
)

// renderSingBox generates a valid sing-box JSON configuration fragment with selector + node outbounds.
// When a capability scope is empty, it explicitly wires selector -> block (never falling back to direct/base!).
func renderSingBox(scope domain.FeedScope, candidates []NodeCandidate, masked bool) (string, error) {
	if len(candidates) == 0 && scope == domain.ScopeBase {
		return "", fmt.Errorf("base scope is empty for sing-box; publishing blocked")
	}

	selectorTag := "linkdeck-" + string(scope)
	outbounds := make([]map[string]any, 0, len(candidates)+2)

	if len(candidates) == 0 {
		outbounds = append(outbounds,
			map[string]any{
				"type":      "selector",
				"tag":       selectorTag,
				"outbounds": []string{"block"},
				"default":   "block",
			},
			map[string]any{
				"type": "block",
				"tag":  "block",
			},
		)
	} else {
		tags := make([]string, 0, len(candidates))
		for _, c := range candidates {
			tags = append(tags, c.OutputName)
		}
		outbounds = append(outbounds, map[string]any{
			"type":      "selector",
			"tag":       selectorTag,
			"outbounds": tags,
			"default":   tags[0],
		})
		for _, c := range candidates {
			ob, err := buildSingBoxOutbound(c, masked)
			if err != nil {
				return "", err
			}
			outbounds = append(outbounds, ob)
		}
	}

	doc := map[string]any{
		"outbounds": outbounds,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}

func buildSingBoxOutbound(c NodeCandidate, masked bool) (map[string]any, error) {
	p := c.Params
	server := maskedServerOrReal(c, masked)
	ob := map[string]any{
		"tag":         c.OutputName,
		"server":      server,
		"server_port": p.Port,
	}

	switch p.Protocol {
	case domain.ProtoSS:
		ob["type"] = "shadowsocks"
		ob["method"] = p.Method
		ob["password"] = maskedSecretOrReal(p.Password, masked)
	case domain.ProtoTrojan:
		ob["type"] = "trojan"
		ob["password"] = maskedSecretOrReal(p.Password, masked)
		ob["tls"] = buildSingBoxTLS(p, true)
	case domain.ProtoVLESS:
		ob["type"] = "vless"
		ob["uuid"] = maskedSecretOrReal(p.UUID, masked)
		if p.Flow != "" {
			ob["flow"] = p.Flow
		}
		if p.TLS {
			ob["tls"] = buildSingBoxTLS(p, false)
		}
	case domain.ProtoVMess:
		ob["type"] = "vmess"
		ob["uuid"] = maskedSecretOrReal(p.UUID, masked)
		ob["security"] = p.Method
		ob["alter_id"] = p.AlterID
		if p.TLS {
			ob["tls"] = buildSingBoxTLS(p, false)
		}
	case domain.ProtoHysteria2:
		ob["type"] = "hysteria2"
		ob["password"] = maskedSecretOrReal(p.Password, masked)
		ob["tls"] = buildSingBoxTLS(p, true)
		if p.Obfs != "" {
			ob["obfs"] = map[string]any{
				"type":     p.Obfs,
				"password": maskedSecretOrReal(p.ObfsPass, masked),
			}
		}
	case domain.ProtoAnyTLS:
		ob["type"] = "anytls"
		ob["password"] = maskedSecretOrReal(p.Password, masked)
		ob["tls"] = buildSingBoxTLS(p, true)
	case domain.ProtoSOCKS5:
		ob["type"] = "socks"
		ob["version"] = "5"
		if p.Username != "" {
			ob["username"] = p.Username
		}
		if p.Password != "" {
			ob["password"] = maskedSecretOrReal(p.Password, masked)
		}
	default:
		return nil, fmt.Errorf("sing-box renderer does not support protocol %s", p.Protocol)
	}

	if p.Network == "ws" {
		tr := map[string]any{
			"type": "ws",
			"path": p.WSPath,
		}
		if p.WSHost != "" {
			tr["headers"] = map[string]any{"Host": p.WSHost}
		}
		ob["transport"] = tr
	} else if p.Network == "grpc" && p.GRPCService != "" {
		ob["transport"] = map[string]any{
			"type":         "grpc",
			"service_name": p.GRPCService,
		}
	}
	return ob, nil
}

func buildSingBoxTLS(p domain.NodeParams, forceEnabled bool) map[string]any {
	tlsCfg := map[string]any{
		"enabled": forceEnabled || p.TLS,
	}
	if p.SNI != "" {
		tlsCfg["server_name"] = p.SNI
	}
	if p.SkipCert {
		tlsCfg["insecure"] = true
	}
	if len(p.ALPN) > 0 {
		tlsCfg["alpn"] = p.ALPN
	}
	if p.Fingerprint != "" {
		tlsCfg["utls"] = map[string]any{
			"enabled":     true,
			"fingerprint": p.Fingerprint,
		}
	} else if p.RealityPK != "" {
		// sing-box REALITY requires uTLS enabled (matching Sub-Store's default "chrome")
		tlsCfg["utls"] = map[string]any{
			"enabled":     true,
			"fingerprint": "chrome",
		}
	}
	if p.RealityPK != "" {
		tlsCfg["reality"] = map[string]any{
			"enabled":    true,
			"public_key": p.RealityPK,
			"short_id":   p.RealitySID,
		}
	}
	return tlsCfg
}

// ValidateSingBoxJSON runs `sing-box check -c <tmp>` if the sing-box binary is available.
func ValidateSingBoxJSON(ctx context.Context, singBoxBin string, configJSON string) error {
	if strings.TrimSpace(singBoxBin) == "" {
		found, err := exec.LookPath("sing-box")
		if err != nil {
			return nil // Skip external binary check if sing-box is not installed
		}
		singBoxBin = found
	}
	tmpDir, err := os.MkdirTemp("", "linkdeck-sbcheck-*")
	if err != nil {
		return nil
	}
	defer os.RemoveAll(tmpDir)
	p := filepath.Join(tmpDir, "config.json")
	if err := os.WriteFile(p, []byte(configJSON), 0o600); err != nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, singBoxBin, "check", "-c", p).CombinedOutput()
	if err != nil {
		return fmt.Errorf("sing-box check failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
