// Package server wires FluxGate HTTP routes, middlewares, repositories, and lifecycle hooks.
package server

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/adaptor"
	"github.com/xukunming/fluxgate/internal/alert"
	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/billing"
	"github.com/xukunming/fluxgate/internal/cache"
	"github.com/xukunming/fluxgate/internal/config"
	"github.com/xukunming/fluxgate/internal/control"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/observability"
	"github.com/xukunming/fluxgate/internal/pkg/crypto"
	"github.com/xukunming/fluxgate/internal/pkg/idgen"
	"github.com/xukunming/fluxgate/internal/pkg/jwt"
	"github.com/xukunming/fluxgate/internal/pkg/logger"
	"github.com/xukunming/fluxgate/internal/pkg/netguard"
	"github.com/xukunming/fluxgate/internal/proxy"
	"github.com/xukunming/fluxgate/internal/quota"
	"github.com/xukunming/fluxgate/internal/ratelimit"
	"github.com/xukunming/fluxgate/internal/repo/memory"
	"github.com/xukunming/fluxgate/internal/repo/mysql"
	"github.com/xukunming/fluxgate/scripts/lua"
)

const Version = "0.4.0-stage4"

// App encapsulates all wired FluxGate subsystems and lifecycle resources.
type App struct {
	Cfg       *config.Config
	Log       *slog.Logger
	MiniRedis *miniredis.Miniredis
	Redis     *redis.Client
	DB        *sql.DB

	TenantRepo     domain.TenantRepo
	APIKeyRepo     domain.APIKeyRepo
	CredentialRepo domain.CredentialRepo
	ChannelRepo    domain.ChannelRepo
	LedgerRepo  domain.LedgerRepo
	PricingRepo domain.ModelPricingRepo
	AlertRepo   domain.AlertRepo

	Cache       *cache.Manager
	RateLimiter *ratelimit.Limiter
	QuotaMgr    *quota.Manager
	Reconciler  *quota.Reconciler
	Balancer    *balancer.Router
	Adaptors    *adaptor.Registry
	Metrics     *observability.Registry
	AlertEngine *alert.Engine
	Sink        domain.UsageEventSink
	Relay       *proxy.RelayHandler
	Control     *control.Handler
	Handler     http.Handler
}

