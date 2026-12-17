package parser

import (
	"encoding/base64"
	"testing"

	"linkdeck/internal/domain"
)

func TestParseUserinfo(t *testing.T) {
	u := ParseUserinfo("upload=1073741824; download=2147483648; total=10737418240; expire=1893456000")
	if u == nil {
		t.Fatal("expected userinfo")
	}
	if *u.UploadBytes != 1073741824 || *u.DownloadBytes != 2147483648 || *u.TotalBytes != 10737418240 {
		t.Fatalf("unexpected byte counts: %+v", u)
	}
	if u.ExpireAt == nil || u.ExpireAt.Unix() != 1893456000 {
		t.Fatalf("unexpected expire: %+v", u.ExpireAt)
	}

	// Partial header: missing expire must stay nil, not 0!
	u2 := ParseUserinfo("upload=0; download=500; total=1000")
	if u2 == nil || u2.ExpireAt != nil {
		t.Fatalf("expected nil expire when omitted, got %+v", u2)
	}

	// Empty header returns nil
	if ParseUserinfo("") != nil {
		t.Fatal("expected nil for empty userinfo")
	}
}

func TestParseURIAndBase64(t *testing.T) {
	ssCred := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:secretpass"))
	raw := "ss://" + ssCred + "@hk1.example.com:8388#%E9%A6%99%E6%B8%AF%2001\n" +
		"trojan://mytrojanpass@jp1.example.com:443?sni=jp1.example.com#日本东京01\n" +
		"vless://11111111-2222-3333-4444-555555555555@us1.example.com:443?security=tls&sni=us1.example.com&type=ws&path=/ws#美国西岸01\n" +
		"hy2://hy2pass@sg1.example.com:8443?sni=sg1.example.com#新加坡01\n"

	encoded := base64.StdEncoding.EncodeToString([]byte(raw))
	res, err := Parse(encoded, domain.ParserAuto)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if res.ParsedCount != 4 {
		t.Fatalf("expected 4 nodes, got %d (skipped: %v)", res.ParsedCount, res.SkipReasons)
	}
	if res.Nodes[0].Region != "HK" || res.Nodes[0].Params.Protocol != domain.ProtoSS {
		t.Fatalf("unexpected node 0: %+v", res.Nodes[0])
	}
	if res.Nodes[1].Region != "JP" || res.Nodes[1].Params.Protocol != domain.ProtoTrojan {
		t.Fatalf("unexpected node 1: %+v", res.Nodes[1])
	}
	if res.Nodes[2].Region != "US" || res.Nodes[2].Params.Protocol != domain.ProtoVLESS {
		t.Fatalf("unexpected node 2: %+v", res.Nodes[2])
	}
	if res.Nodes[3].Region != "SG" || res.Nodes[3].Params.Protocol != domain.ProtoHysteria2 {
		t.Fatalf("unexpected node 3: %+v", res.Nodes[3])
	}
}

func TestParseMihomoYAML(t *testing.T) {
	yml := `
port: 7890
rules:
  - MATCH,DIRECT
proxies:
  - name: "香港 · 节点 01"
    type: ss
    server: hk.example.com
    port: 8388
    cipher: aes-256-gcm
    password: pass1
  - name: "日本 · Trojan"
    type: trojan
    server: jp.example.com
    port: 443
    password: pass2
    sni: jp.example.com
  - name: "Unsupported Wireguard"
    type: wireguard
    server: wg.example.com
    port: 51820
`
	res, err := Parse(yml, domain.ParserAuto)
	if err != nil {
		t.Fatalf("Parse Mihomo failed: %v", err)
	}
	if res.Detected != domain.ParserMihomo {
		t.Fatalf("expected ParserMihomo, got %s", res.Detected)
	}
	if res.ParsedCount != 2 || res.Skipped != 1 {
		t.Fatalf("expected 2 parsed and 1 skipped, got %d/%d", res.ParsedCount, res.Skipped)
	}
}

func TestParseMihomoYAMLWithNonStrictDNSSection(t *testing.T) {
	// Simulates real-world airport Mihomo YAML containing non-strict YAML syntax outside `proxies:`
	yml := `
dns:
  enable: true
  proxy-server-nameserver-policy: { +.example.com: ['https://dns.alidns.com/dns-query'] }
  nameserver-policy: { 'rule-set:cn_domain': ['https://doh.pub/dns-query'], *.bad: [invalid
proxies:
  - {name: "🇭🇰 香港 01", type: ss, server: hk.example.com, port: 8388, cipher: aes-128-gcm, password: "p1"}
  - {name: "🇯🇵 日本 02", type: trojan, server: jp.example.com, port: 443, password: "p2", sni: "jp.example.com"}
proxy-groups:
  - name: Proxy
    type: select
`
	res, err := Parse(yml, domain.ParserAuto)
	if err != nil {
		t.Fatalf("expected proxies section extraction to ignore broken dns section, got err: %v", err)
	}
	if res.ParsedCount != 2 {
		t.Fatalf("expected 2 nodes, got %d", res.ParsedCount)
	}
}

func TestFilterNonNodeBanners(t *testing.T) {
	yml := `
proxies:
  - {name: "剩余流量：52.43 GB", type: anytls, server: hk.example.com, port: 443, password: "p1"}
  - {name: "套餐到期：2027-01-10", type: anytls, server: hk.example.com, port: 443, password: "p1"}
  - {name: "官网订阅防失联", type: ss, server: sub.example.com, port: 8388, cipher: aes-128-gcm, password: "p2"}
  - {name: "XX机场客服公告", type: trojan, server: 127.0.0.1, port: 443, password: "p3"}
  - {name: "🇭🇰HK-01", type: anytls, server: hk.example.com, port: 443, password: "p1"}
  - {name: "🇯🇵JP-01 · 优秀入口", type: anytls, server: jp.example.com, port: 443, password: "p4"}
`
	res, err := Parse(yml, domain.ParserAuto)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if res.ParsedCount != 2 || res.Skipped != 4 {
		t.Fatalf("expected 2 real nodes and 4 filtered banners, got parsed=%d skipped=%d reasons=%v",
			res.ParsedCount, res.Skipped, res.SkipReasons)
	}
	if res.Nodes[0].Name != "🇭🇰HK-01" {
		t.Fatalf("expected real HK-01 node not shadowed by banner, got %s", res.Nodes[0].Name)
	}
}

func TestParseSurge(t *testing.T) {
	cfg := `
[General]
loglevel = notify

[Proxy]
Direct = direct
HK-01 = ss, hk.example.com, 8388, encrypt-method=aes-128-gcm, password=secret
SG-01 = trojan, sg.example.com, 443, password=tpass, sni=sg.example.com

[Proxy Group]
Proxy = select, HK-01, SG-01
`
	res, err := Parse(cfg, domain.ParserAuto)
	if err != nil {
		t.Fatalf("Parse Surge failed: %v", err)
	}
	if res.Detected != domain.ParserSurge || res.ParsedCount != 2 {
		t.Fatalf("expected 2 surge nodes, got %+v", res)
	}
}
