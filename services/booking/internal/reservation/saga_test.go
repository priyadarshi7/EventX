package reservation_test

// L37 contract: booking is the saga coordinator. Every change to an order and every refund it
// orders happen in one transaction.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

func sagaState(t *testing.T, order uuid.UUID) (state string, payment *uuid.UUID) {
	t.Helper()
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT state, payment_id FROM booking_sagas WHERE order_id = $1`, order).Scan(&state, &payment))
	return state, payment
}

// refunds returns "payment:reason" for every refund ordered for the order.
func refunds(t *testing.T, order uuid.UUID) map[uuid.UUID]string {
	t.Helper()
	rows, err := testPool(t).Query(context.Background(), `SELECT payment_id, reason FROM saga_refunds WHERE order_id = $1`, order)
	require.NoError(t, err)
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var p uuid.UUID
		var reason string
		require.NoError(t, rows.Scan(&p, &reason))
		out[p] = reason
	}
	require.NoError(t, rows.Err())
	return out
}

func held(t *testing.T, s *reservation.Store, hold time.Duration) (reservation.ReserveParams, reservation.Order, uuid.UUID, []uuid.UUID) {
	t.Helper()
	show, seats := seed(t, 2, 500)
	p := params(show, seats[0], seats[1])
	if hold > 0 {
		p.HoldFor = hold
	}
	o, err := s.Reserve(context.Background(), p)
	require.NoError(t, err)
	return p, o, show, seats
}

func pay(t *testing.T, s *reservation.Store, order uuid.UUID, payment uuid.UUID, amount int64) reservation.Decision {
	t.Helper()
	d, err := s.PaymentReceived(context.Background(), order, payment, amount)
	require.NoError(t, err)
	return d
}

func TestSaga_HappyPath(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	p, o, _, seats := held(t, s, 0)
	state, _ := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaSeatsHeld, state)

	_, err := s.BeginPayment(ctx, o.ID, p.UserID, 15*time.Minute)
	require.NoError(t, err)
	state, _ = sagaState(t, o.ID)
	require.Equal(t, reservation.SagaAwaitingPayment, state)

	money := uuid.New()
	for i := 0; i < 3; i++ { // retries and duplicate webhooks get the same answer
		d := pay(t, s, o.ID, money, o.TotalPaise)
		require.False(t, d.Refund)
		require.Equal(t, "confirmed", d.Order.Status)
	}
	state, by := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaConfirmed, state)
	require.Equal(t, money, *by)
	require.Equal(t, "booked", seatState(t, seats[0]).Status)
	require.Empty(t, refunds(t, o.ID))
	require.Equal(t, []string{"order.created", "order.confirmed"}, eventTypes(t, o.ID), "confirmed once")
}

func TestSaga_AWrongAmountIsRefundedAndTheOrderStaysPayable(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	_, o, _, seats := held(t, s, 0)
	wrong := uuid.New()

	d := pay(t, s, o.ID, wrong, o.TotalPaise-1)
	require.True(t, d.Refund)
	require.Equal(t, reservation.ReasonAmountMismatch, d.Reason)
	require.Equal(t, "held", seatState(t, seats[0]).Status)
	state, _ := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaSeatsHeld, state, "only the surplus money is undone, not the order")

	require.False(t, pay(t, s, o.ID, uuid.New(), o.TotalPaise).Refund, "a correct payment still works")
	require.Equal(t, map[uuid.UUID]string{wrong: reservation.ReasonAmountMismatch}, refunds(t, o.ID))
}

func TestSaga_MoneyForADeadOrderIsRefunded(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()

	p, o, _, _ := held(t, s, 0)
	require.NoError(t, s.Cancel(ctx, o.ID, p.UserID))
	state, _ := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaCompensated, state, "releasing an unpaid hold is the whole compensation")
	require.Empty(t, refunds(t, o.ID))

	money := uuid.New()
	d := pay(t, s, o.ID, money, o.TotalPaise) // the customer paid anyway
	require.True(t, d.Refund)
	require.Equal(t, reservation.ReasonOrderCancelled, d.Reason)
	state, _ = sagaState(t, o.ID)
	require.Equal(t, reservation.SagaRefunding, state)

	_, o2, _, _ := held(t, s, 100*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	_, err := s.ExpireStale(ctx, 100)
	require.NoError(t, err)
	state, _ = sagaState(t, o2.ID)
	require.Equal(t, reservation.SagaCompensated, state)
	d = pay(t, s, o2.ID, uuid.New(), o2.TotalPaise)
	require.Equal(t, reservation.ReasonOrderExpired, d.Reason)
}

func TestSaga_ResoldSeatsEndTheOrderAndRefund(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	_, o, show, seats := held(t, s, 100*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	other, err := s.Reserve(ctx, params(show, seats[0])) // takes ONE of the two seats
	require.NoError(t, err)

	money := uuid.New()
	d := pay(t, s, o.ID, money, o.TotalPaise)
	require.True(t, d.Refund)
	require.Equal(t, reservation.ReasonSeatsLost, d.Reason)
	require.Equal(t, "expired", orderStatus(t, o.ID))
	require.Equal(t, "held", seatState(t, seats[0]).Status, "the new buyer keeps their seat")
	require.Equal(t, "available", seatState(t, seats[1]).Status, "our other seat goes back on sale: nothing half booked")
	require.Equal(t, "pending", orderStatus(t, other.ID))
	require.Equal(t, []string{"order.created", "order.expired"}, eventTypes(t, o.ID))
	state, _ := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaRefunding, state)
	require.Equal(t, d.Reason, pay(t, s, o.ID, money, o.TotalPaise).Reason, "asked again, same decision")
}

func TestSaga_ASecondPaymentIsHandedBack(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	_, o, _, _ := held(t, s, 0)
	first, second := uuid.New(), uuid.New()
	require.False(t, pay(t, s, o.ID, first, o.TotalPaise).Refund)

	d := pay(t, s, o.ID, second, o.TotalPaise)
	require.True(t, d.Refund)
	require.Equal(t, reservation.ReasonSuperseded, d.Reason)
	state, by := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaConfirmed, state)
	require.Equal(t, first, *by)
	require.False(t, pay(t, s, o.ID, first, o.TotalPaise).Refund, "the first payment is untouched")
}

func TestSaga_CancellingAPaidOrderOrdersTheRefundInTheSameTransaction(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	p, o, _, _ := held(t, s, 0)
	money := uuid.New()
	pay(t, s, o.ID, money, o.TotalPaise)

	require.NoError(t, s.Cancel(ctx, o.ID, p.UserID))
	state, _ := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaRefunding, state)
	require.Equal(t, map[uuid.UUID]string{money: reservation.ReasonCustomerCancelled}, refunds(t, o.ID))

	require.NoError(t, s.Cancel(ctx, o.ID, p.UserID))
	d := pay(t, s, o.ID, money, o.TotalPaise) // payment had not yet recorded "confirmed" and reports again
	require.True(t, d.Refund)
	require.Equal(t, reservation.ReasonCustomerCancelled, d.Reason)
	require.Len(t, refunds(t, o.ID), 1, "one command, however often it is asked for")
}

func TestSaga_ARefusedCancelOrdersNothing(t *testing.T) {
	s := reservation.NewStore(testPool(t), reservation.WithCancelCutoff(48*time.Hour))
	p, o, _, _ := held(t, s, 0)
	pay(t, s, o.ID, uuid.New(), o.TotalPaise)
	require.ErrorIs(t, s.Cancel(context.Background(), o.ID, p.UserID), reservation.ErrTooLateToCancel)
	require.Empty(t, refunds(t, o.ID))
	state, _ := sagaState(t, o.ID)
	require.Equal(t, reservation.SagaConfirmed, state)
}

func TestSaga_AnOrderConfirmedWithoutAPaymentIDStillGetsRefunded(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	p, o, _, _ := held(t, s, 0)
	_, err := s.Confirm(ctx, o.ID) // how orders confirmed before sagas look
	require.NoError(t, err)
	require.NoError(t, s.Cancel(ctx, o.ID, p.UserID))
	require.Equal(t, map[uuid.UUID]string{reservation.AnyPayment: reservation.ReasonCustomerCancelled}, refunds(t, o.ID))
}

func TestSaga_BadReports(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	_, err := s.PaymentReceived(context.Background(), uuid.New(), uuid.New(), 1)
	require.ErrorIs(t, err, reservation.ErrOrderNotFound)
	_, o, _, _ := held(t, s, 0)
	_, err = s.PaymentReceived(context.Background(), o.ID, uuid.Nil, o.TotalPaise)
	require.ErrorIs(t, err, reservation.ErrInvalidRequest)
}

func TestSaga_ConcurrentReportsOfOnePaymentConfirmOnce(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	_, o, _, _ := held(t, s, 0)
	money := uuid.New()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := s.PaymentReceived(context.Background(), o.ID, money, o.TotalPaise)
			require.NoError(t, err)
			require.False(t, d.Refund)
		}()
	}
	wg.Wait()
	require.Equal(t, []string{"order.created", "order.confirmed"}, eventTypes(t, o.ID))
	require.Empty(t, refunds(t, o.ID))
}

func TestSaga_TwoPaymentsRacingExactlyOneIsKept(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	for i := 0; i < 5; i++ {
		_, o, _, _ := held(t, s, 0)
		results := make([]reservation.Decision, 2)
		var wg sync.WaitGroup
		for j := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				d, err := s.PaymentReceived(context.Background(), o.ID, uuid.New(), o.TotalPaise)
				require.NoError(t, err)
				results[j] = d
			}()
		}
		wg.Wait()
		require.NotEqual(t, results[0].Refund, results[1].Refund, "one kept, one refunded")
		require.Len(t, refunds(t, o.ID), 1)
	}
}
