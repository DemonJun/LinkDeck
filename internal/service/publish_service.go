package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/domain"
	"linkdeck/internal/render"
	"linkdeck/internal/store"
)

var (
	ErrCandidateChanged  = errors.New("候选集合已变化，请重新预览核对后再发布")
	ErrJobsRunning       = errors.New("有同步或探测任务正在运行，请等待结果稳定后再发布")
	ErrPublishBlocked    = errors.New("存在空集合，已按保守策略阻断发布")
	ErrTokenInvalid      = errors.New("无效、已过期或已撤销的订阅令牌")
	ErrTokenForbidden    = errors.New("当前令牌无权访问请求的客户端格式或集合")
	ErrArtifactRevoked   = errors.New("该发布产物包含已停用来源或已撤销节点，已停止分发，请重新发布安全版本")
	ErrNoActiveRelease   = errors.New("尚未发布任何订阅版本")
	ErrNoLiveNodes       = errors.New("当前暂无通过测活的可用节点")
)

// PublishService manages previewing, atomic multi-client release, rollback, and tokenized pull delivery.
type PublishService struct {
	cfg   *config.Config
	store *store.Store
	box   *crypto.Box
}

func NewPublishService(cfg *config.Config, st *store.Store, box *crypto.Box) *PublishService {
	return &PublishService{cfg: cfg, store: st, box: box}
}

// PreviewResponse is returned by POST /api/feeds/preview and binds candidate_hash for safe publishing.
type PreviewResponse struct {
	SnapshotRev    int64                                               `json:"snapshot_rev"`
	CandidateHash  string                                              `json:"candidate_hash"`
	RunnerID       string                                              `json:"runner_id"`
	AddressFamily  string                                              `json:"address_family"`
	RuleVersion    string                                              `json:"rule_version"`
	RunningJobs    int                                                 `json:"running_jobs"`
	Deliverable    bool                                                `json:"deliverable"`
	BlockReason    string                                              `json:"block_reason,omitempty"`
	ActiveRelease  *domain.Release                                     `json:"active_release"`
	HasChanges     bool                                                `json:"has_changes"`
	Matrix         map[domain.ClientFormat]map[domain.FeedScope][]string `json:"matrix"`
	Counts         map[domain.ClientFormat]map[domain.FeedScope]int    `json:"counts"`
	SelectedFormat domain.ClientFormat                                 `json:"selected_format"`
	SelectedScope  domain.FeedScope                                    `json:"selected_scope"`
	Diff           render.DiffSummary                                  `json:"diff"`
	Eligibility    []render.NodeEligibility                            `json:"eligibility"`
	MaskedPreview  string                                              `json:"masked_preview"`
	PullPathHint   string                                              `json:"pull_path_hint"`
}

