package cache_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/priyadarshi7/eventx/services/catalog/internal/cache"
)

var (
	once      sync.Once
	setupErr  error
	rdb       *redis.Client
	container *tcredis.RedisContainer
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
		container, setupErr = tcredis.Run(ctx, "redis:7-alpine")
		if setupErr != nil {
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

type item struct {
	Name string `json:"name"`
}

// loader counts its calls; key makes every test independent.
type loader struct {
	calls atomic.Int64
	delay time.Duration
	err   error
}

func (l *loader) load(context.Context) (item, error) {
	l.calls.Add(1)
	time.Sleep(l.delay)
	if l.err != nil {
		return item{}, l.err
	}
	return item{Name: "hello"}, nil
}

func key(t *testing.T) string { return "test:" + t.Name() }

func TestMissThenHit(t *testing.T) {
	c := cache.New(client(t))
	ctx, l := context.Background(), &loader{}

	for i := 0; i < 3; i++ {
		v, err := cache.GetOrLoad(ctx, c, key(t), time.Minute, l.load)
		require.NoError(t, err)
		require.Equal(t, "hello", v.Name)
	}
	require.EqualValues(t, 1, l.calls.Load(), "later reads come from Redis")
}

// 100 simultaneous misses on one key must cost ONE database load.
func TestStampede_SingleLoad(t *testing.T) {
	c := cache.New(client(t))
	l := &loader{delay: 150 * time.Millisecond}

	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
			if err == nil && v.Name != "hello" {
				err = errors.New("wrong value")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, l.calls.Load())
}

func TestNegativeCaching(t *testing.T) {
	c := cache.New(client(t))
	l := &loader{err: cache.ErrNotFound}

	for i := 0; i < 3; i++ {
		_, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
		require.ErrorIs(t, err, cache.ErrNotFound)
	}
	require.EqualValues(t, 1, l.calls.Load(), "absence is remembered")
}

func TestErrorsAreNotCached(t *testing.T) {
	c := cache.New(client(t))
	l := &loader{err: errors.New("db down")}
	_, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
	require.Error(t, err)

	l.err = nil
	v, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
	require.NoError(t, err)
	require.Equal(t, "hello", v.Name)
	require.EqualValues(t, 2, l.calls.Load(), "a failure must not poison the key")
}

func TestInvalidateForcesReload(t *testing.T) {
	c := cache.New(client(t))
	l := &loader{}
	ctx := context.Background()

	_, _ = cache.GetOrLoad(ctx, c, key(t), time.Minute, l.load)
	c.Invalidate(ctx, key(t))
	_, _ = cache.GetOrLoad(ctx, c, key(t), time.Minute, l.load)
	require.EqualValues(t, 2, l.calls.Load())
}

func TestExpiry(t *testing.T) {
	c := cache.New(client(t))
	l := &loader{}
	ctx := context.Background()

	_, _ = cache.GetOrLoad(ctx, c, key(t), 300*time.Millisecond, l.load)
	time.Sleep(450 * time.Millisecond) // beyond ttl + 10% jitter
	_, _ = cache.GetOrLoad(ctx, c, key(t), 300*time.Millisecond, l.load)
	require.EqualValues(t, 2, l.calls.Load())
}

func TestTTLIsJittered(t *testing.T) {
	r := client(t)
	c := cache.New(r)
	ctx := context.Background()

	seen := map[time.Duration]bool{}
	for i := 0; i < 30; i++ {
		k := key(t) + string(rune('a'+i))
		_, err := cache.GetOrLoad(ctx, c, k, 10*time.Minute, (&loader{}).load)
		require.NoError(t, err)
		ttl, err := r.PTTL(ctx, k).Result()
		require.NoError(t, err)
		require.InDelta(t, float64(10*time.Minute), float64(ttl), float64(time.Minute)+float64(time.Second))
		seen[ttl.Round(time.Second)] = true
	}
	require.Greater(t, len(seen), 5, "keys written together must not share one expiry")
}

func TestCorruptValueIsAMiss(t *testing.T) {
	r := client(t)
	c := cache.New(r)
	require.NoError(t, r.Set(context.Background(), key(t), "{not json", time.Minute).Err())

	l := &loader{}
	v, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
	require.NoError(t, err)
	require.Equal(t, "hello", v.Name)
	require.EqualValues(t, 1, l.calls.Load())
}

// Redis being down must slow nothing down except by the cost of the loader.
func TestRedisDown_FailsOpen(t *testing.T) {
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 200 * time.Millisecond, MaxRetries: -1})
	defer dead.Close()
	c := cache.New(dead)
	l := &loader{}

	v, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
	require.NoError(t, err)
	require.Equal(t, "hello", v.Name)
}

// One impatient caller giving up must not fail the callers sharing its load.
func TestCancelledCallerDoesNotBreakOthers(t *testing.T) {
	c := cache.New(client(t))
	l := &loader{delay: 300 * time.Millisecond}

	first, cancel := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(first, c, key(t), time.Minute, l.load)
		firstDone <- err
	}()
	time.Sleep(50 * time.Millisecond) // let it become the load leader

	secondDone := make(chan error, 1)
	go func() {
		_, err := cache.GetOrLoad(context.Background(), c, key(t), time.Minute, l.load)
		secondDone <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()

	require.ErrorIs(t, <-firstDone, context.Canceled)
	require.NoError(t, <-secondDone)
	require.EqualValues(t, 1, l.calls.Load())
}

// The race: a reader loaded the old row before the commit and SETs it after
// our DEL. The delayed second DEL must clear that stale entry.
func TestInvalidate_SecondDeleteClearsRacingStaleWrite(t *testing.T) {
	r := client(t)
	c := cache.New(r).WithSecondDelete(150 * time.Millisecond)
	ctx := context.Background()

	c.Invalidate(ctx, key(t))                                                     // writer: commit, then DEL
	require.NoError(t, r.Set(ctx, key(t), `{"name":"STALE"}`, time.Minute).Err()) // racing reader writes back old value
	require.Equal(t, 1, int(r.Exists(ctx, key(t)).Val()), "stale entry present right after the race")

	require.Eventually(t, func() bool { return r.Exists(ctx, key(t)).Val() == 0 },
		2*time.Second, 25*time.Millisecond, "second delete removes it")
}
