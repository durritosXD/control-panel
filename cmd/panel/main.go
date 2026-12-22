package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/shanmugakrishnan/vpspanel/internal/auth"
	"github.com/shanmugakrishnan/vpspanel/internal/compose"
	"github.com/shanmugakrishnan/vpspanel/internal/config"
	"github.com/shanmugakrishnan/vpspanel/internal/docker"
	"github.com/shanmugakrishnan/vpspanel/internal/store"
	"github.com/shanmugakrishnan/vpspanel/internal/telemetry"
	"github.com/shanmugakrishnan/vpspanel/internal/web"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := config.Load()
	if err != nil {
		slog.Error("load config", "err", err)
		os.Exit(1)
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		slog.Error("open store", "path", cfg.DBPath, "err", err)
		os.Exit(1)
	}
	defer st.Close()

	// Optionally seed the initial admin user from environment variables.
	if err := bootstrapAdmin(cfg, st); err != nil {
		slog.Error("bootstrap admin", "err", err)
		os.Exit(1)
	}

	// Clean expired sessions on startup and hourly.
	_ = st.PruneExpiredSessions()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			_ = st.PruneExpiredSessions()
		}
	}()

	dk, err := docker.NewClient(cfg.DockerHost)
	if err != nil {
		slog.Error("init docker client", "err", err)
		os.Exit(1)
	}

	tel := telemetry.NewCollector(cfg.ProcRoot, cfg.MonitorPaths)
	cm := compose.NewManager(cfg.AppsDir, cfg.ComposeBin, cfg.DockerHost)
	am := auth.NewManager(st, cfg.CookieSecure, cfg.TrustProxy, cfg.SessionTTL)

	srv, err := web.NewServer(cfg, st, am, tel, dk, cm)
	if err != nil {
		slog.Error("init web server", "err", err)
		os.Exit(1)
	}

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// WriteTimeout is intentionally 0 so SSE streams stay open cleanly.
		IdleTimeout: 120 * time.Second,
	}

	go func() {
		slog.Info("starting vpspanel",
			"addr", cfg.ListenAddr(),
			"apps_dir", cfg.AppsDir,
			"docker_host", cfg.DockerHost,
			"cookie_secure", cfg.CookieSecure,
		)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server error", "err", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	slog.Info("shutting down gracefully...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		slog.Error("graceful shutdown failed", "err", err)
	}
}

func bootstrapAdmin(cfg *config.Config, st *store.Store) error {
	hasUser, err := st.HasAnyUser()
	if err != nil || hasUser {
		return err
	}

	hash := cfg.AdminPasswordHash
	if hash == "" && cfg.AdminPassword != "" {
		if len(cfg.AdminPassword) < 10 {
			return errors.New("ADMIN_PASSWORD must be at least 10 characters")
		}
		hash, err = auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return err
		}
	}
	if hash == "" {
		slog.Info("no admin user configured yet; first-run setup enabled at /login")
		return nil
	}

	if _, err := st.CreateUser(cfg.AdminUser, hash); err != nil {
		return err
	}
	slog.Info("seeded initial admin account from environment", "username", cfg.AdminUser)
	return nil
}
