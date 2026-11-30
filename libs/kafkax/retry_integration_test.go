package kafkax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
)

// A record whose dependency is down moves through the retry tiers WITHOUT holding up the record
// behind it, succeeds once the dependency is back, and the topics carry the intended retention.
func TestDelayedRetriesAndRetentionAgainstARealBroker(t *testing.T) {
	brokers := os.Getenv("KAFKA_TEST_BROKERS")
	if brokers == "" {
		t.Skip("set KAFKA_TEST_BROKERS to run against a real broker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	id := rand.Uint32()
	cfg := Config{
		Brokers: brokers, Topic: fmt.Sprintf("kafkax-retry-%d", id), Group: fmt.Sprintf("kafkax-rgroup-%d", id),
		RetryDelays: []time.Duration{time.Second, 2 * time.Second}, InPlaceAttempts: 1,
		DeadLetterRetention: 48 * time.Hour, Backoff: func(int) time.Duration { return 10 * time.Millisecond },
	}
	cl, adm, err := admin(brokers)
	require.NoError(t, err)
	defer cl.Close()
	names := []string{cfg.Topic}
	for _, s := range topicSpecs(cfg.withDefaults()) {
		names = append(names, s.name)
	}
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = adm.DeleteTopics(clean, names...)
	}()
	_, err = adm.CreateTopic(ctx, 1, 1, nil, cfg.Topic) // ONE partition: blocking would be visible
	require.NoError(t, err)

	var mu sync.Mutex
	up := false
	done := map[string]time.Time{}
	tries := map[string]int{}
	handle := func(_ context.Context, _, value []byte) error {
		mu.Lock()
		defer mu.Unlock()
		v := string(value)
		tries[v]++
		if v == "needs-dependency" && !up {
			return Transient(errors.New("dependency down"))
		}
		done[v] = time.Now()
		return nil
	}
	finished := func(v string) bool { mu.Lock(); defer mu.Unlock(); return !done[v].IsZero() }
	attempts := func(v string) int { mu.Lock(); defer mu.Unlock(); return tries[v] }

	for _, v := range []string{"needs-dependency", "independent"} {
		require.NoError(t, cl.ProduceSync(ctx, &kgo.Record{Topic: cfg.Topic, Value: []byte(v)}).FirstErr())
	}
	runCtx, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() { defer close(stopped); _ = Run(runCtx, cfg, handle) }()
	defer func() { stop(); <-stopped }()

	require.Eventually(t, func() bool { return finished("independent") }, 30*time.Second, 50*time.Millisecond,
		"the record behind the failing one is not blocked")
	require.Eventually(t, func() bool { return attempts("needs-dependency") >= 3 }, 40*time.Second, 100*time.Millisecond,
		"it keeps being retried from the delayed topics")
	require.False(t, finished("needs-dependency"))

	mu.Lock()
	up = true
	mu.Unlock()
	require.Eventually(t, func() bool { return finished("needs-dependency") }, 40*time.Second, 100*time.Millisecond)
	pending, err := List(ctx, brokers, cfg.Topic, cfg.Group, 10)
	require.NoError(t, err)
	require.Empty(t, pending, "an outage dead-letters nothing")

	// Topics were configured with explicit retention (an auto-created one is corrected).
	require.NoError(t, EnsureTopics(ctx, cfg))
	rcs, err := adm.DescribeTopicConfigs(ctx, DeadLetterTopic(cfg.Topic, cfg.Group))
	require.NoError(t, err)
	retention := ""
	for _, rc := range rcs {
		for _, c := range rc.Configs {
			if c.Key == "retention.ms" && c.Value != nil {
				retention = *c.Value
			}
		}
	}
	require.Equal(t, fmt.Sprint((48 * time.Hour).Milliseconds()), retention)
}

// The expiry warning counts only dead letters older than the cutoff, and replaying writes an audit
// record naming the operator.
func TestBacklogAgeAndAuditAgainstARealBroker(t *testing.T) {
	brokers := os.Getenv("KAFKA_TEST_BROKERS")
	if brokers == "" {
		t.Skip("set KAFKA_TEST_BROKERS to run against a real broker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	id := rand.Uint32()
	topic, group := fmt.Sprintf("kafkax-age-%d", id), fmt.Sprintf("kafkax-agroup-%d", id)
	cl, adm, err := admin(brokers)
	require.NoError(t, err)
	defer cl.Close()
	dlq := DeadLetterTopic(topic, group)
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = adm.DeleteTopics(clean, dlq, ReplayTopic(topic, group))
		_, _ = adm.DeleteGroups(clean, replayGroup(group))
	}()
	require.NoError(t, EnsureTopics(ctx, Config{Brokers: brokers, Topic: topic, Group: group}))

	old := time.Now().Add(-2 * time.Hour)
	for _, at := range []time.Time{old, old, time.Now()} {
		r := &kgo.Record{Topic: dlq, Partition: 0, Value: []byte("x"), Timestamp: at}
		producer, err := newClient(brokers, kgo.RecordPartitioner(kgo.ManualPartitioner()))
		require.NoError(t, err)
		require.NoError(t, producer.ProduceSync(ctx, r).FirstErr())
		producer.Close()
	}
	pending, expiring, err := backlog(ctx, adm, topic, group, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 3, pending)
	require.EqualValues(t, 2, expiring)

	operator := fmt.Sprintf("alice-%d", id)
	n, err := Replay(ctx, Action{Brokers: brokers, Topic: topic, Group: group, Limit: 1, Operator: operator})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	pending, expiring, err = backlog(ctx, adm, topic, group, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 2, pending)
	require.EqualValues(t, 1, expiring)

	reader, err := newClient(brokers, kgo.ConsumeTopics(AuditTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	require.NoError(t, err)
	defer reader.Close()
	var found auditEntry
	for found.Operator == "" {
		fetches := reader.PollFetches(ctx)
		require.NoError(t, fetches.Err())
		fetches.EachRecord(func(r *kgo.Record) {
			var e auditEntry
			if json.Unmarshal(r.Value, &e) == nil && e.Operator == operator {
				found = e
			}
		})
	}
	rcs, err := adm.DescribeTopicConfigs(ctx, AuditTopic)
	require.NoError(t, err)
	retention := ""
	for _, rc := range rcs {
		for _, c := range rc.Configs {
			if c.Key == "retention.ms" && c.Value != nil {
				retention = *c.Value
			}
		}
	}
	require.Equal(t, fmt.Sprint((365 * 24 * time.Hour).Milliseconds()), retention, "the audit trail is kept for a year")
	require.Equal(t, "replay", found.Action)
	require.Equal(t, []string{"0@0"}, found.Records)
	require.Equal(t, group, found.Group)
}
