Title: The API gateway
Part: Platform
Time: 3 hours
Summary: One public door: a route allow-list, hardened paths and headers, the trusted-proxy rule for client IPs, and rate limits that degrade gracefully.

## Goal

Everything from the internet enters through `gateway :8000`. New backend routes are **private by default**, and a hostile client cannot forge an IP, an internal token or a path trick.

## The idea

### Why a gateway

Without it, each service must implement rate limiting, request ids, body limits and path hygiene, and the browser needs to know every service address. A gateway centralises the *edge* concerns. It deliberately does **not** verify JWTs: each service still verifies its own tokens, so there is no single point of trust.

### Default deny: the route table

```go
var routes = []route{
    {prefix: "/auth/",    target: authURL,    strip: ""},          // path kept
    {prefix: "/catalog/", target: catalogURL, strip: "/catalog"},  // prefix stripped
    {prefix: "/booking/", target: bookingURL, strip: "/booking"},
    {prefix: "/payment/payments", target: paymentURL, rewrite: "/payments"},
    {exact: "POST /webhooks/razorpay", target: paymentURL},
}
```

Anything not in the table is `404` JSON. A new endpoint added to a backend is unreachable from the internet until someone deliberately adds it. `/internal`, `/healthz`, `/readyz`, `/metrics` and `/debug` under catalog and booking are blocked **even though the backends guard them too** (defence in depth).

### Path hygiene, once, at the edge

Reject ambiguous paths with `400`: `..`, `//`, `%2f`, `%2e`, `%5c`, a backslash, a NUL byte. The attack is *parser disagreement*: the gateway thinks the path is `/catalog/x`, the backend decodes it to `/internal/...`.

### Headers: what the client may and may not say

- **Strip** client-supplied `X-Internal-Token`, `X-Real-IP`, `X-Client-IP`.
- **Replace** (never append) `X-Forwarded-For` with the resolved client address.
- Accept `X-Request-Id` only if it is boring (≤ 64 chars of `[A-Za-z0-9_-]`); otherwise generate one. Forward it and echo it back.
- Body limit **1 MiB** (`Content-Length` *and* chunked). Upstream timeouts: dial 3 s, response header 15 s → `504`; refused or other → `502`, with the standard error JSON and **no internal addresses** in it.
- Never log query strings (they carry tokens and PII).

### Who is the client? The trust boundary

`X-Forwarded-For` is just a header; anyone can send `X-Forwarded-For: 1.2.3.4` and dodge a per-IP limit. Rule: **believe it only if the TCP peer is one of your own proxies** (`TRUSTED_PROXIES`, a list of CIDRs), and read it **from the right**, taking the first hop that is *not* a trusted proxy:

```go
func Resolve(peer netip.Addr, xff string, trusted []netip.Prefix) netip.Addr {
    if !contains(trusted, peer) { return peer }       // direct client: ignore the header entirely
    hops := split(xff)
    for i := len(hops) - 1; i >= 0; i-- {
        a, ok := parse(hops[i])
        if !ok { return peer }                         // garbage: distrust all of it
        if !contains(trusted, a) { return a }
    }
    return peer
}
```

IPv6 clients are rate-limited per **/64** (a single customer owns that whole range; limiting per address is meaningless).

!!! warning "A bug this fixed in `auth`"
    Auth keyed its per-IP login limits on the TCP peer. Behind any proxy, **every user shared one bucket**. The same `clientip` logic now lives in auth too (a copy, to avoid a shared module until a third service needs it).

### Rate limiting that degrades gracefully

A Redis **fixed window** per client: `INCR key`; `EXPIRE` on first hit (Lua script, atomic). Three buckets:

| Bucket | Default per minute | Why separate |
|---|---|---|
| global | 600 | general abuse |
| writes (POST/PUT/DELETE) | 120 on top | cheap reads should not use up write budget |
| webhooks | 600, **own bucket** | a busy client must never starve Razorpay |

Over the limit: `429` with `Retry-After`. **Redis down**: fall back to per-process counters (limits become ~N× looser with N replicas, but never "deny everyone" nor "allow everything"), log one line per 30 s, and count it in `eventx_gateway_limiter_fallback_total`. Redis calls use a 50 ms timeout.

### Proxying with the standard library

`httputil.ReverseProxy` with a `Rewrite` function (not the older `Director`) lets you set the target, strip prefixes, drop and add headers explicitly. Webhook bodies pass byte for byte, so the signature stays valid.

## Build it

1. `internal/clientip` with table-driven tests (spoofing, ordering, IPv6, garbage).
2. `internal/limiter`: the Lua script, `Local` fallback, `Fallback` wrapper.
3. `internal/gateway`: route table, `safePath`, header sanitising, `ReverseProxy`, access log (path, route, status, bytes, duration, client ip), error handler mapping timeouts to 504 and everything else to 502.
4. `cmd/server`: env (`AUTH_URL`, `CATALOG_URL`, `BOOKING_URL`, `PAYMENT_URL`, `REDIS_URL`, `TRUSTED_PROXIES`, `RATE_*`, `MAX_BODY_BYTES`, `PORT=8000`, `METRICS_PORT=9100`).
5. Point the frontend rewrite at it: `GATEWAY_URL`. Restart `pnpm dev`.
6. In the dev runner give the gateway an env **whitelist**: never `INTERNAL_TOKEN`, database URLs or JWT material.

## Prove it

- Matrix: `GET /internal/x` through any prefix → `404`; `/catalog/../auth/me` → `400`; `/booking/%2e%2e/` → `400`.
- A client-sent `X-Internal-Token` never reaches a backend.
- Rotating spoofed `X-Forwarded-For` values does **not** bypass the limit (direct peer is not trusted).
- Webhook through the gateway: unsigned → `401` from payment, valid body unchanged.
- Backend stopped → `502`; slow backend → `504`; Redis stopped → still limited, counter increments.
- 2 MiB body → `413`.

## Exercises

1. Add per-**user** limits (extract the `sub` from an already-verified token). What do you do about NAT-ed offices sharing one IP?
2. Add retries for idempotent `GET`s to a second replica. What must you never retry?
3. List what a CDN or ingress (TLS, HSTS, security headers) adds on top of this gateway.
