package limiter

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLocal_FixedWindow(t *testing.T) {
	l := NewLocal()
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		ok, _, _ := l.Allow(ctx, "k", 3, time.Minute)
		require.True(t, ok)
	}
	ok, retry, _ := l.Allow(ctx, "k", 3, time.Minute)
	require.False(t, ok)
	require.Equal(t, time.Minute, retry)

	other, _, _ := l.Allow(ctx, "other", 3, time.Minute)
	require.True(t, other, "keys are independent")

	now = now.Add(61 * time.Second)
	again, _, _ := l.Allow(ctx, "k", 3, time.Minute)
	require.True(t, again, "a new window starts")
}

type broken struct{}

func (broken) Allow(context.Context, string, int, time.Duration) (bool, time.Duration, error) {
	return false, 0, errors.New("redis down")
}

func TestFallback_UsesTheBackupWhenRedisIsDown(t *testing.T) {
	f := &Fallback{Primary: broken{}, Backup: NewLocal()}
	ctx := context.Background()
	ok1, _, err := f.Allow(ctx, "k", 1, time.Minute)
	require.NoError(t, err, "an outage is absorbed, never surfaced to callers")
	require.True(t, ok1)
	ok2, _, _ := f.Allow(ctx, "k", 1, time.Minute)
	require.False(t, ok2, "and limits still apply while it lasts")
}
