package server

import (
	"database/sql"
	"errors"
	"net/http"
	"os/exec"
	"runtime"
	"time"

	"linkdeck/internal/version"
)

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DB().PingContext(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "db_unhealthy", "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_enabled":  s.auth.Enabled(),
		"authenticated": s.auth.IsAuthenticated(r),
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求无效")
		return
	}
	if !s.auth.VerifyPassword(body.Password) {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "管理员口令不正确")
		return
	}
	s.auth.IssueCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.store.ListJobs(r.Context(), 25)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": jobs})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.store.GetJob(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "任务不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents(r.Context(), 40)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": events})
}

func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	runnerMode, mihomoBin := s.probeSvc.RunnerInfo()
	singBoxPath, _ := exec.LookPath("sing-box")
	if s.cfg.SingBoxBin != "" {
		singBoxPath = s.cfg.SingBoxBin
	}
	staticMode := "go:embed"
	if s.cfg.FrontendProxy != "" {
		staticMode = "reverse-proxy (" + s.cfg.FrontendProxy + ")"
	} else if s.cfg.StaticDir != "" {
		staticMode = "static-dir (" + s.cfg.StaticDir + ")"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":           version.Version,
		"go_version":        runtime.Version(),
		"runner_id":         s.cfg.RunnerID,
		"address_family":    s.cfg.AddressFamily,
		"rule_version":      s.cfg.RuleVersion,
		"runner_mode":       runnerMode,
		"mihomo_bin":        mihomoBin,
		"singbox_bin":       singBoxPath,
		"static_mode":       staticMode,
		"auth_enabled":      s.auth.Enabled(),
		"dist_separate":     s.cfg.DistListenAddr != "",
		"public_base_url":   s.cfg.PublicBaseURL,
		"base_ttl_minutes":  int(s.cfg.BaseProbeTTL.Minutes()),
		"web_ttl_hours":     int(s.cfg.WebProbeTTL.Hours()),
		"retention_days":    s.cfg.HistoryRetentionDay,
	})
}
