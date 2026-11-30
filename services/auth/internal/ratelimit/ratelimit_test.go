package ratelimit_test

// Integration tests against a real Redis (Testcontainers). Skipped with -short.

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/priyadarshi7/eventx/services/auth/internal/ratelimit"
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

func testRedis(t *testing.T) *redis.Client {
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

func TestAllow_LimitsAndReportsRetryAfter(t *testing.T) {
	l := ratelimit.New(testRedis(t))
	ctx := context.Background()
	key := "test:" + t.Name()

	for i := 1; i <= 3; i++ {
		ok, _, err := l.Allow(ctx, key, 3, time.Minute)
		require.NoError(t, err)
		require.True(t, ok, "attempt %d is within the limit", i)
	}

	ok, retry, err := l.Allow(ctx, key, 3, time.Minute)
	require.NoError(t, err)
	require.False(t, ok)
	require.Greater(t, retry, 50*time.Second)
	require.LessOrEqual(t, retry, time.Minute)
}

func TestAllow_WindowResets(t *testing.T) {
	l := ratelimit.New(testRedis(t))
	ctx := context.Background()
	key := "test:" + t.Name()

	ok, _, _ := l.Allow(ctx, key, 1, 300*time.Millisecond)
	require.True(t, ok)
	ok, _, _ = l.Allow(ctx, key, 1, 300*time.Millisecond)
	require.False(t, ok)

	time.Sleep(400 * time.Millisecond)
	ok, _, err := l.Allow(ctx, key, 1, 300*time.Millisecond)
	require.NoError(t, err)
	require.True(t, ok, "the key expired by itself, so a new window starts")
}

func TestAllow_KeysAreIndependent(t *testing.T) {
	l := ratelimit.New(testRedis(t))
	ctx := context.Background()
	a, b := "test:"+t.Name()+":a", "test:"+t.Name()+":b"

	_, _, _ = l.Allow(ctx, a, 1, time.Minute)
	ok, _, _ := l.Allow(ctx, a, 1, time.Minute)
	require.False(t, ok)
	ok, _, _ = l.Allow(ctx, b, 1, time.Minute)
	require.True(t, ok, "one client's exhaustion must not affect another")
}

// 50 goroutines race for 10 slots: the atomic script must admit exactly 10.
func TestAllow_ConcurrentExactCount(t *testing.T) {
	l := ratelimit.New(testRedis(t))
	key := "test:" + t.Name()

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _, err := l.Allow(context.Background(), key, 10, time.Minute); err == nil && ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 10, allowed.Load())
}

// A key that lost its TTL (the failure the Lua script guards against) heals.
func TestAllow_RepairsKeyWithoutTTL(t *testing.T) {
	r := testRedis(t)
	l := ratelimit.New(r)
	ctx := context.Background()
	key := "test:" + t.Name()

	require.NoError(t, r.Set(ctx, key, 7, 0).Err()) // no expiry: "immortal"
	_, ttl, err := l.Allow(ctx, key, 3, time.Minute)
	require.NoError(t, err)
	require.Greater(t, ttl, time.Duration(0))
	require.Greater(t, r.PTTL(ctx, key).Val(), time.Duration(0), "TTL must now be set")
}

func TestAllow_ErrorWhenRedisUnreachable(t *testing.T) {
	bad := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 200 * time.Millisecond, MaxRetries: -1})
	defer bad.Close()
	_, _, err := ratelimit.New(bad).Allow(context.Background(), "k", 1, time.Minute)
	require.Error(t, err, "the caller (middleware) decides to fail open; the limiter must report the error")
}
