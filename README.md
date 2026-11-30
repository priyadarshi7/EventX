# eventX

A BookMyShow-style booking platform for movies and live events: pick exact seats, hold them while you pay, get an e-ticket by email.

![eventX home page](docs/images/home.jpg)

## Highlights

- **No double booking:** Postgres row locks, tested with 500 buyers racing for one seat
- **Reliable payments:** idempotent webhooks, transactional outbox with Debezium and Kafka, a saga that confirms or refunds
- **Flash sales:** a Redis waiting room cut the booking service's busiest second from 502 requests to 52 in a [600-buyer load test](docs/course/27-load-testing-the-queue.md), in exchange for longer waits
- **Roles:** customers, venue partners and admins

**Stack:** Go, gRPC, PostgreSQL, Redis, Kafka, Next.js, Docker, Prometheus, Grafana, k6

## Architecture

```mermaid
flowchart LR
    W[Next.js web] --> G[Gateway]
    G --> A[Auth]
    G --> C[Catalog]
    G --> B[Booking]
    G --> P[Payment]
    G --> Q[Waiting room]
    P <-- gRPC --> B
    B -- outbox --> K[(Kafka)]
    K --> N[Notification]
```

## Screenshots

| Seat map | Checkout |
|---|---|
| ![Seat map](docs/images/seat-map.jpg) | ![Checkout](docs/images/checkout.jpg) |
| **Waiting room** | **Admin** |
| ![Waiting room](docs/images/waiting-room.jpg) | ![Admin sale queues](docs/images/admin-queue.jpg) |

## Run locally

<details>
<summary>Setup steps (Go 1.27+, Docker, Node 22+, pnpm, Python 3.11+, golang-migrate; Bash shell)</summary>

```bash
# infrastructure and databases
docker compose -f deploy/docker-compose.yml up -d
for db in auth booking payment notification; do
  docker exec deploy-db-1 psql -U eventx -d eventx -c "CREATE DATABASE $db"
done

# settings
pip install cryptography
cat > .env <<EOF
JWT_SEED=$(python -c "import os,base64;print(base64.b64encode(os.urandom(32)).decode())")
DATABASE_URL=postgres://eventx:eventx@localhost:5433/eventx?sslmode=disable
REDIS_URL=redis://localhost:6379/0
FRONTEND_URL=http://localhost:3000
PAYMENT_PROVIDER=mock
EOF

# migrations and change data capture
for pair in auth:auth catalog:eventx booking:booking payment:payment notification:notification; do
  migrate -path services/${pair%%:*}/migrations \
    -database "postgres://eventx:eventx@localhost:5433/${pair##*:}?sslmode=disable" up
done
python scripts/cdc.py setup

# each of these in its own terminal
python scripts/run_service.py auth    # also: catalog booking payment notification waitingroom gateway
cd web && pnpm install && pnpm dev    # http://localhost:3000

# sample data (local only)
python scripts/seed_dev.py
```

</details>

## More

- [Course](docs/course/00-start-here.md): how it is built, step by step
- [Known gaps](docs/course/30-next-and-reference.md): runs locally; not deployed yet
- Credits: [Aceternity UI](https://ui.aceternity.com), [Magic UI](https://magicui.design), [Wensity](https://ui.wensity.com), [General Sans](https://www.fontshare.com/fonts/general-sans), [photos](web/public/art/CREDITS.md)
