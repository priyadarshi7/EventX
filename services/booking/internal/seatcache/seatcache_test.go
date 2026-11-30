package seatcache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

type fakeBackend struct {
	Backend   // nil: any method not defined here panics
	lists     atomic.Int64
	delay     time.Duration
	err       error
	reserve   error
	orderShow uuid.UUID
	getErr    error
	cancelErr error
	label     atomic.Value // string; lets a test change what the "database" returns
}

func (f *fakeBackend) ListSeats(_ context.Context, id uuid.UUID) ([]reservation.Seat, error) {
	f.lists.Add(1)
	time.Sleep(f.delay)
	if f.err != nil {
		return nil, f.err
	}
	l, _ := f.label.Load().(string)
	return []reservation.Seat{{ID: id, Label: l, Status: "available"}}, nil
}

func (f *fakeBackend) Get(_ context.Context, id, _ uuid.UUID) (reservation.Order, error) {
	return reservation.Order{ID: id, ShowID: f.orderShow}, f.getErr
}

func (f *fakeBackend) Cancel(context.Context, uuid.UUID, uuid.UUID) error { return f.cancelErr }

func (f *fakeBackend) Reserve(_ context.Context, p reservation.ReserveParams) (reservation.Order, error) {
	return reservation.Order{ShowID: p.ShowID}, f.reserve
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newStore(b *fakeBackend) (*Store, *fakeClock) {
	s := New(b, 2*time.Second, 3)
	ck := &fakeClock{t: time.Unix(1_000_000, 0)}
	s.now = ck.now
	return s, ck
}

// 200 simultaneous views of a brand-new popular show: ONE database read.
func TestStampedeIsOneLoad(t *testing.T) {
	b := &fakeBackend{delay: 100 * time.Millisecond}
	b.label.Store("A1")
	s, _ := newStore(b)
	show := uuid.New()

	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			seats, err := s.ListSeats(context.Background(), show)
			require.NoError(t, err)
			require.Equal(t, "A1", seats[0].Label)
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, b.lists.Load())
}

func TestCachedUntilTTL(t *testing.T) {
	b := &fakeBackend{}
	b.label.Store("v1")
	s, ck := newStore(b)
	show, ctx := uuid.New(), context.Background()

	_, _ = s.ListSeats(ctx, show)
	b.label.Store("v2")
	got, _ := s.ListSeats(ctx, show)
	require.Equal(t, "v1", got[0].Label, "within the TTL a slightly stale map is served (display only)")
	require.EqualValues(t, 1, b.lists.Load())

	ck.advance(2*time.Second + time.Millisecond)
	got, _ = s.ListSeats(ctx, show)
	require.Equal(t, "v2", got[0].Label, "after the TTL it reloads")
	require.EqualValues(t, 2, b.lists.Load())
}

func TestErrorsAreNotCached(t *testing.T) {
	b := &fakeBackend{err: errors.New("db down")}
	s, _ := newStore(b)
	show, ctx := uuid.New(), context.Background()

	_, err := s.ListSeats(ctx, show)
	require.Error(t, err)
	b.err = nil
	b.label.Store("ok")
	got, err := s.ListSeats(ctx, show)
	require.NoError(t, err)
	require.Equal(t, "ok", got[0].Label, "a blip must not stick")
}

