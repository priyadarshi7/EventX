package queue_test

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/priyadarshi7/eventx/services/waitingroom/internal/queue"
)

var (
	rdb       *redis.Client
	container *tcredis.RedisContainer
	setupErr  error
	once      sync.Once
)

func TestMain(m *testing.M) {
	code := m.Run()
	if rdb != nil {
		_ = rdb.Close()
	}
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
	os.Exit(code)
}

func client(t *testing.T) *redis.Client {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	once.Do(func() {
		ctx := context.Background()
		if container, setupErr = tcredis.Run(ctx, "redis:7-alpine"); setupErr != nil {
			return
		}
		var url string
		if url, setupErr = container.ConnectionString(ctx); setupErr != nil {
			return
		}
		var opts *redis.Options
		if opts, setupErr = redis.ParseURL(url); setupErr != nil {
			return
		}
		rdb = redis.NewClient(opts)
	})
	require.NoError(t, setupErr)
	return rdb
}

// clock is time the test moves by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) to(t time.Time) { c.mu.Lock(); defer c.mu.Unlock(); c.t = t }
func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type fixture struct {
	*testing.T
	q     *queue.Store
	clock *clock
	event uuid.UUID
	sale  time.Time
}

// setup makes a queue whose sale starts in 30 minutes, so the waiting room is already open.
// Each test uses its own event, so tests share one Redis without seeing each other.
func setup(t *testing.T, perMinute int) fixture {
	t.Helper()
	start := time.Now().UTC().Truncate(time.Second)
	c := &clock{t: start}
	f := fixture{T: t, q: queue.New(client(t), queue.WithClock(c.now)), clock: c, event: uuid.New(), sale: start.Add(30 * time.Minute)}
	require.NoError(t, f.q.Configure(context.Background(), f.event, queue.Config{
		SaleStartsAt: f.sale, AdmitPerMinute: perMinute, Window: 4 * time.Minute, MaxTickets: 4,
	}))
	return f
}

func (f fixture) join(user uuid.UUID) queue.Place {
	f.Helper()
	p, err := f.q.Join(context.Background(), f.event, user)
	require.NoError(f, err)
	return p
}

func (f fixture) status(user uuid.UUID) queue.Place {
	f.Helper()
	p, err := f.q.Status(context.Background(), f.event, user)
	require.NoError(f, err)
	return p
}

func (f fixture) admit() int {
	f.Helper()
	n, err := f.q.Admit(context.Background(), f.event)
	require.NoError(f, err)
	return n
}

func (f fixture) joinMany(n int) []uuid.UUID {
	f.Helper()
	users := make([]uuid.UUID, n)
	for i := range users {
		users[i] = uuid.New()
		f.join(users[i])
	}
	return users
}

func TestNoQueue_EveryonePasses(t *testing.T) {
	q := queue.New(client(t))
	p, err := q.Join(context.Background(), uuid.New(), uuid.New())
	require.NoError(t, err)
	require.Equal(t, queue.NoQueue, p.State)
}

func TestRoomOpensOneHourBeforeTheSale(t *testing.T) {
	f := setup(t, 60)
	f.clock.to(f.sale.Add(-queue.LobbyLead - time.Second))
	early := uuid.New()
	p := f.join(early)
	require.Equal(t, queue.NotOpen, p.State)
	require.Equal(t, f.sale.Add(-queue.LobbyLead), p.At)

	f.clock.to(f.sale.Add(-queue.LobbyLead))
	require.Equal(t, queue.None, f.status(early).State, "an early attempt must not have saved a place")
	require.Equal(t, queue.Lobby, f.join(early).State)
}

func TestWaitingRoomHasNoPositionsAndAdmitsNobody(t *testing.T) {
	f := setup(t, 60_000)
	user := uuid.New()
	p := f.join(user)
	require.Equal(t, queue.Lobby, p.State)
	require.Zero(t, p.Position)
	require.Equal(t, f.sale, p.At)

	f.clock.to(f.sale.Add(-time.Millisecond))
	require.Zero(t, f.admit(), "nobody gets in before the sale starts")
}

