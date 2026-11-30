Title: Catalog: venues, shows, caching and the review model
Part: Catalog
Time: 4 hours
Summary: Cities, venues, screens and shows with database-enforced no-overlap, Redis cache-aside that survives stampedes, and the marketplace trust model.

## Goal

A catalog that models how a real ticketing company works: movies are curated by eventX, venues and live events are submitted by partners and reviewed before going public, shows cannot overlap on a screen, and reads are fast and resilient.

## The idea

### The domain model

```
cities ─< venues ─< screens ─< shows >─ events
                      │          │
              seat layout (JSON)  └─< show_prices (per tier)
```

- **events** is the *title* table: a movie, a concert, a play. Movies are admin-curated; other categories are created by partners (`organiser_id`).
- **venues** belong to a city and a partner owner. A venue has **screens** (halls); each screen has a `layout` JSONB like `[{"row":"A","seats":12,"tier":"gold"}, ...]` and a computed capacity.
- **shows** are an event on a screen at a time, with language and format; **show_prices** has one price per tier of that screen.

### "Two shows cannot overlap on one screen" belongs in the database

An application check races. Postgres can enforce it with an **exclusion constraint**:

```sql
CREATE EXTENSION IF NOT EXISTS btree_gist;

ALTER TABLE shows ADD CONSTRAINT shows_no_overlap
  EXCLUDE USING gist (
    screen_id WITH =,
    tstzrange(starts_at, ends_at) WITH &&     -- half-open: back-to-back is allowed
  );
```

`ends_at = starts_at + event duration` is **stored** so the constraint can see it. A violation (`23P01`) maps to `409 screen_busy`. No amount of concurrent requests can sneak two shows into the same slot.

### Price tiers must match the layout exactly

When creating a show, the prices must cover **exactly** the tiers present in the screen's layout: none missing, none invented. Insert the show and its prices in **one SQL statement** (a CTE) so you can never have a show without prices.

### The trust model (BookMyShow style)

> eventX is the gatekeeper. A partner can **prepare** things; nothing becomes public or sellable until eventX has reviewed it.

- `venues` and live `events` have `status`: `pending | approved | rejected` plus a review note.
- Partner-created rows start `pending`; admin-created rows start `approved`.
- While pending: invisible to the public (every public query filters `status='approved'`), screens may be built, **shows cannot be created** by anyone. One SQL invariant in `CreateShow` requires both the event *and* the venue to be approved.
- Admin endpoints: `GET /admin/reviews/{venues|events}?status=` and `POST .../{id}` with `{approve, note}`. Rejection requires a reason; a second admin gets `409 not_pending`.

**Consent for live events.** An organiser cannot just put their concert on someone's screen, and a venue cannot list someone's concert. The organiser sends a **hosting request** (screen, time, prices); the venue owner approves or declines; approval creates the show and prices in one statement (lock the request, insert show, insert prices, mark approved). A busy screen → `409 screen_busy` and the request stays pending.

**Permissions live in SQL.** Ownership checks are done by passing an `owner` parameter into the query (`NULL` means admin). A request for someone else's venue matches zero rows and returns `404`, so ids are never leaked. If no principal is available the query fails closed.

### Caching without hurting yourself

Reads are public and heavy, so cache them in Redis using **cache-aside** as a *decorator* around the store (handlers do not change):

```go
func (c *Cached) GetEvent(ctx context.Context, id uuid.UUID) (Event, error) {
    key := "catalog:v1:event:" + id.String()
    if ev, ok := c.cache.Get(ctx, key); ok { return ev, nil }
    v, err, _ := c.group.Do(key, func() (any, error) {   // singleflight
        ev, err := c.inner.GetEvent(ctx, id)
        if err == nil { c.cache.Set(ctx, key, ev, ttlWithJitter(5*time.Minute)) }
        return ev, err
    })
    ...
}
```

Four protections, each against a real failure:

| Protection | Stops |
|---|---|
| **singleflight** | cache stampede: 1,000 requests for one cold key cause 1,000 database reads. Now one. |
| **TTL jitter** | everything expiring in the same second |
| **negative caching** | "not found" answers cached briefly so random-id scanners cannot hammer the database |
| **circuit breaker** around Redis | a *slow* Redis (not a dead one) making every request wait for its timeout. After 5 consecutive failures, skip Redis for 5 seconds, then probe once |

Keys are **versioned** (`catalog:v1:`): bump the prefix when the cached shape changes.

!!! warning "Invalidate after commit, then once more"
    Write → commit → delete the key. A racing reader can write the *old* value back between your commit and your delete, so we do a second delayed `DELETE` (1 second later). A review decision also invalidates the event/venue key, because "not found" is negative-cached: without it an approved event stays 404 for minutes.

!!! note "Honest limits"
    `singleflight` is per process, so N replicas can cause up to N loads. If Redis is down, invalidations are skipped and entries live until their TTL. Write these trade-offs down; knowing them is the engineering.

## Build it

1. Migrations: cities, venues (`status`, `partner_id`, `city_id`), screens (JSONB layout + capacity), events, shows with the exclusion constraint, show_prices, hosting_requests (with a **partial unique index**: one pending request per event+screen+start).
2. The `layout` package: parse, validate (row names unique, 1 to N seats, known tiers), compute capacity. Unit-test it hard; every layout comes through here.
3. Handlers grouped by area (`cities.go`, `events.go`, `venues.go`, `shows.go`, `hosting.go`, `reviews.go`), all using `respond.go` and a shared `slot.go` that validates show slots.
4. `RequireAuth`/`RequireRole` middleware that verifies JWTs with the **public key** and puts the principal in the context.
5. The cached decorator, then run the stampede test: 100 goroutines, one cold key, assert the inner store was called once.

## Prove it

- Overlapping shows on one screen: `409`; back-to-back: `201`.
- A partner cannot approve their own venue; nothing pending is publicly visible; approving makes it visible **immediately** (cache invalidation).
- Direct `POST /events/{id}/shows` by a venue owner on someone else's live event is refused; the hosting-request flow works end to end.
- Prices missing a tier or naming an unknown tier: `422`.
- With Redis hanging, 50 requests finish in under 300 ms after the breaker opens.
- Mutation checks: remove singleflight → stampede test fails; remove the jitter → expiry-clustering test fails.

## Pitfalls

!!! warning "`/venues/mine` before `/venues/{id}`"
    With chi, register the fixed path first. Otherwise `mine` is parsed as an id. We hit this; the test caught it.

!!! warning "Do not return the owner's account id on public routes"
    `partner_id` leaked in a public `GET /venues/{id}` until a review caught it. Public DTOs should be allow-lists, not "the row minus a few fields".

## Exercises

1. Add a turnaround buffer: shows on a screen must be at least 15 minutes apart. Do it in the constraint, not the handler.
2. Design **show cancellation**: what must happen to booking's orders for that show? (This is the first step toward the refunds chapter in "What next".)
3. Auto-expire hosting requests when their start time passes. Where should the job run, and is lazy expiry enough?
