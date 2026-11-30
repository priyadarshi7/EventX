package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/priyadarshi7/eventx/libs/admission"
	"github.com/priyadarshi7/eventx/libs/obs"
	bookingv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/booking/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/booking/internal/gate"
	"github.com/priyadarshi7/eventx/services/booking/internal/grpcapi"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/booking/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/booking/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/booking/internal/outbox"
	"github.com/priyadarshi7/eventx/services/booking/internal/paymentclient"
	"github.com/priyadarshi7/eventx/services/booking/internal/provision"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
	"github.com/priyadarshi7/eventx/services/booking/internal/saga"
	"github.com/priyadarshi7/eventx/services/booking/internal/seatcache"
)

const (
	holdFor       = 10 * time.Minute
	sweepInterval = 30 * time.Second
	sweepBatch    = 200
	relayBatch    = 100
	relayIdle     = 300 * time.Millisecond
	sagaInterval  = time.Second
	sagaBatch     = 20
	cleanInterval = 10 * time.Minute
	cleanBatch    = 1000
)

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
		return err
	}
	// Admission passes from the waiting room. Optional: without the key no queue can be switched
	// on, and any event already behind one stays shut.
	var passes httpapi.PassVerifier
	if key := os.Getenv("PASS_PUBLIC_KEY"); key != "" {
		if key == os.Getenv("JWT_PUBLIC_KEY") {
			return errors.New("PASS_PUBLIC_KEY must not equal JWT_PUBLIC_KEY: a pass would work as a login")
		}
		v, err := admission.NewVerifier(key)
		if err != nil {
			return err
		}
		passes = v
	} else {
		slog.Warn("PASS_PUBLIC_KEY not set: waiting room queues cannot be used")
	}
	internalToken := os.Getenv("INTERNAL_TOKEN")
	catalogConn, err := rpc.Dial(os.Getenv("CATALOG_GRPC_ADDR"), internalToken)
	if err != nil {
		return fmt.Errorf("CATALOG_GRPC_ADDR: %w", err) // booking cannot create shows without knowing where catalog is
	}
	defer catalogConn.Close()
	catalog := provision.NewGRPCCatalog(catalogConn)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8082" // catalog 8080, auth 8081
	}

	pool, err := connectDB(databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close() // runs after the sweeper and server have stopped
	slog.Info("database connected")

	publisher, err := outbox.ParseMode(os.Getenv("OUTBOX_PUBLISHER"))
	if err != nil {
		return err
	}
	slot := envOr("CDC_SLOT", outbox.DefaultSlot)
	retention := outbox.DefaultRetention
	if v := os.Getenv("OUTBOX_RETENTION"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Hour {
			return fmt.Errorf("OUTBOX_RETENTION must be a duration of at least 1h, like 168h: %q", v)
		}
		retention = d
	}
	outbox.RegisterMetrics(pool, publisher, slot)
	cancelCutoff := reservation.DefaultCancelCutoff
	if v := os.Getenv("CANCEL_CUTOFF"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return fmt.Errorf("CANCEL_CUTOFF must be a duration like 2h or 90m: %q", v)
		}
		cancelCutoff = d
	}
	store := reservation.NewStore(pool, reservation.WithCancelCutoff(cancelCutoff))
	// Seat maps are display-only and hot: cache them for ~1.5s (reserving never reads this).
	seats := seatcache.New(store, seatcache.DefaultTTL, seatcache.DefaultMax)
	shows := provision.New(pool, catalog)

	// One context cancels the sweeper on shutdown; the WaitGroup lets us wait
	// for an in-flight sweep before the pool closes.
	sweepCtx, stopSweeper := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		reservation.RunSweeper(sweepCtx, store, sweepInterval, sweepBatch)
	}()
	defer func() { stopSweeper(); wg.Wait() }()

	// Events written alongside each order change reach Kafka through Debezium ("cdc", the default),
	// which reads them from the write-ahead log, or through the polling relay ("poll"). Either way
	// nothing is lost while the publisher is down: the events wait in the database.
	switch publisher {
	case outbox.ModePoll:
		if brokers := os.Getenv("KAFKA_BROKERS"); brokers != "" {
			pub, err := outbox.NewKafka(brokers)
			if err != nil {
				return err
			}
			defer pub.Close()
			defer func() { stopSweeper(); wg.Wait() }() // stop the relay before its producer closes
			wg.Add(1)
			go func() {
				defer wg.Done()
				outbox.New(pool, pub, relayBatch).Run(sweepCtx, relayIdle)
			}()
			slog.Info("outbox relay started", "brokers", brokers)
		} else {
			slog.Warn("KAFKA_BROKERS not set: order events stay in the outbox table and are not published")
		}
	case outbox.ModeCDC:
		outbox.CheckSlot(sweepCtx, pool, slot) // only logs: booking works without Debezium, events wait
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		outbox.NewCleaner(pool, publisher, slot, retention).Run(sweepCtx, cleanInterval, cleanBatch)
	}()

	// Service-to-service API (gRPC) for the payment service: its own port, never routed by the
	// gateway, and every call must carry INTERNAL_TOKEN. It replaces the old /internal HTTP routes.
	if internalToken != "" {
		gs, err := rpc.NewServer("booking", internalToken)
		if err != nil {
			return err
		}
		bookingv1.RegisterBookingInternalServiceServer(gs, grpcapi.New(seats)) // seats: confirm also refreshes the seat-map cache
		lis, err := rpc.Listen(":" + envOr("GRPC_PORT", "9082"))
		if err != nil {
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := rpc.Serve(sweepCtx, gs, lis, 10*time.Second); err != nil {
				slog.Error("grpc server stopped", "error", err)
			}
		}()
	} else {
		slog.Warn("INTERNAL_TOKEN not set: the gRPC API is off and payment cannot confirm orders")
	}

	// The saga coordinator's outbound side: refunds ordered by booking are delivered to the
	// payment service until it reports them settled.
	saga.RegisterMetrics(pool)
	if addr := os.Getenv("PAYMENT_GRPC_ADDR"); addr != "" && internalToken != "" {
		paymentConn, err := rpc.Dial(addr, internalToken)
		if err != nil {
			return fmt.Errorf("PAYMENT_GRPC_ADDR: %w", err)
		}
		defer paymentConn.Close() // runs after the deferred wg.Wait below has stopped the worker
		wg.Add(1)
		go func() {
			defer wg.Done()
			saga.New(pool, paymentclient.New(paymentConn)).Run(sweepCtx, sagaInterval, sagaBatch)
		}()
		defer func() { stopSweeper(); wg.Wait() }() // stop the worker before its connection closes
	} else {
		slog.Warn("PAYMENT_GRPC_ADDR or INTERNAL_TOKEN not set: ordered refunds will WAIT and customers will not get their money back")
	}

	r := chi.NewRouter()
	r.Use(obs.Middleware("booking")) // first: measures everything, and fixes the request id the rest agree on
	r.Use(middleware.RequestID)
	r.Use(httpapi.AccessLog)
	r.Use(middleware.Recoverer)
	r.Handle("/metrics", obs.Handler()) // scraped by Prometheus; the gateway has no route to it
	r.Get("/healthz", httpapi.Liveness)
	r.Get("/readyz", httpapi.Readiness(pool))
	r.Mount("/", httpapi.New(httpapi.Deps{
		Provisioner: shows, Reservations: seats, Verifier: verifier, HoldFor: holdFor,
		Gates: gate.New(pool, gate.DefaultTTL), Passes: passes,
	}).Routes())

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

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