// Preview computes the live 4×3 candidate matrix, diff vs active release, eligibility details, and masked preview.
func (s *PublishService) Preview(ctx context.Context, format domain.ClientFormat, scope domain.FeedScope, allowEmptyCapability bool) (*PreviewResponse, error) {
	if format == "" {
		format = domain.FormatSurge
	}
	if scope == "" {
		scope = domain.ScopeGPT
	}

	nodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return nil, err
	}
	rev, err := s.store.GetSnapshotRev(ctx)
	if err != nil {
		return nil, err
	}
	runningJobs, _ := s.store.CountRunningJobs(ctx)
	activeRel, err := s.store.GetActiveRelease(ctx)
	if err != nil {
		return nil, err
	}

	matrix, candHash := render.BuildMatrix(nodes)
	counts := make(map[domain.ClientFormat]map[domain.FeedScope]int, len(domain.AllFormats))
	deliverable := true
	blockReason := ""

	for _, f := range domain.AllFormats {
		counts[f] = make(map[domain.FeedScope]int, len(domain.AllScopes))
		for _, sc := range domain.AllScopes {
			n := len(matrix[f][sc])
			counts[f][sc] = n
			if n == 0 {
				if sc == domain.ScopeBase {
					deliverable = false
					blockReason = fmt.Sprintf("%s 普通测活集合为空，已阻断发布（不会用空订阅覆盖旧版）", f)
				} else if !allowEmptyCapability {
					deliverable = false
					if blockReason == "" {
						blockReason = fmt.Sprintf("%s · %s 能力集合为空：禁止自动回落到普通组，请补测节点或勾选显式空组拒绝模式", f, sc)
					}
				}
			}
		}
	}
	if runningJobs > 0 {
		deliverable = false
		blockReason = "有同步或探测任务进行中，请等待结果稳定后再发布"
	}

	nodeMap := make(map[string]domain.Node, len(nodes))
	nameByID := make(map[string]string, len(nodes))
	for _, n := range nodes {
		nodeMap[n.ID] = n
		nameByID[n.ID] = n.Name
	}

	var prevIDs []string
	hasBaseline := activeRel != nil
	if activeRel != nil && activeRel.Members != nil && activeRel.Members[format] != nil {
		prevIDs = activeRel.Members[format][scope]
	}
	diff := render.ComputeDiff(matrix[format][scope], prevIDs, nameByID, hasBaseline)

	// Build masked preview for selected (format, scope)
	cands, err := s.buildCandidates(matrix[format][scope], nodeMap)
	if err != nil {
		return nil, err
	}
	maskedPreview := "无可用成员：禁止自动回落到普通组。请处理失效节点后再发布。"
	if len(cands) > 0 || scope != domain.ScopeBase {
		if rendered, err := render.Render(format, scope, cands); err == nil {
			maskedPreview = rendered.MaskedBody
		}
	}

	hasChanges := activeRel == nil || activeRel.CandidateHash != candHash

	return &PreviewResponse{
		SnapshotRev:    rev,
		CandidateHash:  candHash,
		RunnerID:       s.cfg.RunnerID,
		AddressFamily:  s.cfg.AddressFamily,
		RuleVersion:    s.cfg.RuleVersion,
		RunningJobs:    runningJobs,
		Deliverable:    deliverable,
		BlockReason:    blockReason,
		ActiveRelease:  activeRel,
		HasChanges:     hasChanges,
		Matrix:         matrix,
		Counts:         counts,
		SelectedFormat: format,
		SelectedScope:  scope,
		Diff:           diff,
		Eligibility:    render.EligibilityList(nodes, format, scope),
		MaskedPreview:  maskedPreview,
		PullPathHint:   fmt.Sprintf("/s/<设备令牌>/%s/%s", format, scope),
	}, nil
}

// PublishInput binds publication to the reviewed candidate_hash.
type PublishInput struct {
	CandidateHash        string `json:"candidate_hash"`
	Note                 string `json:"note"`
	AllowEmptyCapability bool   `json:"allow_empty_capability"`
}

