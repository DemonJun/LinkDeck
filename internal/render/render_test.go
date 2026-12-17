package render

import (
	"context"
	"strings"
	"testing"

	"linkdeck/internal/domain"
)

func TestRenderAllFormatsAndMasking(t *testing.T) {
	cands := []NodeCandidate{
		{
			Node: domain.Node{ID: "N-01", Name: "香港=01\nInjected", Protocol: domain.ProtoSS, ServerMasked: "hk***.example.com"},
			Params: domain.NodeParams{
				Protocol: domain.ProtoSS,
				Server:   "hk1.real.example.com",
				Port:     8388,
				Method:   "aes-128-gcm",
				Password: "super-secret-password",
			},
		},
		{
			Node: domain.Node{ID: "N-02", Name: "日本 02", Protocol: domain.ProtoTrojan, ServerMasked: "jp***.example.com"},
			Params: domain.NodeParams{
				Protocol: domain.ProtoTrojan,
				Server:   "jp1.real.example.com",
				Port:     443,
				Password: "trojan-secret-password",
				SNI:      "jp1.real.example.com",
				TLS:      true,
			},
		},
		{
			Node: domain.Node{ID: "N-03", Name: "新加坡 AnyTLS 03", Protocol: domain.ProtoAnyTLS, ServerMasked: "sg***.example.com"},
			Params: domain.NodeParams{
				Protocol:    domain.ProtoAnyTLS,
				Server:      "sg1.real.example.com",
				Port:        443,
				Password:    "anytls-secret-password",
				SNI:         "sg1.real.example.com",
				ALPN:        []string{"h2", "http/1.1"},
				Fingerprint: "chrome",
				SkipCert:    true,
				TLS:         true,
			},
		},
		{
			Node: domain.Node{ID: "N-04", Name: "台湾 VLESS REALITY 04", Protocol: domain.ProtoVLESS, ServerMasked: "tw***.example.com"},
			Params: domain.NodeParams{
				Protocol:    domain.ProtoVLESS,
				Server:      "tw1.real.example.com",
				Port:        443,
				UUID:        "11111111-2222-3333-4444-555555555555",
				Flow:        "xtls-rprx-vision",
				SNI:         "www.apple.com",
				Fingerprint: "safari",
				RealityPK:   "a1b2c3d4e5f6g7h8i9j0k1l2m3n4o5p6q7r8s9t0u1v",
				RealitySID:  "abcd",
				TLS:         true,
			},
		},
		{
			Node: domain.Node{ID: "N-05", Name: "英国 Hysteria2 05", Protocol: domain.ProtoHysteria2, ServerMasked: "uk***.example.com"},
			Params: domain.NodeParams{
				Protocol: domain.ProtoHysteria2,
				Server:   "uk1.real.example.com",
				Port:     60000,
				Password: "hy2-secret-password",
				SNI:      "uk1.real.example.com",
				Obfs:     "salamander",
				ObfsPass: "obfs-pass",
				SkipCert: true,
				TLS:      true,
			},
		},
	}

	for _, f := range domain.AllFormats {
		res, err := Render(f, domain.ScopeGPT, cands)
		if err != nil {
			t.Fatalf("Render(%s) failed: %v", f, err)
		}
		// Production output MUST contain real credentials
		if !strings.Contains(res.ProdBody, "super-secret-password") {
			t.Fatalf("Render(%s) prod body missing credential", f)
		}
		// Masked preview MUST NEVER leak real credentials or real server hostnames
		if strings.Contains(res.MaskedBody, "super-secret-password") || strings.Contains(res.MaskedBody, "hk1.real.example.com") {
			t.Fatalf("Render(%s) masked body leaked secret:\n%s", f, res.MaskedBody)
		}
		// Sanitized node name must not contain newline injection
		if strings.Contains(res.ProdBody, "香港=01\nInjected") {
			t.Fatalf("Render(%s) did not sanitize newline injection", f)
		}
		if f == domain.FormatSingBox {
			if err := ValidateSingBoxJSON(context.Background(), "", res.ProdBody); err != nil {
				t.Fatalf("sing-box check failed: %v", err)
			}
		}
	}
}

func TestBaseEmptyBlockedAndCapabilityEmptyExplicitBlock(t *testing.T) {
	if _, err := Render(domain.FormatSurge, domain.ScopeBase, nil); err == nil {
		t.Fatal("expected Surge empty base scope to return error")
	}
	res, err := Render(domain.FormatSingBox, domain.ScopeGPT, nil)
	if err != nil {
		t.Fatalf("sing-box empty capability should emit explicit block, got err: %v", err)
	}
	if !strings.Contains(res.ProdBody, `"type": "block"`) {
		t.Fatalf("expected explicit block outbound in sing-box empty capability: %s", res.ProdBody)
	}
}

func TestRenderSOCKS5RelayAllFormats(t *testing.T) {
	cands := []NodeCandidate{
		{
			Node: domain.Node{ID: "nd_r1", Name: "🇭🇰 香港 01"},
			Params: domain.NodeParams{
				Protocol: domain.ProtoSOCKS5,
				Server:   "10.10.10.2",
				Port:     20001,
			},
		},
		{
			Node: domain.Node{ID: "nd_r2", Name: "🇯🇵 日本 02"},
			Params: domain.NodeParams{
				Protocol: domain.ProtoSOCKS5,
				Server:   "10.10.10.2",
				Port:     20002,
				Username: "lanuser",
				Password: "lanpassword",
			},
		},
	}

	for _, f := range domain.AllFormats {
		res, err := Render(f, domain.ScopeBase, cands)
		if err != nil {
			t.Fatalf("Render(%s) SOCKS5 failed: %v", f, err)
		}
		if !strings.Contains(res.ProdBody, "10.10.10.2") || !strings.Contains(res.ProdBody, "20001") || !strings.Contains(res.ProdBody, "20002") {
			t.Fatalf("Render(%s) missing relay host/port:\n%s", f, res.ProdBody)
		}
		if f == domain.FormatSingBox {
			if err := ValidateSingBoxJSON(context.Background(), "", res.ProdBody); err != nil {
				t.Fatalf("sing-box SOCKS5 check failed: %v", err)
			}
		}
	}

	listRes := RenderRelayURIList(cands)
	if !strings.Contains(listRes.ProdBody, "socks5://10.10.10.2:20001#") ||
		!strings.Contains(listRes.ProdBody, "socks5://lanuser:lanpassword@10.10.10.2:20002#") {
		t.Fatalf("unexpected relay URI list:\n%s", listRes.ProdBody)
	}
}
