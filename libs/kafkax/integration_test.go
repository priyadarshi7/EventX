package kafkax

// Runs against a real broker. Start the dev stack (docker compose up) and set
// KAFKA_TEST_BROKERS=localhost:9092. Skipped otherwise. Topics get random names.

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

type sink struct {
	mu    sync.Mutex
	seen  map[string]int
	fixed bool
}

func (s *sink) handle(_ context.Context, _, value []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := string(value)
	if strings.HasPrefix(v, "poison") && !s.fixed {
		return Permanent(errors.New("cannot read " + v))
	}
	s.seen[v]++
	return nil
}

func (s *sink) count(v string) int { s.mu.Lock(); defer s.mu.Unlock(); return s.seen[v] }

func TestDeadLetterReplayAndDiscardAgainstARealBroker(t *testing.T) {
	brokers := os.Getenv("KAFKA_TEST_BROKERS")
	if brokers == "" {
		t.Skip("set KAFKA_TEST_BROKERS to run against a real broker")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	id := rand.Uint32()
	topic, group := fmt.Sprintf("kafkax-test-%d", id), fmt.Sprintf("kafkax-group-%d", id)

	cl, adm, err := admin(brokers)
	require.NoError(t, err)
	defer cl.Close()
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = adm.DeleteTopics(clean, topic, DeadLetterTopic(topic, group), ReplayTopic(topic, group))
		_, _ = adm.DeleteGroups(clean, replayGroup(group))
	}()
	_, err = adm.CreateTopic(ctx, 1, 1, nil, topic)
	require.NoError(t, err)

	// Nothing dead-lettered yet (the topic does not even exist): not an error.
	pending, err := List(ctx, brokers, topic, group, 10)
	require.NoError(t, err)
	require.Empty(t, pending)

	for _, v := range []string{"good-1", "poison-1", "good-2"} {
		require.NoError(t, cl.ProduceSync(ctx, &kgo.Record{Topic: topic, Key: []byte("k"), Value: []byte(v)}).FirstErr())
	}

	s := &sink{seen: map[string]int{}}
	runCtx, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = Run(runCtx, Config{Brokers: brokers, Topic: topic, Group: group}, s.handle)
	}()
	defer func() { stop(); <-stopped }()

	// The poison record is moved aside and the records BEHIND it are processed.
	require.Eventually(t, func() bool { return s.count("good-1") == 1 && s.count("good-2") == 1 }, 30*time.Second, 100*time.Millisecond)
	require.Eventually(t, func() bool {
		pending, err = List(ctx, brokers, topic, group, 10)
		return err == nil && len(pending) == 1
	}, 20*time.Second, 200*time.Millisecond)
	require.Equal(t, "poison-1", string(pending[0].Value))
	require.Equal(t, ReasonPermanent, pending[0].Headers[HeaderReason])
	require.Contains(t, pending[0].Headers[HeaderError], "cannot read poison-1")

	// Listing changes nothing.
	again, err := List(ctx, brokers, topic, group, 10)
	require.NoError(t, err)
	require.Len(t, again, 1)

	// Fix the cause, replay: this group (and only this group) gets the record again.
	s.mu.Lock()
	s.fixed = true
	s.mu.Unlock()
	n, err := Replay(ctx, Action{Brokers: brokers, Topic: topic, Group: group, Limit: 10, Operator: "test"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Eventually(t, func() bool { return s.count("poison-1") == 1 }, 30*time.Second, 100*time.Millisecond)
	require.Equal(t, 1, s.count("good-1"), "replaying one record does not re-deliver the others")

	pending, err = List(ctx, brokers, topic, group, 10)
	require.NoError(t, err)
	require.Empty(t, pending)
	n, err = Replay(ctx, Action{Brokers: brokers, Topic: topic, Group: group, Limit: 10, Operator: "test"})
	require.NoError(t, err)
	require.Zero(t, n, "a replayed record is not replayed twice")

	// Discard: gives up on a record without processing it, one at a time.
	s.mu.Lock()
	s.fixed = false
	s.mu.Unlock()
	for _, v := range []string{"poison-2", "poison-3"} {
		require.NoError(t, cl.ProduceSync(ctx, &kgo.Record{Topic: topic, Value: []byte(v)}).FirstErr())
	}
	require.Eventually(t, func() bool {
		pending, err = List(ctx, brokers, topic, group, 10)
		return err == nil && len(pending) == 2
	}, 30*time.Second, 200*time.Millisecond)
	_, err = Discard(ctx, Action{Brokers: brokers, Topic: topic, Group: group, Limit: 1})
	require.Error(t, err, "nobody may act anonymously")
	n, err = Discard(ctx, Action{Brokers: brokers, Topic: topic, Group: group, Limit: 1, Operator: "test"})
	require.NoError(t, err)
	require.Equal(t, 1, n)
	pending, err = List(ctx, brokers, topic, group, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, "poison-3", string(pending[0].Value), "oldest first")
	require.Zero(t, s.count("poison-2"))

	// The backlog metric agrees.
	ranges, err := pendingRanges(ctx, kadm.NewClient(cl), topic, group)
	require.NoError(t, err)
	var backlog int64
	for _, r := range ranges {
		backlog += r.end - r.from
	}
	require.EqualValues(t, 1, backlog)
}
