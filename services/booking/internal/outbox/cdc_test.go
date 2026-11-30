package outbox

// Change data capture, the database side: what the row carries, what Debezium may see, what the
// metrics say about the replication slot, and when old rows may be deleted. Real Postgres with
// logical replication enabled; skipped with -short.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

var (
	boxOnce sync.Once
	box     *postgres.PostgresContainer
	boxPool *pgxpool.Pool
	boxErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if boxPool != nil {
		boxPool.Close()
	}
	if box != nil {
		_ = testcontainers.TerminateContainer(box)
	}
	os.Exit(code)
}

func migrate(ctx context.Context, pool *pgxpool.Pool, skip func(string) bool) error {
	files, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil || len(files) == 0 {
		return errors.New("no migrations found")
	}
	sort.Strings(files)
	for _, f := range files {
		if skip != nil && skip(filepath.Base(f)) {
			continue
		}
		sqlText, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, string(sqlText)); err != nil {
			return errors.New(f + ": " + err.Error())
		}
	}
	return nil
}

func startBox() {
	ctx := context.Background()
	box, boxErr = postgres.Run(ctx, "postgres:17-alpine",
		postgres.WithDatabase("booking"), postgres.WithUsername("eventx"), postgres.WithPassword("eventx"),
		testcontainers.WithCmdArgs("-c", "wal_level=logical"),
		postgres.BasicWaitStrategies())
}

// testDB gives every test an empty, migrated database of its own (replication slots and row
// counts are global to a database, so tests must not share one).
func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test skipped in -short mode")
	}
	boxOnce.Do(startBox)
	require.NoError(t, boxErr)
	ctx := context.Background()
	url, err := box.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	if boxPool == nil {
		boxPool, err = pgxpool.New(ctx, url)
		require.NoError(t, err)
	}
	name := "t" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err = boxPool.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	pool, err := pgxpool.New(ctx, strings.Replace(url, "/booking?", "/"+name+"?", 1))
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, migrate(ctx, pool, nil))
	return pool
}

func addEvent(t *testing.T, pool *pgxpool.Pool, key, typ, requestID, payload string, age time.Duration) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(), `
		INSERT INTO outbox_events (topic, key, type, request_id, payload, created_at)
		VALUES ('order.events', $1, $2, $3, $4, now() - make_interval(secs => $5)) RETURNING id`,
		key, typ, requestID, payload, age.Seconds()).Scan(&id))
	return id
}

func count(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM outbox_events`).Scan(&n))
	return n
}

func makeSlot(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	name := "s" + strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err := pool.Exec(context.Background(), `SELECT pg_create_logical_replication_slot($1, 'pgoutput')`, name)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `SELECT pg_drop_replication_slot($1)`, name) })
	return name
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"": ModeCDC, "cdc": ModeCDC, "poll": ModePoll} {
		got, err := ParseMode(in)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	for _, typo := range []string{"CDC", "polling", "debezium", "off"} {
		_, err := ParseMode(typo)
		require.Error(t, err, typo)
	}
}

func TestTheDatabaseBuildsTheMessage(t *testing.T) {
	pool := testDB(t)
	id := addEvent(t, pool, "order-1", "order.confirmed", "req-1", `{"order_id":"o1","seats":[{"label":"A1"}],"empty":[],"none":null}`, 0)

	var raw []byte
	var eventID uuid.UUID
	var createdAt time.Time
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT envelope, event_id, created_at FROM outbox_events WHERE id=$1`, id).Scan(&raw, &eventID, &createdAt))

	var env Envelope
	require.NoError(t, json.Unmarshal(raw, &env), "consumers must be able to read it: %s", raw)
	require.Equal(t, eventID, env.EventID, "the id inside the message is the row's id, which consumers de-duplicate on")
	require.Equal(t, "order.confirmed", env.Type)
	require.Equal(t, "req-1", env.RequestID)
	require.WithinDuration(t, createdAt, env.OccurredAt, time.Millisecond)
	require.JSONEq(t, `{"order_id":"o1","seats":[{"label":"A1"}],"empty":[],"none":null}`, string(env.Data), "the data is carried untouched")
}

