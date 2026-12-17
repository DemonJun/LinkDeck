package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/domain"
	"linkdeck/internal/probe"
	"linkdeck/internal/store"
)

// ProbeService coordinates node probing jobs, persistence, and background scheduling.
type ProbeService struct {
	cfg      *config.Config
	store    *store.Store
	box      *crypto.Box
	executor *probe.ProbeExecutor
	logger   *slog.Logger
	onChange func()
}

// SetOnChange registers a callback invoked after probe results are persisted (e.g. relay auto hot-reload).
func (s *ProbeService) SetOnChange(fn func()) {
	s.onChange = fn
}

func NewProbeService(cfg *config.Config, st *store.Store, box *crypto.Box, exec *probe.ProbeExecutor, logger *slog.Logger) *ProbeService {
	svc := &ProbeService{
		cfg:      cfg,
		store:    st,
		box:      box,
		executor: exec,
		logger:   logger,
	}
	svc.loadGeminiEmbedConfig(context.Background())
	return svc
}

const (
	metaGeminiEmbedEnabled = "probe_gemini_embed_enabled"
	metaGeminiEmbedKeyEnc  = "probe_gemini_embed_key_enc"
	metaGeminiEmbedModel   = "probe_gemini_embed_model"
	metaProbeSchedEnabled  = "probe_schedule_enabled"
	metaProbeSchedTime     = "probe_schedule_time"
	metaProbeSchedLastDate = "probe_schedule_last_date"
	metaProbeSchedLastAt   = "probe_schedule_last_at"
)

const defaultScheduleTime = "04:00"

// ProbeSettings exposes safe (masked) probe engine & schedule configuration to the admin UI.
type ProbeSettings struct {
	GeminiEmbedEnabled bool       `json:"gemini_embed_enabled"`
	GeminiEmbedModel   string     `json:"gemini_embed_model"`
	HasGeminiAPIKey    bool       `json:"has_gemini_api_key"`
	GeminiAPIKeyMasked string     `json:"gemini_api_key_masked,omitempty"`
	ScheduleEnabled    bool       `json:"schedule_enabled"`
	ScheduleTime       string     `json:"schedule_time"` // HH:MM in server local timezone
	ScheduleLastRunAt  *time.Time `json:"schedule_last_run_at"`
	ScheduleNextRunAt  *time.Time `json:"schedule_next_run_at"`
}

// UpdateProbeSettingsInput updates probe settings (daily schedule & Gemini embedding API verification).
type UpdateProbeSettingsInput struct {
	GeminiEmbedEnabled *bool   `json:"gemini_embed_enabled"`
	GeminiAPIKey       *string `json:"gemini_api_key"`
	ClearGeminiAPIKey  bool    `json:"clear_gemini_api_key"`
	ScheduleEnabled    *bool   `json:"schedule_enabled"`
	ScheduleTime       *string `json:"schedule_time"`
}

func (s *ProbeService) loadGeminiEmbedConfig(ctx context.Context) {
	enabledStr, _ := s.store.GetMeta(ctx, metaGeminiEmbedEnabled)
	keyEnc, _ := s.store.GetMeta(ctx, metaGeminiEmbedKeyEnc)
	model, _ := s.store.GetMeta(ctx, metaGeminiEmbedModel)
	if strings.TrimSpace(model) == "" {
		model = probe.DefaultGeminiEmbedModel
	}
	var apiKey string
	if keyEnc != "" {
		if plain, err := s.box.DecryptString(keyEnc); err == nil {
			apiKey = strings.TrimSpace(plain)
		}
	}
	s.executor.SetGeminiEmbedConfig(probe.GeminiEmbedConfig{
		Enabled: enabledStr == "1" && apiKey != "",
		APIKey:  apiKey,
		Model:   model,
	})
}

func (s *ProbeService) loadScheduleConfig(ctx context.Context) (enabled bool, hhmm string, lastDate string, lastAt *time.Time) {
	enStr, _ := s.store.GetMeta(ctx, metaProbeSchedEnabled)
	if enStr == "" {
		enabled = true // Default ON: probe once daily
	} else {
		enabled = enStr == "1"
	}
	hhmm, _ = s.store.GetMeta(ctx, metaProbeSchedTime)
	if _, _, ok := parseHHMM(hhmm); !ok {
		hhmm = defaultScheduleTime
	}
	lastDate, _ = s.store.GetMeta(ctx, metaProbeSchedLastDate)
	if lastAtStr, _ := s.store.GetMeta(ctx, metaProbeSchedLastAt); lastAtStr != "" {
		if t, err := time.Parse(time.RFC3339, lastAtStr); err == nil {
			lastAt = &t
		}
	}
	return enabled, hhmm, lastDate, lastAt
}

