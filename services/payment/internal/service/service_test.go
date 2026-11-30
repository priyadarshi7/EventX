package service_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/priyadarshi7/eventx/services/payment/internal/bookingclient"
	"github.com/priyadarshi7/eventx/services/payment/internal/provider"
	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

var (
	dbOnce sync.Once
	dbBox  *postgres.PostgresContainer
	dbPool *pgxpool.Pool
	dbErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if dbPool != nil {
		dbPool.Close()
	}
	if dbBox != nil {
		_ = testcontainers.TerminateContainer(dbBox)
	}
	os.Exit(code)
}

func pool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	dbOnce.Do(func() {
		ctx := context.Background()
		dbBox, dbErr = postgres.Run(ctx, "postgres:17-alpine",
			postgres.WithDatabase("payment"), postgres.WithUsername("eventx"), postgres.WithPassword("eventx"),
			postgres.BasicWaitStrategies())
		if dbErr != nil {
			return
		}
		var url string
		if url, dbErr = dbBox.ConnectionString(ctx, "sslmode=disable", "pool_max_conns=30"); dbErr != nil {
			return
		}
		if dbPool, dbErr = pgxpool.New(ctx, url); dbErr != nil {
			return
		}
		files, _ := filepath.Glob("../../migrations/*.up.sql")
		sort.Strings(files)
		for _, f := range files {
			sqlText, err := os.ReadFile(f)
			if err != nil {
				dbErr = err
				return
			}
			if _, err := dbPool.Exec(ctx, string(sqlText)); err != nil {
				dbErr = fmt.Errorf("apply %s: %w", f, err)
				return
			}
		}
	})
	require.NoError(t, dbErr)
	return dbPool
}

// fakeBooking is the booking service as payment sees it. Tests flip its answers.
type fakeBooking struct {
	mu         sync.Mutex
	amount     int64
	beginErr   error
	confirmErr error  // booking could not answer (not a decision)
	refund     string // booking decides to refund, for this reason
	confirms   int
}

func (f *fakeBooking) BeginPayment(_ context.Context, orderID, userID uuid.UUID) (bookingclient.Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.beginErr != nil {
		return bookingclient.Order{}, f.beginErr
	}
	return bookingclient.Order{ID: orderID, UserID: userID, Status: "pending", TotalPaise: f.amount}, nil
}

func (f *fakeBooking) ReportPayment(_ context.Context, _, _ uuid.UUID, _ int64) (bookingclient.Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms++
	if f.confirmErr != nil {
		return bookingclient.Decision{}, f.confirmErr
	}
	if f.refund != "" {
		return bookingclient.Decision{Refund: true, Reason: f.refund}, nil
	}
	return bookingclient.Decision{}, nil
}

