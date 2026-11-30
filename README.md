# eventX

A ticket booking platform for movies and live events, in the style of BookMyShow. People pick exact seats, hold them while they pay, and get an e-ticket by email. Venues and organisers list their own events, and an admin team reviews them before they go on sale.

It is built to survive what real ticket sales do to a system: two people clicking the same seat, a payment webhook arriving twice, a service dying mid-checkout, and a crowd arriving at the same second.

![eventX home page](docs/images/home.jpg)

## What it does

| Who | Can |
|---|---|
| **Customer** | Browse by city, pick seats on a seat map, hold them, pay, receive an e-ticket, cancel for a refund, queue fairly for high-demand sales |
| **Partner** (venue or organiser) | Apply, design screen layouts, create events and shows, set prices, upload posters and photos |
| **Admin** | Review partners, venues, events and pictures; put an event behind a waiting room and watch the sale |

## The hard problems, and how they are solved

| Problem | Approach |
|---|---|
| Two buyers want the same seat | Postgres row locks taken in a fixed order, status re-checked under the lock. A test sends 500 buyers after one seat at once |
| Someone holds seats and leaves | Holds expire on the database clock; expired seats are free even before the cleanup job runs |
| A double click or a retried request | Idempotency keys on orders; each payment webhook takes effect once |
| An event must never be lost between database and broker | Transactional outbox, published to Kafka by Debezium change data capture |
| Money arrives for an order that is gone | An orchestrated saga in booking decides: confirm, or refund. Refund commands are retried until done |
| A message cannot be processed | Retry topics, a dead-letter topic, and a tool to inspect and replay it |
| A crowd arrives at once | A Redis waiting room: random order at sale start, steady admission, signed passes that booking verifies |
| Stolen refresh tokens | Single-use rotation; reuse revokes the whole token family |
| Untrusted picture uploads | Direct-to-storage uploads, private until approved, camera data removed on the server |

## Architecture

```mermaid
flowchart LR
    B([Browser]) --> W[Web<br/>Next.js]
    RZ([Razorpay]) -- webhooks --> G
    W -- "/api" --> G[Gateway<br/>routing, rate limits]
    W -- cached reads --> C

    G --> A[Auth]
    G --> C[Catalog]
    G --> BK[Booking]
    G --> P[Payment]
    G --> Q[Waiting room]

    P <-- gRPC --> BK
    BK -- gRPC --> C
    Q -- sale gates --> BK

    BK -- outbox + Debezium --> K[(Kafka)]
    K --> N[Notification]
    N -- gRPC --> A
    N --> M([Email])

    C --> S[(Picture storage<br/>S3 compatible)]
    C -. refresh .-> W
    Q --> R[(Redis)]
    G --> R
```

Each service owns its own Postgres database; no service reads another's tables.

| Service | Owns |
|---|---|
| [gateway](services/gateway) | The single public entrance: route allow list, rate limits, request ids |
| [auth](services/auth) | Accounts, argon2id passwords, Ed25519 JWTs, Google sign-in, partner applications |
| [catalog](services/catalog) | Cities, venues, screens, events, shows, prices, reviews, pictures |
| [booking](services/booking) | Seats, holds, orders, the saga and the outbox |
| [payment](services/payment) | Razorpay and a mock gateway, webhooks, refunds, reconciliation |
| [notification](services/notification) | Consumes order events and emails tickets |
| [waitingroom](services/waitingroom) | The queue for high-demand sales |

## Measured: the waiting room

600 buyers arriving within one second for 1000 seats, with k6, everything on one laptop. Three runs of each setup, middle value shown.

| Setup | Booking's busiest second | Holds that sold nothing | Middle time to get seats |
|---|---|---|---|
| No queue | 502 requests | 58% | 3.3 s |
| Queue, 600 admitted a minute | **52 requests** | **30%** | 30.1 s |

No seat was sold twice in any run. The queue protects the worst second and reduces clashes, and the price is waiting. [Method, other rates and limits](docs/course/27-load-testing-the-queue.md).

## Screenshots

| Seat map | Seats held, ready to pay |
|---|---|
| ![Seat map](docs/images/seat-map.jpg) | ![Checkout with countdown](docs/images/checkout.jpg) |

