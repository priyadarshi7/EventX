package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/priyadarshi7/eventx/libs/obs"
	catalogv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/catalog/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/catalog/internal/grpcapi"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/priyadarshi7/eventx/services/catalog/internal/cache"
	"github.com/priyadarshi7/eventx/services/catalog/internal/cached"
	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/catalog/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
	"github.com/priyadarshi7/eventx/services/catalog/internal/webrefresh"
)

// main only reports failure. All real work (and every defer) lives in run,
// because os.Exit would skip deferred cleanup such as pool.Close().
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
	verifier, err := jwtverify.New(os.Getenv("JWT_PUBLIC_KEY"))
	if err != nil {
		return err // writes are admin-only, so refuse to start without the key
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	pool, err := connectDB(databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close() // runs last: after the HTTP server has drained
	slog.Info("database connected")

	// The cache is optional: without REDIS_URL, or with Redis down, every read
	// simply goes to Postgres.
	queries := db.New(pool)
	var store httpapi.FullStore = queries
	if redisURL := os.Getenv("REDIS_URL"); redisURL != "" {
		rdb, err := newRedis(redisURL)
		if err != nil {
			return err
		}
		defer rdb.Close()
		store = cached.New(queries, cache.New(rdb))
		slog.Info("cache enabled")
	} else {
		slog.Warn("REDIS_URL not set: caching disabled")
	}

	r := chi.NewRouter()
	r.Use(obs.Middleware("catalog")) // first: measures everything, and fixes the request id the rest agree on
	r.Use(middleware.RequestID)
	r.Use(httpapi.AccessLog)
	r.Use(middleware.Recoverer)

	r.Handle("/metrics", obs.Handler()) // scraped by Prometheus; the gateway has no route to it
	r.Get("/healthz", httpapi.Liveness)
	r.Get("/readyz", httpapi.Readiness(pool))
	pictures, err := mediaFromEnv()
	if err != nil {
		return err
	}
	storageLimit, err := storageLimitFromEnv()
	if err != nil {
		return err
	}
	opts := []httpapi.Option{httpapi.WithStorageLimit(storageLimit)}
	website, err := refresherFromEnv()
	if err != nil {
		return err
	}
	if website != nil {
		opts = append(opts, httpapi.WithRefresher(website))
		defer website.Wait() // runs after the server has drained: let the last messages leave
	} else {
		slog.Warn("WEB_REFRESH_URL not set: the website shows changes when its saved copies grow old")
	}
	if pictures != nil {
		opts = append(opts, httpapi.WithMedia(pictures))
		slog.Info("picture uploads enabled", "partner_storage_mb", storageLimit>>20)
	} else {
		slog.Warn("S3_ENDPOINT not set: picture uploads are off")
	}
	r.Mount("/", httpapi.NewRouter(store, httpapi.NewAuth(verifier), opts...))

	// Service-to-service API (gRPC) for booking: its own port, never routed by the gateway, and
	// every call must carry INTERNAL_TOKEN. It reads through the same (cached) store as the public
	// HTTP route, so the two cannot disagree about a show.
	grpcCtx, stopGRPC := context.WithCancel(context.Background())
	defer stopGRPC() // also covers the early error returns below
	grpcDone := make(chan struct{})
	if tok := os.Getenv("INTERNAL_TOKEN"); tok != "" {
		gs, err := rpc.NewServer("catalog", tok)
		if err != nil {
			return err
		}
		catalogv1.RegisterShowServiceServer(gs, grpcapi.New(store))
		lis, err := rpc.Listen(":" + envOr("GRPC_PORT", "9080"))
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
		slog.Warn("INTERNAL_TOKEN not set: the gRPC API is off and booking cannot provision shows")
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

// newRedis builds a client that fails fast: a slow or dead Redis must cost a
// request milliseconds, not seconds, because the database is the fallback.
func newRedis(url string) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	opts.DialTimeout = 200 * time.Millisecond
	opts.ReadTimeout = 200 * time.Millisecond
	opts.WriteTimeout = 200 * time.Millisecond
	opts.MaxRetries = 1
	return redis.NewClient(opts), nil
}

// mediaFromEnv returns nil when no storage is configured. A half-configured one is an error:
// better to stop at start-up than to fail on the first upload.
func mediaFromEnv() (media.Store, error) {
	cfg := media.Config{
		Endpoint:     os.Getenv("S3_ENDPOINT"),
		Region:       os.Getenv("S3_REGION"),
		AccessKey:    os.Getenv("S3_ACCESS_KEY_ID"),
		SecretKey:    os.Getenv("S3_SECRET_ACCESS_KEY"),
		UploadBucket: envOr("S3_UPLOAD_BUCKET", "event-uploads"),
		PublicBucket: envOr("S3_PUBLIC_BUCKET", "event-images"),
		PublicURL:    os.Getenv("S3_PUBLIC_URL"),
	}
	if cfg.Endpoint == "" && cfg.AccessKey == "" && cfg.SecretKey == "" && cfg.PublicURL == "" {
		return nil, nil
	}
	s, err := media.NewS3(cfg)
	if err != nil {
		return nil, err
	}
	return s, nil
}

// refresherFromEnv returns nil when the website is not to be told about changes. Like the
// storage settings, half of the pair is a mistake worth stopping for.
func refresherFromEnv() (*webrefresh.Client, error) {
	address, secret := os.Getenv("WEB_REFRESH_URL"), os.Getenv("WEB_REFRESH_SECRET")
	if address == "" && secret == "" {
		return nil, nil
	}
	return webrefresh.New(address, secret)
}

// storageLimitFromEnv is how much each partner's pictures may take: PARTNER_STORAGE_MB.
func storageLimitFromEnv() (int64, error) {
	v := os.Getenv("PARTNER_STORAGE_MB")
	if v == "" {
		return httpapi.DefaultStorageLimit, nil
	}
	mb, err := strconv.ParseInt(v, 10, 32)
	if err != nil || mb<<20 < httpapi.MaxPictureBytes {
		return 0, fmt.Errorf("PARTNER_STORAGE_MB must be a whole number of megabytes, at least 4 (room for one picture); got %q", v)
	}
	return mb << 20, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
