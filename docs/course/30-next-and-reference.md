Title: What next, and the reference sheet
Part: Operating
Time: 30 min
Summary: The honest list of what is missing, the roadmap to production, and the port, environment and glossary reference.

## What is not done (honestly)

A system is defined as much by what it knows it lacks as by what it does.

**Product gaps**

- **Show cancellation.** A customer can now cancel and be refunded (chapter 17), but a venue or admin cannot cancel a *show*, which would have to cancel and refund every order of it. Also no editing of a booking (change seats), no partial refunds or cancellation fees.
- Pictures (chapter 29): no reordering or cropping, and the partner console does not show how much storage is used.
- E-ticket PDF/QR; emails for cancellation, expiry and refund (notification ignores `order.cancelled`).
- Convenience fee, GST, settlement to partners.
- Admin UI to create movies and cities; show and venue editing; layout edits and aisles; general admission.
- A per-user cap on active holds; hosting requests that expire.
- Email verification at sign-up (then account linking can be relaxed).
- Snapshot title/venue/start onto orders so "My bookings" needs no catalog lookups.

**Platform gaps**

- Service-to-service gRPC (chapter 18) has no TLS yet.
- Change data capture (chapter 21) runs one Connect worker, unscraped and without TLS. Kafka security is proven on a separate broker (chapter 19) but the dev broker is open and there is no TLS.
- OpenTelemetry traces, Alertmanager, JSON logs shipped to a store, SLOs.
- Per-user rate limits; circuit breaking and retries at the gateway.
- Role changes are visible only after up to 15 minutes (token lifetime): re-check the database for the truly dangerous actions.

## Roadmap to production

### A. Show cancellation (recommended next)