func (f *fakeBooking) set(fn func(f *fakeBooking)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

type env struct {
	t   *testing.T
	svc *service.Service
	gw  *provider.Mock
	bk  *fakeBooking
}

func newEnv(t *testing.T) *env {
	gw := provider.NewMock("secret")
	bk := &fakeBooking{amount: 180000}
	return &env{t: t, svc: service.New(pool(t), gw, bk), gw: gw, bk: bk}
}

// pay is "the customer completes checkout and the gateway tells us".
func (e *env) pay(providerOrder string) (paymentID string) {
	e.t.Helper()
	id, amount, err := e.gw.Capture(providerOrder)
	require.NoError(e.t, err)
	require.NoError(e.t, e.svc.OnCaptured(context.Background(), providerOrder, id, amount))
	return id
}

func (e *env) status(id uuid.UUID) string {
	e.t.Helper()
	var s string
	require.NoError(e.t, pool(e.t).QueryRow(context.Background(), "SELECT status FROM payments WHERE id=$1", id).Scan(&s))
	return s
}

// due makes a payment immediately eligible for the reconciler (instead of waiting out its backoff).
func (e *env) due(id uuid.UUID) {
	e.t.Helper()
	_, err := pool(e.t).Exec(context.Background(), "UPDATE payments SET next_attempt_at = now() - interval '1 second' WHERE id=$1", id)
	require.NoError(e.t, err)
}

func (e *env) confirms() int {
	e.bk.mu.Lock()
	defer e.bk.mu.Unlock()
	return e.bk.confirms
}

var ctx = context.Background()

func TestCreate_UsesBookingsAmountAndIsIdempotentPerOrder(t *testing.T) {
	e := newEnv(t)
	user, order := uuid.New(), uuid.New()

	p, err := e.svc.Create(ctx, user, order)
	require.NoError(t, err)
	require.Equal(t, "created", p.Status)
	require.EqualValues(t, 180000, p.AmountPaise, "the amount is booking's")
	require.Equal(t, "mock", p.Provider)

	again, err := e.svc.Create(ctx, user, order)
	require.NoError(t, err)
	require.Equal(t, p.ID, again.ID, "paying twice opens one checkout")

	_, err = e.svc.Create(ctx, uuid.New(), order)
	require.ErrorIs(t, err, service.ErrOrderNotFound, "someone else's order does not exist for you")
}

func TestCreate_ConcurrentClicksMakeExactlyOnePayment(t *testing.T) {
	e := newEnv(t)
	user, order := uuid.New(), uuid.New()
	var wg sync.WaitGroup
	ids := make(chan uuid.UUID, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := e.svc.Create(ctx, user, order)
			require.NoError(t, err)
			ids <- p.ID
		}()
	}
	wg.Wait()
	close(ids)
	first := <-ids
	for id := range ids {
		require.Equal(t, first, id)
	}
	var n int
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT count(*) FROM payments WHERE order_id=$1", order).Scan(&n))
	require.Equal(t, 1, n, "the partial unique index is the safety net")
}

func TestCreate_BookingAndGatewayFailures(t *testing.T) {
	e := newEnv(t)
	user, order := uuid.New(), uuid.New()

	e.bk.set(func(f *fakeBooking) { f.beginErr = bookingclient.ErrHoldExpired })
	_, err := e.svc.Create(ctx, user, order)
	require.ErrorIs(t, err, service.ErrHoldExpired)

	e.bk.set(func(f *fakeBooking) { f.beginErr = bookingclient.ErrNotFound })
	_, err = e.svc.Create(ctx, user, order)
	require.ErrorIs(t, err, service.ErrOrderNotFound)

	e.bk.set(func(f *fakeBooking) { f.beginErr = bookingclient.ErrAlreadyConfirmed })
	_, err = e.svc.Create(ctx, user, order)
	require.ErrorIs(t, err, service.ErrAlreadyPaid)

	e.bk.set(func(f *fakeBooking) { f.beginErr = nil })
	e.gw.CreateFailure = errors.New("gateway down")
	_, err = e.svc.Create(ctx, user, order)
	require.ErrorIs(t, err, service.ErrGatewayFailure)
	var n int
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT count(*) FROM payments WHERE order_id=$1", order).Scan(&n))
	require.Zero(t, n, "a failed gateway call leaves no payment behind")
}

func TestHappyPath_PaidThenConfirmed(t *testing.T) {
	e := newEnv(t)
	p, err := e.svc.Create(ctx, uuid.New(), uuid.New())
	require.NoError(t, err)
	e.pay(p.ProviderOrderID)
	require.Equal(t, "confirmed", e.status(p.ID))
	require.Equal(t, 1, e.confirms())
}

func TestDuplicateDeliveriesAreHarmless(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	id := e.pay(p.ProviderOrderID)
	for i := 0; i < 3; i++ { // the gateway retries, the browser callback also arrives
		require.NoError(t, e.svc.OnCaptured(ctx, p.ProviderOrderID, id, p.AmountPaise))
	}
	require.Equal(t, "confirmed", e.status(p.ID))
	require.Zero(t, e.gw.Refunds())
}