| Waiting room | Admin: sale queues |
|---|---|
| ![Waiting room](docs/images/waiting-room.jpg) | ![Admin sale queue controls](docs/images/admin-queue.jpg) |

## Built with

- **Backend:** Go, chi, sqlc, golang-migrate, gRPC with Protocol Buffers
- **Data and messaging:** PostgreSQL, Redis, Apache Kafka, Debezium
- **Frontend:** Next.js (App Router), React, TypeScript, Tailwind CSS
- **Operations:** Docker, Prometheus, Grafana, k6
- **Testing:** Go tests with Testcontainers (real Postgres), Vitest and Testing Library

## Run it locally

You need Go 1.27+, Docker, Node.js 22+ with pnpm, Python 3.11+ (`pip install cryptography`) and [golang-migrate](https://github.com/golang-migrate/migrate) with the `postgres` tag. The commands below are for a Bash shell (Git Bash on Windows).

**1. Start Postgres, Redis, Kafka and monitoring, and create the databases**

```bash
docker compose -f deploy/docker-compose.yml up -d
for db in auth booking payment notification; do
  docker exec deploy-db-1 psql -U eventx -d eventx -c "CREATE DATABASE $db"
done
```

**2. Create `.env` in the project root**

```bash
cat > .env <<EOF
JWT_SEED=$(python -c "import os,base64;print(base64.b64encode(os.urandom(32)).decode())")
DATABASE_URL=postgres://eventx:eventx@localhost:5433/eventx?sslmode=disable
REDIS_URL=redis://localhost:6379/0
FRONTEND_URL=http://localhost:3000
PAYMENT_PROVIDER=mock
EOF
```

Without further settings, payments use the mock gateway, emails are written to the log and picture uploads are off. See the [environment reference](docs/course/30-next-and-reference.md) for Razorpay, SMTP, Google sign-in and picture storage.

**3. Apply migrations and set up change data capture**

```bash
for pair in auth:auth catalog:eventx booking:booking payment:payment notification:notification; do
  migrate -path services/${pair%%:*}/migrations \
    -database "postgres://eventx:eventx@localhost:5433/${pair##*:}?sslmode=disable" up
done
python scripts/cdc.py setup
```

**4. Start the services, one terminal each**

```bash
python scripts/run_service.py auth
python scripts/run_service.py catalog
python scripts/run_service.py booking
python scripts/run_service.py payment
python scripts/run_service.py notification
python scripts/run_service.py waitingroom
python scripts/run_service.py gateway
```

**5. Start the website and add sample data**

```bash
cd web && pnpm install && pnpm dev      # http://localhost:3000
python scripts/seed_dev.py              # from the project root, in another terminal
```

The seed script prints a development admin login. It is for local use only: never run it against a public server.

Grafana is at `http://localhost:3001` and Prometheus at `http://localhost:9090`.

## Tests

```bash
cd services/booking && TESTCONTAINERS_RYUK_DISABLED=true go test -p 1 ./...   # any service or library
cd web && pnpm test && pnpm run typecheck && pnpm run lint
```

There are close to 500 Go tests and 370 web tests. Go integration tests start real Postgres containers, so Docker must be running.

## Learn how it works

The [course](docs/course/00-start-here.md) explains how to build eventX from an empty folder, one idea at a time, with the trade-offs and the mistakes. Download [docs/guide/index.html](docs/guide/index.html) and open it for the searchable offline version.

## Status

The whole system runs locally. It is not deployed publicly yet. The main known gaps are listed in [what is not done](docs/course/30-next-and-reference.md): for example, organisers cannot cancel a show, tickets have no QR code or PDF, and there is no CI pipeline yet.

## Credits

- UI components adapted from [Aceternity UI](https://ui.aceternity.com), [Magic UI](https://magicui.design) and [Wensity](https://ui.wensity.com); each stays under its authors' terms.
- Typeface: [General Sans](https://www.fontshare.com/fonts/general-sans) by Indian Type Foundry, downloaded from Fontshare at build time.
- Photographs: public domain and CC0, [listed here](web/public/art/CREDITS.md).