A `show.cancelled` flow: catalog marks the show cancelled, booking cancels every order of it (reusing chapter 17's path, without the cutoff), payment refunds each, notification emails each customer. It exercises the outbox, idempotency and fan-out at volume (think thousands of orders: batch it, and make it resumable).

### B. More notification channels (optional)

Email over SMTP is what this project uses. Another provider, push or WhatsApp would each be one more implementation behind the notification service's mailer-style interface.

### C. Containers, CI and Kubernetes

- Done in chapter 28: a multi-stage `Dockerfile` shared by the Go services (build in `golang`, run in `distroless`, non-root, no shell), built for ARM.
- CI: `go vet`, `gofmt`, `go test -race` on Linux with Testcontainers, `pnpm build/test`, image build, vulnerability scan.
- Kubernetes: Deployments with readiness/liveness probes (`/readyz`, `/healthz`), resource requests/limits, HorizontalPodAutoscaler, a `NetworkPolicy` so **only the gateway** can reach services and only Prometheus can reach `/metrics`, secrets from a secret manager, an Ingress for TLS.
- Migrations as a Job that runs **before** a new version rolls out (and expand/contract changes so old and new versions can run together).
- Terraform for managed Postgres, Redis, Kafka (MSK), and the cluster.

### D. The waiting room (hot events)

When 200,000 people want 5,000 seats, protect the system. Chapter 22 load tests booking without one, chapter 23 builds the queue, chapter 24 makes booking enforce it, chapter 25 adds the waiting page, chapter 26 the admin screen, metrics and alerts, and chapter 27 load tests the result. Still missing: telling the line when a show sells out, and a revocable pass.

### E. Search and AI

Full-text and typo-tolerant search (OpenSearch or Postgres `tsvector` + trigram), recommendations, and natural-language search ("comedy shows this weekend under ₹800").

## Reference: ports

| What | Port |
|---|---|
| web (Next.js) | 3000 |
| gateway | 8000 (metrics **9100**) |
| catalog | 8080 |
| auth | 8081 |
| booking | 8082 |
| payment | 8083 |
| notification | 8084 |
| waitingroom | 8085 |
| gRPC: catalog / auth / booking / payment | 9080 / 9081 / 9082 / 9083 |
| Postgres (docker) | 5433 |
| Redis | 6379 |
| Kafka (host listener) | 9092 |
| Kafka Connect REST (this machine only) | 8093 |
| Prometheus | 9090 |
| Grafana | 3001 |
| stand-in picture storage (`scripts/fake_s3.py`) | 9400 |

## Reference: environment variables

| Variable | Used by | Meaning |
|---|---|---|
| `DATABASE_URL` | all Go services except gateway | Postgres DSN (the runner swaps the database name per service) |
| `REDIS_URL` | auth, catalog, gateway | optional for catalog (caching off if unset) |
| `JWT_SEED` | auth only | 32-byte base64 Ed25519 seed (private) |
| `JWT_PUBLIC_KEY` | catalog, booking, payment, waitingroom | derived from the seed by the runner |
| `PASS_SEED` | waitingroom only | 32-byte base64 Ed25519 seed that signs admission passes (private; the runner has a development default) |
| `PASS_PUBLIC_KEY` | booking | checks admission passes; unset = no queue can be used |
| `COOKIE_SECURE`, `COOKIE_PATH` | auth | `false` for local http; `/api/auth` behind the proxy |
| `GOOGLE_CLIENT_ID/SECRET/REDIRECT_URL`, `FRONTEND_URL` | auth | enable Google sign-in |
| `INTERNAL_TOKEN` | auth, booking, payment, notification | shared service-to-service secret (**never** to the gateway) |
| `CATALOG_URL` | notification, web, gateway | catalog HTTP address (public data) |
| `BOOKING_URL`, `AUTH_URL`, `PAYMENT_URL` | gateway (`BOOKING_URL` also waitingroom) | HTTP backends it proxies to; the waiting room sets gates through it |
| `QUEUE_URL` | gateway | the waiting room's address (default `http://localhost:8085`) |
| `BOOKING_GRPC_ADDR` | payment | booking's gRPC address |
| `CATALOG_GRPC_ADDR` | booking | catalog's gRPC address |
| `AUTH_GRPC_ADDR` | notification | auth's gRPC address |
| `PAYMENT_GRPC_ADDR` | booking | where the saga sends refund commands; unset = refunds wait |
| `GRPC_PORT` | catalog, auth, booking, payment | port each serves gRPC on (9080 to 9083) |
| `KAFKA_BROKERS` | notification; booking in `poll` mode | `localhost:9092` |
| `PAYMENT_PROVIDER` | payment | `mock` (refused in production) or `razorpay` |
| `RAZORPAY_KEY_ID/KEY_SECRET/WEBHOOK_SECRET` | payment | test or live keys |
| `OUTBOX_PUBLISHER` | booking | who sends events to Kafka: `cdc` (Debezium, default) or `poll` (the relay) |
| `OUTBOX_RETENTION` | booking | age at which outbox rows are deleted (default `168h`, at least `1h`) |
| `CDC_SLOT` | booking | replication slot to watch (default `eventx_booking_outbox`) |
| `DEBEZIUM_DB_PASSWORD` | compose, `scripts/cdc.py` | password of the `debezium` database login |
| `CDC_TEST_CONNECT` | tests (booking) | run the connector contract test against this Connect worker |
| `CANCEL_CUTOFF` | booking | how long before a show a confirmed booking can still be cancelled (default `2h`) |
| `SMTP_HOST/PORT/USER/PASSWORD/FROM` | notification | unset = log mailer |
| `KAFKA_TEST_BROKERS` | tests (libs/kafkax) | run the dead-letter integration test against a real broker |
| `KAFKA_SASL_USERNAME`, `KAFKA_SASL_PASSWORD`, `KAFKA_SASL_MECHANISM`, `KAFKA_TLS` | booking, notification, payment, dlq tool | each process's own Kafka identity; unset = open dev broker |
| `KAFKA_SECURE_TEST_BROKERS` | tests (libs/kafkax) | run the access-rule tests against the secured broker |
| `NOTIFY_MAX_AGE` | notification | events older than this are skipped (default 72 h) |
| `S3_ENDPOINT`, `S3_REGION`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY` | catalog | picture storage (S3 compatible); unset = uploads are off |
| `S3_PUBLIC_URL` | catalog | address under which the public bucket is read |
| `S3_UPLOAD_BUCKET`, `S3_PUBLIC_BUCKET` | catalog | default `event-uploads` (private) and `event-images` (public) |
| `PARTNER_STORAGE_MB` | catalog | picture storage allowed per partner; default 100, at least 4 |
| `WEB_REFRESH_URL` | catalog | the website's `/hooks/catalog-changed`; unset = changes wait for the timed refresh |
| `WEB_REFRESH_SECRET` | catalog, web | shared secret for that hook (16+ characters); required in production |
| `TRUSTED_PROXIES` | gateway, auth | CIDRs whose `X-Forwarded-For` is believed |
| `RATE_GLOBAL_PER_MIN`, `RATE_WRITE_PER_MIN`, `RATE_WEBHOOK_PER_MIN`, `RATE_QUEUE_PER_MIN` | gateway | limits per client address (the queue has its own, default 1200) |
| `MAX_BODY_BYTES` | gateway | default 1 MiB |
| `APP_ENV` | all | `production` refuses mock payments and the log mailer |
| `GATEWAY_URL` | web | where `/api/*` is proxied |

## Glossary

**Idempotent**: doing it twice has the same effect as doing it once. **At-least-once**: delivered one or more times, never lost. **Outbox**: a table that holds events written in the same transaction as the change they describe. **Change data capture**: turning a database's own log of changes into a stream. **Replication slot**: Postgres's bookmark for a log reader, which keeps the log until it is read. **Saga**: a multi-step business process where each step has a compensating action. **Keyset pagination**: paging by "after this key", not by offset. **Lazy expiry**: treating a stale record as expired at read time instead of relying on a cleanup job. **Singleflight**: collapse concurrent identical calls into one. **Cache stampede**: many callers all missing the cache and hitting the origin together. **Circuit breaker**: stop calling a failing dependency for a while. **Cardinality**: the number of distinct label combinations in a metrics system. **RED**: rate, errors, duration. **Reconciler**: a loop that compares what should be true with what is, and fixes the gap. **Trust boundary**: the line past which input is believed. **Tier**: a seat price class (gold, silver). **Paise**: 1/100 of a rupee, the integer unit for money.

## The ten habits this project is trying to teach

1. Let the database enforce the rules.
2. Make every operation safe to repeat.
3. Record that something happened before you act on it.
4. Never trust the client: amounts, roles, ids, headers.
5. Distinguish a *verdict* from a *failure to get a verdict*.
6. Choose retry or give up for **every** error path.
7. Bound everything that grows: caches, sets, queues, labels.
8. Write down the trade-off you accepted.
9. Test the unhappy interleavings, and make the test fail once.
10. Measure what customers feel, and rehearse the alert.
