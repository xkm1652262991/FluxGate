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
	"time"

	"github.com/xukunming/fluxgate/internal/mockupstream"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
)

func main() {
	var (
		addr     = flag.String("addr", ":19090", "HTTP listen address")
		ttftMs   = flag.Int("ttft-ms", 80, "Baseline time-to-first-token delay in milliseconds")
		tpotMs   = flag.Int("tpot-ms", 15, "Baseline inter-token delay in milliseconds")
		tokens   = flag.Int("tokens", 24, "Default generated completion tokens")
		rate429  = flag.Float64("rate-429", 0, "Probabilistic 429 rate-limit injection rate [0,1]")
		rate503  = flag.Float64("rate-503", 0, "Probabilistic 503 error injection rate [0,1]")
		dropRate = flag.Float64("drop-rate", 0, "Probabilistic mid-stream drop rate [0,1]")
	)
	flag.Parse()

	log := logger.New("info", "text")
	profile := mockupstream.ChaosProfile{
		ProviderName:            "mock-upstream",
		BaseTTFTMs:              *ttftMs,
		BaseTPOTMs:              *tpotMs,
		DefaultCompletionTokens: *tokens,
		Rate429:                 *rate429,
		RetryAfterSec:           5,
		Rate503:                 *rate503,
		MidStreamDropRate:       *dropRate,
	}

	handler := mockupstream.NewServer(profile)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		WriteTimeout:      0, // Keep unbounded for long-lived SSE simulations.
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Info("mock-upstream server starting",
			slog.String("addr", *addr),
			slog.Int("ttft_ms", profile.BaseTTFTMs),
			slog.Int("tpot_ms", profile.BaseTPOTMs),
			slog.Int("tokens", profile.DefaultCompletionTokens),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("mock-upstream server error", slog.Any("err", err))
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("mock-upstream graceful shutdown error", slog.Any("err", err))
	}
	log.Info("mock-upstream stopped")
}