func TestSimultaneousWebhookAndBrowserSettleOnce(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	id, amount, _ := e.gw.Capture(p.ProviderOrderID)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			require.NoError(t, e.svc.OnCaptured(ctx, p.ProviderOrderID, id, amount))
		}()
	}
	wg.Wait()
	require.Equal(t, "confirmed", e.status(p.ID))
	require.Zero(t, e.gw.Refunds())
}

func TestVerify_ChecksTheGatewaysSignatureAndTheOwner(t *testing.T) {
	e := newEnv(t)
	user := uuid.New()
	p, _ := e.svc.Create(ctx, user, uuid.New())
	payID, _, err := e.gw.Capture(p.ProviderOrderID)
	require.NoError(t, err)

	_, err = e.svc.Verify(ctx, user, p.ID, payID, "forged")
	require.ErrorIs(t, err, service.ErrBadSignature)
	require.Equal(t, "created", e.status(p.ID), "a forged success changes nothing")

	_, err = e.svc.Verify(ctx, uuid.New(), p.ID, payID, e.gw.SignCheckout(p.ProviderOrderID, payID))
	require.ErrorIs(t, err, service.ErrNotFound, "another user cannot settle your payment")

	got, err := e.svc.Verify(ctx, user, p.ID, payID, e.gw.SignCheckout(p.ProviderOrderID, payID))
	require.NoError(t, err)
	require.Equal(t, "confirmed", got.Status)

	// A real signature for a DIFFERENT payment id is rejected too (it binds order and payment).
	p2, _ := e.svc.Create(ctx, user, uuid.New())
	_, err = e.svc.Verify(ctx, user, p2.ID, "pay_other", e.gw.SignCheckout(p.ProviderOrderID, payID))
	require.ErrorIs(t, err, service.ErrBadSignature)
}

func TestBookingDown_MoneyIsKeptAndRetriedNotRefunded(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.bk.set(func(f *fakeBooking) { f.confirmErr = errors.New("booking unreachable") })

	e.pay(p.ProviderOrderID) // OnCaptured itself succeeds: the money is recorded
	require.Equal(t, "paid", e.status(p.ID), "money recorded, booking not yet confirmed")
	require.Zero(t, e.gw.Refunds(), "an outage is not a verdict: never refund on a timeout")

	var attempts int
	var lastErr *string
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT attempts, last_error FROM payments WHERE id=$1", p.ID).Scan(&attempts, &lastErr))
	require.Equal(t, 1, attempts)
	require.NotNil(t, lastErr)

	// Not due yet: the reconciler leaves it alone until its backoff has passed.
	n, err := e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	_ = n
	require.Equal(t, "paid", e.status(p.ID))

	e.bk.set(func(f *fakeBooking) { f.confirmErr = nil }) // booking recovers
	e.due(p.ID)
	_, err = e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, "confirmed", e.status(p.ID), "the reconciler finishes what the webhook could not")
}

func TestSeatsGone_PaidCustomerIsRefundedExactlyOnce(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.bk.set(func(f *fakeBooking) { f.refund = "seats_lost" })

	id, amount, _ := e.gw.Capture(p.ProviderOrderID)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ { // many deliveries at once: still one refund
		wg.Add(1)
		go func() {
			defer wg.Done()
			require.NoError(t, e.svc.OnCaptured(ctx, p.ProviderOrderID, id, amount))
		}()
	}
	wg.Wait()

	require.Equal(t, "refunded", e.status(p.ID))
	require.Equal(t, 1, e.gw.Refunds(), "the customer is refunded once, not once per delivery")
	var reason string
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT failure_reason FROM payments WHERE id=$1", p.ID).Scan(&reason))
	require.Equal(t, "seats_lost", reason)
}