func TestMigrationGivesExistingEventsAMessage(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	down, err := os.ReadFile("../../migrations/000008_outbox_cdc.down.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(down))
	require.NoError(t, err, "the down migration works")
	_, err = pool.Exec(ctx, `INSERT INTO outbox_events (topic, key, type, payload) VALUES ('order.events','k','order.created','{"a":1}')`)
	require.NoError(t, err)

	up, err := os.ReadFile("../../migrations/000008_outbox_cdc.up.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(up))
	require.NoError(t, err)

	var ok bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT envelope->>'event_id' = event_id::text AND envelope->'data' = payload AND envelope->>'type' = type FROM outbox_events`).Scan(&ok))
	require.True(t, ok)
}

func TestDebeziumSeesOnlyNewOutboxRows(t *testing.T) {
	pool := testDB(t)
	ctx := context.Background()
	var ins, upd, del, trunc, all bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT pubinsert, pubupdate, pubdelete, pubtruncate, puballtables FROM pg_publication WHERE pubname='eventx_outbox'`).Scan(&ins, &upd, &del, &trunc, &all))
	require.Equal(t, []bool{true, false, false, false, false}, []bool{ins, upd, del, trunc, all},
		"marking and deleting rows must never look like events")
	var tables string
	require.NoError(t, pool.QueryRow(ctx, `SELECT string_agg(tablename, ',') FROM pg_publication_tables WHERE pubname='eventx_outbox'`).Scan(&tables))
	require.Equal(t, "outbox_events", tables)
}

// values scrapes the collector into name -> value (labelled series as name{value}).
func values(t *testing.T, c *Collector) map[string]float64 {
	t.Helper()
	reg := prometheus.NewPedanticRegistry()
	require.NoError(t, reg.Register(c))
	families, err := reg.Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, f := range families {
		for _, m := range f.Metric {
			out[series(f.GetName(), m)] = m.GetGauge().GetValue()
		}
	}
	return out
}

func series(name string, m *dto.Metric) string {
	if len(m.Label) == 0 {
		return name
	}
	return name + "{" + m.Label[0].GetValue() + "}"
}

func TestMetrics_CDC(t *testing.T) {
	pool := testDB(t)
	slot := "s" + strings.ReplaceAll(uuid.NewString(), "-", "")
	c := NewCollector(pool, ModeCDC, slot)
	clock := time.Now()
	c.now = func() time.Time { return clock }

	got := values(t, c)
	require.Equal(t, 0.0, got["eventx_cdc_slot_present"])
	require.Equal(t, 0.0, got["eventx_cdc_slot_active"])
	require.NotContains(t, got, "eventx_cdc_seconds_since_progress", "no slot, nothing to measure")
	require.NotContains(t, got, "eventx_outbox_pending_events", "rows are never marked in cdc mode: a backlog metric would only ever grow")

	_, err := pool.Exec(context.Background(), `SELECT pg_create_logical_replication_slot($1, 'pgoutput')`, slot)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `SELECT pg_drop_replication_slot($1)`, slot) })

	clock = clock.Add(5 * time.Second)
	got = values(t, c)
	require.Equal(t, 1.0, got["eventx_cdc_slot_present"])
	require.Equal(t, 0.0, got["eventx_cdc_slot_active"], "nobody is reading it")
	require.Equal(t, 0.0, got["eventx_cdc_slot_lost"])
	require.Equal(t, 0.0, got["eventx_cdc_seconds_since_progress"])

	for i := 0; i < 50; i++ {
		addEvent(t, pool, "k", "order.created", "", `{}`, 0)
	}
	clock = clock.Add(100 * time.Second)
	got = values(t, c)
	require.Equal(t, 100.0, got["eventx_cdc_seconds_since_progress"], "the position has not moved")
	require.Positive(t, got["eventx_cdc_slot_lag_bytes"])
	require.Positive(t, got["eventx_cdc_slot_retained_bytes"])
	require.Equal(t, 50.0, got["eventx_outbox_events_recent{order.created}"])
	require.Equal(t, 0.0, got["eventx_outbox_events_recent{order.expired}"], "a type with no events reads 0, not absent")

	_, err = pool.Exec(context.Background(), `SELECT pg_replication_slot_advance($1, pg_current_wal_lsn())`, slot)
	require.NoError(t, err)
	clock = clock.Add(5 * time.Second)
	got = values(t, c)
	require.Equal(t, 0.0, got["eventx_cdc_seconds_since_progress"], "progress resets the clock")
}