// Arriving early must buy nothing: the order at the start is unrelated to the order of arrival.
func TestWaitingRoomOrderIsRandom(t *testing.T) {
	f := setup(t, 60)
	const n = 1000
	users := f.joinMany(n) // users[0] arrived first
	f.clock.to(f.sale)

	var sumSquares float64
	seen := map[int]bool{}
	for arrival, user := range users {
		p := f.status(user)
		require.Equal(t, queue.Queued, p.State)
		seen[p.Position] = true
		d := float64(arrival + 1 - p.Position)
		sumSquares += d * d
	}
	require.Len(t, seen, n, "every position from 1 to n is held by exactly one buyer")

	// Spearman's rank correlation: 1 means first come first served, 0 means unrelated. For a random
	// order of 1000 it strays about 0.03 from 0, so 0.15 fails by chance about once in a million runs.
	rho := 1 - 6*sumSquares/(float64(n)*(float64(n)*float64(n)-1))
	require.InDelta(t, 0, rho, 0.15, "the waiting room order follows arrival order")
}

func TestLateArrivalsJoinTheBackInOrder(t *testing.T) {
	f := setup(t, 60)
	f.joinMany(50)
	f.clock.to(f.sale)
	late := f.joinMany(5)
	for i, user := range late {
		require.Equal(t, 51+i, f.status(user).Position)
	}
}

func TestOnePlacePerAccount(t *testing.T) {
	f := setup(t, 60)
	f.joinMany(200)
	user := uuid.New()
	f.join(user)

	// Fifty tabs, all joining again.
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.q.Join(context.Background(), f.event, user)
			require.NoError(t, err)
		}()
	}
	f.clock.to(f.sale)
	first := f.status(user).Position
	wg.Wait()
	for range 20 {
		require.Equal(t, first, f.join(user).Position, "joining again must never re-roll the place")
	}
	waiting, _, err := f.q.Counts(context.Background(), f.event)
	require.NoError(t, err)
	require.EqualValues(t, 201, waiting)
}

func TestAdmitsAtTheConfiguredRate(t *testing.T) {
	f := setup(t, 120) // two a second
	users := f.joinMany(100)
	f.clock.to(f.sale)
	require.Zero(t, f.admit(), "no allowance has built up at the first instant")

	total := 0
	for range 20 { // twenty seconds, one round each
		f.clock.pass(time.Second)
		for _, u := range users {
			f.status(u) // everyone stays on the page
		}
		n := f.admit()
		require.LessOrEqual(t, n, 2)
		total += n
	}
	require.Equal(t, 40, total)
}

func TestQuietTimeIsNotSavedUpForAStampede(t *testing.T) {
	f := setup(t, 600) // ten a second, so at most 50 at once
	f.clock.to(f.sale)
	require.Zero(t, f.admit())
	f.clock.pass(10 * time.Minute) // nobody was waiting
	f.joinMany(300)
	require.Equal(t, 50, f.admit(), "only five seconds of allowance may be spent at once")
}

// Ten copies of the service run their rounds at the same instant.
func TestManyCopiesDoNotAdmitMore(t *testing.T) {
	f := setup(t, 600)
	f.clock.to(f.sale.Add(3 * time.Second)) // allowance: 30
	f.joinMany(200)                         // here and now: a silent buyer would be skipped, not admitted

	var mu sync.Mutex
	var wg sync.WaitGroup
	total := 0
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := f.q.Admit(context.Background(), f.event)
			require.NoError(t, err)
			mu.Lock()
			total += n
			mu.Unlock()
		}()
	}
	wg.Wait()
	require.Equal(t, 30, total)
	_, admitted, err := f.q.Counts(context.Background(), f.event)
	require.NoError(t, err)
	require.EqualValues(t, 30, admitted)
}

func TestAdmittedInQueueOrder(t *testing.T) {
	f := setup(t, 60)
	f.clock.to(f.sale)
	users := f.joinMany(3) // after the start: first come, first served
	f.clock.pass(2 * time.Second)
	require.Equal(t, 2, f.admit())

	require.Equal(t, queue.Admitted, f.status(users[0]).State)
	require.Equal(t, queue.Admitted, f.status(users[1]).State)
	third := f.status(users[2])
	require.Equal(t, queue.Queued, third.State)
	require.Equal(t, 1, third.Position)
}

