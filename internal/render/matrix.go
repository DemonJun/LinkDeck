package render

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"linkdeck/internal/domain"
	"linkdeck/internal/security"
)

// NodeCandidate represents a single node with its decrypted parameters and unique output name.
type NodeCandidate struct {
	Node       domain.Node
	Params     domain.NodeParams
	OutputName string
}

// NodeEligibility explains why a node is included or excluded for a specific (format, scope).
type NodeEligibility struct {
	NodeID       string          `json:"node_id"`
	Name         string          `json:"name"`
	OriginalName string          `json:"original_name"`
	Region       string          `json:"region"`
	Protocol     domain.Protocol `json:"protocol"`
	SourceNames  []string        `json:"source_names"`
	Included     bool            `json:"included"`
	ReasonCode   string          `json:"reason_code"`
	ReasonText   string          `json:"reason_text"`
}

// DiffSummary compares candidate member IDs against the previous active release by stable node_id.
type DiffSummary struct {
	HasBaseline bool     `json:"has_baseline"`
	AddedIDs    []string `json:"added_ids"`
	RemovedIDs  []string `json:"removed_ids"`
	AddedNames  []string `json:"added_names"`
	RemovedNames []string `json:"removed_names"`
	SummaryText string   `json:"summary_text"`
}

// Compatible checks whether a node's protocol is supported by the target client
// following Sub-Store's official producer support matrix.
func Compatible(proto domain.Protocol, format domain.ClientFormat) bool {
	switch format {
	case domain.FormatSurge, domain.FormatLoon, domain.FormatSingBox, domain.FormatMihomo:
		return proto == domain.ProtoSS ||
			proto == domain.ProtoTrojan ||
			proto == domain.ProtoVLESS ||
			proto == domain.ProtoVMess ||
			proto == domain.ProtoHysteria2 ||
			proto == domain.ProtoAnyTLS ||
			proto == domain.ProtoSOCKS5
	default:
		return false
	}
}

// EvaluateRationale determines whether node n qualifies for (format, scope) and returns (code, humanReason).
// Empty code means the node is ELIGIBLE.
func EvaluateRationale(n domain.Node, format domain.ClientFormat, scope domain.FeedScope) (code, text string) {
	if n.Revoked {
		return "REVOKED", "节点已显式撤销"
	}
	if !n.Enabled {
		return "SOURCE_PAUSED", "来源已停用"
	}
	if n.BaseResult == nil || n.BaseResult.Status != domain.ProbePass {
		st := domain.ProbeUnknown
		if n.BaseResult != nil {
			st = n.BaseResult.Status
		}
		return "BASE_" + string(st), "通用测活" + statusLabel(st)
	}
	if scope == domain.ScopeGPT || scope == domain.ScopeAI {
		st := domain.ProbeUnknown
		if n.ChatGPTResult != nil {
			st = n.ChatGPTResult.Status
		}
		if st != domain.ProbePass {
			return "GPT_" + string(st), "ChatGPT 能力" + statusLabel(st)
		}
	}
	if scope == domain.ScopeGem || scope == domain.ScopeAI {
		st := domain.ProbeUnknown
		if n.GeminiResult != nil {
			st = n.GeminiResult.Status
		}
		if st != domain.ProbePass {
			return "GEM_" + string(st), "Gemini 能力" + statusLabel(st)
		}
	}
	if !Compatible(n.Protocol, format) {
		return "PROTO_UNSUPPORTED", fmt.Sprintf("协议 %s 未通过 %s 模板验收", n.Protocol, format)
	}
	return "", ""
}

func statusLabel(s domain.ProbeStatus) string {
	switch s {
	case domain.ProbePass:
		return "通过"
	case domain.ProbeFail:
		return "失败"
	case domain.ProbeStale:
		return "过期"
	default:
		return "未知"
	}
}

