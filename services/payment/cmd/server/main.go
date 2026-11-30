package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/priyadarshi7/eventx/libs/obs"
	paymentv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/payment/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/payment/internal/metrics"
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

	"github.com/priyadarshi7/eventx/services/payment/internal/bookingclient"
	"github.com/priyadarshi7/eventx/services/payment/internal/grpcapi"
	"github.com/priyadarshi7/eventx/services/payment/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/payment/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/payment/internal/provider"
	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

const (
	reconcileEvery = 15 * time.Second
	reconcileBatch = 25
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

// gatewayFromEnv picks the payment provider. The mock is for development only: refusing to
// start with it in production means a forgotten variable cannot turn into "payments always succeed".
func gatewayFromEnv() (provider.Provider, *provider.Mock, error) {
	switch name := os.Getenv("PAYMENT_PROVIDER"); name {
	case "", "mock":
		if os.Getenv("APP_ENV") == "production" {
			return nil, nil, errors.New("PAYMENT_PROVIDER=mock is not allowed when APP_ENV=production")
		}
		secret := os.Getenv("MOCK_SECRET")
		if secret == "" {
			secret = "dev-mock-secret"
		}
		m := provider.NewMock(secret)
		return m, m, nil
	case "razorpay":
		id, secret, hook := os.Getenv("RAZORPAY_KEY_ID"), os.Getenv("RAZORPAY_KEY_SECRET"), os.Getenv("RAZORPAY_WEBHOOK_SECRET")
		if id == "" || secret == "" || hook == "" {
			return nil, nil, errors.New("RAZORPAY_KEY_ID, RAZORPAY_KEY_SECRET and RAZORPAY_WEBHOOK_SECRET are required")
		}
		return provider.NewRazorpay(id, secret, hook, os.Getenv("RAZORPAY_BASE_URL")), nil, nil
	default:
		return nil, nil, fmt.Errorf("unknown PAYMENT_PROVIDER %q", name)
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
	bookingAddr, internalToken := os.Getenv("BOOKING_GRPC_ADDR"), os.Getenv("INTERNAL_TOKEN")
	if bookingAddr == "" || internalToken == "" {
		return errors.New("BOOKING_GRPC_ADDR and INTERNAL_TOKEN are required")
	}
	gw, mock, err := gatewayFromEnv()
	if err != nil {
		return err
	}
	if mock != nil {
		slog.Warn("using the MOCK payment provider: no real money moves")
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8083" // catalog 8080, auth 8081, booking 8082
	}

	pool, err := connectDB(databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	slog.Info("database connected", "provider", gw.Name())

	metrics.Register(pool)
	// gRPC to booking: the token, the request id and a default deadline ride on every call.
	bookingConn, err := rpc.Dial(bookingAddr, internalToken)
	if err != nil {
		return fmt.Errorf("BOOKING_GRPC_ADDR: %w", err)
	}
	defer bookingConn.Close()
	svc := service.New(pool, gw, bookingclient.New(bookingConn))

	// The reconciler is what makes "money received" and "seats booked" eventually agree even when
	// a webhook is lost or booking is down. It stops before the pool closes.
	recCtx, stopRec := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		svc.RunReconciler(recCtx, reconcileEvery, reconcileBatch)
	}()
	// Registered right away, so a startup error further down still stops the workers first.
	defer func() { stopRec(); wg.Wait() }()

	// Service-to-service API (gRPC): the booking saga orders refunds here. Own port, never routed by
	// the gateway, and every call must carry INTERNAL_TOKEN.
	gs, err := rpc.NewServer("payment", internalToken)
	if err != nil {
		return err
	}
	paymentv1.RegisterPaymentInternalServiceServer(gs, grpcapi.New(svc))
	lis, err := rpc.Listen(":" + envOr("GRPC_PORT", "9083"))
	if err != nil {
		return err
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := rpc.Serve(recCtx, gs, lis, 10*time.Second); err != nil {
			slog.Error("grpc server stopped", "error", err)
		}
	}()

	r := chi.NewRouter()
	r.Use(obs.Middleware("payment")) // first: measures everything, and fixes the request id the rest agree on
	r.Use(middleware.RequestID)
	r.Use(httpapi.AccessLog)
	r.Use(middleware.Recoverer)
	r.Handle("/metrics", obs.Handler()) // scraped by Prometheus; the gateway has no route to it
	r.Get("/healthz", httpapi.Liveness)
	r.Get("/readyz", httpapi.Readiness(pool))
	r.Mount("/", httpapi.New(httpapi.Deps{Payments: svc, Gateway: gw, Verifier: verifier, Mock: mock}).Routes())

	srv := &http.Server{
		Addr: ":" + port, Handler: r,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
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
