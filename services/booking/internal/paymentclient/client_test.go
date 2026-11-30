package paymentclient_test

import (
	"context"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	paymentv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/payment/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/booking/internal/paymentclient"
)

type fake struct {
	paymentv1.UnimplementedPaymentInternalServiceServer
	status paymentv1.RefundStatus
	err    error
	got    *paymentv1.RequestRefundRequest
}

func (f *fake) RequestRefund(_ context.Context, r *paymentv1.RequestRefundRequest) (*paymentv1.RequestRefundResponse, error) {
	f.got = r
	if f.err != nil {
		return nil, f.err
	}
	return &paymentv1.RequestRefundResponse{Status: f.status}, nil
}

func start(t *testing.T, f *fake) *paymentclient.Client {
	t.Helper()
	srv := grpc.NewServer()
	paymentv1.RegisterPaymentInternalServiceServer(srv, f)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := rpc.Dial("passthrough:///bufnet", "t",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return paymentclient.New(conn)
}

// The saga closes a compensation on "settled", so it must only ever be true when it is certain.
func TestSettledOnlyWhenCertain(t *testing.T) {
	cases := map[string]struct {
		f       *fake
		settled bool
		isErr   bool
	}{
		"refunded":         {&fake{status: paymentv1.RefundStatus_REFUND_STATUS_REFUNDED}, true, false},
		"nothing to do":    {&fake{status: paymentv1.RefundStatus_REFUND_STATUS_NOTHING_TO_REFUND}, true, false},
		"pending":          {&fake{status: paymentv1.RefundStatus_REFUND_STATUS_PENDING}, false, false},
		"unspecified":      {&fake{}, false, true},
		"a newer status":   {&fake{status: paymentv1.RefundStatus(42)}, false, true},
		"payment down":     {&fake{err: status.Error(codes.Unavailable, "x")}, false, true},
		"payment error":    {&fake{err: status.Error(codes.Internal, "x")}, false, true},
		"bad token":        {&fake{err: status.Error(codes.Unauthenticated, "x")}, false, true},
		"unknown payment":  {&fake{err: status.Error(codes.NotFound, "x")}, false, true},
		"old payment code": {&fake{err: status.Error(codes.Unimplemented, "x")}, false, true},
	}
	for name, c := range cases {
		settled, err := start(t, c.f).RequestRefund(context.Background(), uuid.New(), uuid.New(), "r")
		require.Equal(t, c.settled, settled, name)
		require.Equal(t, c.isErr, err != nil, name)
	}
	_, err := start(t, &fake{err: status.Error(codes.NotFound, "x")}).RequestRefund(context.Background(), uuid.New(), uuid.New(), "r")
	require.ErrorIs(t, err, paymentclient.ErrUnknownPayment)
}

func TestTheCommandNamesTheOrderAndPayment(t *testing.T) {
	f := &fake{status: paymentv1.RefundStatus_REFUND_STATUS_REFUNDED}
	c := start(t, f)
	order, payment := uuid.New(), uuid.New()

	_, err := c.RequestRefund(context.Background(), order, payment, "customer_cancelled")
	require.NoError(t, err)
	require.Equal(t, order.String(), f.got.GetOrderId())
	require.Equal(t, payment.String(), f.got.GetPaymentId())
	require.Equal(t, "customer_cancelled", f.got.GetReason())

	_, err = c.RequestRefund(context.Background(), order, uuid.Nil, "customer_cancelled")
	require.NoError(t, err)
	require.Empty(t, f.got.GetPaymentId(), "an unknown payment is sent as empty, never as zeros")
}
