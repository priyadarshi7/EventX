Title: Notifications: consuming events and sending tickets
Part: Events
Time: 3 hours
Summary: A Kafka consumer with manual commits and an idempotency ledger, data lookups across services, and an SMTP mailer you can trust.

## Goal

After a booking is confirmed, the customer receives an e-ticket email within seconds, exactly once in the normal case, and never a duplicate flood when things restart.

!!! note "Later changed"
    This chapter builds the call over HTTP, which is the simplest way to learn the seam. Chapter 18 converts it to gRPC; the rules about verdicts and failures stay exactly the same.
    Chapter 19 replaces "drop the poison message" with a dead-letter topic and error classes.

## The idea

### The consumer contract

```go
// Handle returns nil when the event is DONE (sent, skipped, permanently failed, or poison dropped)
// and an error when it should be RETRIED.
Handle(ctx context.Context, rec Record) error
```

- Offsets are committed **per record, after handling**. A crash before commit means the record is delivered again (at-least-once).
- A record that keeps failing blocks **only its partition**, with backoff (2 s growing to 60 s).
- Everything that can never succeed (unreadable JSON, unknown user) must return `nil`, otherwise the consumer retries forever and blocks the partition. Decide for each failure: **retry or give up**.

### Idempotency with a ledger

```sql
CREATE TABLE notifications (
    event_id UUID PRIMARY KEY,         -- the outbox event id
    order_id UUID NOT NULL, user_id UUID NOT NULL,
    kind     TEXT NOT NULL,
    status   TEXT NOT NULL CHECK (status IN ('sent','skipped','failed')),
    detail   TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Before sending, check the ledger; after sending, insert the row. A duplicate delivery finds the row and does nothing. The email's `Message-ID` is the event id as well.

!!! note "A window we accept and document"
    A crash between "SMTP accepted the message" and "ledger insert" can send **one** duplicate email. SMTP has no transactions, so no code can close that gap. Pick your poison deliberately: duplicate beats lost here.

### Look up, do not copy

The event has no email address and no title. The service fetches them from their owners:

| Need | From | Failure handling |
|---|---|---|
| user email and name | auth `GET /internal/users/{id}` (shared `X-Internal-Token`, mounted at **root** `/internal`, so the browser proxy cannot reach it) | `404` = user deleted → **skip**; `401`/`5xx`/timeout → **retry** (never mistake an outage for "not found") |
| event title | catalog `GET /events/{id}` (public) | `404` → use "Your event"; send anyway |

The auth endpoint returns only `id, email, name`, nothing else that could leak.

### Only the events we care about

The consumer sees every `order.*` event but acts on **`order.confirmed` only**; others are counted as `ignored`. Cancel/expiry/refund emails are a natural extension.

### Starting position and old events

A **new consumer group starts at the oldest event** (`AtStart`). We first used "newest" and **lost events that arrived while the service was down** on partitions that had no committed offset yet: found live. `NOTIFY_MAX_AGE` (default 72 h) records events older than that as `skipped`, so a replay after long downtime does not email people about last week's show.

### The mailer

```go
type Mailer interface { Send(ctx context.Context, m Message) error }
```

- **SMTP**: STARTTLS with certificate verified against the host, `PlainAuth`, a 20 s deadline for the whole conversation, multipart text + HTML in quoted-printable, header-injection stripping (CR/LF removed from every header value), recipient validation before dialing. A `55x` reply is **permanent** (`ErrPermanent` → record as failed, do not retry); anything else is retried.
- **Log**: when `SMTP_HOST` is unset, print the email instead. Refused in production.

The HTML template uses `html/template` (auto-escaping: an event named `<script>` cannot inject). Amounts render in Indian grouping (`₹1,23,456`), times in IST.

## Build it

1. Migration + sqlc queries for the ledger.
2. `internal/directory`: `AuthClient` and `CatalogClient`, classifying responses (found / not found / retryable).
3. `internal/render`: reference (first 8 hex of the order id), title, venue, IST start, seats, total. Test grouping and escaping.
4. `internal/mail`: interface, SMTP, Log. Test header injection, non-ASCII staying 7-bit, bad recipients never dialing.
5. `internal/service.Handle`: parse → type filter → age check → ledger check → look up user and title → render → send → ledger insert.
6. `internal/consumer`: franz-go group consumer, `AtStart`, manual commit, retry/backoff per partition.
7. `cmd/mailcheck`: a one-off command that sends a test email so you can verify SMTP settings without placing an order.

### Gmail for development

Turn on 2-step verification, create an **App password** (16 characters; spaces are ignored), then in `.env`:

```
SMTP_HOST=smtp.gmail.com
SMTP_PORT=587
SMTP_USER=you@gmail.com
SMTP_PASSWORD=abcdabcdabcdabcd
SMTP_FROM=you@gmail.com
```

```bash
python scripts/run_service.py mailcheck     # sends one test mail
```

!!! warning "Real SMTP + fake users = real bounces"
    With Gmail configured, a test order for a made-up `@something.dev` address sends a real email to a domain that does not exist; the bounce lands in your inbox and your sender reputation takes a hit. For tests, **unset `SMTP_*`** (log mailer) or use your own address. Gmail also limits you to ~500 messages a day: it is a dev provider only.

## Prove it

- The same event delivered twice sends one email.
- A retryable failure (auth down) is **not** recorded in the ledger and is retried; a hopeless one (user deleted) is recorded and does not block the partition.
- A poison message (invalid JSON) is dropped and the consumer moves on.
- **Downtime test**: stop notification, confirm an order, start notification: the ticket arrives (this is the one that exposed the `AtEnd` bug).
- Live: confirm an order → email within ~5 s, ledger row `sent`.

## Exercises

1. Add a "booking cancelled / refund issued" email. What new event does it need?
2. Attach a QR code (the order reference) to the ticket. Where is it generated, and how does a scanner verify it is genuine?
3. Add a **dead-letter topic** for `failed` rows with an admin page to replay them.