// NewApp initializes storage, Redis, Lua rate limiter/quota engines, EWMA/P2C balancer,
// billing pipeline, proxy relay, and control-plane routes.
func NewApp(ctx context.Context, cfg *config.Config, log *slog.Logger) (*App, error) {
	if log == nil {
		log = logger.New(cfg.Log.Level, cfg.Log.Format)
	}
	aesKey, err := crypto.ParseAESKeyHex(cfg.Security.ChannelAESKeyHex)
	if err != nil {
		return nil, fmt.Errorf("parse channel AES key: %w", err)
	}

	app := &App{
		Cfg:      cfg,
		Log:      log,
		Adaptors: adaptor.NewRegistry(),
	}

	if cfg.Server.Mode == "embedded" {
		mr, err := miniredis.Run()
		if err != nil {
			return nil, fmt.Errorf("start embedded miniredis: %w", err)
		}
		app.MiniRedis = mr
		app.Redis = redis.NewClient(&redis.Options{Addr: mr.Addr()})

		mem := memory.NewStore()
		app.TenantRepo = mem.TenantRepo()
		app.APIKeyRepo = mem.APIKeyRepo()
		app.CredentialRepo = mem.CredentialRepo()
		app.ChannelRepo = mem.ChannelRepo()
		app.LedgerRepo = mem.LedgerRepo()
		app.PricingRepo = mem.PricingRepo()
		app.AlertRepo = mem.AlertRepo()

		pipe, err := billing.NewEmbeddedPipeline(
			app.LedgerRepo,
			cfg.Kafka.WALDir,
			4,
			cfg.Kafka.BatchSize,
			time.Duration(cfg.Kafka.FlushIntervalMs)*time.Millisecond,
			log,
		)
		if err != nil {
			_ = app.Close()
			return nil, fmt.Errorf("init embedded billing pipeline: %w", err)
		}
		app.Sink = pipe
	} else {
		db, err := mysql.Open(
			ctx,
			cfg.MySQL.DSN,
			cfg.MySQL.MaxOpenConns,
			cfg.MySQL.MaxIdleConns,
			time.Duration(cfg.MySQL.ConnMaxLifetimeSec)*time.Second,
		)
		if err != nil {
			return nil, err
		}
		app.DB = db
		if err := mysql.RunMigrations(ctx, db, log); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("run mysql migrations: %w", err)
		}

		rdb := redis.NewClient(&redis.Options{
			Addr:     cfg.Redis.Addr,
			Password: cfg.Redis.Password,
			DB:       cfg.Redis.DB,
			PoolSize: cfg.Redis.PoolSize,
		})
		if err := rdb.Ping(ctx).Err(); err != nil {
			_ = db.Close()
			_ = rdb.Close()
			return nil, fmt.Errorf("ping redis %s: %w", cfg.Redis.Addr, err)
		}
		app.Redis = rdb

		st := mysql.NewStore(db)
		app.TenantRepo = st.TenantRepo()
		app.APIKeyRepo = st.APIKeyRepo()
		app.CredentialRepo = st.CredentialRepo()
		app.ChannelRepo = st.ChannelRepo()
		app.LedgerRepo = st.LedgerRepo()
		app.PricingRepo = st.PricingRepo()
		app.AlertRepo = st.AlertRepo()

		if len(cfg.Kafka.Brokers) > 0 {
			kp, err := billing.NewKafkaPipeline(
				cfg.Kafka.Brokers,
				cfg.Kafka.UsageTopic,
				app.LedgerRepo,
				cfg.Kafka.WALDir,
				cfg.Kafka.BatchSize,
				time.Duration(cfg.Kafka.FlushIntervalMs)*time.Millisecond,
				log,
			)
			if err != nil {
				_ = app.Close()
				return nil, fmt.Errorf("init kafka billing pipeline: %w", err)
			}
			if cfg.Server.Role == "all" || cfg.Server.Role == "worker" {
				kp.StartConsumer(ctx)
			}
			app.Sink = kp
		} else {
			pipe, err := billing.NewEmbeddedPipeline(
				app.LedgerRepo,
				cfg.Kafka.WALDir,
				4,
				cfg.Kafka.BatchSize,
				time.Duration(cfg.Kafka.FlushIntervalMs)*time.Millisecond,
				log,
			)
			if err != nil {
				_ = app.Close()
				return nil, fmt.Errorf("init direct-mysql billing pipeline: %w", err)
			}
			app.Sink = pipe
		}
	}

	app.Cache = cache.NewManager(app.Redis, app.TenantRepo, app.APIKeyRepo, app.ChannelRepo, log)
	app.Cache.SetPricingRepo(app.PricingRepo)
	if err := app.Cache.StartSubscriber(ctx); err != nil {
		_ = app.Close()
		return nil, err
	}

	app.RateLimiter = ratelimit.NewLimiter(app.Redis)
	app.QuotaMgr = quota.NewManager(app.Redis, app.TenantRepo, app.APIKeyRepo, log)
	app.Reconciler = quota.NewReconciler(app.Redis, app.QuotaMgr, app.LedgerRepo, app.Sink, log)
	if lr, ok := app.Sink.(billing.LagReporter); ok {
		app.QuotaMgr.SetLagProvider(lr.BillingLag)
		app.Reconciler.SetDriftHealing(app.TenantRepo, lr.BillingLag)
	} else {
		app.Reconciler.SetDriftHealing(app.TenantRepo, nil)
	}
	app.Reconciler.Start(ctx, 15*time.Second)

	app.Balancer = balancer.NewRouter(app.Cache)
	if err := app.Balancer.EnableClusterSync(ctx, app.Redis, log); err != nil {
		_ = app.Close()
		return nil, err
	}
	app.Metrics = observability.NewRegistry()
	app.Metrics.SetChannelStatsFn(func(c context.Context) ([]observability.ChannelMetricSnapshot, error) {
		rt, err := app.Balancer.RuntimeStats(c)
		if err != nil {
			return nil, err
		}
		out := make([]observability.ChannelMetricSnapshot, 0, len(rt))
		for _, st := range rt {
			out = append(out, observability.ChannelMetricSnapshot{
				ChannelID:    st.ChannelID,
				Name:         st.Name,
				ProviderType: st.ProviderType,
				Inflight:     st.Inflight,
				EWMATTFTMs:   st.EWMATTFTMs,
				EWMATPOTMs:   st.EWMATPOTMs,
				BreakerState: st.BreakerState,
				Healthy:      st.BreakerState == "closed",
			})
		}
		return out, nil
	})

	app.Relay = proxy.NewRelayHandler(app.Cache, app.Balancer, app.Adaptors, app.ChannelRepo, app.Sink, aesKey, log)
	app.Relay.SetUpstreamTimeouts(cfg.Server.UpstreamHeaderTimeout(), cfg.Server.StreamIdleTimeout())
	app.Relay.SetRateLimiter(app.RateLimiter)
	app.Relay.SetQuotaManager(app.QuotaMgr)
	app.Relay.SetMetrics(app.Metrics)

	app.AlertEngine = alert.NewEngine(app.AlertRepo, app.TenantRepo, app.LedgerRepo, app.Balancer, app.QuotaMgr, app.Redis, app.Metrics, log)
	app.AlertEngine.SetOutboundPolicy(netguard.Policy{
		AllowPrivate: cfg.Server.Mode != "production",
		AllowHosts:   cfg.Security.OutboundAllowHosts,
	})
	app.AlertEngine.Start(ctx, 15*time.Second)

	app.Control = control.NewHandler(
		cfg,
		app.TenantRepo,
		app.APIKeyRepo,
		app.ChannelRepo,
		app.LedgerRepo,
		app.Cache,
		app.Balancer,
		app.QuotaMgr,
		aesKey,
	)
	app.Control.SetPricingRepo(app.PricingRepo)
	app.Control.SetAlertSubsystem(app.AlertRepo, app.AlertEngine)
	app.Control.SetCredentialRepo(app.CredentialRepo)
	app.Control.SetMetricsHandler(app.Metrics)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", app.handleHealthz)
	mux.HandleFunc("GET /readyz", app.handleReadyz)
	mux.Handle("GET /metrics", app.metricsAuthMiddleware(app.Metrics))
	mux.HandleFunc("GET /v1/models", app.Relay.HandleModels)
	mux.HandleFunc("POST /v1/chat/completions", app.Relay.HandleChatCompletions)
	mux.HandleFunc("POST /v1/messages", app.Relay.HandleMessages)
	mux.HandleFunc("POST /v1/embeddings", app.Relay.HandleEmbeddings)
	mux.HandleFunc("POST /v1/rerank", app.Relay.HandleRerank)
	mux.HandleFunc("POST /v1/images/generations", app.Relay.HandleImageGenerations)
	mux.HandleFunc("POST /v1/audio/speech", app.Relay.HandleAudioSpeech)
	mux.HandleFunc("POST /v1/audio/transcriptions", app.Relay.HandleAudioTranscriptions)
	app.Control.RegisterRoutes(mux)

	app.Handler = corsMiddleware(cfg, requestIDMiddleware(mux))
	return app, nil
}

