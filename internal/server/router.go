package server

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"linkdeck/internal/config"
	"linkdeck/internal/security"
	"linkdeck/internal/service"
	"linkdeck/internal/store"
)

// Server wires all HTTP endpoints, middleware, and static frontend proxying.
type Server struct {
	cfg        *config.Config
	store      *store.Store
	auth       *security.AuthManager
	syncSvc    *service.SyncService
	probeSvc   *service.ProbeService
	publishSvc *service.PublishService
	relaySvc   *service.RelayService
	updater    *service.MihomoUpdater
	staticFS   fs.FS
	logger     *slog.Logger
}

// Dependencies groups all services required by Server.
type Dependencies struct {
	Config     *config.Config
	Store      *store.Store
	Auth       *security.AuthManager
	SyncSvc    *service.SyncService
	ProbeSvc   *service.ProbeService
	PublishSvc *service.PublishService
	RelaySvc   *service.RelayService
	Updater    *service.MihomoUpdater
	StaticFS   fs.FS
	Logger     *slog.Logger
}

func New(deps Dependencies) *Server {
	return &Server{
		cfg:        deps.Config,
		store:      deps.Store,
		auth:       deps.Auth,
		syncSvc:    deps.SyncSvc,
		probeSvc:   deps.ProbeSvc,
		publishSvc: deps.PublishSvc,
		relaySvc:   deps.RelaySvc,
		updater:    deps.Updater,
		staticFS:   deps.StaticFS,
		logger:     deps.Logger,
	}
}