func (s *ProbeService) GetProbeSettings(ctx context.Context) (*ProbeSettings, error) {
	s.loadGeminiEmbedConfig(ctx)
	cur := s.executor.GetGeminiEmbedConfig()
	schedEnabled, schedTime, lastDate, lastAt := s.loadScheduleConfig(ctx)
	var nextAt *time.Time
	if schedEnabled {
		nextAt = computeNextDailyRun(time.Now(), schedTime, lastDate)
	}
	return &ProbeSettings{
		GeminiEmbedEnabled: cur.Enabled,
		GeminiEmbedModel:   cur.Model,
		HasGeminiAPIKey:    cur.APIKey != "",
		GeminiAPIKeyMasked: maskAPIKey(cur.APIKey),
		ScheduleEnabled:    schedEnabled,
		ScheduleTime:       schedTime,
		ScheduleLastRunAt:  lastAt,
		ScheduleNextRunAt:  nextAt,
	}, nil
}

func (s *ProbeService) UpdateProbeSettings(ctx context.Context, in UpdateProbeSettingsInput) (*ProbeSettings, error) {
	s.loadGeminiEmbedConfig(ctx)
	cur := s.executor.GetGeminiEmbedConfig()
	schedEnabled, schedTime, lastDate, lastAt := s.loadScheduleConfig(ctx)

	nextEnabled := cur.Enabled
	nextKey := cur.APIKey
	nextModel := probe.DefaultGeminiEmbedModel

	if in.ClearGeminiAPIKey {
		nextKey = ""
	} else if in.GeminiAPIKey != nil {
		trimmed := strings.TrimSpace(*in.GeminiAPIKey)
		if trimmed != "" {
			nextKey = trimmed
		}
	}
	if in.GeminiEmbedEnabled != nil {
		nextEnabled = *in.GeminiEmbedEnabled
	}
	if nextEnabled && nextKey == "" {
		return nil, fmt.Errorf("开启 Gemini Embedding 实测前请先填写 Gemini API Key")
	}

	if in.ScheduleEnabled != nil {
		schedEnabled = *in.ScheduleEnabled
	}
	if in.ScheduleTime != nil {
		tStr := strings.TrimSpace(*in.ScheduleTime)
		h, m, ok := parseHHMM(tStr)
		if !ok {
			return nil, fmt.Errorf("定时探测时间格式无效，需为 HH:MM（例如 04:00）")
		}
		schedTime = fmt.Sprintf("%02d:%02d", h, m)
	}

	if nextKey == "" {
		if err := s.store.SetMeta(ctx, metaGeminiEmbedKeyEnc, ""); err != nil {
			return nil, err
		}
	} else {
		enc, err := s.box.EncryptString(nextKey)
		if err != nil {
			return nil, err
		}
		if err := s.store.SetMeta(ctx, metaGeminiEmbedKeyEnc, enc); err != nil {
			return nil, err
		}
	}

	enVal := "0"
	if nextEnabled {
		enVal = "1"
	}
	if err := s.store.SetMeta(ctx, metaGeminiEmbedEnabled, enVal); err != nil {
		return nil, err
	}
	if err := s.store.SetMeta(ctx, metaGeminiEmbedModel, nextModel); err != nil {
		return nil, err
	}

	schedVal := "0"
	if schedEnabled {
		schedVal = "1"
	}
	if err := s.store.SetMeta(ctx, metaProbeSchedEnabled, schedVal); err != nil {
		return nil, err
	}
	if err := s.store.SetMeta(ctx, metaProbeSchedTime, schedTime); err != nil {
		return nil, err
	}

	s.executor.SetGeminiEmbedConfig(probe.GeminiEmbedConfig{
		Enabled: nextEnabled,
		APIKey:  nextKey,
		Model:   nextModel,
	})

	schedSummary := "定时关闭"
	if schedEnabled {
		schedSummary = "每日 " + schedTime
	}
	gemSummary := "Gemini 地区检测"
	if nextEnabled {
		gemSummary = fmt.Sprintf("Gemini Embedding (%s)", nextModel)
	}
	_ = s.store.AddEvent(ctx, "probe", "已更新探测配置", schedSummary+" · "+gemSummary)

	var nextAt *time.Time
	if schedEnabled {
		nextAt = computeNextDailyRun(time.Now(), schedTime, lastDate)
	}
	return &ProbeSettings{
		GeminiEmbedEnabled: nextEnabled,
		GeminiEmbedModel:   nextModel,
		HasGeminiAPIKey:    nextKey != "",
		GeminiAPIKeyMasked: maskAPIKey(nextKey),
		ScheduleEnabled:    schedEnabled,
		ScheduleTime:       schedTime,
		ScheduleLastRunAt:  lastAt,
		ScheduleNextRunAt:  nextAt,
	}, nil
}

