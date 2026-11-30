package service_test

// Integration tests: real Postgres (Testcontainers), real migrations, real
// sqlc queries, real transactions. Skipped with `go test -short`.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

var (
	setupOnce sync.Once
	setupErr  error
	pool      *pgxpool.Pool
	container *postgres.PostgresContainer
)

func TestMain(m *testing.M) {
	code := m.Run()
	if pool != nil {
		pool.Close()
	}
	if container != nil {
		_ = testcontainers.TerminateContainer(container)
	}
	os.Exit(code)
}

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	setupOnce.Do(func() {
		ctx := context.Background()
		container, setupErr = postgres.Run(ctx, "postgres:17-alpine",
			postgres.WithDatabase("auth"),
			postgres.WithUsername("eventx"),
			postgres.WithPassword("eventx"),
			postgres.BasicWaitStrategies(),
		)
		if setupErr != nil {
			return
		}
		var url string
		if url, setupErr = container.ConnectionString(ctx, "sslmode=disable"); setupErr != nil {
			return
		}
		if pool, setupErr = pgxpool.New(ctx, url); setupErr != nil {
			return
		}
		files, _ := filepath.Glob("../../migrations/*.up.sql")
		sort.Strings(files)
		for _, f := range files {
			sqlText, err := os.ReadFile(f)
			if err != nil {
				setupErr = err
				return
			}
			if _, err := pool.Exec(ctx, string(sqlText)); err != nil {
				setupErr = fmt.Errorf("apply %s: %w", f, err)
				return
			}
		}
	})
	require.NoError(t, setupErr)
	return pool
}

func newService(t *testing.T) *service.Service {
	t.Helper()
	svc, err := service.New(service.NewPgStore(testDB(t)))
	require.NoError(t, err)
	return svc
}

// registerAndLogin returns the user ID and a first refresh token.
func registerAndLogin(t *testing.T, svc *service.Service) (uuid.UUID, string) {
	t.Helper()
	ctx := context.Background()
	email := uuid.NewString() + "@example.com"

	_, err := svc.Register(ctx, email, "Asha", "correct-horse")
	require.NoError(t, err)
	u, err := svc.Login(ctx, email, "correct-horse")
	require.NoError(t, err)
	raw, err := svc.IssueRefresh(ctx, u.ID, service.Meta{})
	require.NoError(t, err)
	return u.ID, raw
}

func TestRegisterLogin(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	email := uuid.NewString() + "@example.com"

	u, err := svc.Register(ctx, email, "Asha", "correct-horse")
	require.NoError(t, err)
	require.Equal(t, "user", u.Role)
	require.NotNil(t, u.PasswordHash)
	require.NotContains(t, *u.PasswordHash, "correct-horse")

	// Case-insensitive uniqueness comes from CITEXT + UNIQUE, not app code.
	_, err = svc.Register(ctx, upper(email), "Other", "correct-horse")
	require.ErrorIs(t, err, service.ErrEmailTaken)

	got, err := svc.Login(ctx, upper(email), "correct-horse")
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)

	_, err = svc.Login(ctx, email, "wrong-password")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	// Guards the pgx v5 ErrNoRows mapping: unknown user must not become a 500.
	_, err = svc.Login(ctx, "nobody-"+email, "correct-horse")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
}

func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return string(b)
}

func TestRefresh_RotatesAndDetectsReuse(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	uid, t1 := registerAndLogin(t, svc)

	u, t2, err := svc.Refresh(ctx, t1, service.Meta{})
	require.NoError(t, err)
	require.Equal(t, uid, u.ID)
	require.NotEqual(t, t1, t2)

	// t2 works and rotates again.
	_, t3, err := svc.Refresh(ctx, t2, service.Meta{})
	require.NoError(t, err)

	// Replaying the spent t1 is detected as theft...
	_, _, err = svc.Refresh(ctx, t1, service.Meta{})
	require.ErrorIs(t, err, service.ErrInvalidRefresh)

	// ...and it killed the whole family: the newest token is dead too.
	// This only passes if the revoke COMMITTED (see the reuse branch).
	_, _, err = svc.Refresh(ctx, t3, service.Meta{})
	require.ErrorIs(t, err, service.ErrInvalidRefresh)
}

func TestRefresh_UnknownToken(t *testing.T) {
	svc := newService(t)
	_, _, err := svc.Refresh(context.Background(), "never-issued", service.Meta{})
	require.ErrorIs(t, err, service.ErrInvalidRefresh)
}

func TestRefresh_ExpiredToken(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	uid, raw := registerAndLogin(t, svc)

	_, err := testDB(t).Exec(ctx, `UPDATE refresh_tokens SET expires_at = now() - interval '1 minute' WHERE user_id = $1`, uid)
	require.NoError(t, err)

	_, _, err = svc.Refresh(ctx, raw, service.Meta{})
	require.ErrorIs(t, err, service.ErrInvalidRefresh)
}

// Two requests present the same token at once: exactly one may win.
func TestRefresh_ConcurrentUseOnlyOneWins(t *testing.T) {
	svc := newService(t)
	_, raw := registerAndLogin(t, svc)

	const n = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0

	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := svc.Refresh(context.Background(), raw, service.Meta{}); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, wins, "a refresh token must be single-use even under concurrency")
}

func TestLogout_RevokesFamily(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	_, t1 := registerAndLogin(t, svc)
	_, t2, err := svc.Refresh(ctx, t1, service.Meta{})
	require.NoError(t, err)

	require.NoError(t, svc.Logout(ctx, t2))
	_, _, err = svc.Refresh(ctx, t2, service.Meta{})
	require.ErrorIs(t, err, service.ErrInvalidRefresh)

	// Idempotent: unknown token is not an error.
	require.NoError(t, svc.Logout(ctx, "never-issued"))
}

// A Google-only user has no password. Password login must say "invalid
// credentials" (not 500, not "use Google") and must not panic on the nil hash.
func TestLogin_SocialOnlyAccountHasNoPasswordLogin(t *testing.T) {
	svc := newService(t)
	ctx := context.Background()
	email := uuid.NewString() + "@example.com"

	_, err := testDB(t).Exec(ctx, `INSERT INTO users (email, name) VALUES ($1, 'Social')`, email)
	require.NoError(t, err)

	_, err = svc.Login(ctx, email, "anything-at-all")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
}
