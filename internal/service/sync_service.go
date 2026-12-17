package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/domain"
	"linkdeck/internal/parser"
	"linkdeck/internal/security"
	"linkdeck/internal/store"
)

// SyncService manages subscription sources and asynchronous snapshot syncing.
type SyncService struct {
	cfg      *config.Config
	store    *store.Store
	box      *crypto.Box
	fetcher  *security.SafeFetcher
	logger   *slog.Logger
	onChange func()
}

// SetOnChange registers a callback invoked after source snapshots mutate nodes (e.g. relay auto hot-reload).
func (s *SyncService) SetOnChange(fn func()) {
	s.onChange = fn
}

func NewSyncService(cfg *config.Config, st *store.Store, box *crypto.Box, logger *slog.Logger) *SyncService {
	return &SyncService{
		cfg:     cfg,
		store:   st,
		box:     box,
		fetcher: security.NewSafeFetcher(cfg.AllowedPrivateHosts),
		logger:  logger,
	}
}

// CreateSourceInput is the validated request payload for creating a new source.
type CreateSourceInput struct {
	Name             string            `json:"name"`
	Type             domain.SourceType `json:"type"`
	Parser           domain.ParserType `json:"parser"`
	NodePrefix       string            `json:"node_prefix"`
	SpeedTestEnabled bool              `json:"speed_test_enabled"`
	URL              string            `json:"url"`
	Payload          string            `json:"payload"`
	Tags             []string          `json:"tags"`
	IntervalMinutes  int               `json:"interval_minutes"`
	SyncNow          bool              `json:"sync_now"`
}

// CreateSource validates, encrypts credentials/URL, persists the source, and optionally triggers an immediate sync.
func (s *SyncService) CreateSource(ctx context.Context, in CreateSourceInput) (*domain.Source, *domain.Job, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		return nil, nil, fmt.Errorf("来源名称长度需在 1-80 字符之间")
	}
	if in.Type == "" {
		in.Type = domain.SourceTypeURL
	}
	if in.Parser == "" {
		in.Parser = domain.ParserAuto
	}

	src := &domain.Source{
		Name:             name,
		Type:             in.Type,
		Parser:           in.Parser,
		NodePrefix:       strings.TrimSpace(in.NodePrefix),
		SpeedTestEnabled: in.SpeedTestEnabled,
		Tags:             in.Tags,
		IntervalMinutes:  in.IntervalMinutes,
		Status:           domain.SourceStatusPending,
	}

	switch in.Type {
	case domain.SourceTypeURL:
		rawURL := strings.TrimSpace(in.URL)
		if err := s.fetcher.ValidateURL(rawURL); err != nil {
			return nil, nil, fmt.Errorf("订阅地址未通过安全校验: %w", err)
		}
		enc, err := s.box.EncryptString(rawURL)
		if err != nil {
			return nil, nil, err
		}
		src.URLEncrypted = enc
		src.MaskedHost = security.MaskURL(rawURL)
	case domain.SourceTypeText, domain.SourceTypeManual:
		payload := strings.TrimSpace(in.Payload)
		if payload == "" {
			return nil, nil, fmt.Errorf("请提供节点文本或配置内容")
		}
		enc, err := s.box.EncryptString(payload)
		if err != nil {
			return nil, nil, err
		}
		src.PayloadEncrypted = enc
		if in.Type == domain.SourceTypeManual {
			src.MaskedHost = "手动录入"
			src.IntervalMinutes = 0
		} else {
			src.MaskedHost = "本地导入文本"
			src.IntervalMinutes = 0
		}
	default:
		return nil, nil, fmt.Errorf("不支持的来源类型: %s", in.Type)
	}

	if err := s.store.CreateSource(ctx, src); err != nil {
		return nil, nil, err
	}
	_ = s.store.AddEvent(ctx, "source", "新增订阅来源", fmt.Sprintf("%s (%s)", src.Name, src.MaskedHost))

	var job *domain.Job
	if in.SyncNow || in.Type != domain.SourceTypeURL {
		var err error
		job, err = s.TriggerSync(ctx, src.ID, "", false)
		if err != nil {
			s.logger.Warn("auto sync after create failed", "source_id", src.ID, "err", err)
		}
	}
	return src, job, nil
}

// UpdateSourceInput updates mutable fields of a source.
type UpdateSourceInput struct {
	Name             *string            `json:"name"`
	Parser           *domain.ParserType `json:"parser"`
	NodePrefix       *string            `json:"node_prefix"`
	SpeedTestEnabled *bool              `json:"speed_test_enabled"`
	URL              *string            `json:"url"`
	Payload          *string            `json:"payload"`
	Tags             []string           `json:"tags"`
	IntervalMinutes  *int               `json:"interval_minutes"`
	Paused           *bool              `json:"paused"`
}

