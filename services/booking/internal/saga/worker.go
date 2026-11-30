// Package saga delivers the coordinator's compensation commands. The commands are rows written in
// the same transaction as the order change that caused them; this worker sends each one to the
// payment service until payment says it is done.
//
// It never gives up on money: after StuckAfter attempts a command is reported as stuck (a metric
// and an alert, so a person looks) and keeps being retried at the slowest pace.
package saga

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

// StuckAfter is the number of unsuccessful attempts after which a refund needs a person.
const StuckAfter = 8

const (
	firstRetry = 5 * time.Second
	maxRetry   = 5 * time.Minute
)

// Payments is the part of the payment service the coordinator commands.
type Payments interface {
	// RequestRefund must be safe to repeat; settled means nothing is left to do.
	RequestRefund(ctx context.Context, orderID, paymentID uuid.UUID, reason string) (settled bool, err error)
}

type Worker struct {
	pool     *pgxpool.Pool
	payments Payments
}

func New(pool *pgxpool.Pool, payments Payments) *Worker {
	return &Worker{pool: pool, payments: payments}
}

// RunOnce claims up to batch due commands and sends them. Safe to run on many replicas.
func (w *Worker) RunOnce(ctx context.Context, batch int) (int, error) {
	q := db.New(w.pool)
	due, err := q.ClaimRefunds(ctx, int32(batch))
	if err != nil {
		return 0, err
	}
	for _, r := range due {
		if ctx.Err() != nil {
			return 0, ctx.Err() // the leases expire and another run picks these up
		}
		// Trace the command back to the request that caused it.
		cctx := ctx
		if obs.ValidRequestID(r.RequestID) {
			cctx = obs.WithRequestID(ctx, r.RequestID)
		}
		settled, err := w.payments.RequestRefund(cctx, r.OrderID, r.PaymentID, r.Reason)
		if err == nil && settled {
			if err := w.complete(ctx, r); err != nil {
				slog.Error("refund done but not recorded; it will be asked again", "order", r.OrderID, "error", err)
				continue
			}
			slog.Info("saga: refund settled", "request_id", r.RequestID, "order", r.OrderID, "reason", r.Reason)
			continue
		}
		w.reschedule(ctx, r, err)
	}
	return len(due), nil
}

// complete marks the command done and, if it was the order's last one, closes the compensation.
func (w *Worker) complete(ctx context.Context, r db.SagaRefund) error {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	// Order first, then saga: the same lock order as every other saga change.
	if _, err := q.LockOrder(ctx, r.OrderID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := q.CompleteRefund(ctx, db.CompleteRefundParams{OrderID: r.OrderID, PaymentID: r.PaymentID}); err != nil {
		return err
	}
	if err := q.FinishCompensation(ctx, r.OrderID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (w *Worker) reschedule(ctx context.Context, r db.SagaRefund, cause error) {
	wait := min(firstRetry<<min(r.Attempts, 6), maxRetry)
	msg := "refund still pending at the payment service"
	if cause != nil {
		msg = cause.Error()
	}
	err := db.New(w.pool).RetryRefund(ctx, db.RetryRefundParams{
		OrderID: r.OrderID, PaymentID: r.PaymentID, DelaySecs: wait.Seconds(), LastError: msg,
	})
	if err != nil {
		slog.Error("saga: could not reschedule a refund (its lease will expire)", "order", r.OrderID, "error", err)
		return
	}
	level := slog.LevelWarn
	if r.Attempts+1 >= StuckAfter {
		level = slog.LevelError
		msg = "STUCK, needs a person: " + msg
	}
	slog.Log(ctx, level, "saga: refund not settled", "order", r.OrderID, "attempts", r.Attempts+1, "retry_in", wait, "detail", msg)
}

// Run works the queue until ctx is cancelled.
func (w *Worker) Run(ctx context.Context, every time.Duration, batch int) {
	for ctx.Err() == nil {
		n, err := w.RunOnce(ctx, batch)
		if err != nil && ctx.Err() == nil {
			slog.Error("saga worker", "error", err)
		}
		if n == batch && err == nil {
			continue // more may be waiting
		}
		select {
		case <-ctx.Done():
		case <-time.After(every):
		}
	}
}