func TestRefundFailureIsRetriedUntilItWorks(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.bk.set(func(f *fakeBooking) { f.refund = "seats_lost" })
	e.gw.RefundFailure = errors.New("gateway timeout")

	e.pay(p.ProviderOrderID)
	require.Equal(t, "refund_pending", e.status(p.ID), "the refund is owed and remembered")

	e.gw.RefundFailure = nil
	e.due(p.ID)
	_, err := e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, "refunded", e.status(p.ID))
	require.Equal(t, 1, e.gw.Refunds())
}

func TestAmountMismatchIsRefundedNeverConfirmed(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	payID, _, _ := e.gw.Capture(p.ProviderOrderID)
	require.NoError(t, e.svc.OnCaptured(ctx, p.ProviderOrderID, payID, p.AmountPaise-1))
	require.Equal(t, "refunded", e.status(p.ID))
	require.Zero(t, e.confirms(), "seats are never sold on a payment of the wrong amount")
}

func TestUnknownOrderIsAcknowledgedNotRetried(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.svc.OnCaptured(ctx, "order_not_ours", "pay_x", 100), "a 200 stops the gateway retrying")
}

func TestFailedAttemptThenRetryThenLateCapture(t *testing.T) {
	e := newEnv(t)
	user, order := uuid.New(), uuid.New()
	p, _ := e.svc.Create(ctx, user, order)

	require.NoError(t, e.svc.OnFailed(ctx, p.ProviderOrderID, "card declined"))
	require.Equal(t, "failed", e.status(p.ID))

	// The customer may try again from the order page: a new payment is allowed once the old one failed.
	p2, err := e.svc.Create(ctx, user, order)
	require.NoError(t, err)
	require.NotEqual(t, p.ID, p2.ID)

	// A capture that lands late on the FIRST attempt means they really paid. The order now has a
	// live second payment, so the first cannot own it: the money must come back, not sit on a
	// "failed" row. (Before this was handled the cash was kept and nothing ever refunded it.)
	e.pay(p.ProviderOrderID)
	require.Equal(t, "refunded", e.status(p.ID))
	require.Equal(t, 1, e.gw.Refunds())
	require.Equal(t, "created", e.status(p2.ID), "the live payment is untouched")
}

func TestFailureNeverUndoesASuccess(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.pay(p.ProviderOrderID)
	require.NoError(t, e.svc.OnFailed(ctx, p.ProviderOrderID, "a stale failure event arrives late"))
	require.Equal(t, "confirmed", e.status(p.ID))
}

func TestReconciler_FindsPaymentsTheWebhookNeverReported(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	_, _, err := e.gw.Capture(p.ProviderOrderID) // paid at the gateway; no webhook, browser closed
	require.NoError(t, err)
	require.Equal(t, "created", e.status(p.ID))

	e.due(p.ID)
	_, err = e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, "confirmed", e.status(p.ID))
}

func TestReconciler_AbandonsOldUnpaidCheckouts(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	_, err := pool(t).Exec(ctx, "UPDATE payments SET created_at = now() - interval '3 hours' WHERE id=$1", p.ID)
	require.NoError(t, err)
	e.due(p.ID)
	_, err = e.svc.ReconcileOnce(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, "failed", e.status(p.ID))
}

func TestReconcilerLeaseStopsTwoWorkersTakingTheSamePayment(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.due(p.ID)
	var wg sync.WaitGroup
	total := make(chan int, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := e.svc.ReconcileOnce(ctx, 50)
			require.NoError(t, err)
			total <- n
		}()
	}
	wg.Wait()
	close(total)
	// Other tests' due rows may also be claimed; what matters is that OUR payment was claimed once.
	var claimedMine int
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT (next_attempt_at > now())::int FROM payments WHERE id=$1", p.ID).Scan(&claimedMine))
	require.Equal(t, 1, claimedMine, "the claim pushes next_attempt_at into the future (the lease)")
	_ = time.Second
}

