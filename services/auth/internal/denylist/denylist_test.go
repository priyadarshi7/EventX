package denylist_test

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/priyadarshi7/eventx/services/auth/internal/denylist"
)

var (
	rdb       *redis.Client
	container *tcredis.RedisContainer
	setupErr  error
)

var once sync.Once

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

func TestDenyThenIsDenied(t *testing.T) {
	d := denylist.New(client(t))
	ctx := context.Background()

	denied, err := d.IsDenied(ctx, "jti-1")
	require.NoError(t, err)
	require.False(t, denied)

	require.NoError(t, d.Deny(ctx, "jti-1", time.Minute))
	denied, err = d.IsDenied(ctx, "jti-1")
	require.NoError(t, err)
	require.True(t, denied)

	denied, _ = d.IsDenied(ctx, "jti-other")
	require.False(t, denied, "only the revoked token is affected")
}

func TestDeny_ExpiresWithTheToken(t *testing.T) {
	d := denylist.New(client(t))
	ctx := context.Background()

	require.NoError(t, d.Deny(ctx, "jti-short", 300*time.Millisecond))
	time.Sleep(450 * time.Millisecond)
	denied, err := d.IsDenied(ctx, "jti-short")
	require.NoError(t, err)
	require.False(t, denied, "entry must vanish once the token is expired anyway")
}

func TestDeny_AlreadyExpiredIsNoop(t *testing.T) {
	d := denylist.New(client(t))
	ctx := context.Background()

	// A zero/negative TTL would make Redis store a key forever (0) or error (<0).
	require.NoError(t, d.Deny(ctx, "jti-dead", 0))
	require.NoError(t, d.Deny(ctx, "jti-dead2", -time.Second))
	denied, _ := d.IsDenied(ctx, "jti-dead")
	require.False(t, denied)
}
