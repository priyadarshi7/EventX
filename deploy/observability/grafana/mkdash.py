"""Generate the Grafana dashboard. Edit this file, not the JSON.

    python deploy/observability/grafana/mkdash.py

Grafana (docker compose) picks up the new file within a few seconds.
"""
import json
import pathlib

ds = {"type": "prometheus", "uid": "prometheus"}
RETRY = 'group=~".*[.]retry-.*"'
NOT_RETRY = 'group!~".*[.]retry-.*"'


def panel(i, title, exprs, x, y, w=8, h=7, unit="short", desc="", kind="timeseries"):
    return {
        "id": i, "type": kind, "title": title, "description": desc, "datasource": ds,
        "gridPos": {"x": x, "y": y, "w": w, "h": h},
        "fieldConfig": {"defaults": {"unit": unit}, "overrides": []},
        "targets": [{"refId": chr(65 + n), "expr": e, "legendFormat": legend, "datasource": ds} for n, (e, legend) in enumerate(exprs)],
    }


def row(i, title, y):
    return {"id": i, "type": "row", "title": title, "gridPos": {"x": 0, "y": y, "w": 24, "h": 1}, "collapsed": False, "panels": []}


P = [row(100, "Customer-facing health (RED)", 0)]
P.append(panel(1, "Requests per second", [('sum by (service) (rate(eventx_http_requests_total[1m]))', "{{service}}")], 0, 1, unit="reqps", desc="Traffic per service."))
P.append(panel(2, "5xx error ratio", [('sum by (service) (rate(eventx_http_requests_total{status=~"5.."}[5m])) / sum by (service) (rate(eventx_http_requests_total[5m]))', "{{service}}")], 8, 1, unit="percentunit", desc="Share of requests failing on the server side. Alert above 5%."))
P.append(panel(3, "p95 latency", [('histogram_quantile(0.95, sum by (le, service) (rate(eventx_http_request_duration_seconds_bucket[5m])))', "{{service}}")], 16, 1, unit="s", desc="95% of requests are faster than this."))
P.append(panel(4, "Slowest routes (p95)", [('topk(8, histogram_quantile(0.95, sum by (le, service, route) (rate(eventx_http_request_duration_seconds_bucket[5m]))))', "{{service}} {{route}}")], 0, 8, 12, unit="s"))
P.append(panel(5, "Gateway: status codes", [('sum by (status) (rate(eventx_http_requests_total{service="gateway"}[1m]))', "{{status}}")], 12, 8, 12, unit="reqps", desc="429 = rate limited, 502/504 = a backend is down or slow, 404 = not a public route."))

P.append(row(101, "Orders, events and tickets", 15))
P.append(panel(6, "Order lifecycle (events in the last 5 minutes)", [('max by (type) (eventx_outbox_events_recent)', "{{type}}")], 0, 16, desc="created, confirmed, cancelled, expired: the business funnel, read from the outbox table."))
P.append(panel(7, "Publishing delay", [('eventx_cdc_seconds_since_progress', "Debezium: seconds since progress"), ('eventx_outbox_oldest_pending_seconds', "polling relay: oldest unpublished (s)")], 8, 16, unit="s", desc="Healthy: under 30s (a heartbeat advances Debezium even with no orders). Growing means events are waiting."))
P.append(panel(8, "Ticket delay p50 / p95", [('histogram_quantile(0.5, sum by (le) (rate(eventx_ticket_delay_seconds_bucket[10m])))', "p50"), ('histogram_quantile(0.95, sum by (le) (rate(eventx_ticket_delay_seconds_bucket[10m])))', "p95")], 16, 16, unit="s", desc="Confirmation to ticket email accepted by the mail provider."))
P.append(panel(9, "Notification outcomes (per minute)", [('sum by (outcome) (rate(eventx_notification_events_total[5m])) * 60', "{{outcome}}")], 0, 23, desc="retry = a temporary failure being retried."))
P.append(panel(10, "Consumer lag", [('eventx_consumer_group_lag{%s}' % NOT_RETRY, "{{group}} / {{topic}}")], 8, 23, desc="Events waiting to be processed (retry topics are shown separately)."))
P.append(panel(11, "Payments waiting to settle (over 5 min)", [('eventx_payments_unsettled', "{{status}}"), ('eventx_payments_oldest_unsettled_seconds', "oldest (s)")], 16, 23, desc="Customers who paid and are still waiting. Should be 0."))

P.append(row(105, "Booking saga", 64))
P.append(panel(22, "Sagas by state", [('eventx_sagas', "{{state}}")], 0, 65, 12, desc="Where every order is. 'refunding' should drain."))
P.append(panel(23, "Refunds ordered but not settled", [('eventx_saga_refunds_pending', "pending"), ('eventx_saga_refunds_stuck', "stuck")], 12, 65, 6, desc="Stuck = failed so often that a person must look."))
P.append(panel(24, "Age of the oldest unsettled refund", [('eventx_saga_oldest_refund_seconds', "seconds")], 18, 65, 6, unit="s", desc="How long a customer has been waiting for money."))

P.append(row(106, "Change data capture", 72))
P.append(panel(25, "Replication slot: log behind and log kept", [('eventx_cdc_slot_lag_bytes', "not yet confirmed"), ('eventx_cdc_slot_retained_bytes', "kept on disk")], 0, 73, 16, unit="bytes", desc="Both should stay small. Kept on disk reaching max_slot_wal_keep_size (2 GB) loses the slot."))
P.append(panel(26, "Slot present / reading", [('eventx_cdc_slot_present', "present"), ('eventx_cdc_slot_active', "reading"), ('eventx_cdc_slot_lost', "lost")], 16, 73, 8, kind="stat", desc="present and reading should be 1, lost 0."))

