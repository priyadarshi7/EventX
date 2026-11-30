// Package rpc is the gRPC kit every eventX service shares, the counterpart of libs/obs for HTTP.
//
// Server side (NewServer): every call is authenticated with the shared service token, carries a
// request id into the context (so logs and outbox events line up with the HTTP request that
// started it), is measured (rate, errors, duration), and a panic becomes INTERNAL instead of a
// dead process.
//
// Client side (Dial): attaches the token and the request id, and gives every call a deadline
// even when the caller forgot, because a call without a deadline can hang forever.
//
// Transport is plaintext inside the dev machine. In production the pod network must be
// mutually authenticated (mTLS from the mesh or credentials passed to Dial/NewServer): the
// token proves WHICH service is calling, TLS keeps it from being read or replayed on the wire.
package rpc

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime/debug"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/priyadarshi7/eventx/libs/obs"
)

const (
	// TokenKey is the metadata key carrying the shared service token (gRPC lower-cases keys).
	TokenKey = "x-internal-token"
	// RequestIDKey carries the request id across the call.
	RequestIDKey = "x-request-id"
	// ErrorDomain scopes ErrorInfo reasons to eventX.
	ErrorDomain = "eventx"
	// DefaultDeadline applies to client calls whose context has no deadline.
	DefaultDeadline = 5 * time.Second
)

var (
	calls = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_grpc_requests_total",
		Help: "gRPC calls handled, by service, method and status code.",
	}, []string{"service", "method", "code"})

	latency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "eventx_grpc_request_duration_seconds",
		Help:    "Time to answer a gRPC call.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
	}, []string{"service", "method"})
)

// NewServer builds a gRPC server that refuses every call without the service token. An empty
// token is a configuration error, not "no authentication": the process must not start open.
func NewServer(service, token string, opts ...grpc.ServerOption) (*grpc.Server, error) {
	if token == "" {
		return nil, errors.New("rpc: INTERNAL_TOKEN is empty; refusing to serve an unauthenticated service API")
	}
	chain := grpc.ChainUnaryInterceptor(
		metricsInterceptor(service), // outermost: measures everything, including rejected calls
		recoverInterceptor(),
		requestIDInterceptor(),
		tokenInterceptor(token),
	)
	srv := grpc.NewServer(append([]grpc.ServerOption{chain}, opts...)...)
	// The standard health service lets Kubernetes and grpc_health_probe ask "are you serving?".
	healthpb.RegisterHealthServer(srv, health.NewServer())
	return srv, nil
}

// Listen binds the gRPC port. Do it at startup, synchronously, so a busy port fails the process
// immediately instead of being a log line nobody reads while the service looks healthy.
func Listen(addr string) (net.Listener, error) {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("grpc listen %s: %w", addr, err)
	}
	slog.Info("grpc listening", "addr", lis.Addr().String())
	return lis, nil
}

// Serve serves on lis and blocks until ctx is cancelled, then stops gracefully (in-flight calls
// finish, up to grace) before forcing the rest.
func Serve(ctx context.Context, srv *grpc.Server, lis net.Listener, grace time.Duration) error {
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(lis) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	done := make(chan struct{})
	go func() { srv.GracefulStop(); close(done) }()
	select {
	case <-done:
	case <-time.After(grace):
		srv.Stop()
	}
	return nil
}

func method(full string) string {
	// "/eventx.booking.v1.BookingInternal/ConfirmOrder" -> "BookingInternal/ConfirmOrder"
	for i := len(full) - 1; i >= 0; i-- {
		if full[i] == '/' {
			for j := i - 1; j >= 0; j-- {
				if full[j] == '.' || full[j] == '/' {
					return full[j+1:]
				}
			}
		}
	}
	return full
}

func metricsInterceptor(service string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := h(ctx, req)
		m := method(info.FullMethod)
		calls.WithLabelValues(service, m, status.Code(err).String()).Inc()
		latency.WithLabelValues(service, m).Observe(time.Since(start).Seconds())
		return resp, err
	}
}

func recoverInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("grpc handler panicked", "method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "internal error") // never leak the panic text
			}
		}()
		return h(ctx, req)
	}
}

func requestIDInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		id := ""
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if v := md.Get(RequestIDKey); len(v) > 0 && obs.ValidRequestID(v[0]) {
				id = v[0]
			}
		}
		if id == "" {
			id = obs.NewRequestID()
		}
		return h(obs.WithRequestID(ctx, id), req)
	}
}

func tokenInterceptor(want string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		got := ""
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if v := md.Get(TokenKey); len(v) > 0 {
				got = v[0]
			}
		}
		// Constant-time compare: the answer time must not leak how much of the secret matched.
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			return nil, status.Error(codes.Unauthenticated, "missing or invalid service token")
		}
		return h(ctx, req)
	}
}

// Dial returns a client connection that attaches the token and request id to every call and
// applies DefaultDeadline when the caller set none. grpc.NewClient connects lazily and
// reconnects by itself, so an unreachable peer is a per-call UNAVAILABLE, not a startup failure.
func Dial(addr, token string, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if addr == "" {
		return nil, errors.New("rpc: empty address")
	}
	base := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()), // dev; production passes mTLS credentials in opts
		grpc.WithChainUnaryInterceptor(clientInterceptor(token)),
	}
	return grpc.NewClient(addr, append(base, opts...)...)
}

func clientInterceptor(token string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if _, has := ctx.Deadline(); !has {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, DefaultDeadline)
			defer cancel()
		}
		pairs := []string{TokenKey, token}
		if id := obs.RequestID(ctx); id != "" {
			pairs = append(pairs, RequestIDKey, id)
		}
		return invoker(metadata.AppendToOutgoingContext(ctx, pairs...), method, req, reply, cc, opts...)
	}
}

// Error builds a gRPC status carrying a machine-readable reason (ErrorInfo), so callers branch on
// the reason ("HOLD_EXPIRED"), never on message text.
func Error(code codes.Code, reason, msg string) error {
	st := status.New(code, msg)
	if withInfo, err := st.WithDetails(&errdetails.ErrorInfo{Reason: reason, Domain: ErrorDomain}); err == nil {
		st = withInfo
	}
	return st.Err()
}

// Reason extracts the ErrorInfo reason of err, or "" when there is none.
func Reason(err error) string {
	st, ok := status.FromError(err)
	if !ok {
		return ""
	}
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			return info.GetReason()
		}
	}
	return ""
}

// Code is status.Code(err) for readability at call sites.
func Code(err error) codes.Code { return status.Code(err) }
