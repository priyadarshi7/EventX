package bookingclient_test

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/priyadarshi7/eventx/libs/obs"
	bookingv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/booking/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/payment/internal/bookingclient"
)

// fakeBooking is booking's gRPC API with a scripted answer; it records what the client sent.
type fakeBooking struct {
	bookingv1.UnimplementedBookingInternalServiceServer
	mu       sync.Mutex
	order    *bookingv1.Order
	decision bookingv1.PaymentDecision
	reason   string
	err      error
	delay    time.Duration
	lastMD   metadata.MD
	lastBegn *bookingv1.BeginPaymentRequest
	lastRept *bookingv1.ReportPaymentRequest
}

func (f *fakeBooking) record(ctx context.Context) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastMD, _ = metadata.FromIncomingContext(ctx)
}

func (f *fakeBooking) answer(ctx context.Context) (*bookingv1.Order, error) {
	f.record(ctx)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.order, f.err
}

func (f *fakeBooking) ReportPayment(ctx context.Context, r *bookingv1.ReportPaymentRequest) (*bookingv1.ReportPaymentResponse, error) {
	f.mu.Lock()
	f.lastRept = r
	f.mu.Unlock()
	o, err := f.answer(ctx)
	if err != nil {
		return nil, err
	}
	return &bookingv1.ReportPaymentResponse{Order: o, Decision: f.decision, Reason: f.reason}, nil
}

func (f *fakeBooking) BeginPayment(ctx context.Context, r *bookingv1.BeginPaymentRequest) (*bookingv1.BeginPaymentResponse, error) {
	f.mu.Lock()
	f.lastBegn = r
	f.mu.Unlock()
	o, err := f.answer(ctx)
	if err != nil {
		return nil, err
	}
	return &bookingv1.BeginPaymentResponse{Order: o}, nil
}

func goodOrder() *bookingv1.Order {
	return &bookingv1.Order{
		Id: uuid.NewString(), UserId: uuid.NewString(), ShowId: uuid.NewString(), Status: "confirmed",
		TotalPaise: 180000, ExpiresAt: timestamppb.New(time.Now().Add(time.Minute)),
	}
}

func start(t *testing.T, f *fakeBooking) (*bookingclient.Client, *grpc.Server) {
	t.Helper()
	srv := grpc.NewServer()
	bookingv1.RegisterBookingInternalServiceServer(srv, f)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := rpc.Dial("passthrough:///bufnet", "svc-token",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return bookingclient.New(conn), srv
}

const (
	keep   = bookingv1.PaymentDecision_PAYMENT_DECISION_CONFIRMED
	refund = bookingv1.PaymentDecision_PAYMENT_DECISION_REFUND
)

func report(ctx context.Context, c *bookingclient.Client) (bookingclient.Decision, error) {
	return c.ReportPayment(ctx, uuid.New(), uuid.New(), 180000)
}

func TestOnlyAnExplicitDecisionCounts(t *testing.T) {
	ctx := context.Background()

	cl, _ := start(t, &fakeBooking{decision: keep})
	d, err := report(ctx, cl)
	require.NoError(t, err)
	require.False(t, d.Refund)

	cl, _ = start(t, &fakeBooking{decision: refund, reason: "seats_lost"})
	d, err = report(ctx, cl)
	require.NoError(t, err)
	require.Equal(t, bookingclient.Decision{Refund: true, Reason: "seats_lost"}, d)

	cases := map[string]struct {
		f    *fakeBooking
		want error // nil: some error that is NOT a verdict
	}{
		"no such order":         {&fakeBooking{err: rpc.Error(codes.NotFound, "ORDER_NOT_FOUND", "x")}, bookingclient.ErrNotFound},
		"booking error":         {&fakeBooking{err: status.Error(codes.Internal, "oops")}, nil},
		"we are misconfigured":  {&fakeBooking{err: status.Error(codes.Unauthenticated, "bad token")}, nil},
		"booking is down":       {&fakeBooking{err: status.Error(codes.Unavailable, "down")}, nil},
		"booking is slow":       {&fakeBooking{err: status.Error(codes.DeadlineExceeded, "slow")}, nil},
		"no decision":           {&fakeBooking{}, nil},
		"a newer, unknown one":  {&fakeBooking{decision: bookingv1.PaymentDecision(99)}, nil},
		"refund with no reason": {&fakeBooking{decision: refund}, nil},
		"unimplemented (old)":   {&fakeBooking{err: status.Error(codes.Unimplemented, "old booking")}, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cl, _ := start(t, c.f)
			d, err := report(ctx, cl)
			require.Error(t, err)
			require.False(t, d.Refund, "an error must never carry a decision")
			if c.want != nil {
				require.ErrorIs(t, err, c.want)
				return
			}
			for _, verdict := range []error{bookingclient.ErrNotFound, bookingclient.ErrHoldExpired, bookingclient.ErrAlreadyConfirmed} {
				require.NotErrorIs(t, err, verdict, "an outage or surprise is never mistaken for a verdict (that would refund or keep money wrongly)")
			}
		})
	}
}

