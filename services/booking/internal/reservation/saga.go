package reservation

// The booking saga: booking is the coordinator. It decides what happens to an order and to the
// money, and records both in one transaction:
//
//	seats_held ──▶ awaiting_payment ──▶ confirmed
//	     │               │                  │ customer cancels
//	  expired/cancel  expired/cancel        ▼
//	     ▼               ▼              refunding ──▶ compensated
//	 compensated     compensated            ▲
//	            money arrives for a dead order ┘
//
// Steps booking can do itself (hold, confirm, release) happen in the transaction, so they need no
// intermediate state. The one remote step, giving money back, is written as a COMMAND row
// (saga_refunds) that a worker delivers to the payment service until it is done.

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

// Saga states.
const (
	SagaSeatsHeld       = "seats_held"
	SagaAwaitingPayment = "awaiting_payment"
	SagaConfirmed       = "confirmed"
	SagaRefunding       = "refunding"
	SagaCompensated     = "compensated"
)

// Why a refund was ordered.
const (
	ReasonCustomerCancelled = "customer_cancelled"
	ReasonOrderCancelled    = "order_cancelled"
	ReasonOrderExpired      = "order_expired"
	ReasonSeatsLost         = "seats_lost"
	ReasonAmountMismatch    = "amount_mismatch"
	ReasonSuperseded        = "superseded" // a second payment for an already paid order
)

// AnyPayment stands for "whichever payment holds this order's money".
var AnyPayment = uuid.Nil

// payerGrace delays the coordinator's own refund command when the payment service has just been
// told (in the reply) to refund: it usually does so itself first.
const payerGrace = 5 // seconds

// Decision is the coordinator's answer to "money arrived".
type Decision struct {
	Refund bool // false: the order is confirmed and the money is kept
	Reason string
	Order  Order
}

// PaymentReceived is the saga's pivot: the payment service reports that money arrived and booking
// decides, atomically, to confirm the order or to give the money back. Safe to call any number of
// times: the same payment always gets the same decision.
func (s *Store) PaymentReceived(ctx context.Context, orderID, paymentID uuid.UUID, amountPaise int64) (Decision, error) {
	if paymentID == uuid.Nil {
		return Decision{}, ErrInvalidRequest
	}
	var out Decision
	err := s.inTx(ctx, func(q *db.Queries) error {
		out = Decision{}
		ord, err := q.LockOrder(ctx, orderID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderNotFound
		}
		if err != nil {
			return err
		}
		saga, err := lockSaga(ctx, q, ord.ID)
		if err != nil {
			return err
		}
		ids, err := q.ListOrderSeatIDs(ctx, ord.ID)
		if err != nil {
			return err
		}
		out.Order = toOrder(ord, ids)

		// Already decided to refund this payment? Say so again.
		prior, err := q.GetRefund(ctx, db.GetRefundParams{OrderID: ord.ID, PaymentID: paymentID})
		switch {
		case err == nil:
			out.Refund, out.Reason = true, prior.Reason
			return nil
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}

		// refund orders the compensation. compensate says the ORDER itself is being undone (and the
		// saga moves to refunding); otherwise only this surplus payment goes back.
		refund := func(reason string, compensate bool) error {
			out.Refund, out.Reason = true, reason
			if err := addRefund(ctx, q, ord.ID, paymentID, reason, payerGrace); err != nil {
				return err
			}
			if !compensate {
				return nil
			}
			return setSaga(ctx, q, ord.ID, SagaRefunding, nil)
		}

		switch ord.Status {
		case "confirmed":
			if saga.PaymentID != nil && *saga.PaymentID != paymentID {
				return refund(ReasonSuperseded, false)
			}
			return setSaga(ctx, q, ord.ID, SagaConfirmed, &paymentID)
		case "cancelled":
			return refund(ReasonOrderCancelled, true)
		case "expired":
			return refund(ReasonOrderExpired, true)
		}

		// pending
		if amountPaise != ord.TotalPaise {
			return refund(ReasonAmountMismatch, false) // the order stays payable
		}
		booked, err := q.BookSeats(ctx, &ord.ID)
		if err != nil {
			return err
		}
		if len(booked) != len(ids) {
			// Some seat was re-sold after the hold lapsed: end the order and give the money back.
			if err := q.ReleaseBookedSeats(ctx, &ord.ID); err != nil {
				return err
			}
			if err := q.SetOrderStatus(ctx, db.SetOrderStatusParams{ID: ord.ID, Status: "expired"}); err != nil {
				return err
			}
			if err := emit(ctx, q, ord.ID, EventOrderExpired); err != nil {
				return err
			}
			out.Order.Status = "expired"
			return refund(ReasonSeatsLost, true)
		}
		if err := q.SetOrderStatus(ctx, db.SetOrderStatusParams{ID: ord.ID, Status: "confirmed"}); err != nil {
			return err
		}
		if err := emit(ctx, q, ord.ID, EventOrderConfirmed); err != nil {
			return err
		}
		out.Order.Status = "confirmed"
		return setSaga(ctx, q, ord.ID, SagaConfirmed, &paymentID)
	})
	if err != nil {
		return Decision{}, err
	}
	return out, nil
}

// lockSaga returns the order's saga row, locked. The caller already holds the order lock, which is
// always taken first (one lock order, no deadlocks).
func lockSaga(ctx context.Context, q *db.Queries, orderID uuid.UUID) (db.BookingSaga, error) {
	if err := q.StartSaga(ctx, orderID); err != nil {
		return db.BookingSaga{}, fmt.Errorf("start saga: %w", err)
	}
	saga, err := q.LockSaga(ctx, orderID)
	if err != nil {
		return db.BookingSaga{}, fmt.Errorf("lock saga: %w", err)
	}
	return saga, nil
}

func setSaga(ctx context.Context, q *db.Queries, orderID uuid.UUID, state string, paymentID *uuid.UUID) error {
	if err := q.SetSagaState(ctx, db.SetSagaStateParams{OrderID: orderID, State: state, PaymentID: paymentID}); err != nil {
		return fmt.Errorf("saga -> %s: %w", state, err)
	}
	return nil
}

func addRefund(ctx context.Context, q *db.Queries, orderID, paymentID uuid.UUID, reason string, delaySecs float64) error {
	err := q.AddRefund(ctx, db.AddRefundParams{
		OrderID: orderID, PaymentID: paymentID, Reason: reason, RequestID: obs.RequestID(ctx), DelaySecs: delaySecs,
	})
	if err != nil {
		return fmt.Errorf("order refund: %w", err)
	}
	return nil
}