// FlushBilling drains pending buffered usage events to persistence (primarily for tests & graceful shutdown).
func (a *App) FlushBilling(ctx context.Context) error {
	if fs, ok := a.Sink.(billing.FlushableSink); ok {
		return fs.Flush(ctx)
	}
	return nil
}

// Close releases open database, Redis, sink, and embedded test resources.
func (a *App) Close() error {
	var firstErr error
	if a.Sink != nil {
		if err := a.Sink.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if a.Redis != nil {
		if err := a.Redis.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if a.MiniRedis != nil {
		a.MiniRedis.Close()
	}
	if a.DB != nil {
		if err := a.DB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// NewHTTPServer builds an SSE-safe *http.Server (WriteTimeout=0).
func NewHTTPServer(cfg *config.Config, handler http.Handler, addrOverride string) *http.Server {
	addr := cfg.Server.Address()
	if strings.TrimSpace(addrOverride) != "" {
		addr = strings.TrimSpace(addrOverride)
	}
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout(),
		IdleTimeout:       cfg.Server.IdleTimeout(),
		WriteTimeout:      0,
	}
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = idgen.NewUUIDv7()
		}
		w.Header().Set("X-FluxGate-Request-Id", reqID)
		ctx := logger.ContextWithRequestID(r.Context(), reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *App) metricsAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		metricsToken := strings.TrimSpace(a.Cfg.Security.MetricsToken)
		if metricsToken == "" && a.Cfg.Server.Mode != "production" {
			next.ServeHTTP(w, r)
			return
		}
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			domain.ErrUnauthorized("metrics endpoint requires bearer authentication").WriteJSON(w)
			return
		}
		tok := strings.TrimSpace(auth[7:])
		if metricsToken != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(metricsToken)) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		if _, err := jwt.Verify(tok, a.Cfg.Security.JWTSecret); err == nil {
			next.ServeHTTP(w, r)
			return
		}
		domain.ErrUnauthorized("invalid metrics bearer token").WriteJSON(w)
	})
}

