package cache_test

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/cache"
)

// blackHole accepts TCP connections and never answers: the worst kind of sick
// Redis (not refusing, just hanging). Every call costs its full timeout.
func blackHole(t *testing.T) (addr string, conns *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	conns = &atomic.Int64{}
	var held []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			mu.Lock()
			held = append(held, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for _, c := range held {
			_ = c.Close()
		}
		mu.Unlock()
	})
	return ln.Addr().String(), conns
}

// The point of the breaker, measured: with a hanging Redis, the first few
// requests pay the timeout, then requests become as fast as the database.
func TestBreaker_HangingRedisStopsCostingLatency(t *testing.T) {
	addr, conns := blackHole(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: addr, DialTimeout: 150 * time.Millisecond,
		ReadTimeout: 150 * time.Millisecond, WriteTimeout: 150 * time.Millisecond, MaxRetries: -1,
	})
	defer rdb.Close()
	c := cache.New(rdb).WithBreaker(3, 700*time.Millisecond)
	l := &loader{}
	ctx := context.Background()

	// Trip it: three calls, each ~one timeout.
	for i := 0; i < 3; i++ {
		v, err := cache.GetOrLoad(ctx, c, key(t)+string(rune('a'+i)), time.Minute, l.load)
		require.NoError(t, err, "a sick Redis never fails a request")
		require.Equal(t, "hello", v.Name)
	}
	require.True(t, c.BreakerOpen())

	// Now 50 more requests: with no breaker this would be ~50 x 150ms+ = 7s+.
	before := conns.Load()
	start := time.Now()
	for i := 0; i < 50; i++ {
		_, err := cache.GetOrLoad(ctx, c, key(t)+"x"+string(rune('A'+i%26))+string(rune('a'+i/26)), time.Minute, l.load)
		require.NoError(t, err)
	}
	elapsed := time.Since(start)
	require.Less(t, elapsed, 300*time.Millisecond, "open circuit must not touch Redis")
	require.Equal(t, before, conns.Load(), "no connection attempts while open")
	c.Invalidate(ctx, key(t)) // writers are not blocked either
	require.Less(t, time.Since(start), 400*time.Millisecond)

	// After the open period exactly one probe goes out; its failure re-opens.
	time.Sleep(750 * time.Millisecond)
	_, err := cache.GetOrLoad(ctx, c, key(t)+"probe", time.Minute, l.load)
	require.NoError(t, err)
	require.True(t, c.BreakerOpen(), "probe failed: open again")
}

// A healthy Redis keeps the breaker closed, however many requests arrive.
func TestBreaker_HealthyRedisStaysClosed(t *testing.T) {
	c := cache.New(client(t)).WithBreaker(2, 300*time.Millisecond)
	l := &loader{}
	for i := 0; i < 20; i++ {
		_, err := cache.GetOrLoad(context.Background(), c, key(t)+string(rune('a'+i)), time.Minute, l.load)
		require.NoError(t, err)
	}
	require.False(t, c.BreakerOpen())
}
