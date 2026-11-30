package rpc

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/priyadarshi7/eventx/libs/obs"
)

// echo is a one-method service used to drive the interceptors without generated code.
// Its reply describes what the handler saw: "<request id>|<seconds left to the deadline>".
type echo struct{ panicOn string }

var echoDesc = grpc.ServiceDesc{
	ServiceName: "test.Echo",
	HandlerType: (*any)(nil),
	Methods: []grpc.MethodDesc{{
		MethodName: "Do",
		Handler: func(srv any, ctx context.Context, dec func(any) error, ic grpc.UnaryServerInterceptor) (any, error) {
			in := new(wrapperspb.StringValue)
			if err := dec(in); err != nil {
				return nil, err
			}
			h := func(ctx context.Context, req any) (any, error) {
				e := srv.(*echo)
				if req.(*wrapperspb.StringValue).GetValue() == e.panicOn {
					panic("secret internal detail")
				}
				left := -1.0
				if d, ok := ctx.Deadline(); ok {
					left = time.Until(d).Seconds()
				}
				return wrapperspb.String(obs.RequestID(ctx) + "|" + time.Duration(left*float64(time.Second)).String()), nil
			}
			if ic == nil {
				return h(ctx, in)
			}
			return ic(ctx, in, &grpc.UnaryServerInfo{Server: srv, FullMethod: "/test.Echo/Do"}, h)
		},
	}},
}

const tok = "secret-token"

func start(t *testing.T, svc string) *grpc.ClientConn {
	t.Helper()
	srv, err := NewServer(svc, tok)
	require.NoError(t, err)
	srv.RegisterService(&echoDesc, &echo{panicOn: "boom"})
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return dial(t, lis, tok)
}

func dial(t *testing.T, lis *bufconn.Listener, token string) *grpc.ClientConn {
	t.Helper()
	conn, err := Dial("passthrough:///bufnet", token,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func call(ctx context.Context, conn *grpc.ClientConn, arg string) (string, error) {
	out := new(wrapperspb.StringValue)
	err := conn.Invoke(ctx, "/test.Echo/Do", wrapperspb.String(arg), out)
	return out.GetValue(), err
}

func TestAServerWithoutATokenRefusesToStart(t *testing.T) {
	_, err := NewServer("x", "")
	require.Error(t, err)
}

func TestTheServiceTokenIsEnforced(t *testing.T) {
	srv, err := NewServer("tok-test", tok)
	require.NoError(t, err)
	srv.RegisterService(&echoDesc, &echo{})
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	_, err = call(context.Background(), dial(t, lis, tok), "hi")
	require.NoError(t, err)

	for _, bad := range []string{"", "wrong", tok + " ", "SECRET-TOKEN"} {
		_, err = call(context.Background(), dial(t, lis, bad), "hi")
		require.Equal(t, codes.Unauthenticated, status.Code(err), "token %q", bad)
	}

	// No credentials at all (a client built without our interceptor).
	raw, err := grpc.NewClient("passthrough:///bufnet", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecureCreds()))
	require.NoError(t, err)
	defer raw.Close()
	_, err = call(context.Background(), raw, "hi")
	require.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestTheRequestIDCrossesTheCall(t *testing.T) {
	conn := start(t, "rid-test")

	got, err := call(obs.WithRequestID(context.Background(), "trace-1"), conn, "hi")
	require.NoError(t, err)
	require.Equal(t, "trace-1", got[:len("trace-1")])

	// No id from the caller (a background job): the server makes one so its own logs still correlate.
	got, err = call(context.Background(), conn, "hi")
	require.NoError(t, err)
	require.NotEqual(t, "|", got[:1], "the server generated an id")

	// A hostile (but sendable) id is replaced, never trusted into logs. Newlines cannot even be
	// sent: gRPC refuses non-printable header values before they leave the client.
	ctx := metadata.AppendToOutgoingContext(context.Background(), RequestIDKey, "bad id with spaces <script>")
	got, err = call(ctx, conn, "hi")
	require.NoError(t, err)
	require.NotContains(t, got, "bad id")
	require.NotContains(t, got, "<script>")
}

func TestAPanicBecomesInternalAndTheServerSurvives(t *testing.T) {
	conn := start(t, "panic-test")
	_, err := call(context.Background(), conn, "boom")
	require.Equal(t, codes.Internal, status.Code(err))
	require.NotContains(t, err.Error(), "secret internal detail", "a panic message never reaches the caller")

	_, err = call(context.Background(), conn, "fine")
	require.NoError(t, err, "one bad call must not take the process down")
}

func TestEveryCallGetsADeadline(t *testing.T) {
	conn := start(t, "deadline-test")

	got, err := call(context.Background(), conn, "hi") // the caller set none
	require.NoError(t, err)
	left := parseLeft(t, got)
	require.True(t, left > 0 && left <= DefaultDeadline, "default deadline applied, got %v", left)

	// A caller's own (shorter) deadline is kept, not overridden.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err = call(ctx, conn, "hi")
	require.NoError(t, err)
	require.True(t, parseLeft(t, got) <= time.Second)
}

func parseLeft(t *testing.T, reply string) time.Duration {
	t.Helper()
	i := len(reply) - 1
	for i >= 0 && reply[i] != '|' {
		i--
	}
	d, err := time.ParseDuration(reply[i+1:])
	require.NoError(t, err, reply)
	return d
}

func TestCallsAreMeasuredByOutcome(t *testing.T) {
	conn := start(t, "metrics-test")
	ok := func() float64 { return testutil.ToFloat64(calls.WithLabelValues("metrics-test", "Echo/Do", "OK")) }
	internal := func() float64 {
		return testutil.ToFloat64(calls.WithLabelValues("metrics-test", "Echo/Do", "Internal"))
	}

	_, _ = call(context.Background(), conn, "hi")
	_, _ = call(context.Background(), conn, "hi")
	_, _ = call(context.Background(), conn, "boom")
	require.Equal(t, 2.0, ok())
	require.Equal(t, 1.0, internal())
}

func TestErrorsCarryAReasonCallersCanBranchOn(t *testing.T) {
	err := Error(codes.FailedPrecondition, "HOLD_EXPIRED", "the hold lapsed")
	require.Equal(t, codes.FailedPrecondition, Code(err))
	require.Equal(t, "HOLD_EXPIRED", Reason(err))

	require.Equal(t, "", Reason(status.Error(codes.Internal, "x")), "no reason when none was attached")
	require.Equal(t, "", Reason(nil))
}

func TestServeStopsGracefullyWhenTheContextEnds(t *testing.T) {
	srv, err := NewServer("serve-test", tok)
	require.NoError(t, err)
	lis, err := Listen("127.0.0.1:0")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, srv, lis, time.Second) }()

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after the context ended")
	}
}

func TestListenFailsFastOnABusyPort(t *testing.T) {
	first, err := Listen("127.0.0.1:0")
	require.NoError(t, err)
	defer first.Close()
	_, err = Listen(first.Addr().String())
	require.Error(t, err, "a port clash must stop startup, not hide in a log line")
}

func TestMethodLabelIsBounded(t *testing.T) {
	require.Equal(t, "BookingInternalService/ConfirmOrder", method("/eventx.booking.v1.BookingInternalService/ConfirmOrder"))
	require.Equal(t, "Echo/Do", method("/test.Echo/Do"))
}

func insecureCreds() credentials.TransportCredentials { return insecure.NewCredentials() }
