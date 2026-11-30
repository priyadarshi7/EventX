// Command server runs the waiting room: it keeps the queue for high-demand sales in Redis and
// lets buyers in at the rate an admin chose. Run any number of copies; they share the queue.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/redis/go-redis/v9"

	"github.com/priyadarshi7/eventx/libs/admission"
	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/bookinggate"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/queue"
)

const admitEvery = time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	verifier, err := jwtverify.New(os.Getenv("JWT_PUBLIC_KEY"))
	if err != nil {
		return err
	}
	passes, err := admission.NewSigner(os.Getenv("PASS_SEED"))
	if err != nil {
		return err
	}
	if passes.PublicKey() == os.Getenv("JWT_PUBLIC_KEY") {
		return errors.New("PASS_SEED must not be the key that signs access tokens: a pass would work as a login")
	}
	booking, err := bookinggate.New(os.Getenv("BOOKING_URL"))
	if err != nil {
		return err
	}
	url := os.Getenv("REDIS_URL")
	if url == "" {
		return errors.New("REDIS_URL is required: the queue lives there")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		return fmt.Errorf("REDIS_URL: %w", err)
	}
	rdb := redis.NewClient(opts)
	defer rdb.Close()
	store := queue.New(rdb)
	queue.RegisterMetrics(store)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8085"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	admitting := make(chan struct{})
	go func() {
		defer close(admitting)
		store.Run(ctx, admitEvery)
	}()

	r := chi.NewRouter()
	r.Use(obs.Middleware("waitingroom"))
	r.Use(middleware.Recoverer)
	// No access log: status is polled by every waiting buyer, and the metrics already count it.
	r.Handle("/metrics", obs.Handler())
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		if err := rdb.Ping(req.Context()).Err(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	r.Mount("/", httpapi.New(store, verifier, booking, passes).Routes())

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

	select {
	case err := <-srvErr:
		return fmt.Errorf("server failed: %w", err)
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	<-admitting
	slog.Info("server stopped")
	return nil
}
