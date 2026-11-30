package cache

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestBreaker(threshold int, openFor time.Duration) (*breaker, *clock) {
	ck := &clock{t: time.Unix(1_000_000, 0)}
	b := newBreaker(threshold, openFor)
	b.now = ck.now
	return b, ck
}

var errBoom = errors.New("boom")

func TestBreaker_OpensAfterConsecutiveFailures(t *testing.T) {
	b, _ := newTestBreaker(3, 5*time.Second)

	for i := 0; i < 2; i++ {
		require.True(t, b.allow())
		b.record(errBoom)
	}
	require.True(t, b.allow(), "two failures: still closed")
	b.record(errBoom) // third
	require.False(t, b.allow(), "three consecutive failures open the circuit")
	require.True(t, b.isOpen())
}

func TestBreaker_SuccessResetsTheCount(t *testing.T) {
	b, _ := newTestBreaker(3, time.Second)
	for i := 0; i < 10; i++ { // failures never reach 3 in a row
		b.allow()
		b.record(errBoom)
		b.allow()
		b.record(errBoom)
		b.allow()
		b.record(nil)
	}
	require.True(t, b.allow())
	require.False(t, b.isOpen())
}

func TestBreaker_RedisNilIsHealthy(t *testing.T) {
	b, _ := newTestBreaker(2, time.Second)
	for i := 0; i < 5; i++ {
		b.allow()
		b.record(redis.Nil) // a cache MISS is not a failure
	}
	require.False(t, b.isOpen())
}

func TestBreaker_HalfOpenAllowsOneProbe(t *testing.T) {
	b, ck := newTestBreaker(1, 5*time.Second)
	b.allow()
	b.record(errBoom)
	require.False(t, b.allow())

	ck.t = ck.t.Add(6 * time.Second) // open period over
	require.True(t, b.allow(), "first caller becomes the probe")
	require.False(t, b.allow(), "everyone else keeps skipping Redis meanwhile")
	require.False(t, b.allow())

	b.record(nil) // probe succeeded
	require.True(t, b.allow(), "closed again")
	require.True(t, b.allow())
}

func TestBreaker_FailedProbeReopens(t *testing.T) {
	b, ck := newTestBreaker(1, 5*time.Second)
	b.allow()
	b.record(errBoom)
	ck.t = ck.t.Add(6 * time.Second)

	require.True(t, b.allow())
	b.record(errBoom) // probe failed
	require.False(t, b.allow(), "open again for a full period")
	ck.t = ck.t.Add(4 * time.Second)
	require.False(t, b.allow())
	ck.t = ck.t.Add(2 * time.Second)
	require.True(t, b.allow(), "next probe after the full period")
}

func TestBreaker_CancelledCallerIsNeutral(t *testing.T) {
	b, ck := newTestBreaker(1, time.Second)
	b.allow()
	b.record(context.Canceled)
	require.False(t, b.isOpen(), "a client hanging up is not a Redis failure")

	b.allow()
	b.record(errBoom)
	ck.t = ck.t.Add(2 * time.Second)
	require.True(t, b.allow()) // probe
	b.record(context.Canceled)
	require.True(t, b.allow(), "a cancelled probe releases the slot for another")
}
