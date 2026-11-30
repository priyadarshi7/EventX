package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/payment/internal/db"
)

// RefundState answers the coordinator's refund command.
type RefundState int

const (
	RefundPending   RefundState = iota + 1 // recorded; the gateway has not confirmed it yet
	Refunded                               // the money is back
	NothingToRefund                        // no money was ever taken
)

// RequestRefund is the saga compensation booking orders. paymentID may be uuid.Nil: refund
// whichever payment holds this order's money.
//
// Safe to repeat and to race with every other entry point: the debt is recorded by a conditional
// UPDATE (only a paid or confirmed payment can become owed), the gateway refund is idempotent, and
// the answer is read back from the row, so "refunded" is only ever said once it is true.
func (s *Service) RequestRefund(ctx context.Context, orderID, paymentID uuid.UUID, reason string) (RefundState, error) {
	targets, err := s.refundTargets(ctx, orderID, paymentID)
	if err != nil {
		return 0, err
	}
	state := NothingToRefund
	for _, p := range targets {
		_, err := s.q.MarkRefundOwedByID(ctx, db.MarkRefundOwedByIDParams{ID: p.ID, FailureReason: &reason})
		switch {
		case err == nil:
			slog.Info("refund ordered by the booking saga", "request_id", obs.RequestID(ctx), "payment", p.ID, "order", orderID, "reason", reason)
		case !errors.Is(err, pgx.ErrNoRows): // no rows: it was not holding money, or is already owed
			return 0, err
		}
		if err := s.Finalize(ctx, p.ID); err != nil {
			// The debt is recorded and the reconciler will retry; the caller is told "pending".
			slog.Warn("refund not completed yet", "request_id", obs.RequestID(ctx), "payment", p.ID, "error", err)
		}
		now, err := s.q.GetPayment(ctx, p.ID)
		if err != nil {
			return 0, err
		}
		switch now.Status {
		case "refund_pending", "paid":
			state = RefundPending
		case "refunded":
			if state != RefundPending {
				state = Refunded
			}
		}
	}
	return state, nil
}

func (s *Service) refundTargets(ctx context.Context, orderID, paymentID uuid.UUID) ([]db.Payment, error) {
	if paymentID == uuid.Nil {
		return s.q.ListPaymentsForOrder(ctx, orderID)
	}
	p, err := s.q.GetPayment(ctx, paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.OrderID != orderID {
		return nil, ErrNotFound // a command naming the wrong order must not move money
	}
	return []db.Payment{p}, nil
}
