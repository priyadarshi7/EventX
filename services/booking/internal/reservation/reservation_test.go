package reservation_test

// Contract tests for reservation.Store.Reserve. They run against a real
// Postgres with the real migrations; skipped with -short.
//
// The concurrency tests are the point of this service: they fail if the
// implementation has ANY gap between "check the seat" and "take the seat".

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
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

	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

var (
	once      sync.Once
	setupErr  error
	pool      *pgxpool.Pool
	container *postgres.PostgresContainer
)

func TestMain(m *testing.M) {
	code := m.Run()
	if pool != nil {
		pool.Close()
	}
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
	os.Exit(code)
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	once.Do(func() {
		ctx := context.Background()
		container, setupErr = postgres.Run(ctx, "postgres:17-alpine",
			postgres.WithDatabase("booking"), postgres.WithUsername("eventx"), postgres.WithPassword("eventx"),
			postgres.BasicWaitStrategies())
		if setupErr != nil {
			return
		}
		var url string
		if url, setupErr = container.ConnectionString(ctx, "sslmode=disable", "pool_max_conns=50"); setupErr != nil {
			return
		}
		if pool, setupErr = pgxpool.New(ctx, url); setupErr != nil {
			return
		}
		files, _ := filepath.Glob("../../migrations/*.up.sql")
		sort.Strings(files)
		for _, f := range files {
			sqlText, err := os.ReadFile(f)
			if err != nil {
				setupErr = err
				return
			}
			if _, err := pool.Exec(ctx, string(sqlText)); err != nil {
				setupErr = fmt.Errorf("apply %s: %w", f, err)
				return
			}
		}
	})
	require.NoError(t, setupErr)
	return pool
}

// seed creates a show with n seats at `price` paise each. Every test gets its
// own show, so tests cannot interfere with each other.
func seed(t *testing.T, n int, price int) (showID uuid.UUID, seatIDs []uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	p := testPool(t)

	require.NoError(t, p.QueryRow(ctx,
		`INSERT INTO shows (event_id, venue, starts_at) VALUES (gen_random_uuid(), 'PVR', now() + interval '1 day') RETURNING id`).Scan(&showID))

	rows, err := p.Query(ctx,
		`INSERT INTO seats (show_id, label, price_paise) SELECT $1, 'S' || g, $2 FROM generate_series(1, $3) g RETURNING id`,
		showID, price, n)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		require.NoError(t, rows.Scan(&id))
		seatIDs = append(seatIDs, id)
	}
	require.NoError(t, rows.Err())
	require.Len(t, seatIDs, n)
	return showID, seatIDs
}

func params(show uuid.UUID, seats ...uuid.UUID) reservation.ReserveParams {
	return reservation.ReserveParams{
		UserID: uuid.New(), ShowID: show, SeatIDs: seats,
		IdempotencyKey: uuid.NewString(), HoldFor: 5 * time.Minute,
	}
}

type seatRow struct {
	Status  string
	OrderID *uuid.UUID
}

func seatState(t *testing.T, id uuid.UUID) seatRow {
	t.Helper()
	var s seatRow
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT status, order_id FROM seats WHERE id = $1`, id).Scan(&s.Status, &s.OrderID))
	return s
}

func countOrders(t *testing.T, showID uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM orders WHERE show_id = $1`, showID).Scan(&n))
	return n
}

func TestReserve_HoldsSeatsAndComputesTotal(t *testing.T) {
	show, seats := seed(t, 5, 25000)
	s := reservation.NewStore(testPool(t))
	p := params(show, seats[0], seats[1])

	o, err := s.Reserve(context.Background(), p)
	require.NoError(t, err)

	require.Equal(t, "pending", o.Status)
	require.Equal(t, p.UserID, o.UserID)
	require.Equal(t, show, o.ShowID)
	require.EqualValues(t, 50000, o.TotalPaise)
	require.ElementsMatch(t, []uuid.UUID{seats[0], seats[1]}, o.SeatIDs)
	require.WithinDuration(t, time.Now().Add(5*time.Minute), o.ExpiresAt, 10*time.Second)

	for _, id := range []uuid.UUID{seats[0], seats[1]} {
		st := seatState(t, id)
		require.Equal(t, "held", st.Status)
		require.Equal(t, &o.ID, st.OrderID)
	}
	require.Equal(t, "available", seatState(t, seats[2]).Status, "untouched seats stay available")
}

