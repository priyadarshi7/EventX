package reservation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

var (
	ErrOrderNotFound  = errors.New("order not found")
	ErrHoldExpired    = errors.New("hold expired and seats were released")
	ErrNotCancellable = errors.New("order cannot be cancelled in its current state")
	// ErrTooLateToCancel: the order is confirmed but the show starts inside the cutoff.
	ErrTooLateToCancel = errors.New("too late to cancel: the show starts soon")
)

// inTx runs fn in a transaction, retrying whole-transaction on deadlock /
// serialization failure. fn must be safe to re-run (it is: nothing commits
// before it returns nil).
func (s *Store) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := func() error {
			tx, err := s.pool.Begin(ctx)
			if err != nil {
				return err
			}
			defer tx.Rollback(ctx)
			if err := fn(s.q.WithTx(tx)); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}()
		if err == nil || !retryable(err) {
			return err
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 5 * time.Millisecond):
		}
	}
	return fmt.Errorf("giving up after %d attempts: %w", maxAttempts, lastErr)
}

func toOrder(o db.Order, seats []uuid.UUID) Order {
	return Order{
		ID: o.ID, UserID: o.UserID, ShowID: o.ShowID, Status: o.Status,
		TotalPaise: o.TotalPaise, ExpiresAt: o.ExpiresAt, SeatIDs: seats,
	}
}

func sorted(ids []uuid.UUID) []uuid.UUID {
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	return ids
}

// Confirm turns a held order into a booked one (payment succeeded). It succeeds
// iff every seat is still held by this order, even if the hold has lapsed.
func (s *Store) Confirm(ctx context.Context, orderID uuid.UUID) (Order, error) {
	var out Order
	err := s.inTx(ctx, func(q *db.Queries) error {
		ord, err := q.LockOrder(ctx, orderID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderNotFound
		}
		if err != nil {
			return err
		}
		switch ord.Status {
		case "confirmed": // duplicate webhook
			ids, err := q.ListOrderSeatIDs(ctx, ord.ID)
			if err != nil {
				return err
			}
			out = toOrder(ord, ids)
			return nil
		case "pending":
		default: // cancelled / expired: seats were released
			return ErrHoldExpired
		}

		all, err := q.ListOrderSeatIDs(ctx, ord.ID)
		if err != nil {
			return err
		}
		booked, err := q.BookSeats(ctx, &ord.ID)
		if err != nil {
			return err
		}
		if len(booked) != len(all) {
			return ErrHoldExpired // rollback undoes the partial BookSeats
		}
		if err := q.SetOrderStatus(ctx, db.SetOrderStatusParams{ID: ord.ID, Status: "confirmed"}); err != nil {
			return err
		}
		if err := emit(ctx, q, ord.ID, EventOrderConfirmed); err != nil {
			return err
		}
		if _, err := lockSaga(ctx, q, ord.ID); err != nil {
			return err
		}
		if err := setSaga(ctx, q, ord.ID, SagaConfirmed, nil); err != nil {
			return err
		}
		ord.Status = "confirmed"
		out = toOrder(ord, sorted(booked))
		return nil
	})
	if err != nil {
		return Order{}, err
	}
	return out, nil
}