func TestSuccessfulReserveInvalidatesOnlyThatShow(t *testing.T) {
	b := &fakeBackend{}
	b.label.Store("v1")
	s, _ := newStore(b)
	a, other, ctx := uuid.New(), uuid.New(), context.Background()
	_, _ = s.ListSeats(ctx, a)
	_, _ = s.ListSeats(ctx, other)
	require.EqualValues(t, 2, b.lists.Load())

	b.label.Store("v2")
	_, err := s.Reserve(ctx, reservation.ReserveParams{ShowID: a})
	require.NoError(t, err)
	got, _ := s.ListSeats(ctx, a)
	require.Equal(t, "v2", got[0].Label, "the buyer sees their own hold immediately")
	got, _ = s.ListSeats(ctx, other)
	require.Equal(t, "v1", got[0].Label, "other shows stay cached")

	// An unrelated failure changed nothing, so nothing is invalidated.
	b.reserve = errors.New("db down")
	before := b.lists.Load()
	_, err = s.Reserve(ctx, reservation.ReserveParams{ShowID: other})
	require.Error(t, err)
	_, _ = s.ListSeats(ctx, other)
	require.Equal(t, before, b.lists.Load())
}

// "Seats unavailable" proves the cached map was stale (it showed them free).
// The client re-reads the map right away; it must not get the same stale map.
func TestSeatsUnavailableInvalidates(t *testing.T) {
	b := &fakeBackend{}
	b.label.Store("stale")
	s, _ := newStore(b)
	show, ctx := uuid.New(), context.Background()
	_, _ = s.ListSeats(ctx, show)

	b.label.Store("fresh")
	b.reserve = reservation.ErrSeatsUnavailable
	_, err := s.Reserve(ctx, reservation.ReserveParams{ShowID: show})
	require.ErrorIs(t, err, reservation.ErrSeatsUnavailable)

	got, _ := s.ListSeats(ctx, show)
	require.Equal(t, "fresh", got[0].Label)
}

func TestMemoryIsBounded(t *testing.T) {
	b := &fakeBackend{}
	b.label.Store("x")
	s, _ := newStore(b) // max 3 shows
	for i := 0; i < 50; i++ {
		_, err := s.ListSeats(context.Background(), uuid.New())
		require.NoError(t, err)
		require.LessOrEqual(t, s.Len(), 3, "the entry cap must hold")
	}
}

func TestCancelledCallerDoesNotBreakOthers(t *testing.T) {
	b := &fakeBackend{delay: 300 * time.Millisecond}
	b.label.Store("x")
	s, _ := newStore(b)
	show := uuid.New()

	first, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() { _, err := s.ListSeats(first, show); firstErr <- err }()
	time.Sleep(50 * time.Millisecond)

	secondErr := make(chan error, 1)
	go func() { _, err := s.ListSeats(context.Background(), show); secondErr <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()

	require.ErrorIs(t, <-firstErr, context.Canceled)
	require.NoError(t, <-secondErr)
	require.EqualValues(t, 1, b.lists.Load())
}

// Cancelling frees seats: the cached map (which shows them held) must not
// outlive it, or the user releasing seats and going straight back sees them blocked.
func TestCancelInvalidatesTheOrdersShow(t *testing.T) {
	b := &fakeBackend{}
	show, other, ctx := uuid.New(), uuid.New(), context.Background()
	b.orderShow = show
	b.label.Store("held-map")
	s, _ := newStore(b)
	_, _ = s.ListSeats(ctx, show)
	_, _ = s.ListSeats(ctx, other)

	b.label.Store("free-map")
	require.NoError(t, s.Cancel(ctx, uuid.New(), uuid.New()))
	got, _ := s.ListSeats(ctx, show)
	require.Equal(t, "free-map", got[0].Label)
	got, _ = s.ListSeats(ctx, other)
	require.Equal(t, "held-map", got[0].Label, "other shows are untouched")

	// A refused cancel changed nothing; a failed lookup must not block the cancel itself.
	b.cancelErr = reservation.ErrNotCancellable
	before := b.lists.Load()
	require.ErrorIs(t, s.Cancel(ctx, uuid.New(), uuid.New()), reservation.ErrNotCancellable)
	_, _ = s.ListSeats(ctx, show)
	require.Equal(t, before, b.lists.Load())

	b.cancelErr, b.getErr = nil, reservation.ErrOrderNotFound
	require.NoError(t, s.Cancel(ctx, uuid.New(), uuid.New()))
}
