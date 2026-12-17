package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/domain"
	"linkdeck/internal/probe"
	"linkdeck/internal/render"
	"linkdeck/internal/store"
)

var (
	ErrRelayNotRunning = errors.New("节点中继未运行或暂无可用暴露端口")
	ErrMihomoMissing   = errors.New("未找到 mihomo 可执行文件，无法启动节点中继")
)

// UpdateRelayConfigInput describes partial/full configuration updates for the relay gateway.
type UpdateRelayConfigInput struct {
	ListenHost    *string  `json:"listen_host"`
	AdvertiseHost *string  `json:"advertise_host"`
	PortStart     *int     `json:"port_start"`
	PortEnd       *int     `json:"port_end"`
	ListenerType  *string  `json:"listener_type"`
	AutoReload    *bool    `json:"auto_reload"`
	SourceIDs     *[]int64 `json:"source_ids"`
	AuthEnabled   *bool    `json:"auth_enabled"`
	AuthUsername  *string  `json:"auth_username"`
	AuthPassword  *string  `json:"auth_password"`
	Reallocate    bool     `json:"reallocate"` // Optional: clear & reassign ports inside new range
}

// RelayService manages a permanent local Mihomo instance that exposes each alive node on its own fixed port,
// hot-reloads automatically when node states change, and generates isolated client subscriptions.
type RelayService struct {
	cfg    *config.Config
	store  *store.Store
	box    *crypto.Box
	logger *slog.Logger

	opMu sync.Mutex // serializes Start / Stop / Reload / Config updates

	stateMu        sync.RWMutex
	cmd            *exec.Cmd
	logFile        *os.File
	running        bool
	pid            int
	startedAt      *time.Time
	lastReloadAt   *time.Time
	lastError      string
	ctrlAddr       string
	ctrlSecret     string
	configPath     string
	activePorts    map[string]int         // node_id -> currently listening port
	activeNodes    map[string]domain.Node // node_id -> snapshot of active node
	desiredRunning bool
	shuttingDown   bool

	debounceMu    sync.Mutex
	debounceTimer *time.Timer
}

func NewRelayService(cfg *config.Config, st *store.Store, box *crypto.Box, logger *slog.Logger) *RelayService {
	if logger == nil {
		logger = slog.Default()
	}
	return &RelayService{
		cfg:         cfg,
		store:       st,
		box:         box,
		logger:      logger,
		activePorts: make(map[string]int),
		activeNodes: make(map[string]domain.Node),
	}
}

// Bootstrap resumes the permanent Mihomo relay daemon on server startup if it was previously enabled.
func (s *RelayService) Bootstrap(ctx context.Context) {
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		s.logger.Warn("load relay config on boot failed", "err", err)
		return
	}
	if !rcfg.Enabled {
		return
	}
	if _, err := s.Start(ctx); err != nil {
		s.logger.Warn("auto-start relay daemon on boot failed", "err", err)
	}
}

// Shutdown cleanly terminates the managed Mihomo relay subprocess on application exit.
func (s *RelayService) Shutdown() {
	s.debounceMu.Lock()
	if s.debounceTimer != nil {
		s.debounceTimer.Stop()
		s.debounceTimer = nil
	}
	s.debounceMu.Unlock()

	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.stateMu.Lock()
	s.shuttingDown = true
	s.desiredRunning = false
	s.stateMu.Unlock()

	s.stopProcessLocked()
}

// TriggerAutoReload schedules a debounced hot-reload whenever nodes/sources change and auto_reload is enabled.
func (s *RelayService) TriggerAutoReload() {
	s.stateMu.RLock()
	shuttingDown := s.shuttingDown
	s.stateMu.RUnlock()
	if shuttingDown {
		return
	}

	s.debounceMu.Lock()
	defer s.debounceMu.Unlock()
	if s.debounceTimer != nil {
		s.debounceTimer.Stop()
	}
	s.debounceTimer = time.AfterFunc(1200*time.Millisecond, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		rcfg, err := s.store.GetRelayConfig(ctx)
		if err != nil || !rcfg.Enabled || !rcfg.AutoReload {
			return
		}
		if _, err := s.Reload(ctx); err != nil {
			s.logger.Warn("relay auto-reload failed", "err", err)
		}
	})
}

// UpdateProxyURL returns a loopback address for a currently active relay listener.
func (s *RelayService) UpdateProxyURL(ctx context.Context, nodeID string) (*url.URL, error) {
	s.stateMu.RLock()
	port, ok := s.activePorts[nodeID]
	running := s.running
	s.stateMu.RUnlock()
	if !running || !ok {
		return nil, errors.New("所选中继节点未运行，请启动中继或选择其他节点")
	}
	cfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		return nil, err
	}
	host := "127.0.0.1"
	if cfg.ListenHost == "::1" || cfg.ListenHost == "::" {
		host = "::1"
	}
	if cfg.ListenHost != "" && cfg.ListenHost != "0.0.0.0" && cfg.ListenHost != "127.0.0.1" && cfg.ListenHost != "::" && cfg.ListenHost != "::1" {
		return nil, errors.New("中继未监听本地回环地址，无法用作更新代理")
	}
	scheme := "http"
	if cfg.ListenerType == "socks" {
		scheme = "socks5"
	}
	proxyURL := &url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(port))}
	if cfg.AuthEnabled {
		proxyURL.User = url.UserPassword(cfg.AuthUsername, cfg.AuthPassword)
	}
	return proxyURL, nil
}

