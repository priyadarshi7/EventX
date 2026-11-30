Title: gRPC between services
Part: Distributed systems
Time: 5 hours
Summary: Replace hand-written internal HTTP calls with typed contracts: protobuf, buf, status codes, deadlines, interceptors, and the one distinction that protects money.

## Goal

The three service-to-service calls (payment → booking, booking → catalog, notification → auth) go over gRPC with a shared, versioned contract. The public REST API does not change.

## The idea

### Why change something that works

The old internal calls were JSON over HTTP, and every side re-declared the shapes by hand:

| Problem with hand-written HTTP | What gRPC gives |
|---|---|
| client and server structs drift silently | one `.proto` file generates both |
| "which status means refund?" lives in comments | status codes and error reasons are part of the contract |
| forgetting a timeout hangs the caller | deadlines are built into every call |
| auth, logging, metrics copied per route | **interceptors** apply to every call |

Public clients (browsers, Razorpay) stay on REST/JSON through the gateway. gRPC is for services you control on both ends.

### Protocol Buffers in five minutes

A `.proto` file describes messages and services. Each field has a **number**, and the number (not the name) is what goes on the wire:

```protobuf
syntax = "proto3";
package eventx.booking.v1;

service BookingInternalService {
  rpc BeginPayment(BeginPaymentRequest) returns (BeginPaymentResponse);
  rpc ConfirmOrder(ConfirmOrderRequest) returns (ConfirmOrderResponse);
}

message ConfirmOrderRequest  { string order_id = 1; }
message ConfirmOrderResponse { Order order = 1; }

message Order {
  string id = 1;
  int64  total_paise = 5;                    // money is still an integer
  google.protobuf.Timestamp expires_at = 6;
  repeated string seat_ids = 7;
}
```

Evolution rules that let old and new versions run side by side during a rollout:

- **Add** fields with new numbers. Old code ignores unknown fields.
- **Never** reuse or renumber a field. Retire one with `reserved 4;`.
- Never change a field's type.
- Unset fields read as zero values, so "missing" and "0" look the same unless you use `optional`.
- Put `v1` in the package. A breaking change is a new package, served alongside the old one.

!!! note "One response message per RPC"
    `returns (Order)` is tempting. Wrap it (`ConfirmOrderResponse { Order order = 1; }`) so you can add fields to that response later without touching `Order` or other RPCs. `buf lint` enforces this, and it caught us on the first attempt.

### Status codes: verdict or failure?

This is the most important design decision in the chapter. Callers must tell **"the other side said no"** from **"I could not find out"**:

| Code | Meaning here | Payment does |
|---|---|---|
| `OK` | done | mark confirmed |
| `NOT_FOUND` | a definitive answer | order missing: refund |
| `FAILED_PRECONDITION` + reason `HOLD_EXPIRED` | definitive: seats gone | **refund** |
| `UNAVAILABLE`, `DEADLINE_EXCEEDED` | unknown outcome | keep the money, retry |
| `INTERNAL` | server bug | retry |
| `UNAUTHENTICATED` | our misconfiguration | retry, and alert |

A code alone is coarse, so errors carry a machine-readable **reason** in an `ErrorInfo` detail. Callers branch on the reason, never on message text:

```go
// server
return nil, rpc.Error(codes.FailedPrecondition, "HOLD_EXPIRED", "the hold lapsed")

// client
switch rpc.Code(err) {
case codes.NotFound:
    return ErrNotFound
case codes.FailedPrecondition:
    if rpc.Reason(err) == "HOLD_EXPIRED" { return ErrHoldExpired }
}
return fmt.Errorf("booking call failed: %w", err)   // NOT a verdict
```

The same rule protects the other two callers: only `NOT_FOUND` means "this user was deleted" (skip the ticket) or "this show does not exist" (remember it, and do not trip the circuit breaker).

### Deadlines

A call with no deadline can hang forever and take your goroutines with it. Every client call gets one: the shared interceptor applies a default (5 s) when the caller set none, and booking uses 3 s for catalog lookups. A deadline **travels with the call**, so the server stops working when the client has given up.

A deadline expiring means *unknown*: the server may have done the work. That is why `ConfirmOrder` is idempotent.

### Interceptors: middleware for RPCs

`libs/rpc` is the gRPC counterpart of `libs/obs`:

```
server:  metrics → recover → request id → token → your handler
client:  deadline → token + request id → network
```