P.append(row(107, "Waiting room", 79))
# Queue gauges describe shared Redis, so every copy reports the same: max, never sum.
P.append(panel(27, "Buyers waiting", [('max by (event) (eventx_waitingroom_waiting)', "{{event}}")], 0, 80, 8, desc="Places held, per event."))
P.append(panel(28, "Choosing seats now", [('max by (event) (eventx_waitingroom_admitted)', "{{event}}")], 8, 80, 8, desc="Turns running. At most about rate x minutes per turn."))
P.append(panel(29, "Let in vs chosen rate (per minute)", [
    ('sum by (event) (rate(eventx_waitingroom_admissions_total[1m])) * 60', "{{event}} let in"),
    ('max by (event) (eventx_waitingroom_admit_per_minute)', "{{event}} chosen rate"),
], 16, 80, 8, desc="The two lines should meet while people are waiting."))
P.append(panel(30, "Turns lost: buyer gone (per minute)", [('sum by (event) (rate(eventx_waitingroom_skipped_total[5m])) * 60', "{{event}}")], 0, 87, 8))
P.append(panel(31, "At booking's gate (per second)", [
    ('sum(rate(eventx_booking_passes_accepted_total[1m]))', "accepted"),
    ('sum by (reason) (rate(eventx_booking_gate_refusals_total[1m]))', "refused: {{reason}}"),
], 8, 87, 10, desc="no_pass is the crowd's first look; expired is normal; invalid or not_configured mean something is wrong."))
P.append(panel(32, "Ticket cap hits / gate lookup failures", [
    ('sum(increase(eventx_booking_ticket_limit_total[5m]))', "over the cap (5m)"),
    ('sum(increase(eventx_booking_gate_lookup_failures_total[5m]))', "lookup failed (5m)"),
], 18, 87, 6, desc="Lookup failures should be 0."))

P.append(row(103, "Failures: dead letters and retries", 30))
P.append(panel(16, "Dead letters pending", [('eventx_dead_letter_pending', "{{group}}")], 0, 31, 6, kind="stat", desc="Needs a human: cd libs/kafkax && go run ./cmd/dlq -group <group>. Should be 0."))
P.append(panel(17, "Dead letters close to expiry", [('eventx_dead_letter_expiring', "{{group}}")], 6, 31, 6, kind="stat", desc="Older than 75% of the retention: the broker will delete them unhandled."))
P.append(panel(18, "Waiting for a delayed retry", [('eventx_consumer_group_lag{%s}' % RETRY, "{{group}}")], 12, 31, 12, desc="Records parked while a dependency is down. Rises during an outage, drains afterwards."))
P.append(panel(19, "Consumer failures per minute", [
    ('sum by (group) (rate(eventx_consumer_retries_total[5m])) * 60', "{{group}} retried in place"),
    ('sum by (group, tier) (rate(eventx_consumer_delayed_total[5m])) * 60', "{{group}} parked {{tier}}"),
    ('sum by (group, reason) (rate(eventx_consumer_dead_lettered_total[5m])) * 60', "{{group}} dead-lettered: {{reason}}"),
], 0, 38, 24, h=6))

P.append(row(104, "Service-to-service (gRPC)", 44))
P.append(panel(20, "gRPC calls by status", [('sum by (service, code) (rate(eventx_grpc_requests_total[5m]))', "{{service}} {{code}}")], 0, 45, 12, unit="reqps", desc="NotFound and FailedPrecondition are answers; Unavailable, Internal and Unauthenticated are faults."))
P.append(panel(21, "gRPC p95 latency", [('histogram_quantile(0.95, sum by (le, service, method) (rate(eventx_grpc_request_duration_seconds_bucket[5m])))', "{{service}} {{method}}")], 12, 45, 12, unit="s"))

P.append(row(102, "Platform", 52))
P.append(panel(12, "Services up", [('up', "{{service}}")], 0, 53, kind="stat", h=5, desc="1 = scraped successfully."))
P.append(panel(13, "In-flight requests", [('sum by (service) (eventx_http_in_flight_requests)', "{{service}}")], 8, 53, h=5))
P.append(panel(14, "Rate limiter on per-process fallback", [('increase(eventx_gateway_limiter_fallback_total[5m])', "fallbacks")], 16, 53, h=5, desc="Non-zero means the gateway could not reach Redis."))
P.append(panel(15, "Go: goroutines and memory", [('go_goroutines', "goroutines {{service}}"), ('go_memstats_alloc_bytes / 1e6', "MB {{service}}")], 0, 58, 24, h=6, desc="A steady climb is a leak."))

dash = {"uid": "eventx-overview", "title": "eventX overview", "schemaVersion": 39, "version": 2, "refresh": "10s",
        "time": {"from": "now-30m", "to": "now"}, "tags": ["eventx"], "panels": P}
out = pathlib.Path(__file__).parent / "dashboards" / "eventx.json"
out.write_text(json.dumps(dash, indent=1) + "\n", encoding="utf-8", newline="\n")
print(f"wrote {out} ({sum(p['type'] != 'row' for p in P)} panels)")
