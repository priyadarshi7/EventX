package service_test

// L37: the booking saga orders refunds. The command must be safe to repeat, to race, and to arrive
// before payment has finished its own bookkeeping.

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

const cancelled = "customer_cancelled"

func reasonOf(e *env, id uuid.UUID) string {
	var r *string
	require.NoError(e.t, pool(e.t).QueryRow(context.Background(), "SELECT failure_reason FROM payments WHERE id=$1", id).Scan(&r))
	if r == nil {
		return ""
	}
	return *r
}

// paid creates an order and pays it all the way to "confirmed".
func paid(t *testing.T, e *env) (order, payment uuid.UUID) {
	t.Helper()
	order = uuid.New()
	p, err := e.svc.Create(ctx, uuid.New(), order)
	require.NoError(t, err)
	e.pay(p.ProviderOrderID)
	require.Equal(t, "confirmed", e.status(p.ID))
	return order, p.ID
}

func TestRequestRefund_RefundsTheNamedPayment(t *testing.T) {
	e := newEnv(t)
	order, id := paid(t, e)

	state, err := e.svc.RequestRefund(ctx, order, id, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.Refunded, state)
	require.Equal(t, "refunded", e.status(id))
	require.Equal(t, cancelled, reasonOf(e, id))
	require.Equal(t, 1, e.gw.Refunds())
}

func TestRequestRefund_WithoutAPaymentIDFindsTheMoney(t *testing.T) {
	e := newEnv(t)
	order, id := paid(t, e) // an order confirmed before sagas existed: booking does not know the id

	state, err := e.svc.RequestRefund(ctx, order, uuid.Nil, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.Refunded, state)
	require.Equal(t, "refunded", e.status(id))
}

func TestRequestRefund_RepeatedAndConcurrentCommandsRefundOnce(t *testing.T) {
	e := newEnv(t)
	order, id := paid(t, e)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.svc.RequestRefund(ctx, order, id, cancelled)
			require.NoError(t, err)
		}()
	}
	wg.Wait()
	state, err := e.svc.RequestRefund(ctx, order, id, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.Refunded, state)
	require.Equal(t, 1, e.gw.Refunds(), "a repeated command must never refund twice")
}

func TestRequestRefund_NothingToRefund(t *testing.T) {
	e := newEnv(t)

	state, err := e.svc.RequestRefund(ctx, uuid.New(), uuid.Nil, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.NothingToRefund, state, "no payment at all")

	order := uuid.New()
	p, _ := e.svc.Create(ctx, uuid.New(), order)
	state, err = e.svc.RequestRefund(ctx, order, p.ID, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.NothingToRefund, state, "an open checkout holds no money")
	require.Equal(t, "created", e.status(p.ID))
	require.Zero(t, e.gw.Refunds())
}

func TestRequestRefund_AWrongOrderOrUnknownPaymentMovesNoMoney(t *testing.T) {
	e := newEnv(t)
	_, id := paid(t, e)

	_, err := e.svc.RequestRefund(ctx, uuid.New(), id, cancelled)
	require.ErrorIs(t, err, service.ErrNotFound)
	_, err = e.svc.RequestRefund(ctx, uuid.New(), uuid.New(), cancelled)
	require.ErrorIs(t, err, service.ErrNotFound)
	require.Equal(t, "confirmed", e.status(id))
	require.Zero(t, e.gw.Refunds())
}

func TestRequestRefund_GatewayDownSaysPendingAndTheReconcilerFinishes(t *testing.T) {
	e := newEnv(t)
	order, id := paid(t, e)
	e.gw.RefundFailure = errors.New("gateway timeout")

	state, err := e.svc.RequestRefund(ctx, order, id, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.RefundPending, state, "never claim the money is back before it is")
	require.Equal(t, "refund_pending", e.status(id))

	e.gw.RefundFailure = nil
	e.due(id)
	_, err = e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	state, err = e.svc.RequestRefund(ctx, order, id, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.Refunded, state)
	require.Equal(t, 1, e.gw.Refunds())
}

// The command can overtake payment's own bookkeeping: booking confirmed (so the customer could
// cancel) but payment has not recorded "confirmed" yet. The refund must win and stay won.
func TestRequestRefund_WhileThePaymentIsStillPaid(t *testing.T) {
	e := newEnv(t)
	order := uuid.New()
	p, _ := e.svc.Create(ctx, uuid.New(), order)
	e.bk.set(func(f *fakeBooking) { f.confirmErr = errors.New("booking unreachable") }) // stays "paid"
	e.pay(p.ProviderOrderID)
	require.Equal(t, "paid", e.status(p.ID))

	state, err := e.svc.RequestRefund(ctx, order, p.ID, cancelled)
	require.NoError(t, err)
	require.Equal(t, service.Refunded, state)

	e.bk.set(func(f *fakeBooking) { f.confirmErr = nil })
	e.due(p.ID)
	_, err = e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, "refunded", e.status(p.ID), "a late 'keep it' must not resurrect a refunded payment")
	require.Equal(t, 1, e.gw.Refunds())
}