- **Metrics** outermost, so rejected calls are counted too: `eventx_grpc_requests_total{service,method,code}`.
- **Recover**: a panic becomes `INTERNAL` with no detail, and the process survives.
- **Request id**: travels in metadata, validated on arrival, put in the context. The trace from chapter 15 keeps working across the new transport.
- **Token**: constant-time compare. `NewServer` **refuses to start** with an empty token, because "unset" must never mean "open".

!!! warning "A token is not transport security"
    These connections are plaintext, which is acceptable only on your laptop. In production use mutual TLS (a service mesh, or credentials passed to `Dial` and `NewServer`). The token says *who* is calling; TLS stops anyone reading or replaying it.

### Connections

`grpc.NewClient` connects lazily and reconnects by itself, so a peer that is down gives a per-call `UNAVAILABLE`, not a startup crash. One connection is shared by all calls (HTTP/2 multiplexes them). Behind a load balancer this matters: a single long-lived connection pins to one replica, so you need client-side balancing or a mesh.

## Build it

### 1. Tools

```bash
go install github.com/bufbuild/buf/cmd/buf@latest
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
```

`buf` replaces hand-written `protoc` commands and adds linting and breaking-change checks.

### 2. A module for the contract

```
libs/pb/
  go.mod
  buf.yaml                   lint + breaking rules
  buf.gen.yaml               which generators, where to write
  proto/eventx/<service>/v1/<service>.proto
  gen/...                    generated, committed, never edited
```

```bash
cd libs/pb
buf lint
buf generate
```

Each service adds it with a `replace` directive, as with `libs/obs`.

### 3. Servers

A server is a **thin adapter**: parse ids, call the existing store, map domain errors to codes, convert to proto. No business logic. Each service gets a second port (`GRPC_PORT`: catalog 9080, auth 9081, booking 9082), bound **synchronously** at startup so a port clash fails loudly.

### 4. Clients

Keep the existing Go interfaces (`Booking`, `Catalog`, `Users`) and swap only the implementation. Nothing in the payment state machine changed, which is the payoff for having put an interface at that seam.

### 5. Delete the old doors

Remove the `/internal` HTTP routes once callers have moved. Two ways to do one thing means two things to secure.

!!! warning "Rolling this out for real"
    We switched everything at once. With zero downtime you would deploy in this order: (1) servers serve **both** HTTP and gRPC, (2) move callers to gRPC, (3) remove the HTTP routes. Each step is separately deployable and reversible.

## Prove it

Use `bufconn`, an in-memory listener, so tests run the real interceptors without opening ports.

- No token, wrong token, empty token → `UNAUTHENTICATED`. A server without a token does not start.
- Each domain error gives the documented code and reason. Internal errors leak nothing.
- Client mapping: every non-verdict code (and a stopped server, and a slow server) is **never** mistaken for a verdict.
- The request id crosses the call; a hostile one is replaced. A panic gives `INTERNAL` and the next call works.
- A default deadline is applied; a caller's shorter one is kept.

Live: start everything, book and pay for a seat in a show nobody has opened yet (catalog call), confirm (booking call), get the ticket (auth call), then check:

```bash
curl -s localhost:8082/metrics | grep eventx_grpc_requests_total
```

## Debugging

- `Unauthenticated`: the two services have different `INTERNAL_TOKEN`s.
- `Unavailable ... connection refused`: wrong `*_GRPC_ADDR`, or the server is not running.
- `Unimplemented`: client and server were built from different protos.
- To call a method by hand, use `grpcurl` with `-import-path libs/pb/proto -proto <file>`, `-plaintext`, and `-H 'x-internal-token: ...'`. We do not enable server reflection.

## Known gaps

- No TLS between services yet.
- No automatic retries (callers already retry: reconciler, consumer, user). If you add a retry policy, only for idempotent methods.
- `buf breaking` is configured but nothing runs it; CI should compare against the main branch.
- Notification still reads event titles from catalog's public HTTP API.
- Only unary calls; no streaming.

## Exercises

1. Add `optional string phone = 4;` to `User`, regenerate, and show an old client still works against the new server.
2. Delete a field and run `buf breaking --against '.git#branch=main'`. Fix it with `reserved`.
3. Add a server-streaming RPC `WatchSeats(show_id)` that pushes seat changes. What would the gateway need to expose it to browsers?
4. Add mutual TLS with a local certificate authority. What changes in `Dial` and `NewServer`?
