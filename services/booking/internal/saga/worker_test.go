package saga_test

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

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/booking/internal/db"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
	"github.com/priyadarshi7/eventx/services/booking/internal/saga"
)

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

func migrations(t *testing.T) []string {
	files, err := filepath.Glob("../../migrations/*.up.sql")
	require.NoError(t, err)
	sort.Strings(files)
	return files
}

func apply(ctx context.Context, p *pgxpool.Pool, files []string) error {
	for _, f := range files {
		sqlText, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if _, err := p.Exec(ctx, string(sqlText)); err != nil {
			return fmt.Errorf("apply %s: %w", f, err)
		}
	}
	return nil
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
		if url, dbErr = dbBox.ConnectionString(ctx, "sslmode=disable", "pool_max_conns=20"); dbErr != nil {
			return
		}
		if dbPool, dbErr = pgxpool.New(ctx, url); dbErr != nil {
			return
		}
		dbErr = apply(ctx, dbPool, migrations(t))
	})
	require.NoError(t, dbErr)
	return dbPool
}

// fake is the payment service as the coordinator sees it.
type fake struct {
	mu      sync.Mutex
	settled bool
	err     error
	calls   []uuid.UUID
	reqID   string
}

func (f *fake) RequestRefund(ctx context.Context, order, _ uuid.UUID, _ string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, order)
	f.reqID = obs.RequestID(ctx)
	return f.settled, f.err
}

// cancelledPaidOrder produces a real saga with one refund ordered, as the application would.
func cancelledPaidOrder(t *testing.T, ctx context.Context) uuid.UUID {
	t.Helper()
	p := pool(t)
	var show, seat uuid.UUID
	require.NoError(t, p.QueryRow(ctx, `INSERT INTO shows (event_id, venue, starts_at) VALUES (gen_random_uuid(), 'PVR', now() + interval '1 day') RETURNING id`).Scan(&show))
	require.NoError(t, p.QueryRow(ctx, `INSERT INTO seats (show_id, label, price_paise) VALUES ($1, 'A1', 500) RETURNING id`, show).Scan(&seat))
	s := reservation.NewStore(p)
	user := uuid.New()
	o, err := s.Reserve(ctx, reservation.ReserveParams{UserID: user, ShowID: show, SeatIDs: []uuid.UUID{seat}, IdempotencyKey: uuid.NewString(), HoldFor: time.Minute})
	require.NoError(t, err)
	_, err = s.PaymentReceived(ctx, o.ID, uuid.New(), o.TotalPaise)
	require.NoError(t, err)
	require.NoError(t, s.Cancel(ctx, o.ID, user))
	return o.ID
}

func clean(t *testing.T) {
	t.Helper()
	_, err := pool(t).Exec(context.Background(), "DELETE FROM saga_refunds")
	require.NoError(t, err)
}

func due(t *testing.T, order uuid.UUID) {
	t.Helper()
	_, err := pool(t).Exec(context.Background(), "UPDATE saga_refunds SET next_attempt_at = now() WHERE order_id = $1", order)
	require.NoError(t, err)
}

type row struct {
	state, lastError, saga string
	attempts               int
	wait                   float64
}

func look(t *testing.T, order uuid.UUID) (r row) {
	t.Helper()
	require.NoError(t, pool(t).QueryRow(context.Background(), `
		SELECT r.state, r.last_error, b.state, r.attempts, extract(epoch FROM r.next_attempt_at - now())::float8
		FROM saga_refunds r JOIN booking_sagas b USING (order_id) WHERE r.order_id = $1`, order).Scan(&r.state, &r.lastError, &r.saga, &r.attempts, &r.wait))
	return r
}

func TestASettledRefundClosesTheCompensation(t *testing.T) {
	clean(t)
	ctx := obs.WithRequestID(context.Background(), "req-cancel-1")
	order := cancelledPaidOrder(t, ctx)
	require.Equal(t, "refunding", look(t, order).saga)

	f := &fake{settled: true}
	n, err := saga.New(pool(t), f).RunOnce(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got := look(t, order)
	require.Equal(t, "done", got.state)
	require.Equal(t, "compensated", got.saga)
	require.Equal(t, "req-cancel-1", f.reqID, "the command is traced to the customer's cancel")

	n, err = saga.New(pool(t), f).RunOnce(context.Background(), 10)
	require.NoError(t, err)
	require.Zero(t, n, "a finished command is never sent again")
}

func TestAPendingOrFailedCommandIsRetriedWithBackoff(t *testing.T) {
	clean(t)
	ctx := context.Background()
	order := cancelledPaidOrder(t, ctx)
	f := &fake{}
	w := saga.New(pool(t), f)

	_, err := w.RunOnce(ctx, 10)
	require.NoError(t, err)
	got := look(t, order)
	require.Equal(t, "pending", got.state)
	require.Equal(t, "refunding", got.saga, "not compensated until the money is back")
	require.Equal(t, 1, got.attempts)
	require.InDelta(t, 5, got.wait, 2)

	n, _ := w.RunOnce(ctx, 10)
	require.Zero(t, n, "not due yet")

	f.err = errors.New("payment unreachable")
	due(t, order)
	_, err = w.RunOnce(ctx, 10)
	require.NoError(t, err)
	got = look(t, order)
	require.Equal(t, 2, got.attempts)
	require.Equal(t, "payment unreachable", got.lastError)
	require.InDelta(t, 10, got.wait, 2, "the pause grows")

	f.err, f.settled = nil, true
	due(t, order)
	_, err = w.RunOnce(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, "compensated", look(t, order).saga)
}

// Money is never abandoned: a command that keeps failing is reported as stuck and still retried.
func TestAStuckRefundIsCountedAndStillRetried(t *testing.T) {
	clean(t)
	ctx := context.Background()
	order := cancelledPaidOrder(t, ctx)
	_, err := pool(t).Exec(ctx, "UPDATE saga_refunds SET attempts = $2 WHERE order_id = $1", order, saga.StuckAfter+20)
	require.NoError(t, err)

	backlog, err := db.New(pool(t)).RefundBacklog(ctx, saga.StuckAfter)
	require.NoError(t, err)
	require.EqualValues(t, 1, backlog.Pending)
	require.EqualValues(t, 1, backlog.Stuck)
	require.GreaterOrEqual(t, backlog.OldestSeconds, 0.0)

	f := &fake{err: errors.New("still broken")}
	_, err = saga.New(pool(t), f).RunOnce(ctx, 10)
	require.NoError(t, err)
	require.Len(t, f.calls, 1, "still tried")
	require.InDelta(t, 300, look(t, order).wait, 3, "at the slowest pace, without overflowing")
}

func TestReplicasNeverSendTheSameCommandAtOnce(t *testing.T) {
	clean(t)
	ctx := context.Background()
	orders := map[uuid.UUID]bool{}
	for i := 0; i < 12; i++ {
		orders[cancelledPaidOrder(t, ctx)] = true
	}
	f := &fake{settled: true}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := saga.New(pool(t), f).RunOnce(ctx, 12)
			require.NoError(t, err)
		}()
	}
	wg.Wait()
	require.Len(t, f.calls, len(orders), "each command sent exactly once")
}

