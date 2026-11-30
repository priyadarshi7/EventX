// Package service holds the payment state machine.
//
//	created --money arrives--> paid --booking: keep---> confirmed              (happy path)
//	                             \--booking: refund--> refund_pending --> refunded
//	                confirmed --booking saga orders a refund--> refund_pending --> refunded
//	created --attempt failed/abandoned--> failed          (a late capture can still move it to paid)
//
// Three rules shape everything here:
//  1. The amount is booking's, never the browser's.
//  2. "The money arrived" is recorded durably BEFORE anything else is attempted. After that,
//     confirming and refunding are retried until they succeed, by a reconciler that survives crashes.
//  3. Every entry point (browser callback, webhook, reconciler) may fire at the same time, twice,
//     or out of order, so each step is a conditional UPDATE ("only if still in state X").
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/payment/internal/bookingclient"
	"github.com/priyadarshi7/eventx/services/payment/internal/db"
	"github.com/priyadarshi7/eventx/services/payment/internal/provider"
)

var (
	ErrNotFound       = errors.New("payment not found")
	ErrOrderNotFound  = errors.New("order not found")
	ErrHoldExpired    = errors.New("the hold lapsed; choose seats again")
	ErrAlreadyPaid    = errors.New("this order is already paid")
	ErrBadSignature   = errors.New("invalid payment signature")
	ErrGatewayFailure = errors.New("the payment gateway is unavailable")
	ErrBadWebhook     = errors.New("unreadable webhook body")
)

// Booking is what payment needs from the booking service.
type Booking interface {
	BeginPayment(ctx context.Context, orderID, userID uuid.UUID) (bookingclient.Order, error)
	// ReportPayment tells the saga coordinator money arrived; it answers keep or refund.
	ReportPayment(ctx context.Context, orderID, paymentID uuid.UUID, amountPaise int64) (bookingclient.Decision, error)
}

type Service struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	gw      provider.Provider
	booking Booking
}

func New(pool *pgxpool.Pool, gw provider.Provider, booking Booking) *Service {
	return &Service{pool: pool, q: db.New(pool), gw: gw, booking: booking}
}

func (s *Service) Provider() provider.Provider { return s.gw }

const uniqueViolation = "23505"

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == uniqueViolation
}

// Create opens (or returns the already open) payment for an order.
// It is idempotent per order: clicking Pay twice, or from two tabs, gives one payment.
func (s *Service) Create(ctx context.Context, userID, orderID uuid.UUID) (db.Payment, error) {
	if existing, err := s.q.GetLivePaymentForOrder(ctx, orderID); err == nil {
		if existing.UserID != userID {
			return db.Payment{}, ErrOrderNotFound // someone else's order does not exist for you
		}
		if existing.Status == "created" {
			// Checkout is still open: keep the hold alive for another stretch.
			if _, err := s.booking.BeginPayment(ctx, orderID, userID); err != nil {
				return db.Payment{}, mapBooking(err)
			}
		}
		return existing, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return db.Payment{}, err
	}

	order, err := s.booking.BeginPayment(ctx, orderID, userID)
	if err != nil {
		return db.Payment{}, mapBooking(err)
	}

	gwOrder, err := s.gw.CreateOrder(ctx, order.TotalPaise, "INR", orderID.String())
	if err != nil {
		slog.Error("gateway create order failed", "order", orderID, "error", err)
		return db.Payment{}, ErrGatewayFailure
	}
	p, err := s.q.CreatePayment(ctx, db.CreatePaymentParams{
		OrderID: orderID, UserID: userID, AmountPaise: order.TotalPaise, Currency: "INR",
		Provider: s.gw.Name(), ProviderOrderID: gwOrder,
	})
	if isUnique(err) { // lost a race with another tab: theirs is the payment
		return s.q.GetLivePaymentForOrder(ctx, orderID)
	}
	return p, err
}

func mapBooking(err error) error {
	switch {
	case errors.Is(err, bookingclient.ErrNotFound):
		return ErrOrderNotFound
	case errors.Is(err, bookingclient.ErrHoldExpired):
		return ErrHoldExpired
	case errors.Is(err, bookingclient.ErrAlreadyConfirmed):
		return ErrAlreadyPaid
	}
	return fmt.Errorf("booking: %w", err)
}

// Get returns a payment to its owner. Anyone else gets "not found".
func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (db.Payment, error) {
	p, err := s.q.GetPayment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.UserID != userID) {
		return db.Payment{}, ErrNotFound
	}
	return p, err
}