func TestReserve_AllOrNothing(t *testing.T) {
	show, seats := seed(t, 3, 100)
	s := reservation.NewStore(testPool(t))

	_, err := s.Reserve(context.Background(), params(show, seats[1]))
	require.NoError(t, err)

	// B wants three seats, one of which is taken: B must get NOTHING.
	b := params(show, seats[0], seats[1], seats[2])
	_, err = s.Reserve(context.Background(), b)
	require.ErrorIs(t, err, reservation.ErrSeatsUnavailable)

	require.Equal(t, "available", seatState(t, seats[0]).Status, "no partial hold")
	require.Equal(t, "available", seatState(t, seats[2]).Status, "no partial hold")
	require.Equal(t, 1, countOrders(t, show), "the failed attempt must not leave an order behind")
}

func TestReserve_SeatFromAnotherShowIsUnavailable(t *testing.T) {
	showA, seatsA := seed(t, 1, 100)
	showB, _ := seed(t, 1, 100)
	_ = showA

	_, err := reservation.NewStore(testPool(t)).Reserve(context.Background(), params(showB, seatsA[0]))
	require.ErrorIs(t, err, reservation.ErrSeatsUnavailable)
	require.Equal(t, "available", seatState(t, seatsA[0]).Status)
}

func TestReserve_ActiveHoldBlocksOthers(t *testing.T) {
	show, seats := seed(t, 1, 100)
	s := reservation.NewStore(testPool(t))

	_, err := s.Reserve(context.Background(), params(show, seats[0]))
	require.NoError(t, err)
	_, err = s.Reserve(context.Background(), params(show, seats[0]))
	require.ErrorIs(t, err, reservation.ErrSeatsUnavailable)
}

// Lazy expiry: no sweeper ran, yet an expired hold is takeable.
func TestReserve_ExpiredHoldCanBeTaken(t *testing.T) {
	show, seats := seed(t, 1, 100)
	s := reservation.NewStore(testPool(t))

	first, err := s.Reserve(context.Background(), params(show, seats[0]))
	require.NoError(t, err)

	_, err = testPool(t).Exec(context.Background(),
		`UPDATE seats SET held_until = now() - interval '1 second' WHERE id = $1`, seats[0])
	require.NoError(t, err)

	second, err := s.Reserve(context.Background(), params(show, seats[0]))
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)

	st := seatState(t, seats[0])
	require.Equal(t, "held", st.Status)
	require.Equal(t, &second.ID, st.OrderID, "the seat now belongs to the new order")
}

func TestReserve_IdempotentReplay(t *testing.T) {
	show, seats := seed(t, 4, 100)
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	p := params(show, seats[0], seats[1])

	first, err := s.Reserve(ctx, p)
	require.NoError(t, err)
	again, err := s.Reserve(ctx, p) // the client retried after a timeout
	require.NoError(t, err)

	require.Equal(t, first.ID, again.ID, "same key returns the same order")
	require.ElementsMatch(t, first.SeatIDs, again.SeatIDs)
	require.Equal(t, 1, countOrders(t, show))

	// Same key, different request: refuse, never silently return the old order.
	other := p
	other.SeatIDs = []uuid.UUID{seats[2]}
	_, err = s.Reserve(ctx, other)
	require.ErrorIs(t, err, reservation.ErrIdempotencyConflict)

	// Keys are scoped per user: another user may reuse the same string.
	third := params(show, seats[3])
	third.IdempotencyKey = p.IdempotencyKey
	_, err = s.Reserve(ctx, third)
	require.NoError(t, err)
}

