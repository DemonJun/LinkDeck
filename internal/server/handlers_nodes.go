package server

import (
	"database/sql"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"linkdeck/internal/domain"
	"linkdeck/internal/service"
)

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.store.ListNodes(r.Context(), s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}

	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	sourceIDStr := strings.TrimSpace(r.URL.Query().Get("source_id"))
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	if target == "" {
		target = "base"
	}
	work := strings.TrimSpace(r.URL.Query().Get("work"))
	if work == "" {
		work = "all"
	}
	order := strings.TrimSpace(r.URL.Query().Get("order"))

	var filterSourceID int64
	if sourceIDStr != "" && sourceIDStr != "all" {
		filterSourceID, _ = strconv.ParseInt(sourceIDStr, 10, 64)
	}

	filtered := make([]domain.Node, 0, len(nodes))
	for _, n := range nodes {
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{
				n.ID, n.Name, n.OriginalName, n.Region, string(n.Protocol), strings.Join(n.SourceNames, " "),
			}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		if filterSourceID > 0 {
			found := false
			for _, sid := range n.SourceIDs {
				if sid == filterSourceID {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		if !matchWorkFilter(n, target, work) {
			continue
		}
		filtered = append(filtered, n)
	}

	if order == "speed" {
		sort.SliceStable(filtered, func(i, j int) bool {
			li, lj := 1<<30, 1<<30
			if filtered[i].LatencyMS != nil {
				li = *filtered[i].LatencyMS
			}
			if filtered[j].LatencyMS != nil {
				lj = *filtered[j].LatencyMS
			}
			if li != lj {
				return li < lj
			}
			return filtered[i].Name < filtered[j].Name
		})
	} else if order == "download" {
		sort.SliceStable(filtered, func(i, j int) bool {
			si, sj := -1.0, -1.0
			if filtered[i].SpeedResult != nil && filtered[i].SpeedResult.Status == "pass" {
				si = filtered[i].SpeedResult.SpeedMBps
			}
			if filtered[j].SpeedResult != nil && filtered[j].SpeedResult.Status == "pass" {
				sj = filtered[j].SpeedResult.SpeedMBps
			}
			if si != sj {
				return si > sj
			}
			return filtered[i].Name < filtered[j].Name
		})
	}

	mode, _ := s.probeSvc.RunnerInfo()
	writeJSON(w, http.StatusOK, map[string]any{
		"items":          filtered,
		"total":          len(filtered),
		"runner_id":      s.cfg.RunnerID,
		"address_family": s.cfg.AddressFamily,
		"rule_version":   s.cfg.RuleVersion,
		"runner_mode":    mode,
	})
}

func matchWorkFilter(n domain.Node, target, work string) bool {
	res := resultForDim(n, target)
	basePass := n.Enabled && n.BaseResult != nil && n.BaseResult.Status == domain.ProbePass
	switch work {
	case "all":
		return n.Enabled
	case "paused":
		return !n.Enabled
	case "todo":
		if !n.Enabled {
			return false
		}
		return n.BaseResult.Status != domain.ProbePass ||
			n.ChatGPTResult.Status != domain.ProbePass ||
			n.GeminiResult.Status != domain.ProbePass
	case "eligible":
		if !basePass {
			return false
		}
		if target == "base" {
			return true
		}
		return res != nil && res.Status == domain.ProbePass
	case "pass", "fail", "stale", "unknown":
		return n.Enabled && res != nil && string(res.Status) == work
	default:
		return true
	}
}

func resultForDim(n domain.Node, dim string) *domain.ProbeResultView {
	switch dim {
	case "gpt", "chatgpt_web":
		return n.ChatGPTResult
	case "gem", "gemini_web":
		return n.GeminiResult
	default:
		return n.BaseResult
	}
}

func (s *Server) handleGetNode(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	node, err := s.store.GetNode(r.Context(), id, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "节点不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	history, _ := s.store.ListNodeProbeHistory(r.Context(), id, 25)
	writeJSON(w, http.StatusOK, map[string]any{
		"node":    node,
		"history": history,
	})
}

func (s *Server) handleNodeHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	history, err := s.store.ListNodeProbeHistory(r.Context(), id, 40)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": history})
}

func (s *Server) handleNodeRevoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Revoked bool   `json:"revoked"`
		Reason  string `json:"reason"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体无效")
		return
	}
	if err := s.store.SetNodeRevoked(r.Context(), id, body.Revoked, body.Reason); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "not_found", "节点不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	title := "已恢复节点"
	if body.Revoked {
		title = "已显式撤销节点"
	}
	_ = s.store.AddEvent(r.Context(), "node", title, id)
	s.triggerRelayAutoReload()
	writeJSON(w, http.StatusOK, map[string]any{"revoked": body.Revoked})
}

func (s *Server) handleCreateProbeRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs []string `json:"node_ids"`
	}
	_ = decodeJSON(r, &body)

	idempKey := r.Header.Get("Idempotency-Key")
	job, err := s.probeSvc.TriggerProbeRun(r.Context(), body.NodeIDs, idempKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, "probe_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (s *Server) handleCreateSpeedRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeIDs []string `json:"node_ids"`
	}
	_ = decodeJSON(r, &body)

	idempKey := r.Header.Get("Idempotency-Key")
	job, err := s.probeSvc.TriggerSpeedTestRun(r.Context(), body.NodeIDs, idempKey)
	if err != nil {
		writeError(w, http.StatusBadRequest, "speed_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (s *Server) handleGetProbeSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.probeSvc.GetProbeSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "probe_settings_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) handleUpdateProbeSettings(w http.ResponseWriter, r *http.Request) {
	var in service.UpdateProbeSettingsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体无效")
		return
	}
	settings, err := s.probeSvc.UpdateProbeSettings(r.Context(), in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "probe_settings_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
