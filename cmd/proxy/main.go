// Command proxy receives CS2 HTTP logs, stores them in Postgres and forwards
// them to downstream receivers. Run several instances against one database
// for failover.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"cs2-log-proxy/internal/api"
	"cs2-log-proxy/internal/config"
	"cs2-log-proxy/internal/forward"
	"cs2-log-proxy/internal/live"
	"cs2-log-proxy/internal/store"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	cfg := config.Load()
	slog.SetDefault(slog.Default().With("instance", cfg.Instance))
	if len(cfg.AllowedTokens) == 0 {
		slog.Warn("ALLOWED_UNIQUE_TOKENS is empty: accepting logs from any server")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	startCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	st, err := store.Open(startCtx, cfg.DatabaseURL)
	cancel()
	if err != nil {
		slog.Error("open store", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	// Background work stops on its own context so in-flight requests can
	// finish during shutdown.
	bgCtx, bgCancel := context.WithCancel(context.Background())
	var bg sync.WaitGroup

	hub := live.NewHub(st, cfg.AllowedOrigins)
	bg.Add(1)
	go func() { defer bg.Done(); hub.Listen(bgCtx) }()

	var fwd *forward.Forwarder
	if cfg.Forwarding {
		fwd = forward.New(st, forward.Config{Instance: cfg.Instance})
		bg.Add(1)
		go func() { defer bg.Done(); fwd.Run(bgCtx) }()
	}

	server := api.New(cfg, st, hub, fwd)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		slog.Info("listening", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	// Cloud Run allows ~10s after SIGTERM. Stop taking new work, let in-flight
	// ingest commit, then release the forwarder lock so another instance can
	// take over immediately.
	slog.Info("shutting down")
	server.SetDraining()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	hub.Shutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("http shutdown", "err", err)
	}
	bgCancel()
	bg.Wait()
	slog.Info("stopped")
}