func (s *SyncService) UpdateSource(ctx context.Context, id int64, in UpdateSourceInput) (*domain.Source, error) {
	src, err := s.store.GetSource(ctx, id)
	if err != nil {
		return nil, err
	}
	prefixChanged := false
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		src.Name = strings.TrimSpace(*in.Name)
	}
	if in.Parser != nil && *in.Parser != "" {
		src.Parser = *in.Parser
	}
	if in.NodePrefix != nil {
		nextPrefix := strings.TrimSpace(*in.NodePrefix)
		if nextPrefix != src.NodePrefix {
			src.NodePrefix = nextPrefix
			prefixChanged = true
		}
	}
	if in.SpeedTestEnabled != nil {
		src.SpeedTestEnabled = *in.SpeedTestEnabled
	}
	if in.Tags != nil {
		src.Tags = in.Tags
	}
	if in.IntervalMinutes != nil {
		src.IntervalMinutes = *in.IntervalMinutes
	}
	if in.URL != nil && strings.TrimSpace(*in.URL) != "" && src.Type == domain.SourceTypeURL {
		rawURL := strings.TrimSpace(*in.URL)
		if err := s.fetcher.ValidateURL(rawURL); err != nil {
			return nil, fmt.Errorf("订阅地址未通过安全校验: %w", err)
		}
		enc, err := s.box.EncryptString(rawURL)
		if err != nil {
			return nil, err
		}
		src.URLEncrypted = enc
		src.MaskedHost = security.MaskURL(rawURL)
	}
	if in.Payload != nil && strings.TrimSpace(*in.Payload) != "" && src.Type != domain.SourceTypeURL {
		enc, err := s.box.EncryptString(strings.TrimSpace(*in.Payload))
		if err != nil {
			return nil, err
		}
		src.PayloadEncrypted = enc
	}
	if in.Paused != nil && *in.Paused != src.Paused {
		src.Paused = *in.Paused
		_, _ = s.store.BumpSnapshotRev(ctx)
	}
	if err := s.store.UpdateSource(ctx, src); err != nil {
		return nil, err
	}
	if prefixChanged {
		if err := s.reapplyRenameForSource(ctx, src); err != nil {
			s.logger.Warn("reapply node rename after prefix update failed", "source_id", src.ID, "err", err)
		}
	}
	_ = s.store.AddEvent(ctx, "source", "已更新订阅来源", src.Name)
	return src, nil
}

func (s *SyncService) reapplyRenameForSource(ctx context.Context, src *domain.Source) error {
	rows, err := s.store.ListActiveSourceNodeOriginals(ctx, src.ID)
	if err != nil || len(rows) == 0 {
		return err
	}
	origs := make([]string, len(rows))
	for i, r := range rows {
		origs[i] = r.OriginalName
	}
	renamed := parser.RenameBatch(origs, src.NodePrefix)
	updates := make([]struct {
		NodeID       string
		Name         string
		OriginalName string
		Region       string
	}, len(rows))
	for i, r := range rows {
		updates[i].NodeID = r.NodeID
		updates[i].Name = renamed[i].Renamed
		updates[i].OriginalName = r.OriginalName
		updates[i].Region = renamed[i].Region
	}
	return s.store.ApplyNodeRenames(ctx, updates)
}

// TriggerSync schedules an asynchronous source sync job (idempotent per source when already running).
func (s *SyncService) TriggerSync(ctx context.Context, sourceID int64, idempKey string, forceRemove bool) (*domain.Job, error) {
	src, err := s.store.GetSource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	if src.Paused {
		return nil, fmt.Errorf("来源 %s 已停用，请先启用后再同步", src.Name)
	}

	if idempKey == "" {
		idempKey = fmt.Sprintf("sync:source:%d", sourceID)
	}
	if existing, err := s.store.FindActiveJobByIdempKey(ctx, idempKey); err == nil && existing != nil {
		return existing, nil
	}

	job := &domain.Job{
		ID:        "job_" + uuid.NewString()[:12],
		Type:      "source_sync",
		TargetRef: fmt.Sprintf("source:%d", sourceID),
		IdempKey:  idempKey,
		Status:    domain.JobPending,
		Total:     1,
		Summary:   fmt.Sprintf("正在同步来源 %s", src.Name),
	}
	if err := s.store.CreateJob(ctx, job); err != nil {
		return nil, err
	}

	go s.runSyncJob(job.ID, sourceID, forceRemove)
	return job, nil
}

