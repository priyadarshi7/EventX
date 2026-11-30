package service_test

// The ledger's SQL carries a rule the dead-letter workflow depends on, so it is tested against a
// real Postgres: a finished row never changes, a failed row can be overwritten by a replay.

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/priyadarshi7/eventx/services/notification/internal/service"
)

func TestPGLedger(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	ctx := context.Background()
	box, err := postgres.Run(ctx, "postgres:17-alpine",
		postgres.WithDatabase("notification"), postgres.WithUsername("eventx"), postgres.WithPassword("eventx"),
		postgres.BasicWaitStrategies())
	require.NoError(t, err)
	defer func() { _ = testcontainers.TerminateContainer(box) }()
	url, err := box.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	pool, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	defer pool.Close()

	files, err := filepath.Glob("../../migrations/*.up.sql")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	sort.Strings(files)
	for _, f := range files {
		sqlText, err := os.ReadFile(f)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, string(sqlText))
		require.NoError(t, err, f)
	}

	l := service.NewPGLedger(pool)
	row := service.Record{EventID: uuid.New(), OrderID: uuid.New(), UserID: uuid.New(), Kind: service.KindTicket}
	record := func(status, detail string) {
		r := row
		r.Status, r.Detail = status, detail
		require.NoError(t, l.Record(ctx, r))
	}
	state := func() (status, detail string) {
		require.NoError(t, pool.QueryRow(ctx, "SELECT status, detail FROM notifications WHERE event_id = $1", row.EventID).Scan(&status, &detail))
		return status, detail
	}
	seen := func() bool {
		ok, err := l.Seen(ctx, row.EventID)
		require.NoError(t, err)
		return ok
	}

	require.False(t, seen(), "an unknown event")
	record(service.StatusFailed, "mail rejected permanently")
	require.False(t, seen(), "a failed event may be replayed")

	record(service.StatusSent, "")
	status, detail := state()
	require.Equal(t, service.StatusSent, status, "the replay overwrote the failure")
	require.Empty(t, detail)
	require.True(t, seen())

	record(service.StatusFailed, "a late duplicate failing")
	status, _ = state()
	require.Equal(t, service.StatusSent, status, "a sent ticket's record never changes")
}
