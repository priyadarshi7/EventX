package kafkax

// Proves the access rules in deploy/kafka/provision.sh against the secured test broker:
//
//   docker compose -p eventx-kafka-secure -f deploy/kafka/docker-compose.secure.yml up -d --wait
//   docker exec eventx-kafka-secure bash /provision/provision.sh
//   KAFKA_SECURE_TEST_BROKERS=localhost:9192 go test ./... -run Access
//
// Every "cannot" here is the point of the file.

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
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

// as switches the identity that clients created from now on will use.
func as(t *testing.T, principal, password string) {
	t.Helper()
	t.Setenv("KAFKA_SASL_MECHANISM", "PLAIN")
	t.Setenv("KAFKA_SASL_USERNAME", principal)
	t.Setenv("KAFKA_SASL_PASSWORD", password)
}

func user(t *testing.T, name string) { as(t, name, name+"-secret") }

func produce(brokers, topic, value string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cl, err := newClient(brokers, kgo.RecordDeliveryTimeout(6*time.Second))
	if err != nil {
		return err
	}
	defer cl.Close()
	return cl.ProduceSync(ctx, &kgo.Record{Topic: topic, Value: []byte(value)}).FirstErr()
}

// consume returns the authorization error a consumer gets, or nil if it could read.
func consume(brokers, group, topic string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cl, err := newClient(brokers, kgo.ConsumeTopics(topic), kgo.ConsumerGroup(group), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		return err
	}
	defer cl.Close()
	for {
		fetches := cl.PollRecords(ctx, 1)
		if err := fetches.Err(); err != nil {
			return err
		}
		if fetches.NumRecords() > 0 {
			return nil
		}
	}
}

// read fetches a topic directly, with no consumer group: exactly what someone snooping would do, so
// only the TOPIC permission stands in the way.
func read(brokers, topic string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cl, err := newClient(brokers, kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		return err
	}
	defer cl.Close()
	for {
		fetches := cl.PollRecords(ctx, 1)
		if err := fetches.Err(); err != nil {
			return err
		}
		if fetches.NumRecords() > 0 {
			return nil
		}
	}
}

func denied(t *testing.T, err error, what string) {
	t.Helper()
	require.Error(t, err, "must be refused: %s", what)
	require.True(t, errors.Is(err, kerr.TopicAuthorizationFailed) || errors.Is(err, kerr.GroupAuthorizationFailed),
		"%s: want an authorization failure, got %v", what, err)
}

func TestAccessRulesOnTheSecuredBroker(t *testing.T) {
	brokers := os.Getenv("KAFKA_SECURE_TEST_BROKERS")
	if brokers == "" {
		t.Skip("set KAFKA_SECURE_TEST_BROKERS to run against the secured broker")
	}
	const source = "order.events"
	dlq, replay := DeadLetterTopic(source, "notification"), ReplayTopic(source, "notification")
	marker := fmt.Sprintf("acl-%d", rand.Uint32())

	t.Run("no credentials, or a wrong password, gets nowhere", func(t *testing.T) {
		t.Setenv("KAFKA_SASL_USERNAME", "")
		t.Setenv("KAFKA_SASL_PASSWORD", "")
		require.Error(t, produce(brokers, source, "anonymous"))
		as(t, "booking", "wrong")
		require.Error(t, produce(brokers, source, "impostor"))
	})

	t.Run("booking may publish events and nothing else", func(t *testing.T) {
		user(t, "booking")
		require.NoError(t, produce(brokers, source, marker+"-good"))
		require.NoError(t, produce(brokers, source, marker+"-poison"))
		denied(t, produce(brokers, dlq, "x"), "booking writing a dead-letter topic")
		denied(t, produce(brokers, replay, "x"), "booking writing a replay topic")
		denied(t, consume(brokers, "booking", source), "booking reading events")
	})

	// The notification service runs with its own principal for the rest of the test.
	var mu sync.Mutex
	seen := map[string]int{}
	count := func(v string) int { mu.Lock(); defer mu.Unlock(); return seen[v] }
	user(t, "notification")
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	cfg := Config{Brokers: brokers, Topic: source, Group: "notification", RetryDelays: []time.Duration{time.Minute, 10 * time.Minute}}
	go func() {
		defer close(stopped)
		_ = Run(ctx, cfg, func(_ context.Context, _, value []byte) error {
			mu.Lock()
			defer mu.Unlock()
			seen[string(value)]++
			if strings.HasSuffix(string(value), "-poison") {
				return Permanent(errors.New("poison"))
			}
			return nil
		})
	}()
	defer func() { stop(); <-stopped }()

	t.Run("the service can do its job: consume and dead-letter", func(t *testing.T) {
		require.Eventually(t, func() bool { return count(marker+"-good") == 1 && count(marker+"-poison") == 1 }, 45*time.Second, 100*time.Millisecond)
	})

	find := func(t *testing.T) bool {
		items, err := List(context.Background(), brokers, source, "notification", 500)
		require.NoError(t, err)
		for _, d := range items {
			if string(d.Value) == marker+"-poison" {
				return true
			}
		}
		return false
	}

	t.Run("no service can read dead letters or replay them, not even its own", func(t *testing.T) {
		for _, svc := range []string{"notification", "payment", "booking"} {
			user(t, svc)
			denied(t, read(brokers, dlq), svc+" reading notification's dead letters")
			c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, err := List(c, brokers, source, "notification", 10)
			cancel()
			require.Error(t, err, "%s must not use the operator tool", svc)
			denied(t, produce(brokers, replay, "forged"), svc+" writing the replay topic")
		}
	})

	t.Run("the operator can look and replay, and the service receives it", func(t *testing.T) {
		user(t, "operator")
		require.Eventually(t, func() bool { return read(brokers, dlq) == nil }, 30*time.Second, 300*time.Millisecond,
			"control: the direct read works for someone who IS allowed, so the refusals above mean something")
		require.Eventually(t, func() bool { return find(t) }, 30*time.Second, 300*time.Millisecond)
		n, err := Replay(context.Background(), Action{Brokers: brokers, Topic: source, Group: "notification", Limit: 500, Operator: "operator"})
		require.NoError(t, err)
		require.Positive(t, n)
		require.Eventually(t, func() bool { return count(marker+"-poison") >= 2 }, 30*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool { return find(t) }, 30*time.Second, 300*time.Millisecond, "it failed again and is back")
		_, err = Discard(context.Background(), Action{Brokers: brokers, Topic: source, Group: "notification", Limit: 500, Operator: "operator"})
		require.NoError(t, err)
		require.False(t, find(t))
	})

	t.Run("the operator cannot forge events", func(t *testing.T) {
		user(t, "operator")
		denied(t, produce(brokers, source, "forged order.confirmed"), "operator writing the source topic")
		denied(t, produce(brokers, dlq, "forged"), "operator writing a dead-letter topic")
	})
}
