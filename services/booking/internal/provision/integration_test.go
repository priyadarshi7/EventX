package provision_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/priyadarshi7/eventx/services/booking/internal/provision"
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

// fakeCatalog serves one show and counts how often it was asked.
type fakeCatalog struct {
	calls    atomic.Int64
	inFlight atomic.Int64
	maxSeen  atomic.Int64
	delay    time.Duration
	detail   provision.Detail
	err      error
}

func (f *fakeCatalog) FetchShow(_ context.Context, id uuid.UUID) (provision.Detail, error) {
	f.calls.Add(1)
	n := f.inFlight.Add(1)
	defer f.inFlight.Add(-1)
	for {
		m := f.maxSeen.Load()
		if n <= m || f.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(f.delay)
	if f.err != nil {
		return provision.Detail{}, f.err
	}
	d := f.detail
	d.ID = id
	return d, nil
}

func goodDetail() provision.Detail {
	return provision.Detail{
		EventID: uuid.New(), VenueName: "PVR Phoenix", Screen: "Audi 1",
		StartsAt: time.Now().Add(24 * time.Hour),
		Layout: []provision.LayoutRow{
			{Row: "A", Seats: 4, Tier: "recliner"}, {Row: "B", Seats: 6, Tier: "prime"}},
		Prices: map[string]int32{"recliner": 90000, "prime": 45000},
	}
}

func count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, pool(t).QueryRow(context.Background(), q, args...).Scan(&n))
	return n
}

func TestEnsure_CreatesShowAndSeats(t *testing.T) {
	cat := &fakeCatalog{detail: goodDetail()}
	s := provision.New(pool(t), cat)
	id := uuid.New()
	ctx := context.Background()

	require.NoError(t, s.Ensure(ctx, id))
	require.Equal(t, 1, count(t, `SELECT count(*) FROM shows WHERE id=$1`, id), "booking show id IS the catalog show id")
	require.Equal(t, 10, count(t, `SELECT count(*) FROM seats WHERE show_id=$1`, id))
	require.Equal(t, 4, count(t, `SELECT count(*) FROM seats WHERE show_id=$1 AND tier='recliner' AND price_paise=90000 AND status='available'`, id))
	require.Equal(t, 1, count(t, `SELECT count(*) FROM seats WHERE show_id=$1 AND label='B6' AND price_paise=45000`, id))
	require.Equal(t, 1, count(t, `SELECT count(*) FROM shows WHERE id=$1 AND venue='PVR Phoenix / Audi 1'`, id))

	require.NoError(t, s.Ensure(ctx, id))
	require.EqualValues(t, 1, cat.calls.Load(), "second call is answered from memory")

	// A fresh process (empty memory) finds the show in the database: still no catalog call.
	s2 := provision.New(pool(t), cat)
	require.NoError(t, s2.Ensure(ctx, id))
	require.EqualValues(t, 1, cat.calls.Load())
	require.Equal(t, 10, count(t, `SELECT count(*) FROM seats WHERE show_id=$1`, id), "no duplicate seats")
}

// 60 requests on a brand-new show: one catalog fetch, one set of seats.
func TestEnsure_ConcurrentSingleFetch(t *testing.T) {
	cat := &fakeCatalog{detail: goodDetail(), delay: 150 * time.Millisecond}
	s := provision.New(pool(t), cat)
	id := uuid.New()

	var wg sync.WaitGroup
	errs := make(chan error, 60)
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.Ensure(context.Background(), id) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, cat.calls.Load())
	require.Equal(t, 10, count(t, `SELECT count(*) FROM seats WHERE show_id=$1`, id))
}

// Two replicas (separate Service values, no shared memory) provisioning the
// same show at once: the database guarantees one winner and ONE set of seats.
func TestEnsure_TwoReplicasRace(t *testing.T) {
	id := uuid.New()
	cat1 := &fakeCatalog{detail: goodDetail(), delay: 100 * time.Millisecond}
	cat2 := &fakeCatalog{detail: cat1.detail, delay: 100 * time.Millisecond}
	a, b := provision.New(pool(t), cat1), provision.New(pool(t), cat2)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range []*provision.Service{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = s.Ensure(context.Background(), id) }()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.Equal(t, 1, count(t, `SELECT count(*) FROM shows WHERE id=$1`, id))
	require.Equal(t, 10, count(t, `SELECT count(*) FROM seats WHERE show_id=$1`, id))
}

func TestEnsure_UnknownShowIsRememberedBriefly(t *testing.T) {
	cat := &fakeCatalog{err: provision.ErrShowNotFound}
	s := provision.New(pool(t), cat)
	id := uuid.New()

	for i := 0; i < 5; i++ {
		require.ErrorIs(t, s.Ensure(context.Background(), id), provision.ErrShowNotFound)
	}
	require.EqualValues(t, 1, cat.calls.Load(), "random ids cannot hammer catalog")
	require.Equal(t, 0, count(t, `SELECT count(*) FROM shows WHERE id=$1`, id))
}