// SyncNowBlocking executes a synchronous source sync (used in tests and direct internal calls).
func (s *SyncService) SyncNowBlocking(ctx context.Context, sourceID int64, forceRemove bool) (*domain.SourceSnapshot, error) {
	src, err := s.store.GetSource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	return s.executeSync(ctx, src, forceRemove)
}

func (s *SyncService) runSyncJob(jobID string, sourceID int64, forceRemove bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_ = s.store.UpdateJob(ctx, jobID, domain.JobRunning, 0, 1, "正在抓取并解析订阅内容", "")
	src, err := s.store.GetSource(ctx, sourceID)
	if err != nil {
		_ = s.store.UpdateJob(ctx, jobID, domain.JobFailed, 1, 1, "来源不存在", err.Error())
		return
	}

	snap, err := s.executeSync(ctx, src, forceRemove)
	if err != nil {
		_ = s.store.UpdateJob(ctx, jobID, domain.JobFailed, 1, 1, fmt.Sprintf("%s 同步失败（已保留旧快照）", src.Name), err.Error())
		return
	}
	summary := fmt.Sprintf("%s 同步完成：%d 有效节点（+%d / -%d / ~%d）", src.Name, snap.ActiveCount, snap.AddedCount, snap.RemovedCount, snap.ChangedCount)
	_ = s.store.UpdateJob(ctx, jobID, domain.JobSuccess, 1, 1, summary, "")
}

func (s *SyncService) executeSync(ctx context.Context, src *domain.Source, forceRemove bool) (*domain.SourceSnapshot, error) {
	var (
		rawText     string
		rawUserinfo string
	)

	if src.Type == domain.SourceTypeURL {
		rawURL, err := s.box.DecryptString(src.URLEncrypted)
		if err != nil {
			return s.recordSyncFailure(ctx, src, "解密来源地址失败")
		}
		fetched, err := s.fetcher.Fetch(ctx, rawURL)
		if err != nil {
			return s.recordSyncFailure(ctx, src, err.Error())
		}
		rawText = string(fetched.Body)
		rawUserinfo = fetched.Userinfo
	} else {
		pt, err := s.box.DecryptString(src.PayloadEncrypted)
		if err != nil {
			return s.recordSyncFailure(ctx, src, "解密本地配置失败")
		}
		rawText = pt
	}

	sha := sha256.Sum256([]byte(rawText))
	contentSHA := hex.EncodeToString(sha[:16])

	parsed, err := parser.Parse(rawText, src.Parser)
	if err != nil || parsed == nil || parsed.ParsedCount == 0 {
		msg := "解析结果为空，已保留上一有效快照"
		if err != nil {
			msg = err.Error()
		}
		snap := &domain.SourceSnapshot{
			SourceID:     src.ID,
			ContentSHA:   contentSHA,
			Success:      false,
			ErrorMessage: msg,
			RawUserinfo:  rawUserinfo,
		}
		if parsed != nil {
			snap.RawCount = parsed.RawCount
			snap.SkippedCount = parsed.Skipped
			snap.SkipReasons = parsed.SkipReasons
		}
		_ = s.store.CreateSourceSnapshot(ctx, snap)
		_ = s.store.UpdateSourceSyncError(ctx, src.ID, msg)
		_ = s.store.AddEvent(ctx, "sync_error", src.Name+" 同步失败", "保留上一有效快照 · "+msg)
		return snap, fmt.Errorf("%s", msg)
	}

	// Deduplicate identical routes inside the same source payload BEFORE sequential renaming
	// so sequence numbers (01, 02, ...) have zero gaps.
	uniqueNodes := make([]parser.ParsedNode, 0, len(parsed.Nodes))
	uniqueFPs := make([]string, 0, len(parsed.Nodes))
	seenFP := make(map[string]bool, len(parsed.Nodes))
	for _, n := range parsed.Nodes {
		fp := s.box.NodeFingerprint(n.Params)
		if seenFP[fp] {
			continue
		}
		seenFP[fp] = true
		uniqueNodes = append(uniqueNodes, n)
		uniqueFPs = append(uniqueFPs, fp)
	}

	// Apply rename.js standardization (preserving OriginalName, setting renamed Name + prefix + Region)
	parser.ApplyRenameToParsedNodes(uniqueNodes, src.NodePrefix)

	inputs := make([]store.ParsedNodeInput, 0, len(uniqueNodes))
	for i, n := range uniqueNodes {
		paramsEnc, err := s.box.EncryptJSON(n.Params)
		if err != nil {
			return s.recordSyncFailure(ctx, src, "加密节点参数失败")
		}
		inputs = append(inputs, store.ParsedNodeInput{
			Fingerprint:     uniqueFPs[i],
			RouteKey:        s.box.RouteKey(n.Params),
			Name:            n.Name,
			OriginalName:    n.OriginalName,
			Region:          n.Region,
			Protocol:        n.Params.Protocol,
			ServerMasked:    security.MaskServer(n.Params.Server),
			Port:            n.Params.Port,
			ParamsEncrypted: paramsEnc,
		})
	}

	stats, err := s.store.ReconcileSourceNodes(ctx, src.ID, inputs, forceRemove)
	if err != nil {
		return s.recordSyncFailure(ctx, src, "写入节点快照失败: "+err.Error())
	}

	now := time.Now().UTC()
	src.LastSyncedAt = &now
	src.LastAttemptedAt = &now
	src.ActiveNodeCount = stats.Active
	src.Status = domain.SourceStatusSynced
	if policy := parser.ExtractProxyDNSPolicy(rawText); len(policy) > 0 {
		src.DNSPolicy = policy
	}

	// Parse Subscription-Userinfo (keep nil if upstream omitted it!)
	if ui := parser.ParseUserinfo(rawUserinfo); ui != nil {
		src.UploadBytes = ui.UploadBytes
		src.DownloadBytes = ui.DownloadBytes
		src.TotalBytes = ui.TotalBytes
		src.ExpireAt = ui.ExpireAt
		src.RawUserinfo = ui.Raw
		src.UserinfoSampledAt = &now

		// Evaluate low-quota / expiring status
		if ui.TotalBytes != nil && *ui.TotalBytes > 0 {
			var used int64
			if ui.UploadBytes != nil {
				used += *ui.UploadBytes
			}
			if ui.DownloadBytes != nil {
				used += *ui.DownloadBytes
			}
			if float64(used)/float64(*ui.TotalBytes) >= 0.85 {
				src.Status = domain.SourceStatusLow
			}
		}
		if ui.ExpireAt != nil && time.Until(*ui.ExpireAt) <= 7*24*time.Hour {
			src.Status = domain.SourceStatusLow
		}
	}

	if err := s.store.UpdateSourceSyncSuccess(ctx, src); err != nil {
		return nil, err
	}

	snap := &domain.SourceSnapshot{
		SourceID:     src.ID,
		ContentSHA:   contentSHA,
		Success:      true,
		RawCount:     parsed.RawCount,
		ParsedCount:  parsed.ParsedCount,
		SkippedCount: parsed.Skipped,
		ActiveCount:  stats.Active,
		AddedCount:   stats.Added,
		RemovedCount: stats.Removed,
		ChangedCount: stats.Changed,
		RawUserinfo:  rawUserinfo,
		SkipReasons:  parsed.SkipReasons,
	}
	_ = s.store.CreateSourceSnapshot(ctx, snap)
	_ = s.store.AddEvent(ctx, "sync", src.Name+" 同步完成", fmt.Sprintf("%d 个有效节点（新增 %d，移除 %d，变更 %d）", stats.Active, stats.Added, stats.Removed, stats.Changed))
	if s.onChange != nil {
		s.onChange()
	}
	return snap, nil
}