// Publish validates the preview binding, renders & verifies all 4×3 client artifacts, and atomically publishes.
func (s *PublishService) Publish(ctx context.Context, in PublishInput) (*domain.Release, error) {
	if running, _ := s.store.CountRunningJobs(ctx); running > 0 {
		return nil, ErrJobsRunning
	}

	nodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return nil, err
	}
	rev, err := s.store.GetSnapshotRev(ctx)
	if err != nil {
		return nil, err
	}

	matrix, candHash := render.BuildMatrix(nodes)
	if in.CandidateHash != "" && in.CandidateHash != candHash {
		return nil, ErrCandidateChanged
	}

	nodeMap := make(map[string]domain.Node, len(nodes))
	for _, n := range nodes {
		nodeMap[n.ID] = n
	}

	artifacts := make([]domain.ReleaseArtifact, 0, len(domain.AllFormats)*len(domain.AllScopes))
	for _, f := range domain.AllFormats {
		for _, sc := range domain.AllScopes {
			ids := matrix[f][sc]
			if len(ids) == 0 {
				if sc == domain.ScopeBase || !in.AllowEmptyCapability {
					return nil, fmt.Errorf("%w (%s/%s)", ErrPublishBlocked, f, sc)
				}
			}
			cands, err := s.buildCandidates(ids, nodeMap)
			if err != nil {
				return nil, fmt.Errorf("prepare candidates %s/%s: %w", f, sc, err)
			}
			rendered, err := render.Render(f, sc, cands)
			if err != nil {
				return nil, fmt.Errorf("render %s/%s: %w", f, sc, err)
			}
			if f == domain.FormatSingBox {
				if err := render.ValidateSingBoxJSON(ctx, s.cfg.SingBoxBin, rendered.ProdBody); err != nil {
					return nil, fmt.Errorf("sing-box 校验失败 (%s): %w", sc, err)
				}
			}
			encProd, err := s.box.EncryptString(rendered.ProdBody)
			if err != nil {
				return nil, err
			}
			artifacts = append(artifacts, domain.ReleaseArtifact{
				Format:      f,
				Scope:       sc,
				ContentType: rendered.ContentType,
				PayloadEnc:  encProd,
				MaskedBody:  rendered.MaskedBody,
				ETag:        rendered.ETag,
				NodeCount:   len(ids),
				NodeIDs:     ids,
			})
		}
	}

	rel := &domain.Release{
		SnapshotRev:   rev,
		CandidateHash: candHash,
		RunnerID:      s.cfg.RunnerID,
		AddressFamily: s.cfg.AddressFamily,
		RuleVersion:   s.cfg.RuleVersion,
		Note:          in.Note,
		Members:       matrix,
	}
	if err := s.store.CreateReleaseAtomically(ctx, rel, artifacts); err != nil {
		return nil, err
	}
	_ = s.store.AddEvent(ctx, "release", "已发布版本 "+rel.Version, fmt.Sprintf("固定候选快照 v%d · 四端产物已原子更新", rev))
	return rel, nil
}

// Rollback activates an earlier release ONLY after verifying it contains no currently paused-source or revoked nodes.
func (s *PublishService) Rollback(ctx context.Context, version string) (*domain.Release, error) {
	rel, err := s.store.GetReleaseByVersion(ctx, version)
	if err != nil {
		return nil, fmt.Errorf("未找到版本 %s", version)
	}
	if err := s.verifyReleaseSafety(ctx, rel); err != nil {
		return nil, err
	}
	if err := s.store.ActivateRelease(ctx, rel.ID); err != nil {
		return nil, err
	}
	rel.IsActive = true
	_ = s.store.AddEvent(ctx, "rollback", "已回退到版本 "+rel.Version, "已核验无停用来源及已撤销节点")
	return rel, nil
}

// CreateTokenInput configures a new per-device pull token.
type CreateTokenInput struct {
	Name           string                `json:"name"`
	AllowedFormats []domain.ClientFormat `json:"allowed_formats"`
	AllowedScopes  []domain.FeedScope    `json:"allowed_scopes"`
	ExpiresDays    int                   `json:"expires_days"` // 0 = no expiry
}

// CreateToken generates a high-entropy token, saves only its SHA-256 hash, and returns the plaintext ONCE.
func (s *PublishService) CreateToken(ctx context.Context, in CreateTokenInput) (*domain.FeedToken, string, error) {
	if in.Name == "" {
		return nil, "", fmt.Errorf("请填写设备或客户端令牌名称")
	}
	if len(in.AllowedFormats) == 0 {
		in.AllowedFormats = domain.AllFormats
	}
	if len(in.AllowedScopes) == 0 {
		in.AllowedScopes = domain.AllScopes
	}
	plain, prefix, hash, err := crypto.GenerateToken()
	if err != nil {
		return nil, "", err
	}
	tok := &domain.FeedToken{
		Name:           in.Name,
		Prefix:         prefix,
		TokenHash:      hash,
		AllowedFormats: in.AllowedFormats,
		AllowedScopes:  in.AllowedScopes,
	}
	if in.ExpiresDays > 0 {
		exp := time.Now().UTC().AddDate(0, 0, in.ExpiresDays)
		tok.ExpiresAt = &exp
	}
	if err := s.store.CreateFeedToken(ctx, tok); err != nil {
		return nil, "", err
	}
	_ = s.store.AddEvent(ctx, "token", "签发设备令牌", fmt.Sprintf("%s (%s)", tok.Name, tok.Prefix))
	return tok, plain, nil
}

