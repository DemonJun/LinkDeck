package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"linkdeck/internal/config"
	"linkdeck/internal/crypto"
	"linkdeck/internal/probe"
	"linkdeck/internal/security"
	"linkdeck/internal/server"
	"linkdeck/internal/service"
	"linkdeck/internal/store"
	"linkdeck/internal/version"
	"linkdeck/web"
)

func main() {
	var (
		listenAddr    string
		distAddr      string
		staticDir     string
		frontendProxy string
		showVersion   bool
	)
	flag.StringVar(&listenAddr, "listen", "", "Primary admin HTTP listen address (overrides LINKDECK_LISTEN_ADDR)")
	flag.StringVar(&distAddr, "dist-listen", "", "Optional dedicated distribution-only listen address")
	flag.StringVar(&staticDir, "static-dir", "", "Optional filesystem directory for frontend static assets")
	flag.StringVar(&frontendProxy, "frontend-proxy", "", "Optional Vite dev server URL to reverse-proxy static assets")
	flag.BoolVar(&showVersion, "version", false, "Print the application version and exit")
	flag.Parse()
	if showVersion {
		fmt.Println(version.Version)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, err := config.Load()
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}
	if listenAddr != "" {
		cfg.ListenAddr = listenAddr
	}
	if distAddr != "" {
		cfg.DistListenAddr = distAddr
	}
	if staticDir != "" {
		cfg.StaticDir = staticDir
	}
	if frontendProxy != "" {
		cfg.FrontendProxy = frontendProxy
	}

	box, err := crypto.LoadOrCreate(cfg.MasterKey, cfg.KeyPath)
	if err != nil {
		logger.Error("init crypto box failed", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		logger.Error("open sqlite store failed", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Recover any jobs interrupted by a prior restart
	if err := st.RecoverInterruptedJobs(ctx); err != nil {
		logger.Warn("recover interrupted jobs failed", "err", err)
	}

	authMgr := security.NewAuthManager(cfg.AdminPassword, box)
	probeExec := probe.NewProbeExecutor(cfg)
	syncSvc := service.NewSyncService(cfg, st, box, logger)
	probeSvc := service.NewProbeService(cfg, st, box, probeExec, logger)
	publishSvc := service.NewPublishService(cfg, st, box)
	relaySvc := service.NewRelayService(cfg, st, box, logger)
	updater := service.NewMihomoUpdater(cfg, st, box)
	updater.SetRelayStartedAt(relaySvc.RunningStartedAt)
	updater.SetUpdateProxyResolver(relaySvc.UpdateProxyURL)
	go updater.StartScheduler(ctx)

	// Automatically hot-reload the permanent Mihomo relay whenever probes or syncs change alive nodes.
	probeSvc.SetOnChange(relaySvc.TriggerAutoReload)
	syncSvc.SetOnChange(relaySvc.TriggerAutoReload)

	// Resume relay daemon if it was enabled before restart
	go relaySvc.Bootstrap(ctx)

	// Start background schedulers
	go syncSvc.StartScheduler(ctx)
	go probeSvc.StartScheduler(ctx)

	distFS, err := web.DistFS()
	if err != nil {
		logger.Warn("embedded web dist unavailable", "err", err)
	}

	srv := server.New(server.Dependencies{
		Config:     cfg,
		Store:      st,
		Auth:       authMgr,
		SyncSvc:    syncSvc,
		ProbeSvc:   probeSvc,
		PublishSvc: publishSvc,
		RelaySvc:   relaySvc,
		Updater:    updater,
		StaticFS:   distFS,
		Logger:     logger,
	})

	// If dedicated distribution listener is NOT set, mount /s/* on the primary server as well.
	adminHandler, err := srv.AdminHandler(cfg.DistListenAddr == "")
	if err != nil {
		logger.Error("build admin handler failed", "err", err)
		os.Exit(1)
	}

	adminHTTP := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           adminHandler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 2)
	go func() {
		mode, _ := probeExec.RunnerInfo()
		logger.Info("LinkDeck admin server listening",
			"addr", cfg.ListenAddr,
			"runner_mode", mode,
			"auth_enabled", authMgr.Enabled(),
			"frontend_proxy", cfg.FrontendProxy,
		)
		if err := adminHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var distHTTP *http.Server
	if cfg.DistListenAddr != "" {
		distHTTP = &http.Server{
			Addr:              cfg.DistListenAddr,
			Handler:           srv.DistHandler(),
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		go func() {
			logger.Info("LinkDeck distribution-only server listening", "addr", cfg.DistListenAddr)
			if err := distHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errCh:
		logger.Error("server exited with error", "err", err)
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	relaySvc.Shutdown()
	_ = adminHTTP.Shutdown(shutCtx)
	if distHTTP != nil {
		_ = distHTTP.Shutdown(shutCtx)
	}
	logger.Info("LinkDeck stopped cleanly")
}
