package kafkax

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
)

var tiers = []time.Duration{time.Minute, 10 * time.Minute}

func down(context.Context, []byte, []byte) error { return Transient(errors.New("auth unavailable")) }

func TestTransientFailuresMoveToTheFirstTierAfterAFewTries(t *testing.T) {
	p, pub, slept := harness(Config{RetryDelays: tiers}, down)
	require.True(t, p.process(context.Background(), record()), "finished here: the records behind it are not blocked")
	require.Len(t, *slept, 2, "two quick retries, then the third failure parks it")
	require.Len(t, pub.got, 1)

	r := pub.got[0]
	require.Equal(t, "order.events.notification.retry.1m", r.Topic)
	require.Equal(t, "order-1", string(r.Key))
	require.Equal(t, "e1", header(r, "event_id"))
	require.Equal(t, "3", header(r, headerTries))
	due, _ := strconv.ParseInt(header(r, headerDue), 10, 64)
	require.Equal(t, p.now().Add(time.Minute).UnixMilli(), due)
	require.NotEmpty(t, header(r, headerFirstFail))
}

func TestARecordClimbsTheTiersAndStaysInTheLast(t *testing.T) {
	p, pub, _ := harness(Config{RetryDelays: tiers}, down)
	r := record()
	require.True(t, p.process(context.Background(), r))

	first := pub.got[0]
	require.True(t, p.process(context.Background(), first))
	second := pub.got[1]
	require.Equal(t, "order.events.notification.retry.10m", second.Topic, "one failure in a tier is enough to move on")
	require.Equal(t, "4", header(second, headerTries), "attempts accumulate across copies")
	require.Equal(t, header(first, headerFirstFail), header(second, headerFirstFail), "the clock started at the FIRST failure")

	require.True(t, p.process(context.Background(), second))
	require.Equal(t, "order.events.notification.retry.10m", pub.got[2].Topic, "it stays in the last tier")
}

func TestTheTimeBudgetIsCountedAcrossTiers(t *testing.T) {
	p, pub, _ := harness(Config{RetryDelays: tiers, MaxTransient: 30 * time.Minute}, down)
	r := record()
	start := p.now()
	r.Topic = RetryTopic("order.events", "notification", 10*time.Minute)
	r.Headers = append(r.Headers,
		kgo.RecordHeader{Key: headerFirstFail, Value: []byte(strconv.FormatInt(start.Add(-31*time.Minute).UnixMilli(), 10))},
		kgo.RecordHeader{Key: headerTries, Value: []byte("7")})

	require.True(t, p.process(context.Background(), r))
	require.Equal(t, "order.events.notification.dlq", pub.got[0].Topic)
	require.Equal(t, ReasonTimeout, header(pub.got[0], HeaderReason))
	require.Equal(t, "8", header(pub.got[0], HeaderAttempts))
	require.Empty(t, header(pub.got[0], headerFirstFail), "retry bookkeeping does not follow it into the dead-letter topic")
}

func TestADelayedRecordThatSucceedsIsFinished(t *testing.T) {
	h, calls := script()
	p, pub, _ := harness(Config{RetryDelays: tiers}, h)
	r := record()
	r.Topic = RetryTopic("order.events", "notification", time.Minute)
	require.True(t, p.process(context.Background(), r))
	require.Equal(t, 1, *calls)
	require.Empty(t, pub.got)
}

func TestPermanentAndUnknownErrorsIgnoreTheTiers(t *testing.T) {
	h, _ := script(Permanent(errors.New("bad")))
	p, pub, _ := harness(Config{RetryDelays: tiers}, h)
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, "order.events.notification.dlq", pub.got[0].Topic)

	boom := errors.New("bug")
	h2, calls := script(boom, boom, boom, boom, boom, boom)
	p2, pub2, _ := harness(Config{RetryDelays: tiers, MaxAttempts: 5}, h2)
	require.True(t, p2.process(context.Background(), record()))
	require.Equal(t, 5, *calls)
	require.Equal(t, ReasonExhausted, header(pub2.got[0], HeaderReason))
}

func TestWithoutTiersAnOutageStillBlocksInPlace(t *testing.T) {
	var errs []error
	for i := 0; i < 10; i++ {
		errs = append(errs, Transient(errors.New("db down")))
	}
	h, calls := script(errs...)
	p, pub, _ := harness(Config{}, h)
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, 11, *calls)
	require.Empty(t, pub.got)
}

func TestAReplayStartsWithAFreshBudget(t *testing.T) {
	r := record()
	r.Headers = append(r.Headers, kgo.RecordHeader{Key: headerFirstFail, Value: []byte("1")}, kgo.RecordHeader{Key: headerTries, Value: []byte("9")})
	out := replayRecord("order.events", "notification", r)
	require.Empty(t, header(out, headerFirstFail))
	require.Empty(t, header(out, headerTries))
}

func TestTierNamesAreStable(t *testing.T) {
	// These names are ACL and operations contracts: changing the format strands records.
	require.Equal(t, "t.g.retry.1m", RetryTopic("t", "g", time.Minute))
	require.Equal(t, "t.g.retry.10m", RetryTopic("t", "g", 10*time.Minute))
	require.Equal(t, "t.g.retry.2h", RetryTopic("t", "g", 2*time.Hour))
	require.Equal(t, "t.g.retry.90s", RetryTopic("t", "g", 90*time.Second))
	require.Equal(t, "t.g.retry.500ms", RetryTopic("t", "g", 500*time.Millisecond))
	require.Equal(t, "g.retry-10m", retryGroup("g", 10*time.Minute))
}

func TestEveryOwnedTopicHasExplicitRetention(t *testing.T) {
	got := map[string]time.Duration{}
	for _, s := range topicSpecs(Config{Topic: "t", Group: "g", RetryDelays: []time.Duration{time.Minute, 5 * 24 * time.Hour}}.withDefaults()) {
		got[s.name] = s.retention
	}
	require.Equal(t, 30*24*time.Hour, got["t.g.dlq"])
	require.Equal(t, 7*24*time.Hour, got["t.g.replay"])
	require.Equal(t, 7*24*time.Hour, got["t.g.retry.1m"])
	require.Equal(t, 10*24*time.Hour, got["t.g.retry.120h"], "never shorter than twice the delay: a record must outlive its wait")
	require.Len(t, got, 4)
}

func TestHalfACredentialIsAnError(t *testing.T) {
	t.Setenv("KAFKA_SASL_USERNAME", "svc")
	t.Setenv("KAFKA_SASL_PASSWORD", "")
	_, err := AuthOptions()
	require.Error(t, err, "never silently fall back to an anonymous connection")

	t.Setenv("KAFKA_SASL_PASSWORD", "x")
	t.Setenv("KAFKA_SASL_MECHANISM", "ROT13")
	_, err = AuthOptions()
	require.Error(t, err)

	for _, m := range []string{"", "SCRAM-SHA-512", "SCRAM-SHA-256", "PLAIN"} {
		t.Setenv("KAFKA_SASL_MECHANISM", m)
		opts, err := AuthOptions()
		require.NoError(t, err, m)
		require.Len(t, opts, 1)
	}
}