// Status returns the full live runtime state, config, and port binding table.
func (s *RelayService) Status(ctx context.Context, reqHost string) (*domain.RelayStatus, error) {
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		return nil, err
	}

	// Reconcile bindings non-destructively so the UI always displays up-to-date eligible nodes & ports.
	nodes, bindings, err := s.reconcileBindings(ctx, rcfg)
	if err != nil {
		return nil, err
	}

	effHost := s.resolveAdvertiseHost(rcfg, reqHost)
	_, binErr := probe.FindMihomoBinary(s.cfg.EffectiveMihomoBin())

	s.stateMu.RLock()
	running := s.running
	pid := s.pid
	startedAt := s.startedAt
	lastReloadAt := s.lastReloadAt
	lastError := s.lastError
	activePortsCopy := make(map[string]int, len(s.activePorts))
	for k, v := range s.activePorts {
		activePortsCopy[k] = v
	}
	s.stateMu.RUnlock()

	nodeByID := make(map[string]domain.Node, len(nodes))
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}

	views := make([]domain.RelayBindingView, 0, len(bindings))
	gptActive := 0
	gemActive := 0
	for _, b := range bindings {
		n, ok := nodeByID[b.NodeID]
		if !ok {
			continue
		}
		// Only show bindings that currently belong to the configured source filter & are enabled+base pass
		if !s.isNodeEligibleForRelay(n, rcfg) {
			continue
		}
		activePort, isRunningPort := activePortsCopy[b.NodeID]
		isActive := running && isRunningPort && activePort == b.Port && b.Enabled

		baseSt := domain.ProbeUnknown
		if n.BaseResult != nil {
			baseSt = n.BaseResult.Status
		}
		gptSt := domain.ProbeUnknown
		if n.ChatGPTResult != nil {
			gptSt = n.ChatGPTResult.Status
		}
		gemSt := domain.ProbeUnknown
		if n.GeminiResult != nil {
			gemSt = n.GeminiResult.Status
		}
		if isActive {
			if gptSt == domain.ProbePass {
				gptActive++
			}
			if gemSt == domain.ProbePass {
				gemActive++
			}
		}

		authPart := ""
		if rcfg.AuthEnabled && (rcfg.AuthUsername != "" || rcfg.AuthPassword != "") {
			authPart = url.UserPassword(rcfg.AuthUsername, rcfg.AuthPassword).String() + "@"
		}
		views = append(views, domain.RelayBindingView{
			NodeID:        n.ID,
			Port:          b.Port,
			Enabled:       b.Enabled,
			Active:        isActive,
			Name:          n.Name,
			OriginalName:  n.OriginalName,
			Region:        n.Region,
			Protocol:      n.Protocol,
			SourceIDs:     n.SourceIDs,
			SourceNames:   n.SourceNames,
			LatencyMS:     n.LatencyMS,
			BaseStatus:    baseSt,
			GPTStatus:     gptSt,
			GemStatus:     gemSt,
			SpeedResult:   n.SpeedResult,
			ProxyAddr:     fmt.Sprintf("socks5://%s%s:%d", authPart, effHost, b.Port),
			HTTPProxyAddr: fmt.Sprintf("http://%s%s:%d", authPart, effHost, b.Port),
		})
	}

	return &domain.RelayStatus{
		Running:         running,
		PID:             pid,
		StartedAt:       startedAt,
		LastReloadAt:    lastReloadAt,
		LastError:       lastError,
		ActivePorts:     len(activePortsCopy),
		TotalBindings:   len(views),
		GPTActivePorts:  gptActive,
		GemActivePorts:  gemActive,
		EffectiveHost:   effHost,
		MihomoAvailable: binErr == nil,
		Config:          rcfg,
		Bindings:        views,
	}, nil
}