// Verify handles the browser's "checkout succeeded" callback. The browser is not trusted:
// the signature proves the GATEWAY authorised this payment id for this order id. The
// webhook may arrive first or second; whichever is later finds the work already done.
func (s *Service) Verify(ctx context.Context, userID, id uuid.UUID, providerPaymentID, signature string) (db.Payment, error) {
	p, err := s.Get(ctx, userID, id)
	if err != nil {
		return db.Payment{}, err
	}
	if !s.gw.VerifyCheckout(p.ProviderOrderID, providerPaymentID, signature) {
		return db.Payment{}, ErrBadSignature
	}
	if err := s.OnCaptured(ctx, p.ProviderOrderID, providerPaymentID, p.AmountPaise); err != nil {
		return db.Payment{}, err
	}
	return s.q.GetPayment(ctx, id)
}

// OnCaptured records that money arrived for a gateway order, then tries to finish the booking.
// The first part is durable; the second is best effort (the reconciler retries it), so a
// failure to reach booking is logged but is not this call's failure.
func (s *Service) OnCaptured(ctx context.Context, providerOrderID, providerPaymentID string, amountPaise int64) error {
	p, err := s.q.GetPaymentByProviderOrder(ctx, providerOrderID)
	if errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("capture for an order we never created", "provider_order", providerOrderID)
		return nil // not ours: acknowledge so the gateway stops retrying
	}
	if err != nil {
		return err
	}

	if amountPaise != p.AmountPaise {
		// The gateway enforces the order amount, so this should be impossible. If it ever happens,
		// do not sell seats on it: hand the money back and shout.
		slog.Error("captured amount differs from the order amount", "payment", p.ID, "expected", p.AmountPaise, "got", amountPaise)
		if _, err := s.q.MarkRefundOwed(ctx, db.MarkRefundOwedParams{ID: p.ID, ProviderPaymentID: &providerPaymentID, FailureReason: ptr("amount_mismatch")}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	} else if _, err := s.q.MarkPaid(ctx, db.MarkPaidParams{ID: p.ID, ProviderPaymentID: &providerPaymentID}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		if !isUnique(err) {
			return err
		}
		// A capture landed on an attempt that has since been replaced by a newer live payment for
		// the same order (the customer retried). Two payments cannot both own one order, and the
		// money is already taken, so hand this one back rather than leave it "failed" with the cash kept.
		slog.Warn("late capture for a superseded payment; refunding it", "payment", p.ID)
		if _, err := s.q.MarkRefundOwed(ctx, db.MarkRefundOwedParams{ID: p.ID, ProviderPaymentID: &providerPaymentID, FailureReason: ptr("superseded")}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	// ErrNoRows above = already paid/confirmed/refunded: a duplicate delivery. Finalising is still safe.

	if err := s.Finalize(ctx, p.ID); err != nil {
		slog.Warn("finalise deferred to the reconciler", "payment", p.ID, "error", err)
	}
	return nil
}

// OnFailed records a failed attempt. The customer may retry within the same gateway order,
// so this only moves a payment that is still waiting; it never undoes a success.
func (s *Service) OnFailed(ctx context.Context, providerOrderID, reason string) error {
	p, err := s.q.GetPaymentByProviderOrder(ctx, providerOrderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.q.MarkFailed(ctx, db.MarkFailedParams{ID: p.ID, FailureReason: &reason}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

// OnRefundProcessed is the gateway confirming a refund we asked for.
func (s *Service) OnRefundProcessed(ctx context.Context, providerPaymentID, refundID string) error {
	p, err := s.q.GetPaymentByProviderPayment(ctx, &providerPaymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.q.MarkRefunded(ctx, db.MarkRefundedParams{ID: p.ID, RefundID: &refundID}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

// Finalize moves a payment as far forward as it can right now. Every step is a conditional
// UPDATE, so concurrent callers cannot both succeed at the same step; the external calls
// they make (confirm, refund) are idempotent, so a loser repeating one does no harm.
func (s *Service) Finalize(ctx context.Context, id uuid.UUID) error {
	p, err := s.q.GetPayment(ctx, id)
	if err != nil {
		return err
	}
	switch p.Status {
	case "paid":
		// Report the money to booking, the saga coordinator, and do what it decides.
		decision, err := s.booking.ReportPayment(ctx, p.OrderID, p.ID, p.AmountPaise)
		reason := decision.Reason
		switch {
		case err == nil && !decision.Refund:
			_, err := s.q.MarkConfirmed(ctx, p.ID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			return nil
		case errors.Is(err, bookingclient.ErrNotFound):
			reason = "order_missing" // booking has never heard of it: there is no saga to ask
		case err != nil:
			// Booking unreachable / erroring: NOT a decision. Keep the money, keep trying.
			s.retry(ctx, p, err)
			return err
		}
		slog.Warn("refunding: booking will not take this payment", "payment", p.ID, "order", p.OrderID, "reason", reason)
		if _, err := s.q.MarkRefundOwed(ctx, db.MarkRefundOwedParams{ID: p.ID, ProviderPaymentID: p.ProviderPaymentID, FailureReason: &reason}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return s.Finalize(ctx, id)
	case "refund_pending":
		if p.ProviderPaymentID == nil {
			return errors.New("refund owed but no gateway payment id is known")
		}
		refundID, err := s.gw.Refund(ctx, *p.ProviderPaymentID, p.AmountPaise)
		switch {
		case err == nil:
		case errors.Is(err, provider.ErrAlreadyRefunded):
			refundID = "already-refunded"
		default:
			s.retry(ctx, p, err)
			return err
		}
		_, err = s.q.MarkRefunded(ctx, db.MarkRefundedParams{ID: p.ID, RefundID: &refundID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	return nil
}

// retry schedules the next attempt with exponential backoff (5s, 10s, 20s ... capped at 5 min).
func (s *Service) retry(ctx context.Context, p db.Payment, cause error) {
	secs := 5 << min(p.Attempts, 6)
	if secs > 300 {
		secs = 300
	}
	msg := cause.Error()
	if err := s.q.ScheduleRetry(ctx, db.ScheduleRetryParams{ID: p.ID, Column2: int32(secs), LastError: &msg}); err != nil {
		slog.Error("could not schedule a retry", "payment", p.ID, "error", err)
	}
	if p.Attempts >= 8 {
		slog.Error("payment still unsettled after many attempts: needs a human", "payment", p.ID, "status", p.Status, "error", cause)
	}
}

func ptr[T any](v T) *T { return &v }

// abandonAfter: a checkout nobody paid for in this long is closed. (A capture arriving even later
// is still accepted; Finalize then refunds it, because the hold is long gone.)
const abandonAfter = 2 * time.Hour

// ReconcileOnce works through payments that are due: money that arrived but is not yet
// confirmed, refunds owed, and checkouts that may have been paid without us hearing.
// It returns how many it looked at.
func (s *Service) ReconcileOnce(ctx context.Context, batch int) (int, error) {
	due, err := s.q.ClaimDue(ctx, int32(batch))
	if err != nil {
		return 0, err
	}
	for _, p := range due {
		switch p.Status {
		case "created":
			s.checkCreated(ctx, p)
		default:
			if err := s.Finalize(ctx, p.ID); err != nil {
				slog.Warn("reconcile: still pending", "payment", p.ID, "status", p.Status, "error", err)
			}
		}
	}
	return len(due), nil
}

// checkCreated asks the gateway whether an open checkout was paid after all (lost webhook AND
// closed tab), and gives up on ones that are clearly abandoned.
func (s *Service) checkCreated(ctx context.Context, p db.Payment) {
	paid, err := s.gw.PaidForOrder(ctx, p.ProviderOrderID)
	switch {
	case err != nil:
		s.retry(ctx, p, err)
	case paid != nil:
		slog.Info("reconcile: found a payment the webhook never told us about", "payment", p.ID)
		if err := s.OnCaptured(ctx, p.ProviderOrderID, paid.ID, paid.AmountPaise); err != nil {
			s.retry(ctx, p, err)
		}
	case time.Since(p.CreatedAt) > abandonAfter:
		if _, err := s.q.MarkFailed(ctx, db.MarkFailedParams{ID: p.ID, FailureReason: ptr("abandoned")}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Error("could not close an abandoned payment", "payment", p.ID, "error", err)
		}
	default:
		_ = s.q.ScheduleRetry(ctx, db.ScheduleRetryParams{ID: p.ID, Column2: 300})
	}
}

// RunReconciler runs ReconcileOnce on a timer until ctx ends.
func (s *Service) RunReconciler(ctx context.Context, every time.Duration, batch int) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := s.ReconcileOnce(ctx, batch); err != nil {
				slog.Error("reconcile failed", "error", err)
			} else if n > 0 {
				slog.Info("reconcile pass", "looked_at", n)
			}
		}
	}
}