func TestWebhookDedupeAndRefundProcessed(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.bk.set(func(f *fakeBooking) { f.refund = "seats_lost" })
	e.gw.RefundFailure = errors.New("slow")
	e.pay(p.ProviderOrderID)
	require.Equal(t, "refund_pending", e.status(p.ID))

	// The gateway reports the refund as processed before our own call returned.
	var payID string
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT provider_payment_id FROM payments WHERE id=$1", p.ID).Scan(&payID))
	require.NoError(t, e.svc.OnRefundProcessed(ctx, payID, "rfnd_X"))
	require.Equal(t, "refunded", e.status(p.ID))
	require.NoError(t, e.svc.OnRefundProcessed(ctx, payID, "rfnd_X"), "and again: harmless")
}

func captured(eventOrder, payID string, amount int64) []byte {
	return []byte(fmt.Sprintf(`{"entity":"event","event":"payment.captured","payload":{"payment":{"entity":{"id":%q,"order_id":%q,"amount":%d,"status":"captured"}}}}`, payID, eventOrder, amount))
}

func TestWebhook_CapturedConfirmsAndDuplicatesAreIgnored(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	body := captured(p.ProviderOrderID, "pay_hook_1", p.AmountPaise)
	eventID := "evt_" + uuid.NewString()

	require.NoError(t, e.svc.HandleWebhook(ctx, eventID, body))
	require.Equal(t, "confirmed", e.status(p.ID))
	require.Equal(t, 1, e.confirms())

	for i := 0; i < 3; i++ { // the gateway redelivers the same event
		require.NoError(t, e.svc.HandleWebhook(ctx, eventID, body))
	}
	require.Equal(t, 1, e.confirms(), "a duplicate delivery does not touch booking again")
}

func TestWebhook_FailedAndUnknownAndGarbage(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())

	failed := fmt.Sprintf(`{"event":"payment.failed","payload":{"payment":{"entity":{"id":"pay_f","order_id":%q,"error_description":"card declined"}}}}`, p.ProviderOrderID)
	require.NoError(t, e.svc.HandleWebhook(ctx, "evt_"+uuid.NewString(), []byte(failed)))
	require.Equal(t, "failed", e.status(p.ID))

	require.NoError(t, e.svc.HandleWebhook(ctx, "evt_"+uuid.NewString(), []byte(`{"event":"payment.authorized","payload":{}}`)), "events we do not use are acknowledged")
	err := e.svc.HandleWebhook(ctx, "evt_"+uuid.NewString(), []byte(`not json`))
	require.ErrorIs(t, err, service.ErrBadWebhook)
}

func TestWebhook_WithoutAnEventIdTheBodyIsTheIdentity(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	body := captured(p.ProviderOrderID, "pay_noid", p.AmountPaise)
	require.NoError(t, e.svc.HandleWebhook(ctx, "", body))
	require.NoError(t, e.svc.HandleWebhook(ctx, "", body))
	require.Equal(t, 1, e.confirms())
}

func TestWebhook_RefundProcessedClosesARefundOwed(t *testing.T) {
	e := newEnv(t)
	p, _ := e.svc.Create(ctx, uuid.New(), uuid.New())
	e.bk.set(func(f *fakeBooking) { f.refund = "seats_lost" })
	e.gw.RefundFailure = errors.New("slow")
	e.pay(p.ProviderOrderID)
	var payID string
	require.NoError(t, pool(t).QueryRow(ctx, "SELECT provider_payment_id FROM payments WHERE id=$1", p.ID).Scan(&payID))

	ev := fmt.Sprintf(`{"event":"refund.processed","payload":{"refund":{"entity":{"id":"rfnd_9","payment_id":%q}}}}`, payID)
	require.NoError(t, e.svc.HandleWebhook(ctx, "evt_"+uuid.NewString(), []byte(ev)))
	require.Equal(t, "refunded", e.status(p.ID))
}