// BuildMatrix computes the 4×3 member ID matrix, per-cell eligibility details, and a deterministic candidate hash.
func BuildMatrix(nodes []domain.Node) (
	matrix map[domain.ClientFormat]map[domain.FeedScope][]string,
	candidateHash string,
) {
	matrix = make(map[domain.ClientFormat]map[domain.FeedScope][]string, len(domain.AllFormats))
	for _, f := range domain.AllFormats {
		matrix[f] = make(map[domain.FeedScope][]string, len(domain.AllScopes))
		for _, sc := range domain.AllScopes {
			ids := make([]string, 0)
			for _, n := range nodes {
				if code, _ := EvaluateRationale(n, f, sc); code == "" {
					ids = append(ids, n.ID)
				}
			}
			matrix[f][sc] = ids
		}
	}

	// Deterministic candidate hash binds preview to exact node IDs + revisions
	revMap := make(map[string]int, len(nodes))
	for _, n := range nodes {
		revMap[n.ID] = n.Revision
	}
	payload := struct {
		Matrix map[domain.ClientFormat]map[domain.FeedScope][]string `json:"matrix"`
		Revs   map[string]int                                        `json:"revs"`
	}{Matrix: matrix, Revs: revMap}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return matrix, hex.EncodeToString(sum[:16])
}

// EligibilityList returns every node's inclusion/exclusion detail for a specific (format, scope).
func EligibilityList(nodes []domain.Node, format domain.ClientFormat, scope domain.FeedScope) []NodeEligibility {
	out := make([]NodeEligibility, 0, len(nodes))
	for _, n := range nodes {
		code, text := EvaluateRationale(n, format, scope)
		out = append(out, NodeEligibility{
			NodeID:       n.ID,
			Name:         n.Name,
			OriginalName: n.OriginalName,
			Region:       n.Region,
			Protocol:     n.Protocol,
			SourceNames:  n.SourceNames,
			Included:     code == "",
			ReasonCode:   code,
			ReasonText:   text,
		})
	}
	return out
}

