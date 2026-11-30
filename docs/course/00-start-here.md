Title: Start here
Part: Welcome
Time: 20 min
Summary: What you will build, what you need installed, how the course works, and the map of the whole system.

## What you are building

**eventX** is a BookMyShow-style platform: people browse movies and live events in their city, pick seats on a seat map, pay, and receive an e-ticket by email. Theatre owners and event organisers ("partners") list venues and shows; the eventX team reviews them before anything goes on sale.

It is deliberately built the way a real company would build it, not as a tutorial toy:

- **Go microservices**, each with its own database: `auth`, `catalog`, `booking`, `payment`, `notification`, `gateway`.
- **Postgres** as the source of truth, **Redis** for caching and rate limits, **Kafka** for events between services.
- **Next.js** frontend with Server Components.
- **Razorpay** for payments (with a mock gateway for development).
- **Prometheus + Grafana** for metrics and alerts.

By the end you will have written, tested and run all of it, and you will understand *why* each piece looks the way it does.

!!! note "What makes this course different"
    Most tutorials stop when the happy path works. This one keeps going until the system survives the things production does to it: two people clicking the same seat at the same millisecond, a payment webhook arriving twice, Kafka going down mid-checkout, a user double-clicking "Pay". Every chapter ends with the test that proves the property holds.

## The map

```
                        Browser
                           |
                     Next.js (web)             Server Components read
                           |                   catalog directly (cached)
                    /api/* rewrite
                           |
                     gateway :8000  ----- Redis (rate limits)
        +---------+--------+---------+----------+
        |         |        |         |          |
      auth     catalog  booking   payment   (webhooks from Razorpay)
      :8081     :8080    :8082     :8083
        |         |        |         |
     Postgres  Postgres Postgres  Postgres        one database per service
      "auth"  "eventx"  "booking" "payment"
                           |
                     outbox table --relay--> Kafka topic order.events
                                                  |
                                           notification :8084 --> email (SMTP)

   Prometheus scrapes /metrics on every service  -->  Grafana + alert rules
```

| Service | Owns | Port |
|---|---|---|
| gateway | public routing, rate limits, request ids | 8000 (metrics 9100) |
| auth | users, passwords, JWTs, refresh tokens, Google login, partner applications | 8081 |
| catalog | cities, events, venues, screens, shows, prices, reviews | 8080 |
| booking | seats, holds, orders, the outbox | 8082 |
| payment | payment attempts, Razorpay, webhooks, refunds | 8083 |
| notification | consuming order events, sending e-tickets | 8084 |

The rule that shapes everything: **a service owns its tables and nobody else touches them.** Services talk over gRPC (HTTP at first; chapter 18 converts them) or events, never through each other's databases.

## How the course works

Each chapter has the same shape:

1. **Goal**: what exists when you finish.
2. **The idea**: the concept in a few paragraphs, with the reasoning, not just the recipe.
3. **Build it**: concrete steps, commands and the important code.
4. **Prove it**: the tests or experiments that show it works.
5. **Pitfalls and exercises**: the traps we fell into, and things to try on your own.

Three kinds of callouts appear throughout:

!!! tip "Tip"
    A shortcut or a thing that saves time.

!!! warning "Pitfall"
    A mistake that cost us real time. Read these.

!!! try "Try it"
    A small experiment. Do not skip these: breaking things on purpose is how the ideas stick.

**Write the code yourself.** The snippets show the heart of each piece, not every line. Type them, make them compile, make the tests pass, then compare with the reference implementation in the repository. If you copy-paste everything you will finish quickly and learn nothing.

## What you need

| Tool | Version used | Why |
|---|---|---|
| Go | 1.24+ | all backend services |
| Docker Desktop | recent | Postgres, Redis, Kafka, Prometheus, Grafana, and Testcontainers in tests |
| Node.js + pnpm | Node 22+, pnpm 9+ | the frontend |
| Python | 3.11+ | the dev runner and seed scripts |
| `sqlc` | latest | turns SQL files into type-safe Go |
| `golang-migrate` | latest | applies database migrations |
| A code editor | any | VS Code or GoLand |

Optional, only for the later chapters: a Razorpay test account (free), a Gmail account with an app password (for real email).

Install the Go tools:

```bash
go install github.com/sqlc-dev/sqlc/cmd/sqlc@latest
go install -tags 'postgres' github.com/golang-migrate/migrate/v4/cmd/migrate@latest
```

!!! warning "Windows notes"
    - Add `%USERPROFILE%\go\bin` to your `PATH` so `sqlc` and `migrate` are found.
    - Set `TESTCONTAINERS_RYUK_DISABLED=true` in your environment, otherwise integration tests may fail to start their Postgres container.
    - Run Go integration tests with `-p 1` (one package at a time). Starting many containers in parallel is flaky on Docker Desktop.
    - If you use Git Bash, prefix `docker exec` and `docker run` with `MSYS_NO_PATHCONV=1` so paths are not rewritten.

## Repository layout

```
eventX/
  services/
    auth/  catalog/  booking/  payment/  notification/  gateway/
      cmd/server/main.go        wiring: config, DB pool, router, graceful shutdown
      internal/...              packages that only this service may import
      migrations/               numbered .sql files (up and down)
      queries/                  .sql files that sqlc turns into Go
      sqlc.yaml
  libs/obs/                     the one shared Go module (metrics + request ids)
  web/                          Next.js app
  deploy/
    docker-compose.yml          Postgres, Redis, Kafka, Prometheus, Grafana
    observability/              Prometheus config, alert rules, Grafana dashboard
  scripts/
    run_service.py              starts any service with the right environment
    seed_dev.py                 fills the dev database with sample data
  docs/                         plan, progress log, this course
```

Each service is its **own Go module** (`go.mod`). That is intentional: it keeps dependencies per service, and forces you to share code only on purpose. The single shared module is `libs/obs`.

## Ground rules we hold ourselves to

These come back in every chapter. Memorise them now.

1. **Money is an integer number of paise.** Never floats. `₹499.50` is `49950`.
2. **Times are `timestamptz` in UTC.** Convert to India time only for display.
3. **One error shape** from every API: `{"error": {"code": "...", "message": "..."}}`.
4. **Config comes from environment variables.** Secrets never go in git.
5. **The database enforces the rules, not just the application.** Constraints make illegal states unrepresentable.
6. **Every step that can be repeated must be safe to repeat** (idempotency). Networks retry, users double-click, brokers redeliver.
7. **Done means**: tests pass, `go vet` clean, `gofmt` clean, and the behaviour was checked under concurrency.

Ready? Next chapter sets up the workspace and writes the first service skeleton.