func parseHHMM(s string) (hour, minute int, ok bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	var h, m int
	if _, err := fmt.Sscanf(parts[0], "%d", &h); err != nil || h < 0 || h > 23 {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &m); err != nil || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func computeNextDailyRun(now time.Time, hhmm, lastDate string) *time.Time {
	h, m, ok := parseHHMM(hhmm)
	if !ok {
		return nil
	}
	todayStr := now.Format("2006-01-02")
	cand := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if lastDate == todayStr {
		cand = cand.AddDate(0, 0, 1)
	} else if !cand.After(now) {
		cand = now
	}
	u := cand.UTC()
	return &u
}

func maskAPIKey(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "****" + k[len(k)-4:]
}

func (s *ProbeService) RunnerInfo() (mode, bin string) {
	return s.executor.RunnerInfo()
}

// TriggerProbeRun starts an async probe job for the requested node IDs (or all enabled nodes if empty).
func (s *ProbeService) TriggerProbeRun(ctx context.Context, nodeIDs []string, idempKey string) (*domain.Job, error) {
	allNodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return nil, err
	}

	filterSet := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		filterSet[strings.TrimSpace(id)] = true
	}

	dnsBySource := s.loadSourceDNSPolicies(ctx)
	var targets []probe.NodeTarget
	for _, n := range allNodes {
		if !n.Enabled {
			continue
		}
		if len(filterSet) > 0 && !filterSet[n.ID] {
			continue
		}
		var params domain.NodeParams
		if err := s.box.DecryptJSON(n.ParamsEncrypted, &params); err != nil {
			s.logger.Warn("failed to decrypt node params", "node_id", n.ID, "err", err)
			continue
		}
		targets = append(targets, probe.NodeTarget{
			Node:      n,
			Params:    params,
			DNSPolicy: mergePoliciesForNode(n.SourceIDs, dnsBySource),
		})
	}

	if len(targets) == 0 {
		return nil, fmt.Errorf("没有可探测的启用节点")
	}

	if idempKey != "" {
		if existing, err := s.store.FindActiveJobByIdempKey(ctx, idempKey); err == nil && existing != nil {
			return existing, nil
		}
	}

	runID := "run_" + uuid.NewString()[:12]
	job := &domain.Job{
		ID:        runID,
		Type:      "probe_run",
		TargetRef: fmt.Sprintf("%d nodes", len(targets)),
		IdempKey:  idempKey,
		Status:    domain.JobPending,
		Total:     len(targets),
		Summary:   fmt.Sprintf("准备探测 %d 条线路", len(targets)),
	}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return nil, err
	}

	go s.runProbeJob(runID, targets)
	return job, nil
}

// ProbeNodesBlocking executes probing synchronously (used in integration tests).
func (s *ProbeService) ProbeNodesBlocking(ctx context.Context, nodeIDs []string) (int, error) {
	allNodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return 0, err
	}
	filterSet := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		filterSet[id] = true
	}
	dnsBySource := s.loadSourceDNSPolicies(ctx)
	var targets []probe.NodeTarget
	for _, n := range allNodes {
		if !n.Enabled {
			continue
		}
		if len(filterSet) > 0 && !filterSet[n.ID] {
			continue
		}
		var params domain.NodeParams
		if err := s.box.DecryptJSON(n.ParamsEncrypted, &params); err != nil {
			continue
		}
		targets = append(targets, probe.NodeTarget{
			Node:      n,
			Params:    params,
			DNSPolicy: mergePoliciesForNode(n.SourceIDs, dnsBySource),
		})
	}
	runID := "run_" + uuid.NewString()[:12]
	results, err := s.executor.ProbeBatch(ctx, runID, targets, nil)
	for i := range results {
		_ = s.store.SaveProbeResult(ctx, &results[i])
	}
	if len(results) > 0 {
		_, _ = s.store.BumpSnapshotRev(ctx)
	}
	return len(results), err
}