// The client retries while the first request is still in flight.
func TestReserve_ConcurrentSameKeyCreatesOneOrder(t *testing.T) {
	show, seats := seed(t, 2, 100)
	s := reservation.NewStore(testPool(t))
	p := params(show, seats[0], seats[1])

	const n = 20
	ids := make([]uuid.UUID, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o, err := s.Reserve(context.Background(), p)
			ids[i], errs[i] = o.ID, err
		}()
	}
	wg.Wait()

	for i := 0; i < n; i++ {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i])
	}
	require.Equal(t, 1, countOrders(t, show))
}

func TestReserve_RejectsInvalidRequests(t *testing.T) {
	show, seats := seed(t, 12, 100)
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()

	tooMany := params(show, seats[:reservation.MaxSeatsPerOrder+1]...)
	noKey := params(show, seats[0])
	noKey.IdempotencyKey = ""
	noHold := params(show, seats[0])
	noHold.HoldFor = 0

	cases := map[string]reservation.ReserveParams{
		"no seats":        params(show),
		"too many seats":  tooMany,
		"duplicate seats": params(show, seats[0], seats[0]),
		"no key":          noKey,
		"no hold time":    noHold,
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := s.Reserve(ctx, p)
			require.ErrorIs(t, err, reservation.ErrInvalidRequest)
		})
	}
	require.Equal(t, 0, countOrders(t, show), "invalid requests must not touch the database")
}

// 500 users click the same seat at the same instant. Exactly one wins.
func TestReserve_RaceForOneSeat(t *testing.T) {
	show, seats := seed(t, 1, 100)
	s := reservation.NewStore(testPool(t))

	const n = 500
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // release everyone together
			_, results[i] = s.Reserve(context.Background(), params(show, seats[0]))
		}()
	}
	close(start)
	wg.Wait()

	wins, losses := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, reservation.ErrSeatsUnavailable):
			losses++
		default:
			t.Fatalf("unexpected error (a deadlock or timeout must be handled inside Reserve): %v", err)
		}
	}
	require.Equal(t, 1, wins, "exactly one user gets the seat")
	require.Equal(t, n-1, losses)
	require.Equal(t, 1, countOrders(t, show), "losers must roll back their orders")
	require.Equal(t, "held", seatState(t, seats[0]).Status)
}

// 300 users each want 3 random seats out of 12, listed in RANDOM order.
// Overlapping sets in different orders is the classic deadlock recipe: the
// implementation must lock in a consistent order and survive it.
func TestReserve_OverlappingSetsNoDeadlockNoDoubleBooking(t *testing.T) {
	const seatCount, users, perOrder = 12, 300, 3
	show, seats := seed(t, seatCount, 100)
	s := reservation.NewStore(testPool(t))

	type result struct {
		order reservation.Order
		err   error
	}
	results := make([]result, users)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < users; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pick := make([]uuid.UUID, perOrder)
			for j, idx := range rand.Perm(seatCount)[:perOrder] {
				pick[j] = seats[idx]
			}
			<-start
			o, err := s.Reserve(context.Background(), params(show, pick...))
			results[i] = result{o, err}
		}()
	}
	close(start)
	wg.Wait()

	owner := map[uuid.UUID]uuid.UUID{} // seat -> order that won it
	wins := 0
	for _, r := range results {
		if r.err != nil {
			require.ErrorIs(t, r.err, reservation.ErrSeatsUnavailable, "only 'unavailable' is an acceptable failure")
			continue
		}
		wins++
		require.Len(t, r.order.SeatIDs, perOrder)
		require.EqualValues(t, perOrder*100, r.order.TotalPaise)
		for _, id := range r.order.SeatIDs {
			prev, taken := owner[id]
			require.Falsef(t, taken, "seat %s sold to two orders (%s and %s)", id, prev, r.order.ID)
			owner[id] = r.order.ID
		}
	}
	require.GreaterOrEqual(t, wins, 1)
	require.LessOrEqual(t, wins, seatCount/perOrder)

	// The database agrees with what the callers were told.
	var held int
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM seats WHERE show_id = $1 AND status = 'held'`, show).Scan(&held))
	require.Equal(t, wins*perOrder, held)
	require.Equal(t, wins, countOrders(t, show))
	for id, orderID := range owner {
		require.Equal(t, &orderID, seatState(t, id).OrderID)
	}
}