const (
	metaGlobalTokenEnc = "global_pull_token_enc"
	metaGlobalTokenID  = "global_pull_token_id"
)

// GetOrCreateGlobalToken returns the single persistent global subscription token, creating one automatically if absent.
func (s *PublishService) GetOrCreateGlobalToken(ctx context.Context) (string, error) {
	enc, err := s.store.GetMeta(ctx, metaGlobalTokenEnc)
	if err != nil {
		return "", err
	}
	if enc != "" {
		if plain, decErr := s.box.DecryptString(enc); decErr == nil && plain != "" {
			if tok, fErr := s.store.FindFeedTokenByHash(ctx, crypto.SHA256Hex(plain)); fErr == nil && tok != nil && !tok.Revoked {
				return plain, nil
			}
		}
	}
	return s.RotateGlobalToken(ctx)
}

// RotateGlobalToken revokes any previous global subscription token and mints a fresh one.
func (s *PublishService) RotateGlobalToken(ctx context.Context) (string, error) {
	if oldIDStr, err := s.store.GetMeta(ctx, metaGlobalTokenID); err == nil && oldIDStr != "" {
		if oldID, parseErr := strconv.ParseInt(oldIDStr, 10, 64); parseErr == nil && oldID > 0 {
			_ = s.store.RevokeFeedToken(ctx, oldID)
		}
	}

	plain, prefix, hash, err := crypto.GenerateToken()
	if err != nil {
		return "", err
	}
	tok := &domain.FeedToken{
		Name:           "全局订阅令牌",
		Prefix:         prefix,
		TokenHash:      hash,
		AllowedFormats: domain.AllFormats,
		AllowedScopes:  domain.AllScopes,
	}
	if err := s.store.CreateFeedToken(ctx, tok); err != nil {
		return "", err
	}
	enc, err := s.box.EncryptString(plain)
	if err != nil {
		return "", err
	}
	if err := s.store.SetMeta(ctx, metaGlobalTokenEnc, enc); err != nil {
		return "", err
	}
	if err := s.store.SetMeta(ctx, metaGlobalTokenID, strconv.FormatInt(tok.ID, 10)); err != nil {
		return "", err
	}
	_ = s.store.AddEvent(ctx, "token", "更新全局订阅令牌", prefix)
	return plain, nil
}

// PullResult is returned to the HTTP pull handler for /s/{token}/{format}/{scope}.
type PullResult struct {
	ContentType string
	Body        string
	ETag        string
	Version     string
}

