package server

import "net/http"

func (s *Server) handleMihomoUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, 503, "unavailable", "更新服务不可用")
		return
	}
	writeJSON(w, http.StatusOK, s.updater.Status())
}
func (s *Server) handleMihomoUpdateConfig(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, 503, "unavailable", "更新服务不可用")
		return
	}
	var body struct {
		AutoUpdate  *bool   `json:"auto_update"`
		Channel     *string `json:"channel"`
		GitHubToken *string `json:"github_token"`
		ProxyNodeID *string `json:"proxy_node_id"`
	}
	if err := decodeJSON(r, &body); err != nil || (body.AutoUpdate == nil && body.Channel == nil && body.GitHubToken == nil && body.ProxyNodeID == nil) {
		writeError(w, 400, "invalid_json", "缺少更新设置")
		return
	}
	if body.ProxyNodeID != nil {
		if err := s.updater.SetProxyNode(r.Context(), *body.ProxyNodeID); err != nil {
			writeError(w, 400, "invalid_proxy", err.Error())
			return
		}
	}
	if body.GitHubToken != nil {
		if err := s.updater.SetGitHubToken(r.Context(), *body.GitHubToken); err != nil {
			writeError(w, 400, "invalid_token", "保存 GitHub Token 失败")
			return
		}
	}
	if body.Channel != nil {
		if err := s.updater.SetChannel(r.Context(), *body.Channel); err != nil {
			writeError(w, 400, "invalid_channel", err.Error())
			return
		}
	}
	if body.AutoUpdate != nil {
		if err := s.updater.SetAuto(r.Context(), *body.AutoUpdate); err != nil {
			writeError(w, 500, "db_error", err.Error())
			return
		}
	}
	writeJSON(w, 200, s.updater.Status())
}
func (s *Server) handleMihomoUpdate(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, 503, "unavailable", "更新服务不可用")
		return
	}
	if err := s.updater.Update(r.Context()); err != nil {
		writeError(w, 502, "update_failed", err.Error())
		return
	}
	writeJSON(w, 200, s.updater.Status())
}