// ComputeDiff compares current member IDs with previous release member IDs by stable node_id.
func ComputeDiff(currentIDs, prevIDs []string, nameByID map[string]string, hasBaseline bool) DiffSummary {
	if !hasBaseline {
		addedNames := make([]string, 0, len(currentIDs))
		for _, id := range currentIDs {
			addedNames = append(addedNames, lookupName(nameByID, id))
		}
		return DiffSummary{
			HasBaseline:  false,
			AddedIDs:     currentIDs,
			RemovedIDs:   []string{},
			AddedNames:   addedNames,
			RemovedNames: []string{},
			SummaryText:  "首次候选 · 尚无发布基线",
		}
	}

	prevSet := make(map[string]bool, len(prevIDs))
	for _, id := range prevIDs {
		prevSet[id] = true
	}
	curSet := make(map[string]bool, len(currentIDs))
	for _, id := range currentIDs {
		curSet[id] = true
	}

	var added, removed []string
	for _, id := range currentIDs {
		if !prevSet[id] {
			added = append(added, id)
		}
	}
	for _, id := range prevIDs {
		if !curSet[id] {
			removed = append(removed, id)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)

	addedNames := make([]string, 0, len(added))
	for _, id := range added {
		addedNames = append(addedNames, lookupName(nameByID, id))
	}
	removedNames := make([]string, 0, len(removed))
	for _, id := range removed {
		removedNames = append(removedNames, lookupName(nameByID, id))
	}

	summary := "与上次发布的成员一致"
	if len(added) > 0 || len(removed) > 0 {
		summary = fmt.Sprintf("新增 %d · 移除 %d", len(added), len(removed))
	}
	return DiffSummary{
		HasBaseline:  true,
		AddedIDs:     nonNilStr(added),
		RemovedIDs:   nonNilStr(removed),
		AddedNames:   nonNilStr(addedNames),
		RemovedNames: nonNilStr(removedNames),
		SummaryText:  summary,
	}
}

// AssignUniqueNames guarantees stable, sanitized, collision-free display names in rendered output.
func AssignUniqueNames(candidates []NodeCandidate) []NodeCandidate {
	used := make(map[string]int, len(candidates))
	out := make([]NodeCandidate, len(candidates))
	for i, c := range candidates {
		base := security.SanitizeNodeName(c.Node.Name)
		count := used[base]
		used[base] = count + 1
		if count > 0 {
			suffix := c.Node.ID
			if len(suffix) > 6 {
				suffix = suffix[len(suffix)-4:]
			}
			c.OutputName = fmt.Sprintf("%s #%s", base, suffix)
		} else {
			c.OutputName = base
		}
		out[i] = c
	}
	return out
}

// RenderResult holds both the real production artifact and the masked preview artifact.
type RenderResult struct {
	ContentType string
	ProdBody    string
	MaskedBody  string
	ETag        string
}

// Render dispatches rendering to the requested client renderer.
func Render(format domain.ClientFormat, scope domain.FeedScope, candidates []NodeCandidate) (*RenderResult, error) {
	named := AssignUniqueNames(candidates)
	var (
		prod, masked, ct string
		err              error
	)
	switch format {
	case domain.FormatSurge:
		ct = "text/plain; charset=utf-8"
		prod, err = renderSurge(scope, named, false)
		if err == nil {
			masked, err = renderSurge(scope, named, true)
		}
	case domain.FormatLoon:
		ct = "text/plain; charset=utf-8"
		prod, err = renderLoon(scope, named, false)
		if err == nil {
			masked, err = renderLoon(scope, named, true)
		}
	case domain.FormatSingBox:
		ct = "application/json; charset=utf-8"
		prod, err = renderSingBox(scope, named, false)
		if err == nil {
			masked, err = renderSingBox(scope, named, true)
		}
	case domain.FormatMihomo:
		ct = "text/yaml; charset=utf-8"
		prod, err = renderMihomo(scope, named, false)
		if err == nil {
			masked, err = renderMihomo(scope, named, true)
		}
	default:
		return nil, fmt.Errorf("unsupported client format %q", format)
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(prod))
	return &RenderResult{
		ContentType: ct,
		ProdBody:    prod,
		MaskedBody:  masked,
		ETag:        `"` + hex.EncodeToString(sum[:16]) + `"`,
	}, nil
}

// RenderRelayURIList renders relay candidates as plain socks5://[user:pass@]host:port#name lines.
func RenderRelayURIList(candidates []NodeCandidate) *RenderResult {
	return renderRelaySchemeList("socks5", candidates)
}

// RenderRelayHTTPList renders relay candidates as plain http://[user:pass@]host:port#name lines.
func RenderRelayHTTPList(candidates []NodeCandidate) *RenderResult {
	return renderRelaySchemeList("http", candidates)
}

func renderRelaySchemeList(scheme string, candidates []NodeCandidate) *RenderResult {
	named := AssignUniqueNames(candidates)
	var b strings.Builder
	for _, c := range named {
		p := c.Params
		var auth string
		if p.Username != "" || p.Password != "" {
			auth = url.UserPassword(p.Username, p.Password).String() + "@"
		}
		fmt.Fprintf(&b, "%s://%s%s:%d#%s\n", scheme, auth, p.Server, p.Port, url.QueryEscape(c.OutputName))
	}
	prod := b.String()
	sum := sha256.Sum256([]byte(prod))
	return &RenderResult{
		ContentType: "text/plain; charset=utf-8",
		ProdBody:    prod,
		MaskedBody:  prod,
		ETag:        `"` + hex.EncodeToString(sum[:16]) + `"`,
	}
}

func lookupName(m map[string]string, id string) string {
	if n, ok := m[id]; ok && n != "" {
		return n
	}
	return id
}

func nonNilStr(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func maskedServerOrReal(c NodeCandidate, masked bool) string {
	if masked {
		if c.Node.ServerMasked != "" {
			return c.Node.ServerMasked
		}
		return "<masked-host>"
	}
	return c.Params.Server
}

func maskedSecretOrReal(real string, masked bool) string {
	if masked {
		return "<已遮掩>"
	}
	return real
}
