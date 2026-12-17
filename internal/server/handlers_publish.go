package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"linkdeck/internal/domain"
	"linkdeck/internal/service"
)

func (s *Server) handleFeedPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Format               domain.ClientFormat `json:"format"`
		Scope                domain.FeedScope    `json:"scope"`
		AllowEmptyCapability bool                `json:"allow_empty_capability"`
	}
	_ = decodeJSON(r, &body)

	prev, err := s.publishSvc.Preview(r.Context(), body.Format, body.Scope, body.AllowEmptyCapability)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "preview_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prev)
}

func (s *Server) handleFeedPublish(w http.ResponseWriter, r *http.Request) {
	var in service.PublishInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体无效")
		return
	}
	rel, err := s.publishSvc.Publish(r.Context(), in)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCandidateChanged):
			writeError(w, http.StatusConflict, "candidate_changed", err.Error())
		case errors.Is(err, service.ErrJobsRunning):
			writeError(w, http.StatusConflict, "jobs_running", err.Error())
		case errors.Is(err, service.ErrPublishBlocked):
			writeError(w, http.StatusUnprocessableEntity, "publish_blocked", err.Error())
		default:
			writeError(w, http.StatusBadRequest, "publish_failed", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"release": rel})
}

func (s *Server) handleListReleases(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListReleases(r.Context(), 30)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) handleRollbackRelease(w http.ResponseWriter, r *http.Request) {
	version := r.PathValue("version")
	rel, err := s.publishSvc.Rollback(r.Context(), version)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "rollback_blocked", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"release": rel})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListFeedTokens(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var in service.CreateTokenInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体无效")
		return
	}
	tok, plain, err := s.publishSvc.CreateToken(r.Context(), in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "token_create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":  tok,
		"secret": plain, // Displayed ONCE upon creation
	})
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的令牌 ID")
		return
	}
	if err := s.store.RevokeFeedToken(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "令牌不存在")
		return
	}
	_ = s.store.AddEvent(r.Context(), "token", "已撤销设备令牌", "Token #"+strconv.FormatInt(id, 10))
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (s *Server) handleGetGlobalToken(w http.ResponseWriter, r *http.Request) {
	plain, err := s.publishSvc.GetOrCreateGlobalToken(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "token_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": plain})
}

func (s *Server) handleRotateGlobalToken(w http.ResponseWriter, r *http.Request) {
	plain, err := s.publishSvc.RotateGlobalToken(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "token_rotate_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": plain})
}

// handlePullArtifact serves GET /s/{token}/{format}/{scope} dynamically from the latest live probe results.
func (s *Server) handlePullArtifact(w http.ResponseWriter, r *http.Request) {
	rawToken := r.PathValue("token")
	format := domain.ClientFormat(strings.ToLower(r.PathValue("format")))
	scope := domain.FeedScope(strings.ToLower(r.PathValue("scope")))

	// Private cache policy & no cross-site Referer leakage
	w.Header().Set("Cache-Control", "private, no-cache, must-revalidate")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	q := r.URL.Query()
	opts := service.RelayQueryOptions{
		Sort: strings.TrimSpace(q.Get("sort")),
	}
	if reg := strings.TrimSpace(q.Get("region")); reg != "" {
		opts.Regions = strings.Split(reg, ",")
	}
	if src := strings.TrimSpace(q.Get("source")); src != "" {
		opts.Sources = strings.Split(src, ",")
	}
	if ms := strings.TrimSpace(q.Get("min_speed")); ms != "" {
		if v, err := strconv.ParseFloat(ms, 64); err == nil && v > 0 {
			opts.MinSpeedMBps = v
		}
	}
	if ml := strings.TrimSpace(q.Get("max_latency")); ml != "" {
		if v, err := strconv.Atoi(ml); err == nil && v > 0 {
			opts.MaxLatencyMS = v
		}
	}

	res, err := s.publishSvc.PullArtifact(r.Context(), rawToken, format, scope, opts)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrTokenInvalid):
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		case errors.Is(err, service.ErrTokenForbidden):
			http.Error(w, "Forbidden", http.StatusForbidden)
		case errors.Is(err, service.ErrNoLiveNodes):
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		case errors.Is(err, service.ErrArtifactRevoked):
			http.Error(w, err.Error(), http.StatusGone)
		case errors.Is(err, service.ErrNoActiveRelease):
			http.Error(w, "No active release published", http.StatusNotFound)
		default:
			http.Error(w, "Artifact unavailable", http.StatusNotFound)
		}
		return
	}

	w.Header().Set("ETag", res.ETag)
	w.Header().Set("X-LinkDeck-Release", res.Version)
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm != "" && inm == res.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Type", res.ContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(res.Body))
}
