package outbox

// The contract with Debezium, tested with the REAL connector configuration
// (deploy/debezium/booking-outbox.json) on a real Kafka Connect worker, against a throw-away
// database and topic inside the development stack:
//
//	docker compose -f deploy/docker-compose.yml up -d --wait
//	CDC_TEST_CONNECT=http://localhost:8093 go test ./internal/outbox -run Connect -v

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

type connectAPI struct {
	t    *testing.T
	base string
}

func (c connectAPI) do(method, path string, body any) (int, []byte) {
	c.t.Helper()
	for attempt := 0; ; attempt++ {
		var r io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			require.NoError(c.t, err)
			r = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, c.base+path, r)
		require.NoError(c.t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		require.NoError(c.t, err)
		out, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(c.t, err)
		if resp.StatusCode == http.StatusConflict && attempt < 30 { // rebalancing
			time.Sleep(time.Second)
			continue
		}
		return resp.StatusCode, out
	}
}

func (c connectAPI) ok(method, path string, body any) {
	c.t.Helper()
	code, out := c.do(method, path, body)
	require.Less(c.t, code, 300, "%s %s: %s", method, path, out)
}

func TestConnectDeliversTheOutbox(t *testing.T) {
	base := os.Getenv("CDC_TEST_CONNECT")
	if base == "" {
		t.Skip("set CDC_TEST_CONNECT to run against the development Kafka Connect")
	}
	envOr := func(k, d string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return d
	}
	adminURL := envOr("CDC_TEST_ADMIN_URL", "postgres://eventx:eventx@localhost:5433/eventx?sslmode=disable")
	brokers := envOr("KAFKA_TEST_BROKERS", "localhost:9092")
	password := envOr("DEBEZIUM_DB_PASSWORD", "debezium-dev-password")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	api := connectAPI{t, base}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	dbName, topic := "cdctest_"+suffix, "cdc.test."+suffix

	admin, err := pgxpool.New(ctx, adminURL)
	require.NoError(t, err)
	t.Cleanup(admin.Close) // registered first, so it runs last
	_, err = admin.Exec(ctx, "CREATE DATABASE "+dbName)
	require.NoError(t, err)
	pool, err := pgxpool.New(ctx, strings.Replace(adminURL, "/eventx?", "/"+dbName+"?", 1))
	require.NoError(t, err)
	require.NoError(t, migrate(ctx, pool, nil))
	_, err = pool.Exec(ctx, fmt.Sprintf(`DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'debezium') THEN
			CREATE ROLE debezium LOGIN REPLICATION PASSWORD '%s';
		END IF; END $$;
		GRANT USAGE ON SCHEMA public TO debezium; GRANT SELECT ON outbox_events TO debezium;`, password))
	require.NoError(t, err)

	kc, err := kgo.NewClient(kgo.SeedBrokers(brokers))
	require.NoError(t, err)
	kadmin := kadm.NewClient(kc)
	_, err = kadmin.CreateTopic(ctx, 3, 1, nil, topic)
	require.NoError(t, err)

	var connectors, slots []string
	removeConnector := func(name string) {
		api.do("PUT", "/connectors/"+name+"/stop", nil)
		require.Eventually(t, func() bool {
			_, out := api.do("GET", "/connectors/"+name+"/status", nil)
			return strings.Contains(string(out), `"STOPPED"`)
		}, time.Minute, time.Second)
		api.do("DELETE", "/connectors/"+name+"/offsets", nil)
		api.do("DELETE", "/connectors/"+name, nil)
	}
	t.Cleanup(func() {
		bg := context.Background()
		for _, name := range connectors {
			if code, _ := api.do("GET", "/connectors/"+name, nil); code == 200 {
				removeConnector(name)
			}
		}
		for _, slot := range slots {
			require.Eventually(t, func() bool {
				_, err := pool.Exec(bg, `SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots WHERE slot_name=$1`, slot)
				return err == nil
			}, 30*time.Second, time.Second, "drop slot %s: a leftover slot retains WAL forever", slot)
		}
		pool.Close()
		_, err := admin.Exec(bg, "DROP DATABASE "+dbName+" WITH (FORCE)")
		require.NoError(t, err)
		if all, err := kadmin.ListTopics(bg); err == nil {
			for _, name := range all.Names() {
				if strings.Contains(name, suffix) {
					_, _ = kadmin.DeleteTopics(bg, name)
				}
			}
		}
		kc.Close()
	})

	// register starts a connector from the real file, changing only what points it at the sandbox.
	register := func(id string) (name, slot string) {
		raw, err := os.ReadFile("../../../../deploy/debezium/booking-outbox.json")
		require.NoError(t, err)
		var cfg map[string]string
		require.NoError(t, json.Unmarshal(raw, &cfg))
		name, slot = "cdctest-"+id+"-"+suffix, "cdctest_"+id+"_"+suffix
		prefix := "cdctest." + id + "." + suffix
		cfg["database.dbname"] = dbName
		cfg["slot.name"] = slot
		cfg["topic.prefix"] = prefix
		cfg["predicates.isOutbox.pattern"] = strings.ReplaceAll(prefix, ".", `\.`) + `\.public\.outbox_events`
		cfg["heartbeat.interval.ms"] = "2000"
		connectors, slots = append(connectors, name), append(slots, slot)
		api.ok("PUT", "/connectors/"+name+"/config", cfg)
		return name, slot
	}
	waitStreaming := func(name, slot string) {
		var last string
		require.Eventually(t, func() bool {
			_, out := api.do("GET", "/connectors/"+name+"/status", nil)
			last = string(out)
			s, err := ReadSlot(ctx, pool, slot)
			return err == nil && s.Healthy() && strings.Count(last, `"RUNNING"`) == 2
		}, 90*time.Second, 500*time.Millisecond, "connector not streaming: %s", &last)
	}

	insert := func(key, typ, requestID, payload string) {
		_, err := pool.Exec(ctx, `INSERT INTO outbox_events (topic, key, type, request_id, payload) VALUES ($1,$2,$3,$4,$5)`,
			topic, key, typ, requestID, payload)
		require.NoError(t, err)
	}

	consumer, err := kgo.NewClient(kgo.SeedBrokers(brokers), kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	require.NoError(t, err)
	t.Cleanup(consumer.Close)
	var buffered []*kgo.Record
	receive := func(n int) []*kgo.Record {
		deadline, stop := context.WithTimeout(ctx, 60*time.Second)
		defer stop()
		for len(buffered) < n {
			f := consumer.PollFetches(deadline)
			require.NoError(t, deadline.Err(), "received %d of %d records", len(buffered), n)
			require.Empty(t, f.Errors())
			buffered = append(buffered, f.Records()...)
		}
		out := buffered[:n]
		buffered = buffered[n:]
		return out
	}
	header := func(r *kgo.Record, key string) string {
		for _, h := range r.Headers {
			if h.Key == key {
				return string(h.Value)
			}
		}
		return "<missing>"
	}

	insert("before", "order.created", "req-before", `{"n":0}`) // written before Debezium exists

	name, slot := register("a")
	waitStreaming(name, slot)
	require.Equal(t, "before", string(receive(1)[0].Key), "the first start sends what is already stored: nothing is left behind by a switch")

	keys := []string{uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	types := []string{"order.created", "order.confirmed", "order.cancelled"}
	for i, typ := range types {
		for k, key := range keys {
			rid := fmt.Sprintf("req-%d-%d", i, k)
			if k == 3 {
				rid = "" // background work has no request
			}
			insert(key, typ, rid, `{"venue":"Café ₹ \"quoted\"","seats":[{"label":"A1","price_paise":30000}],"empty":[],"nothing":null,"big":9007199254740993}`)
		}
	}

	got := receive(len(types) * len(keys))
	seen := map[string][]string{}
	partition := map[string]int32{}
	for _, r := range got {
		var eventID, typ, rid, key, envelope string
		require.NoError(t, pool.QueryRow(ctx, `SELECT event_id::text, type, request_id, key, envelope::text FROM outbox_events WHERE event_id=$1`,
			header(r, "event_id")).Scan(&eventID, &typ, &rid, &key, &envelope), "header event_id names a row")
		require.Equal(t, envelope, string(r.Value), "byte for byte what the polling relay would send")
		require.Equal(t, key, string(r.Key))
		require.Equal(t, typ, header(r, "type"))
		require.Equal(t, rid, header(r, "request_id"))
		var env Envelope
		require.NoError(t, json.Unmarshal(r.Value, &env))
		require.Equal(t, eventID, env.EventID.String())
		if p, ok := partition[key]; ok {
			require.Equal(t, p, r.Partition, "one order, one partition")
		}
		partition[key] = r.Partition
		seen[key] = append(seen[key], typ)
	}
	for _, key := range keys {
		require.Equal(t, types, seen[key], "events of one order arrive in the order they were written")
	}

	// The relay's producer and Connect's must agree on the partition, or an order's events would
	// split across partitions (and lose their order) during a switch between the two.
	for _, key := range keys {
		res := kc.ProduceSync(ctx, &kgo.Record{Topic: topic, Key: []byte(key), Value: []byte("probe")})
		require.NoError(t, res.FirstErr())
		require.Equal(t, partition[key], res[0].Record.Partition, "franz-go and Kafka Connect place key %s alike", key)
	}
	receive(len(keys)) // the probes

	// Updates (the relay marking rows) and deletes (the cleaner) are not events.
	_, err = pool.Exec(ctx, `UPDATE outbox_events SET published_at = now()`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `DELETE FROM outbox_events WHERE key = $1`, keys[0])
	require.NoError(t, err)
	insert("sentinel", "order.created", "", `{}`)
	require.Equal(t, "sentinel", string(receive(1)[0].Key), "nothing was emitted for the update or the delete")

	confirmsUpToNow := func(why string) {
		var target string
		require.NoError(t, pool.QueryRow(ctx, `SELECT pg_current_wal_lsn()::text`).Scan(&target))
		require.Eventually(t, func() bool {
			var passed bool
			err := pool.QueryRow(ctx, `SELECT confirmed_flush_lsn >= $2::pg_lsn FROM pg_replication_slots WHERE slot_name = $1`, slot, target).Scan(&passed)
			return err == nil && passed
		}, 45*time.Second, 500*time.Millisecond, "%s: the connector never confirmed past %s", why, target)
	}

	// Completely quiet: no orders, nothing but the connector's own heartbeat. Progress must still
	// be confirmed, again and again.
	for i := 0; i < 2; i++ {
		time.Sleep(15 * time.Second)
		confirmsUpToNow("quiet database")
	}

	// Idle, while other tables are busy: the connector must keep confirming progress. If it does
	// not, Postgres keeps the log forever, the "no progress" alert cries wolf, and (worse) the next
	// restart finds its saved position too old and treats that as data loss.
	_, err = pool.Exec(ctx, `CREATE TABLE noise (v text)`)
	require.NoError(t, err)
	busyElsewhere := func() {
		_, err := pool.Exec(ctx, `INSERT INTO noise SELECT repeat('x', 1000) FROM generate_series(1, 500)`)
		require.NoError(t, err)
		confirmsUpToNow("other tables busy")
	}
	busyElsewhere()

	// An ordinary restart after such a quiet spell re-sends nothing.
	for i := 1; i <= 3; i++ {
		busyElsewhere()
		time.Sleep(12 * time.Second) // longer than the worker's offset flush interval
		api.ok("PUT", "/connectors/"+name+"/stop", nil)
		require.Eventually(t, func() bool {
			s, err := ReadSlot(ctx, pool, slot)
			return err == nil && s.Present && !s.Active
		}, time.Minute, 500*time.Millisecond)
		api.ok("PUT", "/connectors/"+name+"/resume", nil)
		waitStreaming(name, slot)
		time.Sleep(15 * time.Second)
		confirmsUpToNow("quiet right after a restart")
		key := fmt.Sprintf("after-restart-%d", i)
		insert(key, "order.created", "", `{}`)
		require.Equal(t, key, string(receive(1)[0].Key), "a restart must not look like a lost position and re-send the table")
	}

	// A stopped connector loses nothing: the slot makes Postgres keep the log.
	api.ok("PUT", "/connectors/"+name+"/stop", nil)
	require.Eventually(t, func() bool {
		s, err := ReadSlot(ctx, pool, slot)
		return err == nil && s.Present && !s.Active
	}, time.Minute, 500*time.Millisecond, "the slot stays, unread")
	insert("while-stopped-1", "order.created", "", `{}`)
	insert("while-stopped-2", "order.created", "", `{}`)
	_, err = pool.Exec(ctx, `DELETE FROM outbox_events WHERE key = 'while-stopped-1'`) // even a deleted row is in the log
	require.NoError(t, err)
	api.ok("PUT", "/connectors/"+name+"/resume", nil)
	waitStreaming(name, slot)
	var resumed []string
	for _, r := range receive(2) {
		resumed = append(resumed, string(r.Key))
	}
	require.ElementsMatch(t, []string{"while-stopped-1", "while-stopped-2"}, resumed)

	// A LOST position (the slot was dropped, or Postgres discarded its log): the events written in
	// the gap are not in any log the connector can read. It must notice and re-send what the table
	// still holds, in order. Carrying on quietly would lose them.
	api.ok("PUT", "/connectors/"+name+"/stop", nil)
	require.Eventually(t, func() bool {
		_, err := pool.Exec(ctx, `SELECT pg_drop_replication_slot($1)`, slot)
		return err == nil
	}, time.Minute, time.Second)
	insert("in-the-gap", "order.created", "", `{}`)
	insert(keys[1], "order.expired", "", `{}`)
	var stored int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&stored))
	api.ok("PUT", "/connectors/"+name+"/resume", nil)
	waitStreaming(name, slot)
	order := map[string][]string{}
	for _, r := range receive(stored) {
		var envelope string
		require.NoError(t, pool.QueryRow(ctx, `SELECT envelope::text FROM outbox_events WHERE event_id=$1`, header(r, "event_id")).Scan(&envelope))
		require.Equal(t, envelope, string(r.Value), "re-sent records have the same shape as streamed ones")
		order[string(r.Key)] = append(order[string(r.Key)], header(r, "type"))
	}
	require.Contains(t, order, "in-the-gap", "the events written while the position was lost are delivered")
	require.Equal(t, append(append([]string{}, types...), "order.expired"), order[keys[1]], "re-sent in the order they were written")
	insert("after-recovery", "order.created", "", `{}`)
	require.Equal(t, "after-recovery", string(receive(1)[0].Key), "then streaming carries on")

	// The harder case: by the time the connector returns, a slot of the same name exists again
	// (recreated by hand, or a failover to a server with a younger slot). It starts later than the
	// saved position, so the events in between are in nobody's log.
	api.ok("PUT", "/connectors/"+name+"/stop", nil)
	require.Eventually(t, func() bool {
		_, err := pool.Exec(ctx, `SELECT pg_drop_replication_slot($1)`, slot)
		return err == nil
	}, time.Minute, time.Second)
	insert("before-the-new-slot", "order.created", "", `{}`)
	_, err = pool.Exec(ctx, `SELECT pg_create_logical_replication_slot($1, 'pgoutput')`, slot)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&stored))
	api.ok("PUT", "/connectors/"+name+"/resume", nil)
	waitStreaming(name, slot)
	var keysAgain []string
	for _, r := range receive(stored) {
		keysAgain = append(keysAgain, string(r.Key))
	}
	require.Contains(t, keysAgain, "before-the-new-slot", "a recreated slot is noticed too")
}
