package probe

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"linkdeck/internal/config"
	"linkdeck/internal/domain"
)

// GeminiEmbedConfig configures live Gemini API embedding verification.
type GeminiEmbedConfig struct {
	Enabled bool
	APIKey  string
	Model   string
}

// ProbeExecutor executes single or batch node probes with singleflight, per-host concurrency limiting,
// runner baseline checking, and isolated tunnel execution.
type ProbeExecutor struct {
	cfg      *config.Config
	runner   Runner
	sf       singleflight.Group
	hostMu   sync.Mutex
	hostSems map[string]chan struct{}
	gemMu    sync.RWMutex
	gemEmbed GeminiEmbedConfig
	mockFn   func(node domain.Node, target domain.ProbeTarget) CheckOutcome
}

// SetGeminiEmbedConfig updates the runtime Gemini embedding probe mode thread-safely.
func (e *ProbeExecutor) SetGeminiEmbedConfig(c GeminiEmbedConfig) {
	if c.Model == "" {
		c.Model = DefaultGeminiEmbedModel
	}
	e.gemMu.Lock()
	e.gemEmbed = c
	e.gemMu.Unlock()
}

// GetGeminiEmbedConfig returns the current runtime Gemini embedding probe configuration.
func (e *ProbeExecutor) GetGeminiEmbedConfig() GeminiEmbedConfig {
	e.gemMu.RLock()
	defer e.gemMu.RUnlock()
	return e.gemEmbed
}

// NewProbeExecutor builds a ProbeExecutor choosing MihomoRunner or mock mode per config.
func NewProbeExecutor(cfg *config.Config) *ProbeExecutor {
	e := &ProbeExecutor{
		cfg:      cfg,
		hostSems: make(map[string]chan struct{}),
	}
	if cfg.ProbeMode != "mock" {
		if mr, err := NewMihomoRunner(cfg.EffectiveMihomoBin(), cfg.ProbeTimeout, cfg.ProbeDoHServers...); err == nil {
			e.runner = mr
		}
	}
	return e
}

// SetMockHandler installs a deterministic mock evaluator (used in unit/integration tests or mock mode).
func (e *ProbeExecutor) SetMockHandler(fn func(node domain.Node, target domain.ProbeTarget) CheckOutcome) {
	e.mockFn = fn
}

// RunnerInfo returns diagnostic metadata about the active probe runner.
func (e *ProbeExecutor) RunnerInfo() (mode, bin string) {
	if e.mockFn != nil || e.cfg.ProbeMode == "mock" {
		return "mock", ""
	}
	r, err := NewMihomoRunner(e.cfg.EffectiveMihomoBin(), e.cfg.ProbeTimeout, e.cfg.ProbeDoHServers...)
	if err != nil {
		return "unavailable", ""
	}
	return r.Mode(), r.BinaryPath()
}

// BatchProgressFn is called after each node completes probing.
type BatchProgressFn func(done, total int, nodeID string)