// ControllerConnections reads the local Mihomo connection snapshot without exposing its controller secret.
func (s *RelayService) ControllerConnections(ctx context.Context) (json.RawMessage, error) {
	s.stateMu.RLock()
	addr, secret, running := s.ctrlAddr, s.ctrlSecret, s.running
	s.stateMu.RUnlock()
	if !running || addr == "" {
		return nil, ErrRelayNotRunning
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/connections", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("controller returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if !json.Valid(body) {
		return nil, errors.New("invalid controller response")
	}
	return json.RawMessage(body), nil
}

// UpdateConfig persists relay gateway settings and hot-reloads if currently running.
func (s *RelayService) UpdateConfig(ctx context.Context, in UpdateRelayConfigInput, reqHost string) (*domain.RelayStatus, error) {
	s.opMu.Lock()
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		s.opMu.Unlock()
		return nil, err
	}

	prevRangeChanged := false
	if in.ListenHost != nil {
		h := strings.TrimSpace(*in.ListenHost)
		if h == "" {
			h = "0.0.0.0"
		}
		rcfg.ListenHost = h
	}
	if in.AdvertiseHost != nil {
		rcfg.AdvertiseHost = strings.TrimSpace(*in.AdvertiseHost)
	}
	if in.PortStart != nil {
		if *in.PortStart < 1024 || *in.PortStart > 65000 {
			s.opMu.Unlock()
			return nil, fmt.Errorf("起始端口必须在 1024 - 65000 之间")
		}
		if *in.PortStart != rcfg.PortStart {
			prevRangeChanged = true
		}
		rcfg.PortStart = *in.PortStart
	}
	if in.PortEnd != nil {
		if *in.PortEnd < 1024 || *in.PortEnd > 65535 {
			s.opMu.Unlock()
			return nil, fmt.Errorf("结束端口必须在 1024 - 65535 之间")
		}
		if *in.PortEnd != rcfg.PortEnd {
			prevRangeChanged = true
		}
		rcfg.PortEnd = *in.PortEnd
	}
	if rcfg.PortEnd < rcfg.PortStart {
		s.opMu.Unlock()
		return nil, fmt.Errorf("结束端口不能小于起始端口")
	}
	if in.ListenerType != nil {
		lt := strings.ToLower(strings.TrimSpace(*in.ListenerType))
		if lt != "mixed" && lt != "socks" {
			s.opMu.Unlock()
			return nil, fmt.Errorf("监听协议仅支持 mixed 或 socks")
		}
		rcfg.ListenerType = lt
	}
	if in.AutoReload != nil {
		rcfg.AutoReload = *in.AutoReload
	}
	if in.SourceIDs != nil {
		rcfg.SourceIDs = *in.SourceIDs
	}
	if in.AuthEnabled != nil {
		rcfg.AuthEnabled = *in.AuthEnabled
	}
	if in.AuthUsername != nil {
		rcfg.AuthUsername = strings.TrimSpace(*in.AuthUsername)
	}
	if in.AuthPassword != nil {
		rcfg.AuthPassword = strings.TrimSpace(*in.AuthPassword)
	}

	if err := s.store.SaveRelayConfig(ctx, rcfg); err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	if in.Reallocate || prevRangeChanged {
		_ = s.store.ClearRelayBindings(ctx)
	}
	shouldApply := rcfg.Enabled
	s.opMu.Unlock()

	if shouldApply {
		if _, err := s.Reload(ctx); err != nil {
			s.logger.Warn("relay reload after config update failed", "err", err)
		}
	}
	return s.Status(ctx, reqHost)
}

// Start marks relay enabled and starts (or hot-reloads) the permanent Mihomo relay daemon.
func (s *RelayService) Start(ctx context.Context) (*domain.RelayStatus, error) {
	s.opMu.Lock()
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	rcfg.Enabled = true
	if err := s.store.SaveRelayConfig(ctx, rcfg); err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	err = s.applyLocked(ctx, rcfg, true)
	s.opMu.Unlock()

	st, stErr := s.Status(ctx, "")
	if err != nil {
		return st, err
	}
	return st, stErr
}

// Stop disables the relay gateway and cleanly terminates the managed Mihomo subprocess.
func (s *RelayService) Stop(ctx context.Context) (*domain.RelayStatus, error) {
	s.opMu.Lock()
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	rcfg.Enabled = false
	if err := s.store.SaveRelayConfig(ctx, rcfg); err != nil {
		s.opMu.Unlock()
		return nil, err
	}

	s.stateMu.Lock()
	s.desiredRunning = false
	s.lastError = ""
	s.stateMu.Unlock()

	s.stopProcessLocked()
	_ = s.store.AddEvent(ctx, "relay", "节点中继已停止", "已关闭所有节点独立代理端口")
	s.opMu.Unlock()

	return s.Status(ctx, "")
}

// Reload reconciles eligible nodes/ports and hot-reloads the running Mihomo relay daemon.
func (s *RelayService) Reload(ctx context.Context) (*domain.RelayStatus, error) {
	s.opMu.Lock()
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		s.opMu.Unlock()
		return nil, err
	}
	if !rcfg.Enabled {
		s.opMu.Unlock()
		return s.Status(ctx, "")
	}
	err = s.applyLocked(ctx, rcfg, false)
	s.opMu.Unlock()

	st, stErr := s.Status(ctx, "")
	if err != nil {
		return st, err
	}
	return st, stErr
}

// ToggleBinding enables or disables a single node's relay port and hot-reloads if running.
func (s *RelayService) ToggleBinding(ctx context.Context, nodeID string, enabled bool, reqHost string) (*domain.RelayStatus, error) {
	if err := s.store.SetRelayBindingEnabled(ctx, nodeID, enabled); err != nil {
		return nil, err
	}
	rcfg, err := s.store.GetRelayConfig(ctx)
	if err == nil && rcfg.Enabled {
		_, _ = s.Reload(ctx)
	}
	return s.Status(ctx, reqHost)
}

// RelayQueryOptions filters and orders relay nodes returned by PullRelayFeed.
type RelayQueryOptions struct {
	Sort         string   // port (default) | latency | speed
	Regions      []string // Optional region codes e.g. ["JP", "US"]
	Sources      []string // Optional source names e.g. ["ASH"]
	MinSpeedMBps float64  // Optional minimum download speed in MB/s
	MaxLatencyMS int      // Optional maximum HTTPS latency in ms
}

// RelayFeedNodeItem is a structured JSON representation of a single running relay node port.
type RelayFeedNodeItem struct {
	NodeID        string   `json:"node_id"`
	Name          string   `json:"name"`
	OriginalName  string   `json:"original_name,omitempty"`
	Region        string   `json:"region"`
	Protocol      string   `json:"protocol"`
	Sources       []string `json:"sources"`
	Port          int      `json:"port"`
	SOCKS5        string   `json:"socks5"`
	HTTP          string   `json:"http,omitempty"`
	LatencyMS     *int     `json:"latency_ms"`
	SpeedMBps     *float64 `json:"speed_mbps,omitempty"`
	SpeedMegabits *float64 `json:"speed_megabits,omitempty"`
	Capabilities  []string `json:"capabilities"`
}

