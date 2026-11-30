Title: Observability: metrics, alerts, tracing a request
Part: Platform
Time: 4 hours
Summary: Instrument every service the same way, expose the business signals that matter, alert on symptoms, and follow one request across Kafka.

## Goal

You can answer "is it working, and if not, where?" in under a minute, and the system tells you before customers do.

## The idea

### Metrics, logs, traces

| Signal | Answers | Cost |
|---|---|---|
| **Metrics** (numbers over time) | *is something wrong?* how much? | cheap, aggregate |
| **Logs** (events) | *what exactly happened?* | per event |
| **Traces** (timed spans per hop) | *where did the time go?* | per request; **not built yet** |

We built metrics and **request-id log correlation**. Traces (OpenTelemetry) are the next step.

### The shared module

Five services need the same HTTP middleware, which is why `libs/obs` exists (wired in with `replace ../../libs/obs` in each `go.mod`). `obs.Middleware("booking")`, outermost on the router, records:

- `eventx_http_requests_total{service,method,route,status}`
- `eventx_http_request_duration_seconds` (histogram)
- `eventx_http_in_flight_requests`

!!! warning "Cardinality: the way metrics systems die"
    Every distinct label combination is a separate time series that costs memory forever. The `route` label is the router **pattern** (`/orders/{id}`), never the raw path. Unmatched requests collapse to `unmatched`, or a scanner requesting a million random URLs creates a million series. The same goes for user ids or order ids as labels: never.

### RED, and what to alert on

For every service: **R**ate (requests/s), **E**rrors (5xx ratio), **D**uration (p95 latency). Alert on **symptoms users feel**, not causes:

| Alert | Condition | Why |
|---|---|---|
| ServiceDown | `up == 0` for 1 m | |
| HighErrorRate | 5xx > 5% for 5 m | |
| SlowRequests | p95 > 1 s for 5 m | |
| **OutboxStuck** | oldest pending event > 60 s | events are not leaving booking |
| OutboxPublishFailing | publish failures rising | Kafka unreachable |
| **PaymentsUnsettled** | paid/refund_pending older than 5 m > 0 | **customers paid and are waiting** |
| ConsumerLagHigh / NotCatchingUp | lag growing | notification is behind |
| TicketsSlow | p95 confirm→email > 60 s | |
| RateLimiterDegraded | Redis fallback counter rising | |

Every alert's annotation says **what to check first**, because the person reading it at 3 a.m. should not have to think.

!!! note "Later changed"
    With Debezium (chapter 21) the two outbox alerts apply only to `OUTBOX_PUBLISHER=poll`; the `Cdc*` alerts take over.

!!! note "Why alert on the *age* of the oldest outbox event, not the backlog size?"
    A backlog of 500 during a flash sale that drains in seconds is healthy. A backlog of **one** that has been stuck for 10 minutes is an outage for that customer. Age measures harm; size measures traffic.

### Scrape-time collectors

Domain metrics are **computed when Prometheus asks** (a custom collector querying the database), not incremented by the component they describe:

```go
func (c *backlogCollector) Collect(ch chan<- prometheus.Metric) {
    pending, oldestSeconds := c.queryOutboxStats()     // SELECT count(*), extract(epoch from now()-min(created_at)) ...
    ch <- prometheus.MustNewConstMetric(pendingDesc, prometheus.GaugeValue, pending)
    ch <- prometheus.MustNewConstMetric(oldestDesc,  prometheus.GaugeValue, oldestSeconds)
}
```

Reason: if the relay is dead, a counter the *relay* updates stops moving and looks healthy. A measurement taken by someone else keeps being correct. The same pattern gives `eventx_payments_unsettled{status}` and `eventx_consumer_group_lag` (asked of the brokers at scrape time).

### Request ids across async hops

```
browser -> gateway: generates X-Request-Id
        -> booking: puts it in ctx -> outbox_events.request_id (migration 000006)
        -> Kafka header + envelope field
        -> notification: back into ctx -> every log line carries it
payment -> booking: forwards the id on its calls (a webhook's id ends up on the "ticket sent" line)
```

One `grep rid=abc123` across all service logs shows a customer action from click to email. Background work (sweeper, reconciler) sends **no** id rather than inventing one that could be mistaken for a real request.

### Expose metrics safely

`/metrics` on each service port, but on the gateway a **separate port (9100)**: the gateway's public port is internet-reachable, and metrics would leak internals. In production, network policy lets only the scraper reach `/metrics`.

## Build it

1. `libs/obs`: middleware, request id (validate / generate / context helpers), a `/metrics` handler. Unit-test route labels and that scanner traffic collapses.
2. Wire into every service (`go mod tidy` in each after adding the `replace`, or builds fail on a missing `go.sum`).
3. Domain collectors: booking outbox, payment unsettled, notification outcomes + ticket-delay histogram + lag (franz-go `kadm`), gateway fallback counter.
4. `deploy/docker-compose.yml`: add Prometheus (`:9090`, 7-day retention, `extra_hosts: host.docker.internal:host-gateway` to scrape services on the host) and Grafana (`:3001`, admin/admin **dev only**).
5. `deploy/observability/prometheus.yml` (scrape jobs), `alerts.yml` (the rules above, `promtool check rules` to validate), Grafana provisioning for the datasource and a dashboard JSON (15 panels: RED per service, slowest routes, gateway status codes, order funnel, outbox, ticket delay, lag, unsettled payments, up, goroutines/memory).
6. Optional: generate the dashboard JSON from a small Python script instead of hand-editing 2,000 lines.

## Prove it: the alert drill

An alert you have never seen fire is a hope, not a control. Rehearse:

1. Stop Kafka. Place an order. It still returns `201`.
2. Watch `eventx_outbox_oldest_pending_seconds` climb. `OutboxStuck` goes *pending*, then *firing* after about 2 minutes.
3. Start Kafka. The backlog drains in under a minute; the alert clears. (`OutboxPublishFailing` lingers a few minutes because its window looks back 5 m. That is expected.)
4. Trace one request: place an order with `-H "X-Request-Id: trace-demo-1"`, confirm it, then `grep trace-demo-1` the logs of gateway, booking and notification and `SELECT request_id FROM outbox_events`.

## Gaps (know them)

- **No traces**: logs correlate, but you cannot see latency per hop. Add OpenTelemetry.
- **No Alertmanager**: alerts show in the Prometheus UI; nothing emails or pages anyone.
- **Plain-text logs per process**: production ships JSON to a log store (Loki/ELK).
- **No SLOs/error budgets**, **default Grafana password** (dev only).

## Exercises

1. Add an SLO: 99.5% of `POST /orders` succeed over 30 days. Write the burn-rate alert.
2. Add a histogram of seat-hold-to-payment time. What does a long tail tell the product team?
3. Add Alertmanager with an email receiver using the SMTP settings you already have.