// ProbeBatch runs general + ChatGPT Web + Gemini Web checks for all provided targets.
// It returns all generated ProbeResult rows ready for persistence.
func (e *ProbeExecutor) ProbeBatch(
	ctx context.Context,
	runID string,
	targets []NodeTarget,
	progress BatchProgressFn,
) ([]domain.ProbeResult, error) {
	if len(targets) == 0 {
		return nil, nil
	}

	runner := e.runner
	if e.mockFn == nil && e.cfg.ProbeMode != "mock" {
		runner, _ = NewMihomoRunner(e.cfg.EffectiveMihomoBin(), e.cfg.ProbeTimeout, e.cfg.ProbeDoHServers...)
	}
	useMock := e.mockFn != nil || e.cfg.ProbeMode == "mock"
	if !useMock && runner == nil {
		return nil, fmt.Errorf("未安装系统管理的 Mihomo 内核，请先在中继设置中安装")
	}
	var session TunnelSession
	if !useMock {
		var err error
		session, err = runner.StartSession(ctx, targets)
		if err != nil {
			// Runner failed to start: do NOT poison nodes as FAIL; record UNKNOWN with RUNNER_ERROR.
			now := time.Now().UTC()
			results := make([]domain.ProbeResult, 0, len(targets))
			for _, t := range targets {
				results = append(results, domain.ProbeResult{
					RunID:         runID,
					NodeID:        t.Node.ID,
					NodeRevision:  t.Node.Revision,
					Target:        domain.TargetBase,
					RunnerID:      e.cfg.RunnerID,
					AddressFamily: e.cfg.AddressFamily,
					RuleVersion:   e.cfg.RuleVersion,
					Status:        domain.ProbeUnknown,
					ReasonCode:    "RUNNER_ERROR",
					ReasonDetail:  "探测执行器启动失败: " + err.Error(),
					CheckedAt:     now,
					ExpiresAt:     now.Add(e.cfg.BaseProbeTTL),
				})
			}
			return results, err
		}
		defer session.Close()
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		results []domain.ProbeResult
		doneCnt int
	)

	// Overall worker semaphore (fixed concurrency 5, matching probe-subscriptions.py)
	workerSem := make(chan struct{}, 5)

	for _, tgt := range targets {
		wg.Add(1)
		go func(t NodeTarget) {
			defer wg.Done()
			workerSem <- struct{}{}
			defer func() { <-workerSem }()

			// Small jitter (0-180ms) to avoid synchronized bursts
			if !useMock {
				jitter := time.Duration(rand.IntN(180)) * time.Millisecond
				select {
				case <-time.After(jitter):
				case <-ctx.Done():
					return
				}
			}

			nodeResults := e.probeSingleNode(ctx, runID, t, session, useMock)

			mu.Lock()
			results = append(results, nodeResults...)
			doneCnt++
			curDone := doneCnt
			mu.Unlock()

			if progress != nil {
				progress(curDone, len(targets), t.Node.ID)
			}
		}(tgt)
	}
	wg.Wait()
	return results, nil
}

func (e *ProbeExecutor) probeSingleNode(
	ctx context.Context,
	runID string,
	t NodeTarget,
	session TunnelSession,
	useMock bool,
) []domain.ProbeResult {
	var out []domain.ProbeResult

	baseOut := e.evalTarget(ctx, t, domain.TargetBase, session, useMock)
	now := time.Now().UTC()
	out = append(out, e.toResult(runID, t.Node, domain.TargetBase, baseOut, now, e.cfg.BaseProbeTTL))

	if baseOut.Status != domain.ProbePass {
		// General liveness did not pass -> do not issue capability requests; mark UNKNOWN clearly.
		skip := CheckOutcome{
			Status:       domain.ProbeUnknown,
			ReasonCode:   "BASE_NOT_PASS",
			ReasonDetail: "通用测活未通过，未发起能力探测",
		}
		out = append(out,
			e.toResult(runID, t.Node, domain.TargetChatGPTWeb, skip, now, e.cfg.WebProbeTTL),
			e.toResult(runID, t.Node, domain.TargetGeminiWeb, skip, now, e.cfg.WebProbeTTL),
		)
		return out
	}

	// Run ChatGPT Web and Gemini Web capability probes sequentially for this node (low pressure)
	gptOut := e.evalTarget(ctx, t, domain.TargetChatGPTWeb, session, useMock)
	out = append(out, e.toResult(runID, t.Node, domain.TargetChatGPTWeb, gptOut, time.Now().UTC(), e.cfg.WebProbeTTL))

	gemOut := e.evalTarget(ctx, t, domain.TargetGeminiWeb, session, useMock)
	out = append(out, e.toResult(runID, t.Node, domain.TargetGeminiWeb, gemOut, time.Now().UTC(), e.cfg.WebProbeTTL))

	return out
}

