Title: Run it all, test it, fix it
Part: Operating
Time: 90 min
Summary: Bring up the whole system, walk the full customer journey, understand the test strategy, and use the troubleshooting table when something breaks.

## Goal

From a clean machine to a confirmed booking and a ticket in your inbox, in one sitting.

## Start the system

### 1. Infrastructure

```bash
docker compose -f deploy/docker-compose.yml up -d
docker compose -f deploy/docker-compose.yml ps        # db, redis, kafka, connect healthy; prometheus, grafana up
```

### 2. Configuration

Create a root `.env` (never commit it):

```
# one signing seed for everyone (dev only: 32 random bytes, base64)
JWT_SEED=<python -c "import os,base64;print(base64.b64encode(os.urandom(32)).decode())">
DATABASE_URL=postgres://eventx:eventx@localhost:5433/eventx?sslmode=disable
REDIS_URL=redis://localhost:6379/0
COOKIE_SECURE=false
COOKIE_PATH=/api/auth
FRONTEND_URL=http://localhost:3000

# optional
PAYMENT_PROVIDER=mock
# SMTP_HOST=...   (leave unset to log emails instead of sending)
```

### 3. Migrations

```bash
export PATH="$PATH:$HOME/go/bin"
for s in auth:auth catalog:eventx booking:booking payment:payment notification:notification; do
  svc=${s%%:*}; db=${s##*:}
  migrate -path services/$svc/migrations \
    -database "postgres://eventx:eventx@localhost:5433/$db?sslmode=disable" up
done
```

Then tell Debezium to publish booking's events (once; it remembers):

```bash
python scripts/cdc.py setup      # database login + connector (chapter 21)
```

### 4. Services (one terminal each)

```bash
python scripts/run_service.py auth
python scripts/run_service.py catalog
python scripts/run_service.py booking
python scripts/run_service.py payment
python scripts/run_service.py notification
python scripts/run_service.py gateway
cd web && pnpm install && pnpm dev          # http://localhost:3000
```

### 5. Seed data and an admin

```bash
# make yourself admin: register in the UI first, then
docker exec deploy-db-1 psql -U eventx -d auth -c "UPDATE users SET role='admin' WHERE email='you@example.com'"
python scripts/seed_dev.py     # admin@eventx.dev / correct-horse-battery, 5 titles, 3 venues, ~66 shows
```

Sign out and in again after changing a role (the role lives in the token).

## The full journey (do this once by hand)

1. Open `http://localhost:3000`, pick a city, open a movie, choose a day and a show.
2. Select two seats. Press Continue; sign in if asked and notice your selection is restored.
3. Hold the seats: the countdown starts. Refresh the page: **same order**, no duplicate hold.
4. Pay. With the mock gateway use the simulated checkout; with Razorpay use the test card.
5. The page waits, then shows **Confirmed**. "My bookings" lists it.
6. Within seconds a ticket email arrives (or is logged by notification).
7. Look at Grafana (`http://localhost:3001`, admin/admin) and watch the order funnel move.

!!! tip "Prove invariants by breaking them"
    Open the same show in two browsers and race for one seat. One gets a friendly "just taken". Stop Kafka and book: it still works; start Kafka and the ticket arrives. Kill booking mid-payment: the reconciler finishes it when you restart.

## Testing strategy

| Layer | Tool | What it proves | Command |
|---|---|---|---|
| Pure logic | Go `testing`, Vitest | rules (layout validation, IST day grouping, seat toggling, signatures) | `go test -short ./...`, `pnpm test` |
| Store/SQL | Testcontainers (real Postgres) | constraints, locks, transactions, pagination | `TESTCONTAINERS_RYUK_DISABLED=true go test -p 1 ./...` |
| HTTP | `httptest` + real Postgres | auth, ownership, idempotency, concurrency | same |
| Components | Vitest + Testing Library (jsdom) | UI behaviour, keyboard, error states | `pnpm test` |
| Mutation checks (manual) | you | the tests can actually fail | break the code on purpose |
| Live drills | curl + the real stack | outages, alerts, request tracing | chapters 12, 15 |

Rules we kept:

- **Test the interleavings**, not just the sequence: concurrent reserves, duplicate webhooks, a refund racing a confirm.
- **Never mock the database** where the database *is* the behaviour.
- A new test must be **seen to fail** first (mutation check) or it may be asserting nothing.
- `go vet ./...` and `gofmt -l .` must be clean. CI should run them plus `go test -race` on Linux (the race detector needs a C toolchain that is awkward on Windows).

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| Every API call returns `401` | services started with different `JWT_SEED`s | start **all** through `run_service.py`; restart auth and catalog |
| Refresh cookie never sent | `COOKIE_PATH` does not match `/api/auth` | set it and restart auth |
| `pnpm dev` ignores new proxy target | rewrites are read at startup | restart `pnpm dev` |
| `go build` fails on `libs/obs` | missing `go.sum` after adding the `replace` | `go mod tidy` in that service |
| Integration tests cannot start Postgres | Ryuk reaper problem | `TESTCONTAINERS_RYUK_DISABLED=true`; run with `-p 1` |
| "rootless Docker is not supported" flake | too many containers starting in parallel | `-p 1` |
| `docker exec` path garbled in Git Bash | MSYS path conversion | prefix with `MSYS_NO_PATHCONV=1` |
| Orders return `201` but no emails | connector not set up, `connect` or Kafka down, or notification down | `python scripts/cdc.py status`, then the notification log |
| Event missing after notification downtime | consumer group started at the newest offset | `AtStart` + `NOTIFY_MAX_AGE` (already set) |
| Login from Google fails `invalid_state` | state cookie not `SameSite=Lax` | fix the cookie attribute |
| A killed consumer lingers in its group | broker waits for the session timeout (~45-60 s) | wait; events are redelivered after the rebalance |
| `429` for all users behind the proxy | client IP read from the TCP peer | set `TRUSTED_PROXIES` correctly |
| Prometheus targets "down" | services listen elsewhere or host.docker.internal missing | check `prometheus.yml` targets and `extra_hosts` |
| New show not visible for ~2 min | stacked caches (Redis 60 s + Next 60 s) | by design; see chapter 9 |

## Hand-off checklist (before you call it done)

- [ ] `go vet ./... && gofmt -l .` clean in every service
- [ ] All Go tests green with `-p 1`; `pnpm build` and `pnpm test` green
- [ ] The journey above works with the **mock** and with **Razorpay test mode**
- [ ] Kafka stop/start drill and one alert fired and cleared
- [ ] No secret in `git status`; `.env.example` files are current
- [ ] `docs/PROGRESS.md` updated with decisions **and the gaps you accepted**
