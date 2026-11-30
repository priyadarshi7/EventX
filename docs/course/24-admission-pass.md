Title: The admission pass: making booking enforce the queue
Part: Scale
Time: 5 hours
Summary: A signed pass that booking checks without calling anyone, a gate that stays shut when the queue breaks, and a ticket limit that survives simultaneous requests.

## Goal

A queue that only the web page respects is no queue: a script calls booking directly. After this lesson, a show behind a queue refuses anyone who was not admitted, admitted buyers can finish even if the queue is broken, and each account gets at most the allowed tickets.

## See it first

```bash
docker compose -f deploy/docker-compose.yml up -d db redis
python scripts/gate_demo.py
```

It runs the real booking and waiting room on a throwaway database. Part of a run:

```
An admin switches the queue on (4 tickets each, 12 buyers a minute)
  ok   a stranger looks at the seat map                           401 unauthorized
  ok   a signed-in buyer without a pass looks                     403 admission_required
  ...
  ok   Ben borrows Asha's pass                                    403 admission_required
  ok   Asha holds 2 seats                                         201
  ok   Asha asks for 3 more (5 in total)                          409 ticket_limit_reached

The queue breaks (the waiting room is killed)
  ok   Asha still sees the seats                                  200
  ok   Asha holds 2 more                                          201
  ok   Ben tries to hold a seat                                   403 admission_required
```

## The ideas

### 1. A signed pass instead of a phone call

Booking could ask the waiting room "was this person admitted?" on every request. Then every seat map costs a network call, and booking stops whenever the waiting room does.

Instead the waiting room **signs** a statement, and booking **verifies** the signature:

```json
{ "sub": "user id", "evt": "event id", "aud": "eventx:admission", "exp": 1796112240 }
```

The private key stays in the waiting room; booking has only the public key, so booking can check passes and cannot make them. No call, no shared state. The code is in `libs/admission`, shared by both so the format cannot drift.

The price: **a pass cannot be taken back** before it expires. That is acceptable because it lasts minutes.

### 2. Check everything the pass claims

A valid signature only says "the waiting room wrote this". Each of these is a separate check, with a separate test:

| Check | Without it |
|---|---|
| algorithm is EdDSA | a forger picks a weaker one, using the public key as the secret |
| audience is `eventx:admission` | a token signed for another purpose gets in |
| expiry exists and is in the future | one admission lasts forever |
| user in the pass = user in the login token | one pass is shared with thousands |
| event in the pass = event of the show | queue for a small show, buy the big one |

The pass key is **not** the login key. With one key, a pass would also verify as a login token. Both services refuse to start if the keys are equal.

Clocks on two machines disagree slightly, so expiry has 5 seconds of **leeway**.

### 3. The enforcement point keeps its own copy of the rule

How does booking know that a show needs a pass? It must know even when the queue is broken, so it cannot ask then. The waiting room tells booking **when the admin switches the queue on**, and booking stores it in `event_gates`.

| If this is down | Booking does |
|---|---|
| waiting room or Redis | keeps enforcing: passes verify offline, nobody new gets one |
| booking's database | refuses (`503`): **unknown is not open** |
| pass key missing | keeps gated events shut, and refuses new gates |

This is called **failing closed**. Failing open would release the whole crowd onto booking at the worst moment. An admin can still open the sale deliberately: switching the queue off removes the gate first, so it works even with Redis broken.

The rule is cached for 2 seconds per replica, because every seat map request asks.

### 4. Order the two writes by which failure is safer

Switching on writes to two places, and either can fail between them. There is no transaction across services, so choose the order:

```
on :  gate, then queue     failure between them: event shut, nobody sells      (retry)
off:  gate, then queue     failure between them: event open, leftovers in Redis (retry)
```

Both steps are safe to repeat.

### 5. Borrow the admin's authority

The waiting room faces the crowd. Giving it booking's internal service token would let anyone who broke into it confirm unpaid orders. Instead it **forwards the admin's own token**, and booking checks that the caller is an admin. The path starts with `/internal`, which the gateway never routes.

### 6. A limit is a race

"Count the buyer's tickets; if under 4, add more" has a gap. Two requests at once both count 0 and both take 4. A transaction alone does not close it: under Postgres's default isolation neither sees the other's uncommitted rows.

The fix is a **lock on the thing being limited**:

```sql
SELECT pg_advisory_xact_lock(727002, hashtext(user_and_event));
-- count, then insert; the lock is released at commit or rollback
```

Only the same buyer on the same event waits. Everyone else is unaffected.

**What to count** is the subtle part. A hold that has lapsed looks dead, but until the sweeper closes it a late payment can still confirm it. Counting only live holds would let a buyer collect two sets. So count every `pending` or `confirmed` order: *count what can still become a ticket, not what looks alive.*

A retried request (same idempotency key) is answered before the count, so it is never refused for its own seats.

### 7. What does not need a pass

Paying for seats already held, viewing the order and cancelling it. The hold is the proof, and the 4 minute window is for **choosing**, not for typing a card number.

## The API

| Request | Needs |
|---|---|
| `GET /queues/{event}/me` (admitted) | returns `pass`, `admitted_until`, `max_tickets` |
| `GET /shows/{id}/seats`, gated | login **and** `X-Admission-Pass` |
| `POST /orders`, gated | login **and** `X-Admission-Pass` |
| `PUT`/`DELETE /internal/gates/{event}` | admin token; called by the waiting room |

Refusals: `403 admission_required` (with `event_id`, so a page can open the right queue) and `409 ticket_limit_reached`.

!!! note "In the browser"
    The waiting page that fetches and sends the pass is chapter 25.

## Run it in development

```bash
migrate -path services/booking/migrations -database "$BOOKING_DATABASE_URL" up
python scripts/run_service.py booking
python scripts/run_service.py waitingroom
```

The runner supplies a development key pair. In production set your own `PASS_SEED` (waiting room only) and `PASS_PUBLIC_KEY` (booking).

## What can go wrong

- **Redis loses data:** the gate stays, the queue is gone, so nobody can be admitted. The admin switches the queue on again, or off.
- **A pass is stolen** together with the login token: it works until it expires.
- **Expired window, retried request:** the retry gets `403` although the first attempt succeeded. The order is still listed under the buyer's bookings.
- **Many accounts** still mean many limits.

## Try it

!!! try "Remove the lock"
    In `services/booking/queries/gate.sql`, replace the lock with `SELECT hashtext(...)`, run `sqlc generate`, then `go test ./internal/httpapi -run TicketCap`. How many of the six requests succeed?

!!! try "Use one key for both"
    Set `PASS_PUBLIC_KEY` to the login public key and start booking. Then remove that startup check and explain what a pass could now do.

!!! try "Swap the order"
    In the waiting room's `configure`, create the queue before the gate. Describe a failure that now leaves seats open, then run its tests.

## Check yourself

1. Why does booking verify a signature instead of asking the waiting room?
2. Redis dies in the middle of a sale. Who can still buy, and why?
3. A valid pass for event A is sent for a show of event B. Which line stops it?
4. Why is a transaction not enough to enforce 4 tickets?
5. Why does a lapsed, unswept hold count against the limit?
