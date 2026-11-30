package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/gateway/internal/clientip"
	"github.com/priyadarshi7/eventx/services/gateway/internal/gateway"
	"github.com/priyadarshi7/eventx/services/gateway/internal/limiter"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envInt(name string, def int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return n, nil
}

func run() error {
	trusted, err := clientip.ParseCIDRs(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	if len(trusted) == 0 {
		slog.Warn("TRUSTED_PROXIES is empty: every caller is treated as the end client (correct only if nothing sits in front of the gateway)")
	}

	// Redis is optional at startup: without it the limits are per process.
	var lim limiter.Limiter = limiter.NewLocal()
	if url := os.Getenv("REDIS_URL"); url != "" {
		opt, err := redis.ParseURL(url)
		if err != nil {
			return fmt.Errorf("REDIS_URL: %w", err)
		}
		rdb := redis.NewClient(opt)
		defer rdb.Close()
		lim = &limiter.Fallback{Primary: limiter.NewRedis(rdb), Backup: limiter.NewLocal()}
	} else {
		slog.Warn("REDIS_URL not set: rate limits are per gateway process")
	}

	cfg := gateway.Config{
		Auth: envOr("AUTH_URL", "http://localhost:8081"), Catalog: envOr("CATALOG_URL", "http://localhost:8080"),
		Booking: envOr("BOOKING_URL", "http://localhost:8082"), Payment: envOr("PAYMENT_URL", "http://localhost:8083"),
		Queue:   envOr("QUEUE_URL", "http://localhost:8085"),
		Trusted: trusted, Limiter: lim,
	}
	for _, s := range []struct {
		dst  *int
		name string
		def  int
	}{{&cfg.GlobalPerMin, "RATE_GLOBAL_PER_MIN", 600}, {&cfg.WritePerMin, "RATE_WRITE_PER_MIN", 120}, {&cfg.WebhookPerMin, "RATE_WEBHOOK_PER_MIN", 600}, {&cfg.QueuePerMin, "RATE_QUEUE_PER_MIN", 1200}} {
		if *s.dst, err = envInt(s.name, s.def); err != nil {
			return err
		}
	}
	maxBody, err := envInt("MAX_BODY_BYTES", 1<<20)
	if err != nil {
		return err
	}
	cfg.MaxBody = int64(maxBody)

	h, err := gateway.New(cfg)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              ":" + envOr("PORT", "8000"),
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	// Metrics on their OWN port. The public port is reachable from the internet (through the
	// web app's /api proxy); a metrics endpoint there would expose traffic and route data.
	go func() {
		m := http.NewServeMux()
		m.Handle("GET /metrics", obs.Handler())
		ms := &http.Server{Addr: ":" + envOr("METRICS_PORT", "9100"), Handler: m, ReadHeaderTimeout: 5 * time.Second}
		if err := ms.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("metrics server", "error", err)
		}
	}()
	errc := make(chan error, 1)
	go func() {
		slog.Info("gateway listening", "addr", srv.Addr, "global_per_min", cfg.GlobalPerMin, "write_per_min", cfg.WritePerMin)
		errc <- srv.ListenAndServe()
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