// RelayFeedJSONPayload is returned by GET /s/{token}/relay/json/{scope}.
type RelayFeedJSONPayload struct {
	Scope        string              `json:"scope"`
	Host         string              `json:"host"`
	ListenerType string              `json:"listener_type"`
	Count        int                 `json:"count"`
	UpdatedAt    string              `json:"updated_at,omitempty"`
	Nodes        []RelayFeedNodeItem `json:"nodes"`
}

// PullRelayFeed renders an isolated relay subscription or capability-filtered node list
// for the requested format (surge|loon|sing-box|mihomo|list|http|json) & scope (base|gpt|gem|ai),
// validated strictly by the device feed token.
func (s *RelayService) PullRelayFeed(
	ctx context.Context,
	rawToken string,
	format string,
	scope domain.FeedScope,
	reqHost string,
	opts RelayQueryOptions,
) (*PullResult, error) {
	tokHash := crypto.SHA256Hex(rawToken)
	tok, err := s.store.FindFeedTokenByHash(ctx, tokHash)
	if err != nil || tok == nil || tok.Revoked {
		return nil, ErrTokenInvalid
	}
	if tok.ExpiresAt != nil && time.Now().UTC().After(*tok.ExpiresAt) {
		return nil, ErrTokenInvalid
	}

	if scope != domain.ScopeBase && scope != domain.ScopeGPT && scope != domain.ScopeGem && scope != domain.ScopeAI {
		return nil, ErrTokenForbidden
	}
	if len(tok.AllowedScopes) > 0 {
		if scope == domain.ScopeAI {
			if !containsScope(tok.AllowedScopes, domain.ScopeAI) &&
				(!containsScope(tok.AllowedScopes, domain.ScopeGPT) || !containsScope(tok.AllowedScopes, domain.ScopeGem)) {
				return nil, ErrTokenForbidden
			}
		} else if !containsScope(tok.AllowedScopes, scope) {
			return nil, ErrTokenForbidden
		}
	}

	isList := format == "list"
	isHTTPList := format == "http"
	isJSON := format == "json"
	clientFmt := domain.ClientFormat(format)
	if !isList && !isHTTPList && !isJSON {
		if clientFmt != domain.FormatSurge && clientFmt != domain.FormatLoon &&
			clientFmt != domain.FormatSingBox && clientFmt != domain.FormatMihomo {
			return nil, ErrTokenForbidden
		}
		if len(tok.AllowedFormats) > 0 && !containsFormat(tok.AllowedFormats, clientFmt) {
			return nil, ErrTokenForbidden
		}
	}

	rcfg, err := s.store.GetRelayConfig(ctx)
	if err != nil {
		return nil, err
	}

	s.stateMu.RLock()
	running := s.running
	activePortsCopy := make(map[string]int, len(s.activePorts))
	for k, v := range s.activePorts {
		activePortsCopy[k] = v
	}
	activeNodesCopy := make(map[string]domain.Node, len(s.activeNodes))
	for k, v := range s.activeNodes {
		activeNodesCopy[k] = v
	}
	lastReload := s.lastReloadAt
	s.stateMu.RUnlock()

	if !running || len(activePortsCopy) == 0 {
		return nil, ErrRelayNotRunning
	}

	effHost := s.resolveAdvertiseHost(rcfg, reqHost)

	regionSet := make(map[string]bool, len(opts.Regions))
	for _, r := range opts.Regions {
		if r = strings.ToUpper(strings.TrimSpace(r)); r != "" {
			regionSet[r] = true
		}
	}
	sourceSet := make(map[string]bool, len(opts.Sources))
	for _, src := range opts.Sources {
		if src = strings.ToLower(strings.TrimSpace(src)); src != "" {
			sourceSet[src] = true
		}
	}

	type entry struct {
		node domain.Node
		port int
	}
	entries := make([]entry, 0, len(activePortsCopy))
	for nodeID, port := range activePortsCopy {
		n, ok := activeNodesCopy[nodeID]
		if !ok {
			continue
		}
		gptOK := n.ChatGPTResult != nil && n.ChatGPTResult.Status == domain.ProbePass
		gemOK := n.GeminiResult != nil && n.GeminiResult.Status == domain.ProbePass
		if scope == domain.ScopeGPT && !gptOK {
			continue
		}
		if scope == domain.ScopeGem && !gemOK {
			continue
		}
		if scope == domain.ScopeAI && (!gptOK || !gemOK) {
			continue
		}
		if len(regionSet) > 0 && !regionSet[strings.ToUpper(strings.TrimSpace(n.Region))] {
			continue
		}
		if len(sourceSet) > 0 {
			matched := false
			for _, sn := range n.SourceNames {
				if sourceSet[strings.ToLower(strings.TrimSpace(sn))] {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if opts.MaxLatencyMS > 0 {
			if n.LatencyMS == nil || *n.LatencyMS > opts.MaxLatencyMS {
				continue
			}
		}
		if opts.MinSpeedMBps > 0 {
			if n.SpeedResult == nil || n.SpeedResult.Status != "pass" || n.SpeedResult.SpeedMBps < opts.MinSpeedMBps {
				continue
			}
		}
		entries = append(entries, entry{node: n, port: port})
	}

	sortMode := strings.ToLower(strings.TrimSpace(opts.Sort))
	sort.Slice(entries, func(i, j int) bool {
		switch sortMode {
		case "latency":
			li, lj := 1<<30, 1<<30
			if entries[i].node.LatencyMS != nil {
				li = *entries[i].node.LatencyMS
			}
			if entries[j].node.LatencyMS != nil {
				lj = *entries[j].node.LatencyMS
			}
			if li != lj {
				return li < lj
			}
		case "speed":
			si, sj := -1.0, -1.0
			if entries[i].node.SpeedResult != nil && entries[i].node.SpeedResult.Status == "pass" {
				si = entries[i].node.SpeedResult.SpeedMBps
			}
			if entries[j].node.SpeedResult != nil && entries[j].node.SpeedResult.Status == "pass" {
				sj = entries[j].node.SpeedResult.SpeedMBps
			}
			if si != sj {
				return si > sj
			}
		}
		if entries[i].port != entries[j].port {
			return entries[i].port < entries[j].port
		}
		return entries[i].node.Name < entries[j].node.Name
	})

	cands := make([]render.NodeCandidate, 0, len(entries))
	for _, e := range entries {
		p := domain.NodeParams{
			Protocol: domain.ProtoSOCKS5,
			Server:   effHost,
			Port:     e.port,
		}
		if rcfg.AuthEnabled {
			p.Username = rcfg.AuthUsername
			p.Password = rcfg.AuthPassword
		}
		cands = append(cands, render.NodeCandidate{
			Node:   e.node,
			Params: p,
		})
	}

	var rendered *render.RenderResult
	switch {
	case isList:
		rendered = render.RenderRelayURIList(cands)
	case isHTTPList:
		rendered = render.RenderRelayHTTPList(cands)
	case isJSON:
		authPart := ""
		if rcfg.AuthEnabled && (rcfg.AuthUsername != "" || rcfg.AuthPassword != "") {
			authPart = url.UserPassword(rcfg.AuthUsername, rcfg.AuthPassword).String() + "@"
		}
		items := make([]RelayFeedNodeItem, 0, len(entries))
		for _, e := range entries {
			caps := []string{"base"}
			if e.node.ChatGPTResult != nil && e.node.ChatGPTResult.Status == domain.ProbePass {
				caps = append(caps, "gpt")
			}
			if e.node.GeminiResult != nil && e.node.GeminiResult.Status == domain.ProbePass {
				caps = append(caps, "gem")
			}
			item := RelayFeedNodeItem{
				NodeID:       e.node.ID,
				Name:         e.node.Name,
				OriginalName: e.node.OriginalName,
				Region:       e.node.Region,
				Protocol:     string(e.node.Protocol),
				Sources:      e.node.SourceNames,
				Port:         e.port,
				SOCKS5:       fmt.Sprintf("socks5://%s%s:%d", authPart, effHost, e.port),
				LatencyMS:    e.node.LatencyMS,
				Capabilities: caps,
			}
			if rcfg.ListenerType != "socks" {
				item.HTTP = fmt.Sprintf("http://%s%s:%d", authPart, effHost, e.port)
			}
			if e.node.SpeedResult != nil && e.node.SpeedResult.Status == "pass" {
				mb := e.node.SpeedResult.SpeedMBps
				mbps := e.node.SpeedResult.SpeedMegabits
				item.SpeedMBps = &mb
				item.SpeedMegabits = &mbps
			}
			items = append(items, item)
		}
		updatedAt := ""
		if lastReload != nil {
			updatedAt = lastReload.UTC().Format(time.RFC3339)
		}
		payload := RelayFeedJSONPayload{
			Scope:        string(scope),
			Host:         effHost,
			ListenerType: rcfg.ListenerType,
			Count:        len(items),
			UpdatedAt:    updatedAt,
			Nodes:        items,
		}
		raw, mErr := json.MarshalIndent(payload, "", "  ")
		if mErr != nil {
			return nil, mErr
		}
		body := string(raw) + "\n"
		sum := sha256.Sum256([]byte(body))
		rendered = &render.RenderResult{
			ContentType: "application/json; charset=utf-8",
			ProdBody:    body,
			MaskedBody:  body,
			ETag:        `"` + hex.EncodeToString(sum[:16]) + `"`,
		}
	default:
		rendered, err = render.Render(clientFmt, scope, cands)
		if err != nil {
			return nil, err
		}
	}

	_ = s.store.TouchFeedToken(ctx, tok.ID)
	ver := "relay-live"
	if lastReload != nil {
		ver = "relay-" + lastReload.UTC().Format("20060102150405")
	}
	return &PullResult{
		ContentType: rendered.ContentType,
		Body:        rendered.ProdBody,
		ETag:        rendered.ETag,
		Version:     ver,
	}, nil
}

// applyLocked reconciles bindings, writes & validates config.yaml, and hot-reloads or (re)starts Mihomo.
// Caller must hold s.opMu.
func (s *RelayService) applyLocked(ctx context.Context, rcfg domain.RelayConfig, forceStart bool) error {
	var binPath string
	if s.cfg.ProbeMode != "mock" {
		var err error
		binPath, err = probe.FindMihomoBinary(s.cfg.EffectiveMihomoBin())
		if err != nil {
			s.setLastError(ErrMihomoMissing.Error())
			return ErrMihomoMissing
		}
	}

	nodes, bindings, err := s.reconcileBindings(ctx, rcfg)
	if err != nil {
		s.setLastError(err.Error())
		return err
	}

	nodeByID := make(map[string]domain.Node, len(nodes))
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}

	// Build active proxies & listeners from enabled eligible bindings
	dnsBySource := s.loadSourceDNSPolicies(ctx)
	mergedPolicy := make(map[string][]string)

	proxies := make([]map[string]any, 0, len(bindings))
	listeners := make([]map[string]any, 0, len(bindings))
	nextActivePorts := make(map[string]int, len(bindings))
	nextActiveNodes := make(map[string]domain.Node, len(bindings))

	listenerType := rcfg.ListenerType
	if listenerType != "socks" {
		listenerType = "mixed"
	}

	for _, b := range bindings {
		if !b.Enabled {
			continue
		}
		n, ok := nodeByID[b.NodeID]
		if !ok || !s.isNodeEligibleForRelay(n, rcfg) {
			continue
		}
		var params domain.NodeParams
		if err := s.box.DecryptJSON(n.ParamsEncrypted, &params); err != nil {
			s.logger.Warn("relay decrypt node params failed", "node_id", n.ID, "err", err)
			continue
		}
		proxyName := fmt.Sprintf("relay-node-%d", b.Port)
		pMap, err := probe.BuildMihomoOutboundMap(proxyName, params)
		if err != nil {
			continue
		}
		proxies = append(proxies, pMap)

		lMap := map[string]any{
			"name":   fmt.Sprintf("in-%d", b.Port),
			"type":   listenerType,
			"port":   b.Port,
			"listen": rcfg.ListenHost,
			"proxy":  proxyName,
			"udp":    true,
		}
		if rcfg.AuthEnabled && (rcfg.AuthUsername != "" || rcfg.AuthPassword != "") {
			lMap["users"] = []map[string]any{
				{"username": rcfg.AuthUsername, "password": rcfg.AuthPassword},
			}
		}
		listeners = append(listeners, lMap)
		nextActivePorts[n.ID] = b.Port
		nextActiveNodes[n.ID] = n

		for k, v := range mergePoliciesForNode(n.SourceIDs, dnsBySource) {
			if len(v) > 0 {
				mergedPolicy[k] = v
			}
		}
	}

	if len(listeners) == 0 {
		s.stopProcessLocked()
		msg := "暂无可暴露的存活节点（请先完成节点测活，待出现存活节点后将自动热载启动）"
		s.stateMu.Lock()
		s.desiredRunning = rcfg.Enabled
		s.lastError = msg
		s.stateMu.Unlock()
		if forceStart {
			return errors.New(msg)
		}
		return nil
	}

	if s.cfg.ProbeMode == "mock" {
		now := time.Now().UTC()
		s.stateMu.Lock()
		s.running = true
		s.pid = 99999
		if s.startedAt == nil {
			s.startedAt = &now
		}
		s.lastReloadAt = &now
		s.lastError = ""
		s.activePorts = nextActivePorts
		s.activeNodes = nextActiveNodes
		s.desiredRunning = true
		s.stateMu.Unlock()
		return nil
	}

	relayDir := filepath.Join(s.cfg.DataDir, "relay")
	if strings.TrimSpace(s.cfg.DataDir) == "" {
		relayDir = filepath.Join(os.TempDir(), "linkdeck-relay")
	}
	if err := os.MkdirAll(relayDir, 0o750); err != nil {
		s.setLastError(err.Error())
		return fmt.Errorf("create relay dir: %w", err)
	}
	absRelayDir, err := filepath.Abs(relayDir)
	if err != nil {
		absRelayDir = relayDir
	}

	// Preserve existing controller address/secret when already running so hot-reload keeps the same API port.
	s.stateMu.RLock()
	isRunning := s.running && s.cmd != nil && s.cmd.Process != nil
	ctrlAddr := s.ctrlAddr
	ctrlSecret := s.ctrlSecret
	s.stateMu.RUnlock()

	if !isRunning || ctrlAddr == "" || ctrlSecret == "" {
		ctrlPort, err := pickFreeLoopbackPort()
		if err != nil {
			s.setLastError(err.Error())
			return fmt.Errorf("allocate relay controller port: %w", err)
		}
		ctrlAddr = fmt.Sprintf("127.0.0.1:%d", ctrlPort)
		ctrlSecret = randomHex(16)
	}

	cfgDoc := map[string]any{
		"mixed-port":          0,
		"allow-lan":           rcfg.ListenHost != "127.0.0.1",
		"mode":                "rule",
		"log-level":           "warning",
		"ipv6":                true,
		"external-controller": ctrlAddr,
		"secret":              ctrlSecret,
		"tun":                 map[string]any{"enable": false},
		"dns":                 probe.BuildMihomoDNSConfig(s.cfg.ProbeDoHServers, mergedPolicy),
		"proxies":             proxies,
		"listeners":           listeners,
		"rules":               []string{"MATCH,REJECT"},
	}

	cfgBytes, err := yaml.Marshal(cfgDoc)
	if err != nil {
		s.setLastError(err.Error())
		return fmt.Errorf("marshal relay config: %w", err)
	}

	tmpPath := filepath.Join(absRelayDir, "config.yaml.tmp")
	cfgPath := filepath.Join(absRelayDir, "config.yaml")
	if err := os.WriteFile(tmpPath, cfgBytes, 0o600); err != nil {
		s.setLastError(err.Error())
		return fmt.Errorf("write temp relay config: %w", err)
	}

	// Pre-validate with `mihomo -t` BEFORE touching running daemon
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	checkOut, checkErr := exec.CommandContext(checkCtx, binPath, "-t", "-d", absRelayDir, "-f", tmpPath).CombinedOutput()
	cancel()
	if checkErr != nil {
		_ = os.Remove(tmpPath)
		errMsg := "mihomo 中继配置校验失败: " + trimSummary(string(checkOut), 260)
		s.setLastError(errMsg)
		return errors.New(errMsg)
	}

	if err := os.Rename(tmpPath, cfgPath); err != nil {
		s.setLastError(err.Error())
		return fmt.Errorf("commit relay config: %w", err)
	}

	now := time.Now().UTC()

	// Attempt zero-downtime hot reload via local loopback Mihomo controller API if already running
	if isRunning {
		if err := s.hotReloadViaAPI(ctx, ctrlAddr, ctrlSecret, cfgPath); err == nil {
			s.stateMu.Lock()
			s.configPath = cfgPath
			s.lastReloadAt = &now
			s.lastError = ""
			s.activePorts = nextActivePorts
			s.activeNodes = nextActiveNodes
			s.desiredRunning = true
			s.stateMu.Unlock()

			s.logger.Info("mihomo relay hot-reloaded", "ports", len(nextActivePorts), "controller", ctrlAddr)
			_ = s.store.AddEvent(ctx, "relay", "节点中继热重载完成", fmt.Sprintf("已暴露 %d 个独立 %s 端口", len(nextActivePorts), listenerType))
			return nil
		} else {
			s.logger.Warn("mihomo API hot-reload failed, falling back to clean restart", "err", err)
		}
	}

	// Fresh start / clean restart
	s.stopProcessLocked()

	logPath := filepath.Join(absRelayDir, "mihomo.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		s.setLastError(err.Error())
		return fmt.Errorf("open relay log: %w", err)
	}

	cmd := exec.Command(binPath, "-d", absRelayDir, "-f", cfgPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		s.setLastError(err.Error())
		return fmt.Errorf("start mihomo relay: %w", err)
	}

	// Wait up to 4s until internal controller accepts TCP connections
	if err := waitTCPReady(ctx, ctrlAddr, 4*time.Second); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = logFile.Close()
		tail := readLogTail(logPath, 260)
		errMsg := "mihomo 中继启动超时"
		if tail != "" {
			errMsg += ": " + tail
		}
		s.setLastError(errMsg)
		return errors.New(errMsg)
	}

	s.stateMu.Lock()
	s.cmd = cmd
	s.logFile = logFile
	s.running = true
	s.pid = cmd.Process.Pid
	s.startedAt = &now
	s.lastReloadAt = &now
	s.lastError = ""
	s.ctrlAddr = ctrlAddr
	s.ctrlSecret = ctrlSecret
	s.configPath = cfgPath
	s.activePorts = nextActivePorts
	s.activeNodes = nextActiveNodes
	s.desiredRunning = true
	s.stateMu.Unlock()

	go s.watchProcess(cmd)

	s.logger.Info("mihomo relay daemon started", "pid", cmd.Process.Pid, "ports", len(nextActivePorts), "listen", rcfg.ListenHost)
	_ = s.store.AddEvent(ctx, "relay", "节点中继已启动", fmt.Sprintf("PID %d · 已暴露 %d 个独立 %s 端口", cmd.Process.Pid, len(nextActivePorts), listenerType))
	return nil
}

func (s *RelayService) watchProcess(cmd *exec.Cmd) {
	err := cmd.Wait()

	s.stateMu.Lock()
	// Ignore if another command replaced this one or we're intentionally stopping
	if s.cmd != cmd {
		s.stateMu.Unlock()
		return
	}
	s.running = false
	s.pid = 0
	s.cmd = nil
	if s.logFile != nil {
		_ = s.logFile.Close()
		s.logFile = nil
	}
	s.activePorts = make(map[string]int)
	s.activeNodes = make(map[string]domain.Node)
	shouldRestart := s.desiredRunning && !s.shuttingDown
	if shouldRestart && err != nil {
		s.lastError = "mihomo 中继进程意外退出，正在自动拉起: " + err.Error()
	}
	s.stateMu.Unlock()

	if shouldRestart {
		s.logger.Warn("mihomo relay exited unexpectedly; restarting after backoff", "err", err)
		time.Sleep(3 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, rErr := s.Reload(ctx); rErr != nil {
			s.logger.Error("mihomo relay auto-restart failed", "err", rErr)
		}
	}
}

func (s *RelayService) stopProcessLocked() {
	s.stateMu.Lock()
	cmd := s.cmd
	logFile := s.logFile
	s.cmd = nil
	s.logFile = nil
	s.running = false
	s.pid = 0
	s.startedAt = nil
	s.activePorts = make(map[string]int)
	s.activeNodes = make(map[string]domain.Node)
	s.stateMu.Unlock()

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	if logFile != nil {
		_ = logFile.Close()
	}
}

func (s *RelayService) hotReloadViaAPI(ctx context.Context, ctrlAddr, secret, absConfigPath string) error {
	body, err := json.Marshal(map[string]string{"path": absConfigPath})
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, "http://"+ctrlAddr+"/configs?force=true", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	// Never use environment proxy when talking to 127.0.0.1
	client := &http.Client{
		Timeout:   6 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("controller reload HTTP %d", resp.StatusCode)
	}
	return nil
}

// reconcileBindings ensures every eligible alive node has a sticky port inside [PortStart, PortEnd].
func (s *RelayService) reconcileBindings(ctx context.Context, rcfg domain.RelayConfig) ([]domain.Node, []domain.RelayBinding, error) {
	nodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return nil, nil, err
	}
	existing, err := s.store.ListRelayBindings(ctx)
	if err != nil {
		return nil, nil, err
	}

	existingByNode := make(map[string]domain.RelayBinding, len(existing))
	usedPorts := make(map[int]string, len(existing))
	for _, b := range existing {
		if b.Port >= rcfg.PortStart && b.Port <= rcfg.PortEnd {
			existingByNode[b.NodeID] = b
			usedPorts[b.Port] = b.NodeID
		} else {
			_ = s.store.DeleteRelayBinding(ctx, b.NodeID)
		}
	}

	s.stateMu.RLock()
	ownedPorts := make(map[int]bool, len(s.activePorts))
	for _, p := range s.activePorts {
		ownedPorts[p] = true
	}
	s.stateMu.RUnlock()

	// Deterministic node order so fresh port assignment is tidy
	eligible := make([]domain.Node, 0, len(nodes))
	for _, n := range nodes {
		if s.isNodeEligibleForRelay(n, rcfg) {
			eligible = append(eligible, n)
		}
	}
	sort.Slice(eligible, func(i, j int) bool {
		if eligible[i].Name != eligible[j].Name {
			return eligible[i].Name < eligible[j].Name
		}
		return eligible[i].ID < eligible[j].ID
	})

	nextPort := rcfg.PortStart
	for _, n := range eligible {
		if _, ok := existingByNode[n.ID]; ok {
			continue
		}
		assigned := 0
		for p := nextPort; p <= rcfg.PortEnd; p++ {
			if _, taken := usedPorts[p]; taken {
				continue
			}
			if !ownedPorts[p] && s.cfg.ProbeMode != "mock" && !isPortAvailable(rcfg.ListenHost, p) {
				continue
			}
			assigned = p
			nextPort = p + 1
			break
		}
		if assigned == 0 {
			break // Port range exhausted
		}
		b := domain.RelayBinding{
			NodeID:  n.ID,
			Port:    assigned,
			Enabled: true,
		}
		if err := s.store.UpsertRelayBinding(ctx, b); err != nil {
			return nil, nil, err
		}
		existingByNode[n.ID] = b
		usedPorts[assigned] = n.ID
	}

	finalBindings, err := s.store.ListRelayBindings(ctx)
	if err != nil {
		return nil, nil, err
	}
	return nodes, finalBindings, nil
}

func (s *RelayService) isNodeEligibleForRelay(n domain.Node, rcfg domain.RelayConfig) bool {
	if !n.Enabled || n.Revoked {
		return false
	}
	if n.BaseResult == nil || n.BaseResult.Status != domain.ProbePass {
		return false
	}
	if len(rcfg.SourceIDs) > 0 {
		allowed := make(map[int64]bool, len(rcfg.SourceIDs))
		for _, id := range rcfg.SourceIDs {
			allowed[id] = true
		}
		matched := false
		for _, sid := range n.SourceIDs {
			if allowed[sid] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (s *RelayService) loadSourceDNSPolicies(ctx context.Context) map[int64]map[string][]string {
	out := make(map[int64]map[string][]string)
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		return out
	}
	for _, src := range sources {
		if len(src.DNSPolicy) > 0 {
			out[src.ID] = src.DNSPolicy
		}
	}
	return out
}

func (s *RelayService) resolveAdvertiseHost(rcfg domain.RelayConfig, reqHost string) string {
	if h := strings.TrimSpace(rcfg.AdvertiseHost); h != "" {
		return stripPort(h)
	}
	if h := extractHostFromURL(s.cfg.PublicBaseURL); h != "" && h != "0.0.0.0" {
		return h
	}
	if h := stripPort(reqHost); h != "" && h != "0.0.0.0" && h != "localhost" && h != "127.0.0.1" {
		return h
	}
	if rcfg.ListenHost == "127.0.0.1" {
		return "127.0.0.1"
	}
	if ip := detectLANIPv4(); ip != "" {
		return ip
	}
	if h := stripPort(reqHost); h != "" && h != "0.0.0.0" {
		return h
	}
	return "127.0.0.1"
}

func (s *RelayService) setLastError(msg string) {
	s.stateMu.Lock()
	s.lastError = msg
	s.stateMu.Unlock()
}

func isPortAvailable(listenHost string, port int) bool {
	if listenHost == "" {
		listenHost = "0.0.0.0"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func pickFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func waitTCPReady(ctx context.Context, addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s", addr)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func stripPort(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return ""
	}
	if strings.Contains(hostport, "://") {
		if u, err := url.Parse(hostport); err == nil {
			return u.Hostname()
		}
	}
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func extractHostFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func detectLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			// Skip Surge/TUN Fake-IP 198.18.0.0/15
			if ip[0] == 198 && (ip[1] == 18 || ip[1] == 19) {
				continue
			}
			return ip.String()
		}
	}
	return ""
}

func trimSummary(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}

func readLogTail(path string, maxLen int) string {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > maxLen {
		s = s[len(s)-maxLen:]
	}
	return trimSummary(s, maxLen)
}

// RunningStartedAt reports when the current relay process was started.
func (s *RelayService) RunningStartedAt() *time.Time {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if !s.running || s.startedAt == nil {
		return nil
	}
	t := *s.startedAt
	return &t
}
