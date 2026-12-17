package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/server"
)

func main() {
	var (
		configPath = flag.String("config", "", "Path to YAML configuration file")
		addr       = flag.String("addr", "", "Override HTTP listen address (e.g. :8080)")
		mode       = flag.String("mode", "", "Runtime mode override: embedded | production")
		role       = flag.String("role", "", "Process role override: all | gateway | worker")
	)
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("failed to load configuration", slog.Any("err", err))
		os.Exit(1)
	}
	if *mode != "" {
		cfg.Server.Mode = *mode
	}
	if *role != "" {
		cfg.Server.Role = *role
	}
	if err := cfg.Validate(); err != nil {
		slog.Error("invalid configuration", slog.Any("err", err))
		os.Exit(1)
	}

	log := logger.New(cfg.Log.Level, cfg.Log.Format)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app, err := server.NewApp(ctx, cfg, log)
	if err != nil {
		log.Error("failed to initialize fluxgate app", slog.Any("err", err))
		os.Exit(1)
	}
	defer func() {
		if closeErr := app.Close(); closeErr != nil {
			log.Warn("error closing app resources", slog.Any("err", closeErr))
		}
	}()

	srv := server.NewHTTPServer(cfg, app.Handler, *addr)

	go func() {
		log.Info("fluxgate gateway starting",
			slog.String("version", server.Version),
			slog.String("addr", srv.Addr),
			slog.String("mode", cfg.Server.Mode),
			slog.String("role", cfg.Server.Role),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("fluxgate HTTP server stopped unexpectedly", slog.Any("err", err))
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	log.Info("shutting down fluxgate gateway...", slog.Duration("grace_period", cfg.Server.ShutdownTimeout()))
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout())
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("fluxgate graceful shutdown error", slog.Any("err", err))
	}
	log.Info("fluxgate gateway stopped")
}