func (s *ProbeService) runProbeJob(runID string, targets []probe.NodeTarget) {
	timeout := time.Duration(len(targets))*4*time.Second + 30*time.Second
	if timeout > 5*time.Minute {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	_ = s.store.UpdateJob(ctx, runID, domain.JobRunning, 0, len(targets), fmt.Sprintf("正在探测 %d 条线路", len(targets)), "")

	results, runErr := s.executor.ProbeBatch(ctx, runID, targets, func(done, total int, nodeID string) {
		_ = s.store.UpdateJob(ctx, runID, domain.JobRunning, done, total, fmt.Sprintf("已探测 %d / %d 条线路", done, total), "")
	})

	// Batch anomaly guard: if all nodes failed base probe simultaneously, verify runner baseline health
	// before persisting FAIL so a local outage doesn't poison all nodes!
	if len(targets) >= 3 && runErr == nil {
		baseFails := 0
		baseTotal := 0
		for _, r := range results {
			if r.Target == domain.TargetBase {
				baseTotal++
				if r.Status == domain.ProbeFail {
					baseFails++
				}
			}
		}
		if baseTotal >= 3 && baseFails == baseTotal && !s.executor.CheckBaselineHealth(ctx) {
			for i := range results {
				results[i].Status = domain.ProbeUnknown
				results[i].ReasonCode = "RUNNER_BASELINE_DOWN"
				results[i].ReasonDetail = "探测端基准网络异常，未将节点误判为失败"
			}
		}
	}

	passBase := 0
	for i := range results {
		if err := s.store.SaveProbeResult(ctx, &results[i]); err != nil {
			s.logger.Warn("save probe result failed", "node_id", results[i].NodeID, "err", err)
		}
		if results[i].Target == domain.TargetBase && results[i].Status == domain.ProbePass {
			passBase++
		}
	}

	_, _ = s.store.BumpSnapshotRev(ctx)
	if runErr != nil {
		_ = s.store.UpdateJob(ctx, runID, domain.JobFailed, len(targets), len(targets), "探测执行器异常", runErr.Error())
		_ = s.store.AddEvent(ctx, "probe_error", "探测任务异常", runErr.Error())
		return
	}

	summary := fmt.Sprintf("完成 %d 条线路探测（通用通过 %d）", len(targets), passBase)
	_ = s.store.UpdateJob(ctx, runID, domain.JobSuccess, len(targets), len(targets), summary, "")
	_ = s.store.AddEvent(ctx, "probe", "能力探测完成", summary)
	if s.onChange != nil {
		s.onChange()
	}
}

// TriggerSpeedTestRun schedules a manual, strictly serial download speed test ONLY for alive nodes
// belonging to sources that explicitly enabled `speed_test_enabled`.
func (s *ProbeService) TriggerSpeedTestRun(ctx context.Context, nodeIDs []string, idempKey string) (*domain.Job, error) {
	allNodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return nil, err
	}

	filterSet := make(map[string]bool, len(nodeIDs))
	for _, id := range nodeIDs {
		filterSet[strings.TrimSpace(id)] = true
	}

	dnsBySource := s.loadSourceDNSPolicies(ctx)
	var targets []probe.NodeTarget
	for _, n := range allNodes {
		if !n.Enabled || !n.SpeedTestEligible {
			continue
		}
		if n.BaseResult == nil || n.BaseResult.Status != domain.ProbePass {
			continue
		}
		if len(filterSet) > 0 && !filterSet[n.ID] {
			continue
		}
		var params domain.NodeParams
		if err := s.box.DecryptJSON(n.ParamsEncrypted, &params); err != nil {
			s.logger.Warn("failed to decrypt node params for speed test", "node_id", n.ID, "err", err)
			continue
		}
		targets = append(targets, probe.NodeTarget{
			Node:      n,
			Params:    params,
			DNSPolicy: mergePoliciesForNode(n.SourceIDs, dnsBySource),
		})
	}

	if len(targets) == 0 {
		return nil, fmt.Errorf("没有符合条件的可测速存活节点（请先在「订阅来源」为对应订阅开启下载测速，并确保节点已通过通用测活）")
	}

	if idempKey != "" {
		if existing, err := s.store.FindActiveJobByIdempKey(ctx, idempKey); err == nil && existing != nil {
			return existing, nil
		}
	}

	runID := "spd_" + uuid.NewString()[:12]
	job := &domain.Job{
		ID:        runID,
		Type:      "speed_test",
		TargetRef: fmt.Sprintf("%d nodes", len(targets)),
		IdempKey:  idempKey,
		Status:    domain.JobPending,
		Total:     len(targets),
		Summary:   fmt.Sprintf("准备串行测速 %d 条存活线路", len(targets)),
	}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return nil, err
	}

	go s.runSpeedJob(runID, targets)
	return job, nil
}