func TestBeginPaymentVerdicts(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		f    *fakeBooking
		want error
	}{
		"missing":      {&fakeBooking{err: rpc.Error(codes.NotFound, "ORDER_NOT_FOUND", "x")}, bookingclient.ErrNotFound},
		"seats gone":   {&fakeBooking{err: rpc.Error(codes.FailedPrecondition, "HOLD_EXPIRED", "x")}, bookingclient.ErrHoldExpired},
		"already done": {&fakeBooking{err: rpc.Error(codes.FailedPrecondition, "ALREADY_CONFIRMED", "x")}, bookingclient.ErrAlreadyConfirmed},
	} {
		cl, _ := start(t, c.f)
		_, err := cl.BeginPayment(ctx, uuid.New(), uuid.New())
		require.ErrorIs(t, err, c.want, name)
	}
	cl, _ := start(t, &fakeBooking{order: &bookingv1.Order{Id: "not-a-uuid"}})
	_, err := cl.BeginPayment(ctx, uuid.New(), uuid.New())
	require.Error(t, err, "an unreadable order is an error, not an order")
}

func TestUnreachableBookingIsNotAVerdict(t *testing.T) {
	cl, srv := start(t, &fakeBooking{decision: keep})
	srv.Stop()
	_, err := report(context.Background(), cl)
	require.Error(t, err)
	require.NotErrorIs(t, err, bookingclient.ErrNotFound)
}

// A hung booking must never hang payment: the call carries a deadline even when the caller set none,
// and running out of time is "unknown", not "no".
func TestASlowBookingTimesOutAsUnknown(t *testing.T) {
	cl, _ := start(t, &fakeBooking{decision: keep, delay: 5 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err := report(ctx, cl)
	require.Error(t, err)
	require.Less(t, time.Since(began), 2*time.Second)
	require.NotErrorIs(t, err, bookingclient.ErrNotFound)
}

func TestRequestsCarryTheServiceTokenAndTheUser(t *testing.T) {
	order, user := uuid.New(), uuid.New()
	f := &fakeBooking{order: goodOrder()}
	cl, _ := start(t, f)

	o, err := cl.BeginPayment(context.Background(), order, user)
	require.NoError(t, err)
	require.EqualValues(t, 180000, o.TotalPaise)
	require.Equal(t, []string{"svc-token"}, f.lastMD.Get(rpc.TokenKey))
	require.Equal(t, order.String(), f.lastBegn.GetOrderId())
	require.Equal(t, user.String(), f.lastBegn.GetUserId())
}

func TestTheRequestIDIsForwardedToBooking(t *testing.T) {
	f := &fakeBooking{decision: keep}
	cl, _ := start(t, f)

	_, err := report(obs.WithRequestID(context.Background(), "req-webhook-1"), cl)
	require.NoError(t, err)
	require.Equal(t, []string{"req-webhook-1"}, f.lastMD.Get(rpc.RequestIDKey),
		"booking logs and events for this call are tied to the webhook that triggered it")

	_, err = report(context.Background(), cl)
	require.NoError(t, err)
	require.Empty(t, f.lastMD.Get(rpc.RequestIDKey), "background work (the reconciler) sends none rather than inventing one")
}
