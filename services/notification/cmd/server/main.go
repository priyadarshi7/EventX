package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/priyadarshi7/eventx/libs/kafkax"
	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/notification/internal/directory"
	"github.com/priyadarshi7/eventx/services/notification/internal/mail"
	"github.com/priyadarshi7/eventx/services/notification/internal/service"
)

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "error", err)
		os.Exit(1)
	}
}

func need(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return v, nil
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// mailer picks the provider. With no SMTP settings it only logs (development); in
// production that would silently drop every ticket, so it is refused there.
func mailer() (mail.Mailer, error) {
	host := os.Getenv("SMTP_HOST")
	if host == "" {
		if os.Getenv("APP_ENV") == "production" {
			return nil, errors.New("SMTP_HOST is required in production")
		}
		slog.Warn("SMTP_HOST not set: emails are only logged, not sent")
		return mail.Log{}, nil
	}
	user, pass := os.Getenv("SMTP_USER"), strings.Join(strings.Fields(os.Getenv("SMTP_PASSWORD")), "") // Google shows app passwords in groups of four
	if user == "" || pass == "" {
		return nil, errors.New("SMTP_USER and SMTP_PASSWORD are required with SMTP_HOST")
	}
	from := envOr("SMTP_FROM", user)
	slog.Info("smtp mailer", "host", host, "from", from)
	return mail.SMTP{
		Host: host, Port: envOr("SMTP_PORT", "587"), User: user, Password: pass,
		From: from, FromName: envOr("SMTP_FROM_NAME", "eventX"),
	}, nil
}

func run() error {
	databaseURL, err := need("DATABASE_URL")
	if err != nil {
		return err
	}
	brokers, err := need("KAFKA_BROKERS")
	if err != nil {
		return err
	}
	authAddr, err := need("AUTH_GRPC_ADDR")
	if err != nil {
		return err
	}
	token, err := need("INTERNAL_TOKEN")
	if err != nil {
		return err
	}
	catalogURL, err := need("CATALOG_URL")
	if err != nil {
		return err
	}
	m, err := mailer()
	if err != nil {
		return err
	}

	maxAge := 72 * time.Hour
	if v := os.Getenv("NOTIFY_MAX_AGE"); v != "" {
		if maxAge, err = time.ParseDuration(v); err != nil {
			return fmt.Errorf("NOTIFY_MAX_AGE: %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	pool, err := pgxpool.New(pctx, databaseURL)
	if err == nil {
		err = pool.Ping(pctx)
	}
	cancel()
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()
	slog.Info("database connected")

	// gRPC to auth: the token, the request id and a default deadline ride on every call.
	authConn, err := rpc.Dial(authAddr, token)
	if err != nil {
		return fmt.Errorf("AUTH_GRPC_ADDR: %w", err)
	}
	defer authConn.Close()

	svc := &service.Service{
		Ledger: service.NewPGLedger(pool),
		Users:  directory.NewAuth(authConn),
		Events: directory.NewCatalog(catalogURL),
		Mailer: m,
		MaxAge: maxAge,
	}

	// A tiny health endpoint so an orchestrator can tell the process is alive.
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", obs.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"status":"ok"}`)) })
	srv := &http.Server{Addr: ":" + envOr("PORT", "8084"), Handler: obs.MiddlewareWith("notification", func(r *http.Request) string {
		if r.Pattern != "" {
			return r.Pattern
		}
		return "unmatched"
	})(mux), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("health server", "error", err)
		}
	}()
	defer srv.Shutdown(context.Background())

	group := envOr("CONSUMER_GROUP", "notification")
	consume := kafkax.Config{
		Brokers: brokers,
		Topic:   envOr("ORDER_EVENTS_TOPIC", "order.events"),
		Group:   group,
		// A ticket that cannot be sent because something is down is parked and retried later, so the
		// customers queued behind it are not held up. After half an hour it needs a person.
		RetryDelays:  []time.Duration{time.Minute, 10 * time.Minute},
		MaxTransient: 30 * time.Minute,
	}
	if err := kafkax.RegisterMetrics(consume); err != nil {
		return fmt.Errorf("consumer metrics: %w", err)
	}
	err = kafkax.Run(ctx, consume, func(ctx context.Context, _, value []byte) error { return svc.Handle(ctx, value) })
	slog.Info("notification stopped")
	return err
}