func (s *ProbeService) runSpeedJob(runID string, targets []probe.NodeTarget) {
	timeout := time.Duration(len(targets))*(s.cfg.SpeedTestDuration+10*time.Second) + 30*time.Second
	if timeout > 20*time.Minute {
		timeout = 20 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	_ = s.store.UpdateJob(ctx, runID, domain.JobRunning, 0, len(targets), fmt.Sprintf("正在串行测速 %d 条线路", len(targets)), "")

	passed := 0
	var topMBps float64
	results, runErr := s.executor.SpeedTestBatch(ctx, runID, targets, func(done, total int, res domain.SpeedResult) {
		// Persist each node's speed immediately so the UI shows live results as the serial run progresses!
		if err := s.store.SaveSpeedResult(ctx, &res); err != nil {
			s.logger.Warn("save speed result failed", "node_id", res.NodeID, "err", err)
		}
		note := fmt.Sprintf("已测速 %d / %d 条线路", done, total)
		if res.Status == "pass" {
			passed++
			if res.SpeedMBps > topMBps {
				topMBps = res.SpeedMBps
			}
			note = fmt.Sprintf("已测速 %d / %d · 最新 %.1f MB/s (%.0f Mbps)", done, total, res.SpeedMBps, res.SpeedMegabits)
		}
		_ = s.store.UpdateJob(ctx, runID, domain.JobRunning, done, total, note, "")
	})

	if runErr != nil {
		_ = s.store.UpdateJob(ctx, runID, domain.JobFailed, len(results), len(targets), "下载测速启动失败", runErr.Error())
		_ = s.store.AddEvent(ctx, "speed_error", "下载测速失败", runErr.Error())
		return
	}

	summary := fmt.Sprintf("完成 %d 条存活线路测速（成功 %d，峰值 %.1f MB/s）", len(targets), passed, topMBps)
	_ = s.store.UpdateJob(ctx, runID, domain.JobSuccess, len(targets), len(targets), summary, "")
	_ = s.store.AddEvent(ctx, "speed", "下载测速完成", summary)
}

// StartScheduler runs daily scheduled node probing at the configured HH:MM local time and prunes old history.
func (s *ProbeService) StartScheduler(ctx context.Context) {
	if s.cfg.DisableScheduler {
		return
	}
	checkTicker := time.NewTicker(30 * time.Second)
	pruneTicker := time.NewTicker(6 * time.Hour)
	defer checkTicker.Stop()
	defer pruneTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-checkTicker.C:
			enabled, hhmm, lastDate, _ := s.loadScheduleConfig(ctx)
			if !enabled {
				continue
			}
			h, m, ok := parseHHMM(hhmm)
			if !ok {
				continue
			}
			now := time.Now()
			todayStr := now.Format("2006-01-02")
			if lastDate == todayStr {
				continue
			}
			target := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
			// Catch up once today after downtime; only mark a successfully submitted job.
			if !now.Before(target) {
				if _, err := s.TriggerProbeRun(ctx, nil, "sched:daily:"+todayStr); err != nil {
					s.logger.Warn("daily scheduled probe trigger failed", "err", err)
				} else {
					if err := s.store.SetMeta(ctx, metaProbeSchedLastDate, todayStr); err != nil {
						s.logger.Error("save daily probe date failed", "err", err)
					}
					if err := s.store.SetMeta(ctx, metaProbeSchedLastAt, now.UTC().Format(time.RFC3339)); err != nil {
						s.logger.Error("save daily probe time failed", "err", err)
					}
					s.logger.Info("daily scheduled probe triggered", "time", hhmm, "date", todayStr)
				}
			}
		case <-pruneTicker.C:
			_ = s.store.PruneOldHistory(ctx, s.cfg.HistoryRetentionDay)
		}
	}
}

func (s *ProbeService) loadSourceDNSPolicies(ctx context.Context) map[int64]map[string][]string {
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

func mergePoliciesForNode(sourceIDs []int64, bySource map[int64]map[string][]string) map[string][]string {
	var merged map[string][]string
	for _, sid := range sourceIDs {
		pol := bySource[sid]
		if len(pol) == 0 {
			continue
		}
		if merged == nil {
			merged = make(map[string][]string, len(pol))
		}
		for k, v := range pol {
			merged[k] = v
		}
	}
	return merged
}