func TestAbsentBuyersAreSkippedAndCostNothing(t *testing.T) {
	f := setup(t, 60)
	f.clock.to(f.sale)
	gone, here := uuid.New(), uuid.New()
	f.join(gone)
	f.join(here)

	f.clock.pass(queue.IdleLimit + time.Second)
	f.status(here) // only one of them is still on the page
	require.Equal(t, 1, f.admit())
	require.Equal(t, queue.Admitted, f.status(here).State, "the absent buyer must not use up the allowance")
	require.Equal(t, queue.None, f.status(gone).State, "their place is dropped")
}

func TestAbsenceIsForgivenIfBackBeforeTheirTurn(t *testing.T) {
	f := setup(t, 1)
	f.clock.to(f.sale)
	user := uuid.New()
	f.join(user)
	f.clock.pass(30 * time.Second) // less than one allowance: their turn has not come
	require.Zero(t, f.admit())
	require.Equal(t, 1, f.status(user).Position)
}

func TestAdmissionRunsOutThenRejoinsAtTheBack(t *testing.T) {
	f := setup(t, 60)
	f.clock.to(f.sale)
	user := uuid.New()
	f.join(user)
	f.clock.pass(time.Second)
	require.Equal(t, 1, f.admit())

	admitted := f.status(user)
	require.Equal(t, queue.Admitted, admitted.State)
	require.Equal(t, f.clock.now().Add(4*time.Minute), admitted.At)
	require.Equal(t, queue.Admitted, f.join(user).State, "joining again while admitted changes nothing")

	f.clock.to(admitted.At)
	require.Equal(t, queue.None, f.status(user).State)
	f.joinMany(2)
	require.Equal(t, 3, f.join(user).Position)
}

func TestSwitchingOff(t *testing.T) {
	f := setup(t, 60)
	user := uuid.New()
	f.join(user)
	require.NoError(t, f.q.Remove(context.Background(), f.event))
	require.Equal(t, queue.NoQueue, f.status(user).State)
	require.Equal(t, -1, f.admit())
}

func TestEverythingExpires(t *testing.T) {
	f := setup(t, 60)
	f.joinMany(3)
	f.clock.to(f.sale)
	f.clock.pass(time.Second)
	f.admit()

	found, err := client(t).Keys(context.Background(), "wr:{"+f.event.String()+"}:*").Result()
	require.NoError(t, err)
	require.NotEmpty(t, found)
	for _, key := range found {
		ttl, err := client(t).PTTL(context.Background(), key).Result()
		require.NoError(t, err)
		require.Positive(t, ttl, "%s would live for ever", key)
	}
}

func TestSettingsAreChecked(t *testing.T) {
	f := setup(t, 60)
	good := queue.Config{SaleStartsAt: f.sale, AdmitPerMinute: 60, Window: time.Minute, MaxTickets: 4}
	for name, spoil := range map[string]func(*queue.Config){
		"no sale time":        func(c *queue.Config) { c.SaleStartsAt = time.Time{} },
		"long past":           func(c *queue.Config) { c.SaleStartsAt = time.Now().Add(-48 * time.Hour) },
		"zero rate":           func(c *queue.Config) { c.AdmitPerMinute = 0 },
		"window too short":    func(c *queue.Config) { c.Window = time.Second },
		"more than ten seats": func(c *queue.Config) { c.MaxTickets = 11 },
	} {
		bad := good
		spoil(&bad)
		require.ErrorIs(t, f.q.Configure(context.Background(), uuid.New(), bad), queue.ErrInvalidConfig, name)
	}
	got, ok, err := f.q.Config(context.Background(), f.event)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, f.sale, got.SaleStartsAt)
	require.Equal(t, 4*time.Minute, got.Window)
}

// With the real clock (Redis's own), as in production.
func TestUsesRedisTimeInProduction(t *testing.T) {
	q := queue.New(client(t))
	ctx := context.Background()
	event, user := uuid.New(), uuid.New()
	require.NoError(t, q.Configure(ctx, event, queue.Config{SaleStartsAt: time.Now().Add(-time.Second), AdmitPerMinute: 60_000, Window: time.Minute, MaxTickets: 4}))
	p, err := q.Join(ctx, event, user)
	require.NoError(t, err)
	require.Equal(t, queue.Queued, p.State)
	require.Eventually(t, func() bool {
		require.NoError(t, q.AdmitAll(ctx))
		p, err := q.Status(ctx, event, user)
		return err == nil && p.State == queue.Admitted
	}, 3*time.Second, 50*time.Millisecond)
}
