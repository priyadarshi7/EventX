package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/priyadarshi7/eventx/libs/obs"
	authv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/auth/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/auth/internal/clientip"
	"github.com/priyadarshi7/eventx/services/auth/internal/grpcapi"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/priyadarshi7/eventx/services/auth/internal/denylist"
	"github.com/priyadarshi7/eventx/services/auth/internal/googleauth"
	"github.com/priyadarshi7/eventx/services/auth/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/auth/internal/oauthstate"
	"github.com/priyadarshi7/eventx/services/auth/internal/ratelimit"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

// main only reports failure; all work and every defer live in run, because
// os.Exit would skip deferred cleanup such as pool.Close().
func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8081" // catalog uses 8080
	}

	pool, err := connectDB(databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close() // runs last: after the HTTP server has drained
	slog.Info("database connected")

	authSvc, err := service.New(service.NewPgStore(pool))
	if err != nil {
		return fmt.Errorf("create auth service: %w", err)
	}

	tokens, err := token.NewManager(os.Getenv("JWT_SEED"))
	if err != nil {
		return err
	}
	slog.Info("jwt public key (give this to other services as JWT_PUBLIC_KEY)", "key", tokens.PublicKeyB64())

	rdb, err := connectRedis(os.Getenv("REDIS_URL"))
	if err != nil {
		return err
	}
	defer rdb.Close()
	slog.Info("redis connected")

	trustedProxies, err := clientip.ParseCIDRs(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	deps := httpapi.Deps{
		Service:        authSvc,
		Tokens:         tokens,
		Limiter:        ratelimit.New(rdb),
		Denylist:       denylist.New(rdb),
		SecureCookies:  os.Getenv("COOKIE_SECURE") != "false",
		CookiePath:     os.Getenv("COOKIE_PATH"), // "/api/auth" when the browser reaches auth through the Next.js proxy
		Partners:       service.NewPartners(pool),
		TrustedProxies: trustedProxies,
	}
	// Google sign-in is optional: without a client id the routes are not mounted.
	// (Assign only when non-nil: a nil *Provider inside the interface would
	// look "enabled" to the handler.)
	if id := os.Getenv("GOOGLE_CLIENT_ID"); id != "" {
		gctx, gcancel := context.WithTimeout(context.Background(), 10*time.Second)
		deps.RedirectURL = os.Getenv("GOOGLE_REDIRECT_URL")
		g, err := googleauth.New(gctx, id, os.Getenv("GOOGLE_CLIENT_SECRET"), deps.RedirectURL)
		gcancel()
		if err != nil {
			return err
		}
		deps.Google = g
		deps.OAuthState = oauthstate.New(rdb)
		deps.FrontendURL = os.Getenv("FRONTEND_URL")
		if deps.FrontendURL == "" {
			return errors.New("FRONTEND_URL is required when GOOGLE_CLIENT_ID is set")
		}
		slog.Info("google sign-in enabled")
	}

	r := chi.NewRouter()
	r.Use(obs.Middleware("auth")) // first: measures everything, and fixes the request id the rest agree on
	r.Use(middleware.RequestID)
	r.Use(httpapi.AccessLog)
	r.Use(middleware.Recoverer)

	r.Handle("/metrics", obs.Handler()) // scraped by Prometheus; the gateway has no route to it
	r.Get("/healthz", httpapi.Liveness)
	r.Get("/readyz", httpapi.Readiness(pool))
	api := httpapi.New(deps)
	r.Mount("/auth", api.Routes())

	// Service-to-service API (gRPC): its own port, never routed by the gateway, and every call must
	// carry INTERNAL_TOKEN. It replaces the old /internal HTTP route.
	grpcCtx, stopGRPC := context.WithCancel(context.Background())
	defer stopGRPC() // also covers the early error returns below
	grpcDone := make(chan struct{})
	if tok := os.Getenv("INTERNAL_TOKEN"); tok != "" {
		gs, err := rpc.NewServer("auth", tok)
		if err != nil {
			return err
		}
		authv1.RegisterUserServiceServer(gs, grpcapi.New(authSvc))
		lis, err := rpc.Listen(":" + envOr("GRPC_PORT", "9081"))
		if err != nil {
			return err
		}
		go func() {
			defer close(grpcDone)
			if err := rpc.Serve(grpcCtx, gs, lis, 10*time.Second); err != nil {
				slog.Error("grpc server stopped", "error", err)
			}
		}()
	} else {
		slog.Warn("INTERNAL_TOKEN not set: the gRPC API is off and notifications cannot look up users")
		close(grpcDone)
	}
	defer func() { stopGRPC(); <-grpcDone }()

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	srvErr := make(chan error, 1)
	go func() {
		slog.Info("server listening", "addr", srv.Addr)
		srvErr <- srv.ListenAndServe()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case err := <-srvErr:
		// ListenAndServe only returns before Shutdown if it failed (e.g. port in use).
		return fmt.Errorf("server failed: %w", err)
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-srvErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("server: %w", err)
	}

	slog.Info("server stopped")
	return nil
}

func connectRedis(url string) (*redis.Client, error) {
	if url == "" {
		return nil, errors.New("REDIS_URL is required")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	// Short timeouts: with fail-open limiting, a hung Redis must not stall logins.
	opts.DialTimeout = 2 * time.Second
	opts.ReadTimeout = 500 * time.Millisecond
	opts.WriteTimeout = 500 * time.Millisecond

	rdb := redis.NewClient(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("ping redis: %w", err)
	}
	return rdb, nil
}

func connectDB(url string) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
