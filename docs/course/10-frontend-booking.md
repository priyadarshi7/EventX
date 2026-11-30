Title: Frontend II: seat map, holds, partner and admin consoles
Part: Frontend
Time: 5 hours
Summary: A live, keyboard-accessible seat map; safe idempotency keys; a server-clock countdown; and role-gated consoles.

## Goal

A user selects seats on a live map, holds them (with the right retry behaviour), and sees an honest countdown. Partners and admins get consoles to manage venues, screens, shows and reviews.

## The idea

### Two sources meet on the seat label

The catalog gives the **layout** (rows, seat counts, tiers, prices), fetched server-side and cached. Booking gives **availability** (`id`, `status`), fetched by the browser from `/api/booking/shows/{id}/seats`. They meet on the label (`"A1"`). The total shown to the user is a **preview**: the server recomputes it from its own prices at order time.

### Pure logic, thin components

Everything with rules goes into `src/lib/seatmap.ts` as pure functions with unit tests: build the grid from the layout, toggle a seat with the 10-seat cap, `reconcile()` when someone else takes a seat you selected, total in integer paise, tier colour ranks, and the polling backoff delay. The component only renders.

### Polling that behaves

`use-seats.ts` polls every 5 seconds, with rules that each prevent a real bug:

- **One request at a time** (an in-flight guard; without it a slow response causes overlapping requests).
- **Exponential backoff** on errors up to 30 s.
- **Paused when the tab is hidden**, refreshed on return.
- **Keeps the old seats on error** and shows a banner (a blank screen is worse than slightly stale).
- Stops on `show_not_found`; retries on `catalog_unavailable`.

Availability can be ~1.5 s stale, so a `409 seats_unavailable` at hold time is **normal** and must be handled gracefully: refresh the map and keep what is still free.

### Keyboard accessibility with a roving tabindex

~100 seat buttons must not be 100 tab stops. The grid is **one** tab stop; arrow keys, Home and End move focus (clamped to shorter rows). Unavailable seats use `aria-disabled` (focusable and announced, but not selectable), not `disabled`. `moveFocus` is a pure function with tests.

### The idempotency key lifetime (subtle, important)

```
one key per INTENT (show + sorted seat ids), stored in sessionStorage

network error / 5xx / 503 / 429  -> outcome unknown -> REUSE the key on retry
201 / 409 / any other 4xx        -> definite answer  -> FORGET the key
```

Reuse on unknown outcome means a lost response, a refresh or a double-click can never create a second hold. Forget on a definite answer so *cancel, then reselect* is a fresh order (a reused key would replay the cancelled one). The server rejects the same key with different seats (`422`), which is why the key is tied to the seat set.

### The sign-in round trip

Selection is saved per show in `sessionStorage`; an anonymous user clicking Continue goes to `/login?next=...`, and on return the saved seats are restored and **re-checked against live availability**. If the session is lost mid-hold (`401` after a failed refresh) they go back to login with `next`.

### An honest countdown

`orders/[id]` shows the hold timer using the **server's clock**: compute skew from the `Date` response header and add 999 ms so any error shows *less* time, never more. It flips to "expired" locally at `expires_at` (the server sweeper lags ~30 s). A foreign order and a missing one both read "not found", matching the server.

## Build it

1. `seatmap.ts` with tests first (grid, toggle cap, reconcile, total, moveFocus, backoff).
2. `use-seats.ts` and `seat-picker.tsx`. Component tests in jsdom (`// @vitest-environment jsdom`) with fake backends that route by URL; treat `init.method` undefined *and* `"GET"` as GET.
3. `idempotency.ts` + `orders.ts`: `holdSeats()` implementing the key rules above.
4. Order page with countdown and cancel (handle `409` by re-reading the order).
5. `/orders` (my bookings) with cursor pagination.
6. **Partner console** (`/partner`): sidebar on desktop, tabs on phones; overview, venues, venue page (shows by day, screens), events, requests received/sent. Screen builder with templates and "add N rows of S seats in tier T" with a live coloured preview; validation mirrors the server's, which stays the authority. Use native `<dialog>` for modals (focus trap and Esc for free). Money parsed from digits to paise (no floats); typed date/time are India time converted to UTC.
7. **Admin console** (`/admin`): application queue, venue reviews, event reviews, partners (revoke), each with approve / reject-with-reason.
8. `RequireRole`: loading, redirect to sign-in with `?next=`, or a 403 panel. Remember: a **courtesy**, the backend checks every call.

!!! warning "A fresh role is not in your token yet"
    After an admin approves a partner application the user's token still says `user` for up to 15 minutes. The apply page shows "Approved: refresh my access", which calls refresh (reading the role from the database). Without it the user is sent to a 403 right after being approved.

!!! warning "Stale data under a new label"
    `useLoad` tags each result with the fetcher that produced it, so switching a tab never shows the previous tab's rows under the new heading, and superseded responses are dropped.

## Prove it

- 244+ client tests: seat logic, keyboard navigation, idempotency lifetime (**mutation-check**: remove the forget rule and two tests fail), clock skew (ignore the header and the skew test fails).
- Live flow: select 2 seats → hold → refresh the page mid-request (same order, no duplicate) → cancel → reselect (a new order).
- A 409 from a taken seat refreshes the map and keeps the remaining selection.

## Exercises

1. Add "best available N seats" auto-pick. Where does it live (pure function), and how do you handle holes in a row?
2. Add a visible warning at 60 seconds left. How do you make it announced to screen readers without spamming?
3. `/orders` does N catalog lookups per page for titles. Design snapshotting title and venue onto the order at booking time. What event carries it?
