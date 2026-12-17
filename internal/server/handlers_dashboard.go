package server

import (
	"net/http"
	"time"

	"linkdeck/internal/domain"
	"linkdeck/internal/render"
)

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sources, err := s.store.ListSources(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	nodes, err := s.store.ListNodes(ctx, s.cfg.RunnerID, s.cfg.AddressFamily, s.cfg.RuleVersion)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	events, _ := s.store.ListEvents(ctx, 12)
	activeRel, _ := s.store.GetActiveRelease(ctx)
	rev, _ := s.store.GetSnapshotRev(ctx)
	runningJobs, _ := s.store.CountRunningJobs(ctx)

	_, candHash := render.BuildMatrix(nodes)

	now := time.Now().UTC()
	var (
		enabledSources  int
		expiringSources []domain.Source
		errorSources    []domain.Source
		enabledNodes    int
		basePass        int
		gptEligible     int
		gemEligible     int
		todoNodes       int
	)

	for _, src := range sources {
		if !src.Paused {
			enabledSources++
			if src.ExpireAt != nil && src.ExpireAt.Sub(now) <= 7*24*time.Hour {
				expiringSources = append(expiringSources, src)
			}
			if src.Status == domain.SourceStatusError {
				errorSources = append(errorSources, src)
			}
		}
	}

	for _, n := range nodes {
		if !n.Enabled {
			continue
		}
		enabledNodes++
		bOK := n.BaseResult != nil && n.BaseResult.Status == domain.ProbePass
		gOK := n.ChatGPTResult != nil && n.ChatGPTResult.Status == domain.ProbePass
		mOK := n.GeminiResult != nil && n.GeminiResult.Status == domain.ProbePass
		if bOK {
			basePass++
			if gOK {
				gptEligible++
			}
			if mOK {
				gemEligible++
			}
		}
		if !bOK || !gOK || !mOK {
			todoNodes++
		}
	}

	if expiringSources == nil {
		expiringSources = []domain.Source{}
	}
	if errorSources == nil {
		errorSources = []domain.Source{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"snapshot_rev":     rev,
		"candidate_hash":   candHash,
		"has_changes":      activeRel == nil || activeRel.CandidateHash != candHash,
		"running_jobs":     runningJobs,
		"active_release":   activeRel,
		"enabled_sources":  enabledSources,
		"total_sources":    len(sources),
		"enabled_nodes":    enabledNodes,
		"base_pass":        basePass,
		"gpt_eligible":     gptEligible,
		"gem_eligible":     gemEligible,
		"todo_nodes":       todoNodes,
		"expiring_sources": expiringSources,
		"error_sources":    errorSources,
		"sources":          sources,
		"events":           events,
	})
}