func TestMetrics_Poll(t *testing.T) {
	pool := testDB(t)
	addEvent(t, pool, "k", "order.created", "", `{}`, 90*time.Second)
	got := values(t, NewCollector(pool, ModePoll, "unused"))
	require.Equal(t, 1.0, got["eventx_outbox_pending_events"])
	require.InDelta(t, 90, got["eventx_outbox_oldest_pending_seconds"], 5)
	require.NotContains(t, got, "eventx_cdc_slot_present", "a poll deployment must not raise 'slot missing'")
}

func TestCleaner_PollDeletesOnlyOldPublishedRows(t *testing.T) {
	pool := testDB(t)
	old := addEvent(t, pool, "a", "order.created", "", `{}`, 48*time.Hour)
	addEvent(t, pool, "b", "order.created", "", `{}`, 48*time.Hour) // old but never sent
	young := addEvent(t, pool, "c", "order.created", "", `{}`, time.Minute)
	_, err := pool.Exec(context.Background(), `UPDATE outbox_events SET published_at = now() WHERE id = ANY($1)`, []int64{old, young})
	require.NoError(t, err)

	n, err := NewCleaner(pool, ModePoll, "unused", 24*time.Hour).RunOnce(context.Background(), 100)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 2, count(t, pool))
}

func TestCleaner_CDCDeletesNothingUnlessDebeziumIsReading(t *testing.T) {
	pool := testDB(t)
	for i := 0; i < 5; i++ {
		addEvent(t, pool, "old", "order.created", "", `{}`, 48*time.Hour)
	}
	addEvent(t, pool, "new", "order.created", "", `{}`, time.Minute)

	run := func(c *Cleaner, batch int) int {
		n, err := c.RunOnce(context.Background(), batch)
		require.NoError(t, err)
		return n
	}
	require.Zero(t, run(NewCleaner(pool, ModeCDC, "no_such_slot", 24*time.Hour), 100), "no slot")
	require.Zero(t, run(NewCleaner(pool, ModeCDC, makeSlot(t, pool), 24*time.Hour), 100), "a slot nobody reads")
	for name, s := range map[string]Slot{
		"lost":     {Present: true, Active: true, WALStatus: "lost"},
		"inactive": {Present: true, WALStatus: "reserved"},
		"missing":  {},
	} {
		c := NewCleaner(pool, ModeCDC, "x", 24*time.Hour)
		c.read = func(context.Context) (Slot, error) { return s, nil }
		require.Zero(t, run(c, 100), name)
	}
	failing := NewCleaner(pool, ModeCDC, "x", 24*time.Hour)
	failing.read = func(context.Context) (Slot, error) { return Slot{}, errors.New("cannot tell") }
	_, err := failing.RunOnce(context.Background(), 100)
	require.Error(t, err)
	require.Equal(t, 6, count(t, pool), "when in doubt, keep")

	healthy := NewCleaner(pool, ModeCDC, "x", 24*time.Hour)
	healthy.read = func(context.Context) (Slot, error) {
		return Slot{Present: true, Active: true, WALStatus: "reserved"}, nil
	}
	require.Equal(t, 3, run(healthy, 3), "bounded batches")
	require.Equal(t, 2, run(healthy, 3))
	require.Equal(t, 1, count(t, pool), "the recent row stays")
}