func (s *SyncService) recordSyncFailure(ctx context.Context, src *domain.Source, msg string) (*domain.SourceSnapshot, error) {
	snap := &domain.SourceSnapshot{
		SourceID:     src.ID,
		ContentSHA:   "",
		Success:      false,
		ErrorMessage: msg,
	}
	_ = s.store.CreateSourceSnapshot(ctx, snap)
	_ = s.store.UpdateSourceSyncError(ctx, src.ID, msg)
	_ = s.store.AddEvent(ctx, "sync_error", src.Name+" 同步失败", "保留上一有效快照 · "+msg)
	return snap, fmt.Errorf("%s", msg)
}

// StartScheduler periodically triggers auto-sync for enabled URL sources whose interval has elapsed.
func (s *SyncService) StartScheduler(ctx context.Context) {
	if s.cfg.DisableScheduler {
		return
	}
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sources, err := s.store.ListSources(ctx)
			if err != nil {
				continue
			}
			now := time.Now().UTC()
			for _, src := range sources {
				if src.Paused || src.Type != domain.SourceTypeURL || src.IntervalMinutes <= 0 {
					continue
				}
				interval := time.Duration(src.IntervalMinutes) * time.Minute
				if src.LastAttemptedAt == nil || now.Sub(*src.LastAttemptedAt) >= interval {
					_, _ = s.TriggerSync(ctx, src.ID, fmt.Sprintf("sched:sync:%d", src.ID), false)
				}
			}
		}
	}
}
