package probe

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
	"gopkg.in/yaml.v3"

	"linkdeck/internal/domain"
)

// NodeTarget pairs a canonical node with its decrypted routing parameters for probing.
type NodeTarget struct {
	Node      domain.Node
	Params    domain.NodeParams
	DNSPolicy map[string][]string
}

// TunnelSession exposes per-node proxy-bound HTTP clients with strict route isolation.
type TunnelSession interface {
	ClientFor(nodeID string) (*http.Client, error)
	Close() error
	Mode() string
}

// Runner creates isolated TunnelSessions for a batch of nodes.
type Runner interface {
	StartSession(ctx context.Context, targets []NodeTarget) (TunnelSession, error)
	Mode() string
	BinaryPath() string
}

// MihomoRunner launches an ephemeral, isolated Mihomo subprocess where each node gets
// its own dedicated local SOCKS5 listener (`listeners: [{type: socks, proxy: <node>}]`)
// and `rules: [MATCH,REJECT]` so traffic can NEVER leak to DIRECT or cross-talk across nodes.
type MihomoRunner struct {
	binPath    string
	timeout    time.Duration
	dohServers []string
}

// FindMihomoBinary locates an executable mihomo binary from explicit path or PATH.
func FindMihomoBinary(binPath string) (string, error) {
	if strings.TrimSpace(binPath) == "" {
		found, err := exec.LookPath("mihomo")
		if err != nil {
			return "", fmt.Errorf("mihomo binary not found in PATH: %w", err)
		}
		binPath = found
	}
	if _, err := os.Stat(binPath); err != nil {
		return "", fmt.Errorf("mihomo binary %q inaccessible: %w", binPath, err)
	}
	return binPath, nil
}

// NewMihomoRunner finds and wraps the mihomo executable.
func NewMihomoRunner(binPath string, timeout time.Duration, dohServers ...string) (*MihomoRunner, error) {
	resolved, err := FindMihomoBinary(binPath)
	if err != nil {
		return nil, err
	}
	if len(dohServers) == 0 {
		dohServers = []string{
			"https://dns.alidns.com/dns-query",
			"https://sm2.doh.pub/dns-query",
			"https://223.5.5.5/dns-query",
			"https://120.53.53.53/dns-query",
		}
	}
	return &MihomoRunner{binPath: resolved, timeout: timeout, dohServers: dohServers}, nil
}

func (r *MihomoRunner) Mode() string       { return "mihomo" }
func (r *MihomoRunner) BinaryPath() string { return r.binPath }

type mihomoSession struct {
	cmd      *exec.Cmd
	tempDir  string
	logFile  *os.File
	portByID map[string]int
	timeout  time.Duration
}

func (r *MihomoRunner) StartSession(ctx context.Context, targets []NodeTarget) (TunnelSession, error) {
	if len(targets) == 0 {
		return &mihomoSession{portByID: map[string]int{}, timeout: r.timeout}, nil
	}

	tempDir, err := os.MkdirTemp("", "linkdeck-probe-*")
	if err != nil {
		return nil, fmt.Errorf("create probe temp dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tempDir) }

	proxies := make([]map[string]any, 0, len(targets))
	listeners := make([]map[string]any, 0, len(targets))
	portByID := make(map[string]int, len(targets))

	for i, t := range targets {
		proxyName := fmt.Sprintf("probe-node-%d", i)
		pMap, err := BuildMihomoOutboundMap(proxyName, t.Params)
		if err != nil {
			continue // Unsupported protocol skipped; ClientFor will report error cleanly
		}
		port, err := pickFreePort()
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("allocate ephemeral port: %w", err)
		}
		proxies = append(proxies, pMap)
		listeners = append(listeners, map[string]any{
			"name":   fmt.Sprintf("in-%d", i),
			"type":   "mixed",
			"port":   port,
			"listen": "127.0.0.1",
			"proxy":  proxyName,
		})
		portByID[t.Node.ID] = port
	}

	if len(proxies) == 0 {
		cleanup()
		return &mihomoSession{portByID: map[string]int{}, timeout: r.timeout}, nil
	}

	mergedPolicy := make(map[string][]string)
	for _, t := range targets {
		for k, v := range t.DNSPolicy {
			if len(v) > 0 {
				mergedPolicy[k] = v
			}
		}
	}

	dnsCfg := BuildMihomoDNSConfig(r.dohServers, mergedPolicy)

	cfgDoc := map[string]any{
		"mixed-port": 0,
		"allow-lan":  false,
		"mode":       "rule",
		"log-level":  "error",
		"ipv6":       true,
		"tun":        map[string]any{"enable": false},
		"dns":        dnsCfg,
		"proxies":    proxies,
		"listeners":  listeners,
		"rules":      []string{"MATCH,REJECT"},
	}

	cfgBytes, err := yaml.Marshal(cfgDoc)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("marshal mihomo probe config: %w", err)
	}
	cfgPath := filepath.Join(tempDir, "config.yaml")
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		cleanup()
		return nil, fmt.Errorf("write mihomo probe config: %w", err)
	}

	// Pre-validate generated config with `mihomo -t` before launching subprocess (matching probe-subscriptions.py)
	checkCtx, checkCancel := context.WithTimeout(ctx, 10*time.Second)
	checkOut, checkErr := exec.CommandContext(checkCtx, r.binPath, "-t", "-d", tempDir, "-f", cfgPath).CombinedOutput()
	checkCancel()
	if checkErr != nil {
		cleanup()
		return nil, fmt.Errorf("mihomo config check failed: %s", truncate(strings.TrimSpace(string(checkOut)), 300))
	}

	logPath := filepath.Join(tempDir, "mihomo.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("create mihomo log: %w", err)
	}

	cmd := exec.Command(r.binPath, "-d", tempDir, "-f", cfgPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		cleanup()
		return nil, fmt.Errorf("start mihomo runner: %w", err)
	}

	// Wait until the first listener accepts TCP connections (up to 4s)
	var firstPort int
	for _, p := range portByID {
		firstPort = p
		break
	}
	ready := false
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			cleanup()
			return nil, ctx.Err()
		}
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(firstPort)), 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			ready = true
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		cleanup()
		return nil, fmt.Errorf("mihomo probe listener did not become ready in time")
	}

	return &mihomoSession{
		cmd:      cmd,
		tempDir:  tempDir,
		logFile:  logFile,
		portByID: portByID,
		timeout:  r.timeout,
	}, nil
}