// A worker that dies after claiming a command loses nothing: the lease runs out and it is sent again.
func TestAClaimedCommandSurvivesACrash(t *testing.T) {
	clean(t)
	ctx := context.Background()
	order := cancelledPaidOrder(t, ctx)
	claimed, err := db.New(pool(t)).ClaimRefunds(ctx, 10) // claim, then "crash"
	require.NoError(t, err)
	require.Len(t, claimed, 1)

	got := look(t, order)
	require.Equal(t, "pending", got.state)
	require.InDelta(t, 60, got.wait, 3, "invisible to others for the lease")
	due(t, order) // the lease expires
	f := &fake{settled: true}
	_, err = saga.New(pool(t), f).RunOnce(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, "compensated", look(t, order).saga)
}

func TestRefundingASurplusPaymentLeavesTheOrderConfirmed(t *testing.T) {
	clean(t)
	ctx := context.Background()
	p := pool(t)
	var show, seat uuid.UUID
	require.NoError(t, p.QueryRow(ctx, `INSERT INTO shows (event_id, venue, starts_at) VALUES (gen_random_uuid(), 'PVR', now() + interval '1 day') RETURNING id`).Scan(&show))
	require.NoError(t, p.QueryRow(ctx, `INSERT INTO seats (show_id, label, price_paise) VALUES ($1, 'A1', 500) RETURNING id`, show).Scan(&seat))
	s := reservation.NewStore(p)
	o, err := s.Reserve(ctx, reservation.ReserveParams{UserID: uuid.New(), ShowID: show, SeatIDs: []uuid.UUID{seat}, IdempotencyKey: uuid.NewString(), HoldFor: time.Minute})
	require.NoError(t, err)
	for range 2 {
		_, err = s.PaymentReceived(ctx, o.ID, uuid.New(), o.TotalPaise)
		require.NoError(t, err)
	}
	due(t, o.ID)
	_, err = saga.New(p, &fake{settled: true}).RunOnce(ctx, 10)
	require.NoError(t, err)
	got := look(t, o.ID)
	require.Equal(t, "done", got.state)
	require.Equal(t, "confirmed", got.saga)
}

// The migration must give every order that already exists a saga in the matching state.
func TestTheMigrationBackfillsExistingOrders(t *testing.T) {
	ctx := context.Background()
	_, err := pool(t).Exec(ctx, "CREATE DATABASE backfill")
	require.NoError(t, err)
	cfg := pool(t).Config().Copy()
	cfg.ConnConfig.Database = "backfill"
	old, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	defer old.Close()

	var before, saga7 []string
	for _, f := range migrations(t) {
		if filepath.Base(f) < "000007" {
			before = append(before, f)
		} else if filepath.Base(f) < "000008" {
			saga7 = append(saga7, f)
		}
	}
	require.Len(t, saga7, 1)
	require.NoError(t, apply(ctx, old, before))

	var show uuid.UUID
	require.NoError(t, old.QueryRow(ctx, `INSERT INTO shows (event_id, venue, starts_at) VALUES (gen_random_uuid(), 'PVR', now()) RETURNING id`).Scan(&show))
	want := map[string]string{"pending": "seats_held", "confirmed": "confirmed", "cancelled": "compensated", "expired": "compensated"}
	ids := map[uuid.UUID]string{}
	for status := range want {
		var id uuid.UUID
		require.NoError(t, old.QueryRow(ctx, `INSERT INTO orders (user_id, show_id, status, total_paise, expires_at, idempotency_key)
			VALUES (gen_random_uuid(), $1, $2, 1, now(), gen_random_uuid()::text) RETURNING id`, show, status).Scan(&id))
		ids[id] = want[status]
	}
	require.NoError(t, apply(ctx, old, saga7))

	for id, state := range ids {
		var got string
		require.NoError(t, old.QueryRow(ctx, "SELECT state FROM booking_sagas WHERE order_id = $1", id).Scan(&got))
		require.Equal(t, state, got)
	}
}
