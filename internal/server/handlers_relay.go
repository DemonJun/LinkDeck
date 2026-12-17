package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"linkdeck/internal/domain"
	"linkdeck/internal/service"
)

func (s *Server) triggerRelayAutoReload() {
	if s.relaySvc != nil {
		s.relaySvc.TriggerAutoReload()
	}
}

func (s *Server) handleRelayConnections(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		http.Error(w, "Relay unavailable", http.StatusServiceUnavailable)
		return
	}
	data, err := s.relaySvc.ControllerConnections(r.Context())
	if err != nil {
		http.Error(w, "Mihomo controller unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (s *Server) handleRelayStatus(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		writeError(w, http.StatusServiceUnavailable, "relay_unavailable", "节点中继服务未启用")
		return
	}
	st, err := s.relaySvc.Status(r.Context(), r.Host)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "relay_status_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRelayUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		writeError(w, http.StatusServiceUnavailable, "relay_unavailable", "节点中继服务未启用")
		return
	}
	var in service.UpdateRelayConfigInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体无效")
		return
	}
	st, err := s.relaySvc.UpdateConfig(r.Context(), in, r.Host)
	if err != nil {
		writeError(w, http.StatusBadRequest, "relay_config_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRelayStart(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		writeError(w, http.StatusServiceUnavailable, "relay_unavailable", "节点中继服务未启用")
		return
	}
	st, err := s.relaySvc.Start(r.Context())
	if err != nil {
		if st != nil {
			// Return status + error detail cleanly
			writeError(w, http.StatusUnprocessableEntity, "relay_start_failed", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "relay_start_failed", err.Error())
		return
	}
	// Refresh effective host with current request host
	if fresh, fErr := s.relaySvc.Status(r.Context(), r.Host); fErr == nil {
		st = fresh
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRelayStop(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		writeError(w, http.StatusServiceUnavailable, "relay_unavailable", "节点中继服务未启用")
		return
	}
	st, err := s.relaySvc.Stop(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "relay_stop_failed", err.Error())
		return
	}
	if fresh, fErr := s.relaySvc.Status(r.Context(), r.Host); fErr == nil {
		st = fresh
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRelayReload(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		writeError(w, http.StatusServiceUnavailable, "relay_unavailable", "节点中继服务未启用")
		return
	}
	st, err := s.relaySvc.Reload(r.Context())
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "relay_reload_failed", err.Error())
		return
	}
	if fresh, fErr := s.relaySvc.Status(r.Context(), r.Host); fErr == nil {
		st = fresh
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleRelayToggleBinding(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		writeError(w, http.StatusServiceUnavailable, "relay_unavailable", "节点中继服务未启用")
		return
	}
	nodeID := strings.TrimSpace(r.PathValue("node_id"))
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体无效")
		return
	}
	st, err := s.relaySvc.ToggleBinding(r.Context(), nodeID, body.Enabled, r.Host)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "未找到该节点的端口绑定")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "relay_toggle_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// handlePullRelayFeed serves GET /s/{token}/relay/{format}/{scope} (safe for Caddy external exposure).
func (s *Server) handlePullRelayFeed(w http.ResponseWriter, r *http.Request) {
	if s.relaySvc == nil {
		http.Error(w, "Relay unavailable", http.StatusServiceUnavailable)
		return
	}
	rawToken := r.PathValue("token")
	format := strings.ToLower(strings.TrimSpace(r.PathValue("format")))
	scope := domain.FeedScope(strings.ToLower(strings.TrimSpace(r.PathValue("scope"))))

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

	res, err := s.relaySvc.PullRelayFeed(r.Context(), rawToken, format, scope, r.Host, opts)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrTokenInvalid):
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		case errors.Is(err, service.ErrTokenForbidden):
			http.Error(w, "Forbidden", http.StatusForbidden)
		case errors.Is(err, service.ErrRelayNotRunning):
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		default:
			http.Error(w, "Relay feed unavailable", http.StatusNotFound)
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
