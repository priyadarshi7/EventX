Title: Connecting catalog to booking
Part: Catalog
Time: 90 min
Summary: How booking learns about a show it does not own: pull-based provisioning with singleflight, a concurrency cap and a circuit breaker.

## Goal

When someone opens the seat map of a brand-new show, booking creates its seats from the catalog's layout, exactly once, even if 200 people open it at the same instant, and without taking the catalog down.

!!! note "Later changed"
    This chapter builds the call over HTTP, which is the simplest way to learn the seam. Chapter 18 converts it to gRPC; the rules about verdicts and failures stay exactly the same.

## The idea

### Ownership split

- **Catalog owns discovery**: events, venues, shows, layouts, prices.
- **Booking owns inventory**: seats, holds, orders.

Booking's `shows.id` equals the catalog show id. The two never share a database. So how do the seats come to exist?

### Push vs pull

| | Push (catalog tells booking) | Pull (booking asks catalog) |
|---|---|---|
| Dual write | catalog must write its DB **and** notify booking: can fail between the two | none: catalog never knows booking exists |
| Booking down | catalog must retry | nothing to retry |
| Cost | needs reliable messaging | first view of a show pays one lookup |

We chose **pull** first (simple and correct), keeping a push design (outbox + Kafka `ShowCreated`) as a later optimisation. `Ensure(showID)` stays as the safety net either way.

### What `Ensure` does

On first sight of a show id (seat map or order):

1. Is it in the in-memory "known" set? Done.
2. Otherwise fetch `GET {CATALOG_URL}/shows/{id}` (venue name, screen, prices, layout).
3. Build seats from the layout: row `A` with 12 seats → `A1..A12`, price by tier.
4. Insert the show and all seats in **one transaction** with `CopyFrom` for speed, using `ON CONFLICT DO NOTHING` so two replicas racing is harmless.

Protections, all of which exist because we imagined the failure first:

- **singleflight** per show id: 200 simultaneous first-viewers → one catalog call.
- **Concurrency cap**: at most 20 catalog lookups at once; extra callers wait 500 ms then get `503` (shed load, do not queue forever).
- **Circuit breaker**: 5 consecutive catalog failures → stop calling for 5 s, then probe once.
- **"Show not found" is an answer, not a failure.** It never trips the breaker (or scanners could open the circuit with random ids), and it is remembered for 30 s so random ids cannot hammer the catalog.
- **Catalog down → `503` with `Retry-After`, never cached.** Invalid data from catalog → nothing stored.

!!! warning "Bound every in-memory set"
    The "known shows" set is size-capped. An unbounded map keyed by user-supplied ids is a memory leak you hand to attackers.

## Build it

1. `internal/provision/client.go`: an HTTP client with a 2 s timeout that distinguishes `404` (answer), `5xx`/network (failure) and `200` (validate the JSON before trusting it).
2. `breaker.go`: a small state machine (`closed → open → half-open`). Keep it under 80 lines and unit-test the transitions with a fake clock.
3. `provision.go`: `Ensure(ctx, showID)` combining singleflight, the cap (a buffered channel used as a semaphore), the breaker and the transaction.
4. Call `Ensure` from the seat-map handler and from `POST /orders`.

## Prove it

- Two-replica race test: two `Ensure` calls on separate instances for one show leave exactly one set of seats.
- 200 concurrent first views: catalog sees one request.
- Unknown show: `404`, and a second call within 30 s does not touch catalog.
- Catalog stopped: `503` + `Retry-After`; restart it and the next request succeeds.
- Mutation check: remove the concurrency cap → the cap test fails.

## Exercises

1. Booking currently never updates seats after provisioning, so a later layout edit is invisible. How would you propagate edits? (This is where events become the better tool.)
2. Booking does not refuse an order for a show that already started. Add `starts_at` to booking's `shows` and enforce it in `Reserve`.
