package grpcapi_test

// Contract tests for booking's service-to-service gRPC API, run through the REAL client and
// server interceptors (token, request id) over an in-memory connection, against a real Postgres.

import (
	"context"
	"fmt"
	"net"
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
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/priyadarshi7/eventx/libs/obs"
	bookingv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/booking/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/booking/internal/grpcapi"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

const token = "test-service-token"

var (
	dbOnce sync.Once
	dbErr  error
	dbPool *pgxpool.Pool
	dbBox  *postgres.PostgresContainer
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
			postgres.WithDatabase("booking"), postgres.WithUsername("eventx"), postgres.WithPassword("eventx"),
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

func seed(t *testing.T, n int) (show uuid.UUID, seats []uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, pool(t).QueryRow(ctx,
		`INSERT INTO shows (event_id, venue, starts_at) VALUES (gen_random_uuid(), 'PVR', now() + interval '1 day') RETURNING id`).Scan(&show))
	rows, err := pool(t).Query(ctx,
		`INSERT INTO seats (show_id, label, price_paise) SELECT $1, 'S' || g, 25000 FROM generate_series(1, $2) g RETURNING id`, show, n)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		seats = append(seats, id)
	}
	require.NoError(t, rows.Err())
	return show, seats
}

func reserve(t *testing.T, s *reservation.Store, show uuid.UUID, user uuid.UUID, hold time.Duration, seats ...uuid.UUID) reservation.Order {
	t.Helper()
	o, err := s.Reserve(context.Background(), reservation.ReserveParams{
		UserID: user, ShowID: show, SeatIDs: seats, IdempotencyKey: uuid.NewString(), HoldFor: hold,
	})
	require.NoError(t, err)
	return o
}

// serve starts the real gRPC server (with its interceptors) in memory and returns a dialer that
// connects with the given token.
func serve(t *testing.T, orders grpcapi.Orders) func(token string) bookingv1.BookingInternalServiceClient {
	t.Helper()
	srv, err := rpc.NewServer("booking-test", token)
	require.NoError(t, err)
	bookingv1.RegisterBookingInternalServiceServer(srv, grpcapi.New(orders))
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	dialer := grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) })
	return func(tok string) bookingv1.BookingInternalServiceClient {
		conn, err := rpc.Dial("passthrough:///bufnet", tok, dialer)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return bookingv1.NewBookingInternalServiceClient(conn)
	}
}

func want(t *testing.T, err error, code codes.Code, reason string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, status.Code(err), err.Error())
	if reason != "" {
		require.Equal(t, reason, rpc.Reason(err))
	}
}

// Only the payment service may call: a wrong token, an empty token and no token at all are refused.
func TestServiceTokenIsRequired(t *testing.T) {
	dial := serve(t, reservation.NewStore(pool(t)))
	req := report(uuid.New(), uuid.New(), 100)
	ctx := context.Background()

	_, err := dial("wrong").ReportPayment(ctx, req)
	want(t, err, codes.Unauthenticated, "")
	_, err = dial("").ReportPayment(ctx, req)
	want(t, err, codes.Unauthenticated, "")

	// Right token: the call gets as far as booking, which has never heard of this order.
	_, err = dial(token).ReportPayment(ctx, req)
	want(t, err, codes.NotFound, grpcapi.ReasonOrderNotFound)
}

func TestAServerWithoutATokenRefusesToStart(t *testing.T) {
	_, err := rpc.NewServer("booking-test", "")
	require.Error(t, err, "an empty INTERNAL_TOKEN must never mean 'no authentication'")
}

func TestBeginPaymentAndConfirm(t *testing.T) {
	store := reservation.NewStore(pool(t))
	c := serve(t, store)(token)
	ctx := context.Background()
	show, seats := seed(t, 2)
	user := uuid.New()
	o := reserve(t, store, show, user, 10*time.Minute, seats[0], seats[1])

	// Bad input.
	_, err := c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: "nope", UserId: user.String()})
	want(t, err, codes.InvalidArgument, "INVALID_ORDER_ID")
	_, err = c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: o.ID.String()})
	want(t, err, codes.InvalidArgument, "INVALID_USER_ID")

	// The order must be the named user's: a different user looks like a missing order.
	_, err = c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: o.ID.String(), UserId: uuid.NewString()})
	want(t, err, codes.NotFound, grpcapi.ReasonOrderNotFound)

	before := time.Now().Add(10 * time.Minute)
	resp, err := c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: o.ID.String(), UserId: user.String()})
	require.NoError(t, err)
	got := resp.GetOrder()
	require.Equal(t, user.String(), got.GetUserId())
	require.EqualValues(t, 50000, got.GetTotalPaise(), "the amount comes from booking, never from the caller")
	require.Len(t, got.GetSeatIds(), 2)
	require.True(t, got.GetExpiresAt().AsTime().After(before.Add(4*time.Minute)), "the hold now outlives the checkout")

	// Reporting the money books the seats, and repeating it (a retry, a duplicate webhook) gets the
	// same decision.
	paid := report(o.ID, uuid.New(), 50000)
	for i := 0; i < 2; i++ {
		cr, err := c.ReportPayment(ctx, paid)
		require.NoError(t, err)
		require.Equal(t, bookingv1.PaymentDecision_PAYMENT_DECISION_CONFIRMED, cr.GetDecision())
		require.Equal(t, "confirmed", cr.GetOrder().GetStatus())
	}
	// A SECOND payment for the same order is handed back.
	second, err := c.ReportPayment(ctx, report(o.ID, uuid.New(), 50000))
	require.NoError(t, err)
	require.Equal(t, bookingv1.PaymentDecision_PAYMENT_DECISION_REFUND, second.GetDecision())
	require.Equal(t, reservation.ReasonSuperseded, second.GetReason())

	_, err = c.ReportPayment(ctx, &bookingv1.ReportPaymentRequest{OrderId: o.ID.String(), PaymentId: "x"})
	want(t, err, codes.InvalidArgument, "INVALID_PAYMENT_ID")

	// A paid order cannot start another payment.
	_, err = c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: o.ID.String(), UserId: user.String()})
	want(t, err, codes.FailedPrecondition, grpcapi.ReasonAlreadyConfirmed)
}