func (e *ProbeExecutor) evalTarget(
	ctx context.Context,
	t NodeTarget,
	target domain.ProbeTarget,
	session TunnelSession,
	useMock bool,
) CheckOutcome {
	sfKey := fmt.Sprintf("%s:%d:%s", t.Node.ID, t.Node.Revision, target)
	val, _, _ := e.sf.Do(sfKey, func() (any, error) {
		if useMock {
			if e.mockFn != nil {
				return e.mockFn(t.Node, target), nil
			}
			return defaultMockOutcome(t.Node, target), nil
		}

		// Acquire per-host concurrency slot (max 2 concurrent checks per target server host)
		sem := e.hostSemaphore(t.Params.Server)
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return CheckOutcome{Status: domain.ProbeUnknown, ReasonCode: "CANCELLED", ReasonDetail: "探测任务已取消"}, nil
		}

		client, err := session.ClientFor(t.Node.ID)
		if err != nil {
			return CheckOutcome{Status: domain.ProbeUnknown, ReasonCode: "RUNNER_UNSUPPORTED", ReasonDetail: err.Error()}, nil
		}

		switch target {
		case domain.TargetBase:
			return RunBaseCheck(ctx, client, e.cfg.BaseTargetURL), nil
		case domain.TargetChatGPTWeb:
			return RunChatGPTWebCheck(ctx, client, e.cfg.ChatGPTTargetURL), nil
		case domain.TargetGeminiWeb:
			return RunGeminiTwoStageCheck(ctx, client, e.cfg.GeminiTargetURL, e.GetGeminiEmbedConfig()), nil
		default:
			return CheckOutcome{Status: domain.ProbeUnknown, ReasonCode: "UNKNOWN_TARGET", ReasonDetail: "未知探测目标"}, nil
		}
	})
	return val.(CheckOutcome)
}

func (e *ProbeExecutor) hostSemaphore(host string) chan struct{} {
	e.hostMu.Lock()
	defer e.hostMu.Unlock()
	if sem, ok := e.hostSems[host]; ok {
		return sem
	}
	sem := make(chan struct{}, e.cfg.PerHostConcurrency)
	e.hostSems[host] = sem
	return sem
}

func (e *ProbeExecutor) toResult(runID string, n domain.Node, target domain.ProbeTarget, o CheckOutcome, checked time.Time, ttl time.Duration) domain.ProbeResult {
	return domain.ProbeResult{
		RunID:         runID,
		NodeID:        n.ID,
		NodeRevision:  n.Revision,
		Target:        target,
		RunnerID:      e.cfg.RunnerID,
		AddressFamily: e.cfg.AddressFamily,
		RuleVersion:   e.cfg.RuleVersion,
		Status:        o.Status,
		LatencyMS:     o.LatencyMS,
		HTTPStatus:    o.HTTPStatus,
		ExitEvidence:  o.ExitEvidence,
		ReasonCode:    o.ReasonCode,
		ReasonDetail:  o.ReasonDetail,
		CheckedAt:     checked,
		ExpiresAt:     checked.Add(ttl),
	}
}

// CheckBaselineHealth verifies that the host itself can reach the benchmark HTTPS endpoint.
func (e *ProbeExecutor) CheckBaselineHealth(ctx context.Context) bool {
	if e.mockFn != nil || e.cfg.ProbeMode == "mock" {
		return true
	}
	c := &http.Client{Timeout: 5 * time.Second}
	out := RunBaseCheck(ctx, c, e.cfg.BaseTargetURL)
	return out.Status == domain.ProbePass
}

func defaultMockOutcome(n domain.Node, target domain.ProbeTarget) CheckOutcome {
	ms := 45 + (len(n.Name)*7)%90
	switch target {
	case domain.TargetBase:
		return CheckOutcome{
			Status:       domain.ProbePass,
			LatencyMS:    &ms,
			HTTPStatus:   204,
			ExitEvidence: "mock-exit:" + n.Region,
			ReasonCode:   "MOCK_OK_204",
			ReasonDetail: fmt.Sprintf("模拟基准 HTTPS 204 匹配 (%d ms)", ms),
		}
	case domain.TargetChatGPTWeb:
		return CheckOutcome{
			Status:       domain.ProbePass,
			LatencyMS:    &ms,
			HTTPStatus:   200,
			ExitEvidence: "mock-exit:" + n.Region,
			ReasonCode:   "MOCK_WEB_OK",
			ReasonDetail: "模拟 ChatGPT Web 特征匹配",
		}
	default:
		return CheckOutcome{
			Status:       domain.ProbePass,
			LatencyMS:    &ms,
			HTTPStatus:   200,
			ExitEvidence: "mock-exit:" + n.Region,
			ReasonCode:   "MOCK_WEB_OK",
			ReasonDetail: "模拟 Gemini Web 特征匹配",
		}
	}
}