// Cancel releases a pending order's seats. Another user's order is reported as
// not found so order IDs cannot be probed.
func (s *Store) Cancel(ctx context.Context, orderID, userID uuid.UUID) error {
	return s.inTx(ctx, func(q *db.Queries) error {
		ord, err := q.LockOrder(ctx, orderID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderNotFound
		}
		if err != nil {
			return err
		}
		if ord.UserID != userID {
			return ErrOrderNotFound
		}
		next := SagaCompensated // an unpaid hold: releasing the seats is all there is to undo
		switch ord.Status {
		case "cancelled", "expired":
			return nil
		case "confirmed":
			// Judged by the DATABASE clock, inside the transaction that holds the order lock,
			// so the show cannot cross the cutoff between this check and the write below.
			late, err := q.CancelWindowClosed(ctx, db.CancelWindowClosedParams{
				OrderID: ord.ID, CutoffSecs: s.cancelCutoff.Seconds(),
			})
			if err != nil {
				return err
			}
			if late {
				return ErrTooLateToCancel
			}
			if err := q.ReleaseBookedSeats(ctx, &ord.ID); err != nil {
				return err
			}
			// A paid order: order the refund in THIS transaction, so cancelling without
			// refunding is impossible.
			saga, err := lockSaga(ctx, q, ord.ID)
			if err != nil {
				return err
			}
			payment := AnyPayment
			if saga.PaymentID != nil {
				payment = *saga.PaymentID
			}
			if err := addRefund(ctx, q, ord.ID, payment, ReasonCustomerCancelled, 0); err != nil {
				return err
			}
			next = SagaRefunding
		default:
			if err := q.ReleaseSeats(ctx, &ord.ID); err != nil {
				return err
			}
		}
		if err := q.SetOrderStatus(ctx, db.SetOrderStatusParams{ID: ord.ID, Status: "cancelled"}); err != nil {
			return err
		}
		if err := setSaga(ctx, q, ord.ID, next, nil); err != nil {
			return err
		}
		return emit(ctx, q, ord.ID, EventOrderCancelled)
	})
}

// ExpireStale is the sweeper's unit of work: expire up to batch lapsed orders
// and free any seats they still hold. Safe to run from many replicas.
func (s *Store) ExpireStale(ctx context.Context, batch int) (int, error) {
	var n int
	err := s.inTx(ctx, func(q *db.Queries) error {
		n = 0
		ids, err := q.PickStaleOrders(ctx, int32(batch))
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := q.ReleaseSeats(ctx, &id); err != nil {
				return err
			}
			if err := q.SetOrderStatus(ctx, db.SetOrderStatusParams{ID: id, Status: "expired"}); err != nil {
				return err
			}
			if err := emit(ctx, q, id, EventOrderExpired); err != nil {
				return err
			}
			if err := setSaga(ctx, q, id, SagaCompensated, nil); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

var ErrAlreadyConfirmed = errors.New("order is already confirmed")

// BeginPayment is called by the payment service before it opens a checkout. It
// proves the order is the user's and still live, and stretches the hold so the
// customer is not racing the 10-minute timer while typing a card number or an
// OTP. It never shortens a hold, and an order whose hold has already lapsed is
// refused (its seats may belong to someone else by now).
func (s *Store) BeginPayment(ctx context.Context, orderID, userID uuid.UUID, window time.Duration) (Order, error) {
	var out Order
	err := s.inTx(ctx, func(q *db.Queries) error {
		ord, err := q.LockOrder(ctx, orderID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrOrderNotFound
		}
		if err != nil {
			return err
		}
		if ord.UserID != userID {
			return ErrOrderNotFound // other people's orders do not exist
		}
		switch ord.Status {
		case "confirmed":
			return ErrAlreadyConfirmed
		case "pending":
		default:
			return ErrHoldExpired
		}
		until := time.Now().Add(window)
		ext, err := q.ExtendOrderHold(ctx, db.ExtendOrderHoldParams{ID: ord.ID, Column2: until})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrHoldExpired // lapsed, even if the sweeper has not marked it yet
		}
		if err != nil {
			return err
		}
		if err := q.ExtendSeatHolds(ctx, db.ExtendSeatHoldsParams{OrderID: &ord.ID, Column2: until}); err != nil {
			return err
		}
		if err := q.MarkSagaAwaitingPayment(ctx, ord.ID); err != nil {
			return err
		}
		ids, err := q.ListOrderSeatIDs(ctx, ord.ID)
		if err != nil {
			return err
		}
		out = toOrder(ext, ids)
		return nil
	})
	return out, err
}
