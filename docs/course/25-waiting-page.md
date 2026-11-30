Title: The waiting page: polling a queue from the browser
Part: Scale
Time: 5 hours
Summary: A page that joins the queue, shows the buyer's place, opens the seats on their turn, and asks politely enough that a huge crowd does not become a second stampede.

## Goal

A buyer opens a queued show and everything else happens by itself: sign in, wait, see their position, choose seats on their turn. After this lesson the waiting room is usable from the web app.

## See it first

Restart booking and the gateway (both changed), then:

```bash
python scripts/run_service.py booking        # one terminal each
python scripts/run_service.py gateway
python scripts/run_service.py waitingroom
python scripts/queue_admin.py on http://localhost:3000/<city>/shows/<show id>
```

Chapter 26 adds an admin screen that replaces the last command.

Open that show page as a signed-in buyer. You see the waiting room count down, then your place, then the seats with a timer. Finish with `queue_admin.py off <same address>`: the queue covers every show of the event.

## The flow

```
open the show  ->  GET seats  ->  403 admission_required  ->  waiting room
                                                                |  join, then ask again and again
seats + timer  <-  GET seats with the pass  <-  "admitted" + pass
```

The page does not ask "is there a queue?" first. It tries the seats, and **the refusal is the signal**. For the usual show with no queue, nothing extra happens.

## The ideas

### 1. Polling, not a live connection

A WebSocket would push each change, but 200,000 of them are 200,000 open connections to hold, balance and reconnect. Asking again every few seconds needs nothing new: any copy of the service can answer, and every proxy understands it. A position that is a few seconds old does no harm.

### 2. The server sets the pace

Each answer carries `poll_after_seconds`: up to 30 far back, 2 near the front. Under strain, the server can slow every page down without a new release.

### 3. Jitter

Near the sale start every page in the lobby is told "3 seconds", so they would all return in the same instant. The page adds a random bit:

```ts
delay = base * (1 + random * 0.2) + random * 1000   // capped
```

The cap matters: it must stay far below the 2 minutes after which the queue treats a buyer as gone.

### 4. Stop what you no longer need

While a buyer waits, the page asks the seat map **nothing**. One refusal, then silence until admitted. A queue that still let every waiting page poll the 119 KB map would not protect anything.

### 5. Keep asking when hidden

The seat map stops polling in a hidden tab, to save work. The queue must **not**: asking is how it knows the buyer is still there. Same browser event, opposite rule, because the request means something different.

Browsers slow timers in hidden tabs (to about once a minute at worst, still within the limit), and a phone may freeze the page entirely. So the page says to keep it open, asks at once on return, and puts the position in the tab title.

### 6. Back off, and keep what you know

On errors the delay doubles up to about 30 seconds. The last position stays on screen with "your place is kept", which is true: it lives in Redis, not in the page.

The same goes if booking refuses a fresh pass (say, mismatched keys): retry, more slowly each time. Without that, "admitted, refused, admitted" is an endless fast loop.

### 7. Never rejoin without asking

Arriving joins by itself. Losing a turn does not: rejoining means the back of the line, so the buyer presses the button. To remember that a turn happened across a reload, the page keeps the expired pass.

### 8. The pass survives a reload

It is kept in `sessionStorage`, so refreshing during a queue outage does not cost the turn. This is acceptable for the pass and not for the login token: the pass is useless without the same account's login, and lasts minutes.

### 9. The order must not depend on the map

The order page used to read the seat map to turn seat ids into names. On a queued show that map closes when the turn ends, so a paid ticket would have lost its seat names. Now `GET /orders/{id}` returns `seat_labels`: **a record should be able to describe itself.**

## The gateway

Only two routes are public:

| Public | Reaches |
|---|---|
| `POST /queue/queues/{event}/join` | waiting room |
| `GET /queue/queues/{event}/me` | waiting room |

Switching queues on and off is not routed. The two routes have **their own rate limit** (`RATE_QUEUE_PER_MIN`, 1200 per address): waiting must not use up the budget for buying.

!!! warning "Many buyers, one address"
    A mobile network or office can put thousands of people behind one IP address. At 2 questions a minute each, 1200 covers 600 of them. A large sale needs a higher limit, or one counted per account.

## Testing it

```bash
cd web && pnpm test
cd services/gateway && go test ./...
```

The page tests run the real components against a fake booking and queue, with a fake clock, so an hour of waiting takes milliseconds: joining, hidden tabs, backoff, the cap, expiry, rejoining.

## What can go wrong

- **The page is closed or frozen** when the turn comes: the place is dropped.
- **Two tabs:** same account, same place; the second adds requests, nothing else.
- **The queue is switched off:** the next answer is `no_queue` and the page opens the seats.
- **Booking is older than the page:** the ticket shows `…` instead of seat names. Deploy the backend first.

## Try it

!!! try "Pause in a hidden tab"
    In `web/src/lib/use-queue.ts`, return early from `tick` when the tab is hidden. Predict which test fails, then think what a buyer would experience.

!!! try "Remove the jitter"
    Make `pollDelayMs` return only the base. Draw the requests per second arriving from 10,000 lobby pages told "wait 3 seconds".

## Check yourself

1. Why is polling a reasonable choice here, and when would a push connection be worth it?
2. Why does the seat map stop in a hidden tab while the queue continues?
3. What stops a buyer's page from looping quickly if booking rejects its pass?
4. Why do the queue routes have their own rate limit?
