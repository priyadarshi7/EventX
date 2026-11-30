package grpcapi_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	paymentv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/payment/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/payment/internal/grpcapi"
	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

const token = "svc-token"

type fake struct {
	state          service.RefundState
	err            error
	order, payment uuid.UUID
	reason         string
	calls          int
}

func (f *fake) RequestRefund(_ context.Context, order, payment uuid.UUID, reason string) (service.RefundState, error) {
	f.calls++
	f.order, f.payment, f.reason = order, payment, reason
	return f.state, f.err
}

func client(t *testing.T, f *fake, tok string) paymentv1.PaymentInternalServiceClient {
	t.Helper()
	srv, err := rpc.NewServer("payment-test", token)
	require.NoError(t, err)
	paymentv1.RegisterPaymentInternalServiceServer(srv, grpcapi.New(f))
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := rpc.Dial("passthrough:///bufnet", tok,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return paymentv1.NewPaymentInternalServiceClient(conn)
}

func req(order, payment, reason string) *paymentv1.RequestRefundRequest {
	return &paymentv1.RequestRefundRequest{OrderId: order, PaymentId: payment, Reason: reason}
}

func TestStatesMapToTheContract(t *testing.T) {
	order, payment := uuid.New(), uuid.New()
	for state, want := range map[service.RefundState]paymentv1.RefundStatus{
		service.RefundPending:   paymentv1.RefundStatus_REFUND_STATUS_PENDING,
		service.Refunded:        paymentv1.RefundStatus_REFUND_STATUS_REFUNDED,
		service.NothingToRefund: paymentv1.RefundStatus_REFUND_STATUS_NOTHING_TO_REFUND,
	} {
		f := &fake{state: state}
		resp, err := client(t, f, token).RequestRefund(context.Background(), req(order.String(), payment.String(), "r"))
		require.NoError(t, err)
		require.Equal(t, want, resp.GetStatus())
		require.Equal(t, order, f.order)
		require.Equal(t, payment, f.payment)
	}
	f := &fake{state: service.Refunded}
	_, err := client(t, f, token).RequestRefund(context.Background(), req(order.String(), "", "r"))
	require.NoError(t, err)
	require.Equal(t, uuid.Nil, f.payment, "empty means: whichever payment holds the money")
}

// Only the booking service may order refunds, and nothing malformed reaches the money code.
func TestOnlyAuthenticatedWellFormedCommandsGetThrough(t *testing.T) {
	ok := req(uuid.NewString(), uuid.NewString(), "r")
	for _, tok := range []string{"", "wrong"} {
		f := &fake{state: service.Refunded}
		_, err := client(t, f, tok).RequestRefund(context.Background(), ok)
		require.Equal(t, codes.Unauthenticated, status.Code(err))
		require.Zero(t, f.calls)
	}
	f := &fake{state: service.Refunded}
	c := client(t, f, token)
	for name, bad := range map[string]*paymentv1.RequestRefundRequest{
		"order":       req("x", "", "r"),
		"payment":     req(uuid.NewString(), "x", "r"),
		"no reason":   req(uuid.NewString(), "", ""),
		"long reason": req(uuid.NewString(), "", strings.Repeat("r", 101)),
	} {
		_, err := c.RequestRefund(context.Background(), bad)
		require.Equal(t, codes.InvalidArgument, status.Code(err), name)
	}
	require.Zero(t, f.calls)
}

func TestErrors(t *testing.T) {
	ok := req(uuid.NewString(), uuid.NewString(), "r")
	_, err := client(t, &fake{err: service.ErrNotFound}, token).RequestRefund(context.Background(), ok)
	require.Equal(t, codes.NotFound, status.Code(err))

	_, err = client(t, &fake{err: errors.New("secret database detail")}, token).RequestRefund(context.Background(), ok)
	require.Equal(t, codes.Internal, status.Code(err))
	require.NotContains(t, err.Error(), "secret database detail")
}