// Starting a payment protects the seats: without it a short hold could lapse mid-checkout and be
// sold to someone else while the first buyer is entering an OTP.
func TestExtendedHoldSurvivesTheOriginalDeadline(t *testing.T) {
	store := reservation.NewStore(pool(t))
	c := serve(t, store)(token)
	ctx := context.Background()
	show, seats := seed(t, 1)
	user := uuid.New()
	o := reserve(t, store, show, user, 250*time.Millisecond, seats[0])

	_, err := c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: o.ID.String(), UserId: user.String()})
	require.NoError(t, err)

	time.Sleep(450 * time.Millisecond) // the original hold is over
	_, err = store.Reserve(ctx, reservation.ReserveParams{
		UserID: uuid.New(), ShowID: show, SeatIDs: seats, IdempotencyKey: uuid.NewString(), HoldFor: time.Minute,
	})
	require.ErrorIs(t, err, reservation.ErrSeatsUnavailable, "the extended hold still protects the seat")

	got, err := c.ReportPayment(ctx, report(o.ID, uuid.New(), 25000))
	require.NoError(t, err)
	require.Equal(t, bookingv1.PaymentDecision_PAYMENT_DECISION_CONFIRMED, got.GetDecision())
}

// Money arrived too late: the hold lapsed and the seat was sold to someone else. The coordinator
// must DECIDE to refund, so the seat is never sold twice.
func TestLatePaymentAfterTheSeatWasResold(t *testing.T) {
	store := reservation.NewStore(pool(t))
	c := serve(t, store)(token)
	ctx := context.Background()
	show, seats := seed(t, 1)
	user := uuid.New()
	o := reserve(t, store, show, user, 150*time.Millisecond, seats[0])

	time.Sleep(300 * time.Millisecond)
	_, err := c.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: o.ID.String(), UserId: user.String()})
	want(t, err, codes.FailedPrecondition, grpcapi.ReasonHoldExpired) // too late to start paying

	reserve(t, store, show, uuid.New(), 10*time.Minute, seats[0]) // someone else takes the seat

	got, err := c.ReportPayment(ctx, report(o.ID, uuid.New(), 25000))
	require.NoError(t, err)
	require.Equal(t, bookingv1.PaymentDecision_PAYMENT_DECISION_REFUND, got.GetDecision())
	require.Equal(t, reservation.ReasonSeatsLost, got.GetReason())

	_, err = c.ReportPayment(ctx, report(uuid.New(), uuid.New(), 25000))
	want(t, err, codes.NotFound, grpcapi.ReasonOrderNotFound)
}

func report(order, payment uuid.UUID, amount int64) *bookingv1.ReportPaymentRequest {
	return &bookingv1.ReportPaymentRequest{OrderId: order.String(), PaymentId: payment.String(), AmountPaise: amount}
}

// The request id of the caller reaches booking's context, so booking's logs and the outbox events
// it writes carry the id of the request that started it all.
func TestRequestIDCrossesTheCall(t *testing.T) {
	seen := make(chan string, 1)
	dial := serve(t, spy{seen: seen})
	ctx := obs.WithRequestID(context.Background(), "trace-123")
	_, err := dial(token).ReportPayment(ctx, report(uuid.New(), uuid.New(), 1))
	require.NoError(t, err)
	require.Equal(t, "trace-123", <-seen)
}

type spy struct{ seen chan string }

func (s spy) BeginPayment(context.Context, uuid.UUID, uuid.UUID, time.Duration) (reservation.Order, error) {
	return reservation.Order{}, nil
}

func (s spy) PaymentReceived(ctx context.Context, _, _ uuid.UUID, _ int64) (reservation.Decision, error) {
	s.seen <- obs.RequestID(ctx)
	return reservation.Decision{Order: reservation.Order{ID: uuid.New(), UserID: uuid.New(), ShowID: uuid.New(), Status: "confirmed"}}, nil
}

// An unexpected failure is INTERNAL and says nothing about the order: payment must retry, not refund.
func TestUnexpectedErrorsAreNotVerdicts(t *testing.T) {
	dial := serve(t, failing{})
	_, err := dial(token).ReportPayment(context.Background(), report(uuid.New(), uuid.New(), 1))
	want(t, err, codes.Internal, "")
	require.NotContains(t, err.Error(), "secret database detail", "internal errors must not leak")
}

type failing struct{}

func (failing) BeginPayment(context.Context, uuid.UUID, uuid.UUID, time.Duration) (reservation.Order, error) {
	return reservation.Order{}, fmt.Errorf("secret database detail")
}

func (failing) PaymentReceived(context.Context, uuid.UUID, uuid.UUID, int64) (reservation.Decision, error) {
	return reservation.Decision{}, fmt.Errorf("secret database detail")
}
