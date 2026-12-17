package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"linkdeck/internal/service"
)

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) handleCreateSource(w http.ResponseWriter, r *http.Request) {
	var in service.CreateSourceInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体格式无效")
		return
	}
	src, job, err := s.syncSvc.CreateSource(r.Context(), in)
	if err != nil {
		writeError(w, http.StatusBadRequest, "create_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"source": src,
		"job":    job,
	})
}

func (s *Server) handleGetSource(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的来源 ID")
		return
	}
	src, err := s.store.GetSource(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "来源不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	snaps, _ := s.store.ListSourceSnapshots(r.Context(), id, 15)
	writeJSON(w, http.StatusOK, map[string]any{
		"source":    src,
		"snapshots": snaps,
	})
}

func (s *Server) handleUpdateSource(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的来源 ID")
		return
	}
	var in service.UpdateSourceInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求体格式无效")
		return
	}
	src, err := s.syncSvc.UpdateSource(r.Context(), id, in)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "来源不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": src})
}

func (s *Server) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的来源 ID")
		return
	}
	src, err := s.store.GetSource(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "来源不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if err := s.store.DeleteSource(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "delete_failed", err.Error())
		return
	}
	_ = s.store.AddEvent(r.Context(), "source", "已删除订阅来源", src.Name)
	s.triggerRelayAutoReload()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleSyncSource(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的来源 ID")
		return
	}
	var body struct {
		ForceRemove bool `json:"force_remove"`
	}
	_ = decodeJSON(r, &body)

	idempKey := r.Header.Get("Idempotency-Key")
	job, err := s.syncSvc.TriggerSync(r.Context(), id, idempKey, body.ForceRemove)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "来源不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "sync_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
}

func (s *Server) handleToggleSource(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的来源 ID")
		return
	}
	src, err := s.store.GetSource(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "来源不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	nextPaused := !src.Paused
	if err := s.store.SetSourcePaused(r.Context(), id, nextPaused); err != nil {
		writeError(w, http.StatusInternalServerError, "toggle_failed", err.Error())
		return
	}
	title := "来源已启用"
	if nextPaused {
		title = "来源已停用"
	}
	_ = s.store.AddEvent(r.Context(), "source", title, src.Name)
	src.Paused = nextPaused
	s.triggerRelayAutoReload()
	writeJSON(w, http.StatusOK, map[string]any{"source": src})
}

func (s *Server) handleSourceSnapshots(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "无效的来源 ID")
		return
	}
	snaps, err := s.store.ListSourceSnapshots(r.Context(), id, 30)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": snaps})
}
