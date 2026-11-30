Title: Workspace and a first service
Part: Foundations
Time: 90 min
Summary: Docker infrastructure, a Go HTTP server with graceful shutdown, configuration from the environment, and the dev runner.

## Goal

A running Postgres and Redis in Docker, and a tiny Go service that answers `GET /healthz`, reads its config from the environment, and shuts down cleanly. Every later service starts from this skeleton.

## The idea

### Why a skeleton matters

Every service needs the same four things: configuration, a database pool, an HTTP router and **graceful shutdown**. Getting shutdown right is the part people skip. When Kubernetes (or you pressing Ctrl+C) stops a process, in-flight requests should finish and connections should close. If they do not, you lose half-completed work.

### One database server, one database per service

Locally we run a single Postgres container but create a **separate database** per service (`eventx` for catalog, `auth`, `booking`, `payment`, `notification`). That mirrors production where each service owns its data, and it stops you accidentally writing a cross-service `JOIN`.

## Build it

### 1. Infrastructure

Create `deploy/docker-compose.yml`:

```yaml
services:
  db:
    image: postgres:17-alpine
    environment:
      POSTGRES_USER: eventx
      POSTGRES_PASSWORD: eventx
      POSTGRES_DB: eventx
    ports: ["5433:5432"]          # 5433 on the host so it never clashes with a local Postgres
    volumes: [pgdata:/var/lib/postgresql/data]
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U eventx -d eventx"]
      interval: 5s
      retries: 5
  redis:
    image: redis:7-alpine
    ports: ["6379:6379"]
volumes:
  pgdata:
```

Start it and create the other databases:

```bash
docker compose -f deploy/docker-compose.yml up -d
for d in auth booking payment notification; do
  docker exec deploy-db-1 psql -U eventx -d eventx -c "CREATE DATABASE $d"
done
```

!!! tip "Container name"
    Compose names containers `<folder>-<service>-<n>`. If your folder is not called `deploy`, run `docker ps` to find the real name.

### 2. The first module

```bash
mkdir -p services/catalog/cmd/server && cd services/catalog
go mod init github.com/<you>/eventx/services/catalog
go get github.com/go-chi/chi/v5
```

We use **chi**, a small router built on the standard library. It gives URL parameters (`/events/{id}`) and middleware without hiding `net/http`.

### 3. `main.go`: config, router, graceful shutdown

```go
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))

	addr := ":" + env("PORT", "8080")

	r := chi.NewRouter()
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second, // slowloris protection
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Cancel this context on Ctrl+C or SIGTERM (what Kubernetes sends).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		slog.Info("listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")

	// Give in-flight requests 15 seconds to finish, then stop waiting.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown", "error", err)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
```

Things worth noticing:

- `http.Server` timeouts are **not optional**. The default server has none, so one slow client can hold a connection forever.
- `signal.NotifyContext` turns a signal into a cancelled context. Everything that should stop when the process stops can watch that one context. You will reuse this pattern for background workers (the sweeper, the outbox relay, the Kafka consumer).
- `Shutdown` stops accepting new connections and waits for active ones.

### 4. Run it and stop it

```bash
go run ./cmd/server
curl localhost:8080/healthz        # {"status":"ok"}
# press Ctrl+C: you should see "shutting down", and the process exits cleanly
```

!!! try "Try it"
    Add a handler that sleeps 10 seconds. Call it with `curl`, and press Ctrl+C while it is sleeping. The response still arrives, because `Shutdown` waits. Now remove the `Shutdown` call and repeat. The request is cut off.

### 5. Structured errors and responses

Decide the error envelope once and use it everywhere:

```go
type errBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	var b errBody
	b.Error.Code, b.Error.Message = code, msg
	writeJSON(w, status, b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
```

The `code` is for programs (the frontend switches on `seats_unavailable`), the `message` is for humans. Never leak internal error text to the client: log the real error, return a generic message.

### 6. The dev runner

Running six services, each with the right port, database name and secrets, by hand does not scale. `scripts/run_service.py` does it:

```bash
python scripts/run_service.py auth      # reads .env, picks port 8081 and database "auth"
python scripts/run_service.py catalog
```

It layers configuration from lowest to highest priority: built-in defaults, then the root `.env`, then `services/<name>/.env`, then your shell. It also hands each secret **only to the service that needs it** (Razorpay keys go to `payment` and nowhere else). Build your own simple version now and extend it as services appear: a dictionary of `service -> (port, database)` and a function that merges environment layers is enough.

!!! warning "Pitfall: one signing key for all"
    Auth signs tokens with a secret seed; catalog and booking verify them with the matching public key. If you start services from different shells with different seeds, every token is rejected with `401` and it looks like a bug in your code. The runner derives the public key from a single `JWT_SEED` so this cannot drift.

## Prove it

- `curl /healthz` works; Ctrl+C prints the shutdown line and exits with code 0.
- `docker exec deploy-db-1 psql -U eventx -l` lists your five databases.

## Exercises

1. Add a `/readyz` endpoint that returns 503 until the database answers `SELECT 1`. Why do health (am I alive?) and readiness (can I serve traffic?) differ? (Hint: what should Kubernetes do with a pod that is alive but cannot reach its database?)
2. Add a request-logging middleware that logs method, path, status and duration with `slog`.
3. Read the process exit code after Ctrl+C. Make a failing startup (bad config) exit non-zero.