func TestEnsure_CatalogDownIsNotRemembered(t *testing.T) {
	cat := &fakeCatalog{err: fmt.Errorf("%w: boom", provision.ErrCatalogUnavailable), detail: goodDetail()}
	s := provision.New(pool(t), cat)
	id := uuid.New()

	require.ErrorIs(t, s.Ensure(context.Background(), id), provision.ErrCatalogUnavailable)
	cat.err = nil // catalog recovers
	require.NoError(t, s.Ensure(context.Background(), id), "an outage must not poison the show")
	require.EqualValues(t, 2, cat.calls.Load())
}

func TestEnsure_InvalidShowStoresNothing(t *testing.T) {
	d := goodDetail()
	d.Prices = map[string]int32{"recliner": 90000} // "prime" has no price
	s := provision.New(pool(t), &fakeCatalog{detail: d})
	id := uuid.New()

	err := s.Ensure(context.Background(), id)
	require.True(t, errors.Is(err, provision.ErrInvalidShow), err)
	require.Equal(t, 0, count(t, `SELECT count(*) FROM shows WHERE id=$1`, id), "no show without seats")
	require.Equal(t, 0, count(t, `SELECT count(*) FROM seats WHERE show_id=$1`, id))
}

// A big on-sale touches many DIFFERENT new shows at once. Catalog must never
// see more than the configured number of simultaneous lookups.
func TestEnsure_CapsConcurrentCatalogFetches(t *testing.T) {
	cat := &fakeCatalog{detail: goodDetail(), delay: 100 * time.Millisecond}
	s := provision.New(pool(t), cat)
	s.Tune(5, 5*time.Second, 100, time.Second) // patient: everyone eventually gets a slot

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- s.Ensure(context.Background(), uuid.New()) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 40, cat.calls.Load())
	require.LessOrEqual(t, cat.maxSeen.Load(), int64(5), "catalog never saw more than 5 at once")
}

// When the cap is reached and nobody frees a slot in time, requests are shed
// quickly with a retryable error instead of queueing behind a slow catalog.
func TestEnsure_ShedsLoadWhenSaturated(t *testing.T) {
	cat := &fakeCatalog{detail: goodDetail(), delay: 400 * time.Millisecond}
	s := provision.New(pool(t), cat)
	s.Tune(2, 50*time.Millisecond, 100, time.Second)

	var wg sync.WaitGroup
	var shed, ok atomic.Int64
	var slowest atomic.Int64
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			err := s.Ensure(context.Background(), uuid.New())
			if errors.Is(err, provision.ErrCatalogUnavailable) {
				shed.Add(1)
				if d := time.Since(start).Milliseconds(); d > slowest.Load() {
					slowest.Store(d)
				}
			} else if err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 2, ok.Load(), "only the two that got slots were served")
	require.EqualValues(t, 8, shed.Load())
	require.Less(t, slowest.Load(), int64(300), "shed requests fail fast, not after the 400ms lookup")
	require.LessOrEqual(t, cat.maxSeen.Load(), int64(2))
	require.False(t, s.CatalogCircuitOpen(), "shedding is our choice, not evidence catalog is sick")
}

func TestEnsure_BreakerStopsCallingASickCatalog(t *testing.T) {
	cat := &fakeCatalog{detail: goodDetail(), err: fmt.Errorf("%w: down", provision.ErrCatalogUnavailable)}
	s := provision.New(pool(t), cat)
	s.Tune(10, 100*time.Millisecond, 3, 400*time.Millisecond)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		require.ErrorIs(t, s.Ensure(ctx, uuid.New()), provision.ErrCatalogUnavailable)
	}
	require.True(t, s.CatalogCircuitOpen())
	require.EqualValues(t, 3, cat.calls.Load())

	start := time.Now()
	for i := 0; i < 50; i++ {
		require.ErrorIs(t, s.Ensure(ctx, uuid.New()), provision.ErrCatalogUnavailable)
	}
	require.EqualValues(t, 3, cat.calls.Load(), "open circuit: catalog is left alone")
	require.Less(t, time.Since(start), 200*time.Millisecond)

	// Catalog comes back; after the open period one probe succeeds and the circuit closes.
	cat.err = nil
	time.Sleep(450 * time.Millisecond)
	require.NoError(t, s.Ensure(ctx, uuid.New()))
	require.False(t, s.CatalogCircuitOpen())
	require.NoError(t, s.Ensure(ctx, uuid.New()))
}

// "No such show" is an ANSWER, not an outage: scanners must not be able to
// open the circuit and lock real users out of provisioning.
func TestEnsure_NotFoundNeverOpensTheBreaker(t *testing.T) {
	cat := &fakeCatalog{err: provision.ErrShowNotFound, detail: goodDetail()}
	s := provision.New(pool(t), cat)
	s.Tune(10, 100*time.Millisecond, 3, time.Second)

	for i := 0; i < 20; i++ {
		require.ErrorIs(t, s.Ensure(context.Background(), uuid.New()), provision.ErrShowNotFound)
	}
	require.False(t, s.CatalogCircuitOpen())
	cat.err = nil
	require.NoError(t, s.Ensure(context.Background(), uuid.New()))
}