func (s *mihomoSession) Mode() string { return "mihomo" }

func (s *mihomoSession) ClientFor(nodeID string) (*http.Client, error) {
	port, ok := s.portByID[nodeID]
	if !ok {
		return nil, fmt.Errorf("node %s has no isolated probe listener (unsupported protocol)", nodeID)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	dialer, err := proxy.SOCKS5("tcp", addr, nil, &net.Dialer{Timeout: s.timeout})
	if err != nil {
		return nil, fmt.Errorf("build socks5 dialer: %w", err)
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return nil, fmt.Errorf("socks5 dialer does not support DialContext")
	}

	tr := &http.Transport{
		DialContext:         cd.DialContext,
		TLSHandshakeTimeout: s.timeout,
		DisableKeepAlives:   true,
		ForceAttemptHTTP2:   false,
		TLSNextProto:        make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Transport: tr,
		Timeout:   s.timeout,
	}, nil
}

func (s *mihomoSession) Close() error {
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}
	if s.logFile != nil {
		_ = s.logFile.Close()
	}
	if s.tempDir != "" {
		_ = os.RemoveAll(s.tempDir)
	}
	return nil
}

// BuildMihomoDNSConfig constructs an isolated Mihomo DNS block using pure IP-DoH bootstrap,
// multi-DoH resolvers, and merged per-source proxy-server-nameserver-policy entries.
func BuildMihomoDNSConfig(dohServers []string, mergedPolicy map[string][]string) map[string]any {
	if len(dohServers) == 0 {
		dohServers = []string{
			"https://dns.alidns.com/dns-query",
			"https://sm2.doh.pub/dns-query",
			"https://223.5.5.5/dns-query",
			"https://120.53.53.53/dns-query",
		}
	}
	dnsCfg := map[string]any{
		"enable":                  true,
		"ipv6":                    true,
		"enhanced-mode":           "normal",
		"default-nameserver":      []string{"https://223.5.5.5/dns-query", "https://120.53.53.53/dns-query"},
		"nameserver":              dohServers,
		"proxy-server-nameserver": dohServers,
	}
	if len(mergedPolicy) > 0 {
		dnsCfg["proxy-server-nameserver-policy"] = mergedPolicy
	}
	return dnsCfg
}

// BuildMihomoOutboundMap converts canonical LinkDeck NodeParams into a Mihomo proxy outbound map.
func BuildMihomoOutboundMap(name string, p domain.NodeParams) (map[string]any, error) {
	m := map[string]any{
		"name":   name,
		"server": p.Server,
		"port":   p.Port,
		"udp":    true,
	}
	switch p.Protocol {
	case domain.ProtoSS:
		m["type"] = "ss"
		m["cipher"] = p.Method
		m["password"] = p.Password
		if p.Plugin != "" {
			m["plugin"] = p.Plugin
			if len(p.PluginOpts) > 0 {
				m["plugin-opts"] = p.PluginOpts
			}
		}
	case domain.ProtoTrojan:
		m["type"] = "trojan"
		m["password"] = p.Password
		if p.SNI != "" {
			m["sni"] = p.SNI
		}
		if p.SkipCert {
			m["skip-cert-verify"] = true
		}
	case domain.ProtoVLESS:
		m["type"] = "vless"
		m["uuid"] = p.UUID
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
		m["uuid"] = p.UUID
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
		m["password"] = p.Password
		if p.SNI != "" {
			m["sni"] = p.SNI
		}
		if p.Obfs != "" {
			m["obfs"] = p.Obfs
			m["obfs-password"] = p.ObfsPass
		}
		if p.SkipCert {
			m["skip-cert-verify"] = true
		}
	case domain.ProtoAnyTLS:
		m["type"] = "anytls"
		m["password"] = p.Password
		if p.SNI != "" {
			m["sni"] = p.SNI
		}
		if p.Fingerprint != "" {
			m["client-fingerprint"] = p.Fingerprint
		}
		if p.SkipCert {
			m["skip-cert-verify"] = true
		}
	default:
		return nil, fmt.Errorf("unsupported protocol %s", p.Protocol)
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
	return m, nil
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