// PullArtifact authenticates the device token and dynamically renders the latest live passing nodes
// directly from the most recent probe results (no manual publish step required).
func (s *PublishService) PullArtifact(
	ctx context.Context,
	rawToken string,
	format domain.ClientFormat,
	scope domain.FeedScope,
	opts RelayQueryOptions,
) (*PullResult, error) {
	hash := crypto.SHA256Hex(rawToken)
	tok, err := s.store.FindFeedTokenByHash(ctx, hash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTokenInvalid
		}
		return nil, err
	}
	if tok.Revoked {
		return nil, ErrTokenInvalid
	}
	if tok.ExpiresAt != nil && time.Now().UTC().After(*tok.ExpiresAt) {
		return nil, ErrTokenInvalid
	}

	if format != domain.FormatSurge && format != domain.FormatLoon &&
		format != domain.FormatSingBox && format != domain.FormatMihomo {
		return nil, ErrTokenForbidden
	}
	if scope != domain.ScopeBase && scope != domain.ScopeGPT && scope != domain.ScopeGem && scope != domain.ScopeAI {
		return nil, ErrTokenForbidden
	}
	if len(tok.AllowedFormats) > 0 && !containsFormat(tok.AllowedFormats, format) {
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

	nodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return nil, err
	}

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

	matched := make([]domain.Node, 0, len(nodes))
	for _, n := range nodes {
		if code, _ := render.EvaluateRationale(n, format, scope); code != "" {
			continue
		}
		if len(regionSet) > 0 && !regionSet[strings.ToUpper(strings.TrimSpace(n.Region))] {
			continue
		}
		if len(sourceSet) > 0 {
			okSrc := false
			for _, sn := range n.SourceNames {
				if sourceSet[strings.ToLower(strings.TrimSpace(sn))] {
					okSrc = true
					break
				}
			}
			if !okSrc {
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
		matched = append(matched, n)
	}

	if scope == domain.ScopeBase && len(matched) == 0 {
		return nil, ErrNoLiveNodes
	}

	sortMode := strings.ToLower(strings.TrimSpace(opts.Sort))
	sort.Slice(matched, func(i, j int) bool {
		switch sortMode {
		case "latency":
			li, lj := 1<<30, 1<<30
			if matched[i].LatencyMS != nil {
				li = *matched[i].LatencyMS
			}
			if matched[j].LatencyMS != nil {
				lj = *matched[j].LatencyMS
			}
			if li != lj {
				return li < lj
			}
		case "speed":
			si, sj := -1.0, -1.0
			if matched[i].SpeedResult != nil && matched[i].SpeedResult.Status == "pass" {
				si = matched[i].SpeedResult.SpeedMBps
			}
			if matched[j].SpeedResult != nil && matched[j].SpeedResult.Status == "pass" {
				sj = matched[j].SpeedResult.SpeedMBps
			}
			if si != sj {
				return si > sj
			}
		}
		if matched[i].Name != matched[j].Name {
			return matched[i].Name < matched[j].Name
		}
		return matched[i].ID < matched[j].ID
	})

	cands := make([]render.NodeCandidate, 0, len(matched))
	for _, n := range matched {
		var params domain.NodeParams
		if err := s.box.DecryptJSON(n.ParamsEncrypted, &params); err != nil {
			return nil, fmt.Errorf("decrypt node %s: %w", n.ID, err)
		}
		cands = append(cands, render.NodeCandidate{Node: n, Params: params})
	}

	rendered, err := render.Render(format, scope, cands)
	if err != nil {
		return nil, err
	}

	_ = s.store.TouchFeedToken(ctx, tok.ID)
	return &PullResult{
		ContentType: rendered.ContentType,
		Body:        rendered.ProdBody,
		ETag:        rendered.ETag,
		Version:     "live",
	}, nil
}

func (s *PublishService) verifyReleaseSafety(ctx context.Context, rel *domain.Release) error {
	seen := make(map[string]bool)
	var allIDs []string
	for _, scopes := range rel.Members {
		for _, ids := range scopes {
			for _, id := range ids {
				if !seen[id] {
					seen[id] = true
					allIDs = append(allIDs, id)
				}
			}
		}
	}
	return s.verifyNodeIDsSafe(ctx, allIDs)
}

func (s *PublishService) verifyNodeIDsSafe(ctx context.Context, nodeIDs []string) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	nodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		return err
	}
	enabledSet := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.Enabled && !n.Revoked {
			enabledSet[n.ID] = true
		}
	}
	for _, id := range nodeIDs {
		if !enabledSet[id] {
			return fmt.Errorf("节点 %s 已被撤销或所属来源已停用，禁止继续分发或回退", id)
		}
	}
	return nil
}

func (s *PublishService) buildCandidates(ids []string, nodeMap map[string]domain.Node) ([]render.NodeCandidate, error) {
	out := make([]render.NodeCandidate, 0, len(ids))
	for _, id := range ids {
		n, ok := nodeMap[id]
		if !ok {
			continue
		}
		var params domain.NodeParams
		if err := s.box.DecryptJSON(n.ParamsEncrypted, &params); err != nil {
			return nil, fmt.Errorf("decrypt node %s: %w", id, err)
		}
		out = append(out, render.NodeCandidate{Node: n, Params: params})
	}
	return out, nil
}

func containsFormat(list []domain.ClientFormat, target domain.ClientFormat) bool {
	for _, x := range list {
		if x == target {
			return true
		}
	}
	return false
}

func containsScope(list []domain.FeedScope, target domain.FeedScope) bool {
	for _, x := range list {
		if x == target {
			return true
		}
	}
	return false
}
