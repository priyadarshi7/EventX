package oauthstate_test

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

	"github.com/priyadarshi7/eventx/services/auth/internal/oauthstate"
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

func TestPutTake_SingleUse(t *testing.T) {
	s := oauthstate.New(client(t))
	ctx := context.Background()

	require.NoError(t, s.Put(ctx, "state-1", "verifier-1", time.Minute))

	v, found, err := s.Take(ctx, "state-1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "verifier-1", v)

	_, found, err = s.Take(ctx, "state-1")
	require.NoError(t, err)
	require.False(t, found, "a state can be redeemed only once")
}

func TestTake_UnknownState(t *testing.T) {
	_, found, err := oauthstate.New(client(t)).Take(context.Background(), "never-issued")
	require.NoError(t, err)
	require.False(t, found)
}

func TestTake_ExpiredState(t *testing.T) {
	s := oauthstate.New(client(t))
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "state-exp", "v", 300*time.Millisecond))
	time.Sleep(450 * time.Millisecond)
	_, found, err := s.Take(ctx, "state-exp")
	require.NoError(t, err)
	require.False(t, found)
}

// Two callbacks racing with the same state: GETDEL is atomic, so exactly one wins.
func TestTake_ConcurrentOnlyOneWins(t *testing.T) {
	s := oauthstate.New(client(t))
	ctx := context.Background()
	require.NoError(t, s.Put(ctx, "state-race", "v", time.Minute))

	var wins atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, found, err := s.Take(ctx, "state-race"); err == nil && found {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, wins.Load())
}
