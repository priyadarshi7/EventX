# eventX: architecture and quality bar

## Working agreement
- Each lesson starts from a design and a spec; tests are the contract.
- Lessons are short: concept (3-5 lines), spec, acceptance test, commands.
- Done = tests pass + `go vet` + `gofmt` clean + behaviour verified under concurrency.

## Services (Go, one module each, monorepo under /services)
| Service | Owns | Notes |
|---|---|---|
| gateway | routing, authN check, rate limit | Envoy later; Chi first |
| auth | users, sessions, JWT, OAuth2 | access 15m + refresh rotation |
| catalog | events, venues, shows | read-heavy, Redis cache-aside |
| booking | seats, holds, orders | the hard part; see invariants |
| payment | Razorpay orders, webhooks | idempotent |
| notification | email/push/WhatsApp | Kafka consumer |
| waitingroom | hot-event queue | Redis ZSET + WebSocket |
Each service owns its DB schema. No cross-service table access.

## Invariants (must hold under concurrency)
1. A seat is never confirmed for two orders.
2. A hold expires automatically (TTL) and frees the seat.
3. A payment webhook processed twice has the effect of once (idempotency key).
4. An event is published iff its DB transaction commits (transactional outbox).
5. Saga: reserve -> pay -> confirm; every step has a compensation.

## Core design decisions
- Seat locking: Postgres `SELECT ... FOR UPDATE SKIP LOCKED` for truth; Redis hold TTL for UX speed.
- Hot events: virtual queue, admission tokens, rate-limited entry to seat map.
- Messaging: Kafka, at-least-once, consumers idempotent. Debezium reads outbox table.
- Sync calls: gRPC + protobuf. Public API: REST/JSON.
- Money: integer paise, never floats. Times: timestamptz UTC.
- Errors: one JSON envelope `{ "error": { "code", "message" } }`.
- Config: env vars only. Secrets never in git.

## Auth service design (Phase 2)
- Postgres `auth` DB (database-per-service): `users`(citext email unique, argon2id hash, role),
  `refresh_tokens`(sha256 hash, family_id, expires_at, revoked_at, replaced_by).
- Access JWT: EdDSA (Ed25519), 15m, claims sub/role/jti; public key exposed for other services (JWKS later).
- Refresh: opaque 32-byte random, stored hashed, single-use rotation, reuse => revoke whole family.
- Redis: login/register rate limit (fail-open), logout `jti` denylist (TTL = remaining life), OAuth state.
- Endpoints: POST /auth/register, /auth/login, /auth/refresh, /auth/logout; GET /auth/me. Google OAuth2 after.

## Phases
0 foundations (done) | 1 catalog data layer (sqlc) + HTTP | 2 auth | 3 booking+locking |
4 frontend | 5 payments | 6 kafka/outbox/saga/grpc/debezium | 7 waiting room + k6 |
8 search + AI | 9 observability, CI, k8s, terraform

## Verification per phase
Integration tests with Testcontainers (real Postgres/Redis/Kafka), race detector (`go test -race`),
and a k6 load script for booking and the waiting room.