// AdminHandler builds the primary HTTP handler: admin API + static frontend proxy/embed + optional /s/* pull endpoint.
func (s *Server) AdminHandler(includePullRoutes bool) (http.Handler, error) {
	mux := http.NewServeMux()

	// Public health & auth endpoints
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	// Protected Admin API routes
	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/dashboard", s.handleDashboard)
	apiMux.HandleFunc("GET /api/system/info", s.handleSystemInfo)

	// Sources
	apiMux.HandleFunc("GET /api/sources", s.handleListSources)
	apiMux.HandleFunc("POST /api/sources", s.handleCreateSource)
	apiMux.HandleFunc("GET /api/sources/{id}", s.handleGetSource)
	apiMux.HandleFunc("PATCH /api/sources/{id}", s.handleUpdateSource)
	apiMux.HandleFunc("DELETE /api/sources/{id}", s.handleDeleteSource)
	apiMux.HandleFunc("POST /api/sources/{id}/sync", s.handleSyncSource)
	apiMux.HandleFunc("POST /api/sources/{id}/toggle", s.handleToggleSource)
	apiMux.HandleFunc("GET /api/sources/{id}/snapshots", s.handleSourceSnapshots)

	// Nodes & Probes
	apiMux.HandleFunc("GET /api/nodes", s.handleListNodes)
	apiMux.HandleFunc("GET /api/nodes/{id}", s.handleGetNode)
	apiMux.HandleFunc("GET /api/nodes/{id}/history", s.handleNodeHistory)
	apiMux.HandleFunc("POST /api/nodes/{id}/revoke", s.handleNodeRevoke)
	apiMux.HandleFunc("POST /api/probe-runs", s.handleCreateProbeRun)
	apiMux.HandleFunc("POST /api/speed-runs", s.handleCreateSpeedRun)
	apiMux.HandleFunc("GET /api/probe/settings", s.handleGetProbeSettings)
	apiMux.HandleFunc("PATCH /api/probe/settings", s.handleUpdateProbeSettings)

	// Jobs & Events
	apiMux.HandleFunc("GET /api/jobs", s.handleListJobs)
	apiMux.HandleFunc("GET /api/jobs/{id}", s.handleGetJob)
	apiMux.HandleFunc("GET /api/events", s.handleListEvents)

	// Feeds / Preview / Publish / Releases / Tokens
	apiMux.HandleFunc("POST /api/feeds/preview", s.handleFeedPreview)
	apiMux.HandleFunc("POST /api/feeds/{id}/preview", s.handleFeedPreview)
	apiMux.HandleFunc("POST /api/feeds/publish", s.handleFeedPublish)
	apiMux.HandleFunc("POST /api/feeds/{id}/publish", s.handleFeedPublish)
	apiMux.HandleFunc("GET /api/releases", s.handleListReleases)
	apiMux.HandleFunc("POST /api/releases/{version}/rollback", s.handleRollbackRelease)
	apiMux.HandleFunc("GET /api/tokens", s.handleListTokens)
	apiMux.HandleFunc("GET /api/tokens/global", s.handleGetGlobalToken)
	apiMux.HandleFunc("POST /api/tokens/global/rotate", s.handleRotateGlobalToken)
	apiMux.HandleFunc("POST /api/tokens", s.handleCreateToken)
	apiMux.HandleFunc("POST /api/tokens/{id}/revoke", s.handleRevokeToken)

	apiMux.HandleFunc("GET /api/mihomo/update", s.handleMihomoUpdateStatus)
	apiMux.HandleFunc("PUT /api/mihomo/update", s.handleMihomoUpdateConfig)
	apiMux.HandleFunc("POST /api/mihomo/update", s.handleMihomoUpdate)

	// Mihomo Per-Node Relay Gateway
	apiMux.HandleFunc("GET /api/relay/status", s.handleRelayStatus)
	apiMux.HandleFunc("GET /api/relay/connections", s.handleRelayConnections)
	apiMux.HandleFunc("PATCH /api/relay/config", s.handleRelayUpdateConfig)
	apiMux.HandleFunc("POST /api/relay/start", s.handleRelayStart)
	apiMux.HandleFunc("POST /api/relay/stop", s.handleRelayStop)
	apiMux.HandleFunc("POST /api/relay/reload", s.handleRelayReload)
	apiMux.HandleFunc("POST /api/relay/bindings/{node_id}/toggle", s.handleRelayToggleBinding)

	mux.Handle("/api/", s.auth.Middleware(apiMux))

	if includePullRoutes {
		mux.HandleFunc("GET /s/{token}/{format}/{scope}", s.handlePullArtifact)
		mux.HandleFunc("GET /s/{token}/relay/{format}/{scope}", s.handlePullRelayFeed)
	}

	// Static frontend assets (embedded or dev-proxied by Go server)
	staticHandler, err := NewStaticHandler(s.staticFS, s.cfg.StaticDir, s.cfg.FrontendProxy)
	if err != nil {
		return nil, err
	}
	mux.Handle("/", staticHandler)

	return s.wrapMiddleware(mux), nil
}

// DistHandler builds the dedicated distribution-only HTTP handler for external reverse-proxy exposure (e.g. Caddy).
// It exposes ONLY tokenized subscription pull endpoints (/s/*) and strictly denies admin APIs and UI pages.
func (s *Server) DistHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /s/{token}/{format}/{scope}", s.handlePullArtifact)
	mux.HandleFunc("GET /s/{token}/relay/{format}/{scope}", s.handlePullRelayFeed)
	return s.wrapMiddleware(mux)
}

func (s *Server) wrapMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// Security baseline headers
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if recov := recover(); recov != nil {
				s.logger.Error("http panic recovered",
					"path", security.RedactPath(r.URL.Path),
					"panic", recov,
					"stack", string(debug.Stack()),
				)
				writeJSON(rec, http.StatusInternalServerError, map[string]any{"error": "internal_error", "message": "服务器内部异常"})
			}
			// Structured access log with strict token redaction!
			s.logger.Info("http",
				"method", r.Method,
				"path", security.RedactPath(r.URL.Path),
				"status", rec.status,
				"dur_ms", time.Since(start).Milliseconds(),
			)
		}()

		next.ServeHTTP(rec, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error":   code,
		"message": msg,
	})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4*1024*1024))
	return dec.Decode(dst)
}