func corsMiddleware(cfg *config.Config, next http.Handler) http.Handler {
	allowedAdminOrigins := make(map[string]struct{})
	allowAllAdmin := false
	if cfg != nil {
		for _, o := range cfg.Security.AdminCORSOrigins {
			trimmed := strings.TrimRight(strings.TrimSpace(o), "/")
			if trimmed == "*" {
				allowAllAdmin = true
			} else if trimmed != "" {
				allowedAdminOrigins[strings.ToLower(trimmed)] = struct{}{}
			}
		}
	}
	isProd := cfg != nil && cfg.Server.Mode == "production"

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isAdminRoute := strings.HasPrefix(r.URL.Path, "/api/admin/") || r.URL.Path == "/metrics"
		if isAdminRoute {
			w.Header().Add("Vary", "Origin")
			origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
			if allowAllAdmin || (!isProd && len(allowedAdminOrigins) == 0) {
				if origin != "" {
					w.Header().Set("Access-Control-Allow-Origin", origin)
				} else if !isProd {
					w.Header().Set("Access-Control-Allow-Origin", "*")
				}
			} else if origin != "" {
				if _, ok := allowedAdminOrigins[strings.ToLower(origin)]; ok {
					w.Header().Set("Access-Control-Allow-Origin", origin)
				}
			}
		} else {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, x-api-key, anthropic-version, anthropic-beta, Content-Type, X-Request-Id, X-Mock-TTFT-Ms, X-Mock-TPOT-Ms, X-Mock-Tokens, X-Mock-Force-Status, X-Mock-Retry-After, X-Mock-Drop-After-Chunks")
		w.Header().Set("Access-Control-Expose-Headers", "X-FluxGate-Request-Id, X-FluxGate-Channel-Id, X-FluxGate-Provider, X-FluxGate-Retry-Count, X-FluxGate-TTFT-Ms, X-FluxGate-Reserved-Quota")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) handleHealthz(w http.ResponseWriter, req *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"service":       "fluxgate",
		"version":       Version,
		"mode":          a.Cfg.Server.Mode,
		"role":          a.Cfg.Server.Role,
		"kafka_enabled": a.Cfg.Server.Mode == "production" && len(a.Cfg.Kafka.Brokers) > 0,
		"request_id":    logger.RequestIDFromContext(req.Context()),
	})
}

func (a *App) handleReadyz(w http.ResponseWriter, req *http.Request) {
	entries, err := fs.Glob(lua.Scripts, "*.lua")
	if err != nil || len(entries) == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":  "not_ready",
			"error":   "embedded lua scripts missing",
			"service": "fluxgate",
		})
		return
	}
	if a.Redis != nil {
		if err := a.Redis.Ping(req.Context()).Err(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"status":  "not_ready",
				"error":   "redis unreachable",
				"service": "fluxgate",
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ready",
		"service":            "fluxgate",
		"version":            Version,
		"lua_scripts_loaded": len(entries),
		"request_id":         logger.RequestIDFromContext(req.Context()),
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
