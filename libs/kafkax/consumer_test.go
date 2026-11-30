package kafkax

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kgo"
)

type fakePub struct {
	got   []*kgo.Record
	fails int // the first n publishes fail
}

func (f *fakePub) publish(_ context.Context, r *kgo.Record) error {
	if f.fails > 0 {
		f.fails--
		return errors.New("broker unavailable")
	}
	f.got = append(f.got, r)
	return nil
}

// harness runs the processor with a fake clock: sleeping advances time instead of waiting.
func harness(cfg Config, h Handler) (*processor, *fakePub, *[]time.Duration) {
	cfg.Topic, cfg.Group = "order.events", "notification"
	pub := &fakePub{}
	p := newProcessor(cfg, h, pub)
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slept []time.Duration
	p.now = func() time.Time { return clock }
	p.sleep = func(_ context.Context, d time.Duration) { slept = append(slept, d); clock = clock.Add(d) }
	return p, pub, &slept
}

func record() *kgo.Record {
	return &kgo.Record{Topic: "order.events", Partition: 2, Offset: 41, Key: []byte("order-1"), Value: []byte(`{"type":"order.confirmed"}`),
		Headers: []kgo.RecordHeader{{Key: "event_id", Value: []byte("e1")}}}
}

func header(r *kgo.Record, k string) string {
	for _, h := range r.Headers {
		if h.Key == k {
			return string(h.Value)
		}
	}
	return ""
}

func script(errs ...error) (Handler, *int) {
	calls := 0
	return func(context.Context, []byte, []byte) error {
		calls++
		if calls <= len(errs) {
			return errs[calls-1]
		}
		return nil
	}, &calls
}

func TestSuccessIsNeverDeadLettered(t *testing.T) {
	h, calls := script()
	p, pub, _ := harness(Config{}, h)
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, 1, *calls)
	require.Empty(t, pub.got)
}

func TestPermanentErrorsAreDeadLetteredAtOnce(t *testing.T) {
	h, calls := script(Permanent(errors.New("unreadable\nevent")))
	p, pub, slept := harness(Config{}, h)
	require.True(t, p.process(context.Background(), record()), "finished: the offset may be committed")
	require.Equal(t, 1, *calls, "no retry")
	require.Empty(t, *slept)
	require.Len(t, pub.got, 1)

	d := pub.got[0]
	require.Equal(t, "order.events.notification.dlq", d.Topic)
	require.Equal(t, "order-1", string(d.Key))
	require.Equal(t, `{"type":"order.confirmed"}`, string(d.Value), "the original bytes, so a replay is faithful")
	require.Equal(t, "e1", header(d, "event_id"), "original headers are kept")
	require.Equal(t, ReasonPermanent, header(d, HeaderReason))
	require.Equal(t, "order.events", header(d, HeaderTopic))
	require.Equal(t, "2", header(d, HeaderPartition))
	require.Equal(t, "41", header(d, HeaderOffset))
	require.Equal(t, "notification", header(d, HeaderGroup))
	require.Equal(t, "1", header(d, HeaderAttempts))
	require.Equal(t, "unreadable event", header(d, HeaderError), "one line")
	require.NotEmpty(t, header(d, HeaderFailedAt))
}

func TestUnknownErrorsAreRetriedThenDeadLettered(t *testing.T) {
	boom := errors.New("boom")
	h, calls := script(boom, boom, boom, boom, boom, boom, boom)
	p, pub, slept := harness(Config{MaxAttempts: 3}, h)
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, 3, *calls)
	require.Len(t, *slept, 2, "no pause after the last attempt")
	require.Equal(t, ReasonExhausted, header(pub.got[0], HeaderReason))
	require.Equal(t, "3", header(pub.got[0], HeaderAttempts))
}

func TestAnErrorThatClearsUpIsNotDeadLettered(t *testing.T) {
	h, calls := script(errors.New("x"), errors.New("x"))
	p, pub, _ := harness(Config{MaxAttempts: 5}, h)
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, 3, *calls)
	require.Empty(t, pub.got)
}

// The property that protects against mass dead-lettering during an outage.
func TestTransientErrorsDoNotCountTowardsTheAttemptLimit(t *testing.T) {
	down := Transient(errors.New("auth unavailable"))
	var errs []error
	for i := 0; i < 50; i++ {
		errs = append(errs, down)
	}
	h, calls := script(errs...)
	p, pub, _ := harness(Config{MaxAttempts: 3}, h) // no MaxTransient: wait as long as it takes
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, 51, *calls)
	require.Empty(t, pub.got, "an outage never dead-letters when there is no time limit")
}

func TestAnOutageLongerThanTheLimitIsDeadLettered(t *testing.T) {
	h := func(context.Context, []byte, []byte) error { return Transient(errors.New("smtp down")) }
	p, pub, slept := harness(Config{MaxTransient: 10 * time.Minute}, h)
	require.True(t, p.process(context.Background(), record()))
	require.Equal(t, ReasonTimeout, header(pub.got[0], HeaderReason))
	var total time.Duration
	for _, d := range *slept {
		total += d
	}
	require.GreaterOrEqual(t, total, 10*time.Minute, "it really waited out the limit")
	require.Less(t, total, 12*time.Minute)
}

func TestBackoffGrowsAndIsCapped(t *testing.T) {
	var errs []error
	for i := 0; i < 40; i++ {
		errs = append(errs, Transient(errors.New("x")))
	}
	h, _ := script(errs...)
	p, _, slept := harness(Config{}, h)
	p.process(context.Background(), record())
	require.Equal(t, 2*time.Second, (*slept)[0])
	require.Equal(t, 4*time.Second, (*slept)[1])
	require.Equal(t, time.Minute, (*slept)[39])
}

func TestAPanickingHandlerEndsUpDeadLettered(t *testing.T) {
	h := func(context.Context, []byte, []byte) error { panic("nil map write") }
	p, pub, _ := harness(Config{MaxAttempts: 2}, h)
	require.True(t, p.process(context.Background(), record()), "the service survives")
	require.Contains(t, header(pub.got[0], HeaderError), "panicked")
}

func TestTheRecordIsNotCommittedUntilTheDeadLetterIsWritten(t *testing.T) {
	h, _ := script(Permanent(errors.New("bad")))
	p, pub, slept := harness(Config{}, h)
	pub.fails = 3
	require.True(t, p.process(context.Background(), record()))
	require.Len(t, pub.got, 1)
	require.Len(t, *slept, 3, "it waited and retried the write instead of moving on")
}

func TestShutdownNeverDeadLettersOrCommits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := func(context.Context, []byte, []byte) error {
		cancel() // the failure is caused by the shutdown itself
		return Permanent(context.Canceled)
	}
	p, pub, _ := harness(Config{}, h)
	require.False(t, p.process(ctx, record()), "the offset stays: the record is delivered again")
	require.Empty(t, pub.got)

	// ...also while the dead-letter topic is unreachable.
	ctx, cancel = context.WithCancel(context.Background())
	h2, _ := script(Permanent(errors.New("bad")))
	p, pub, _ = harness(Config{}, h2)
	pub.fails = 1000
	p.sleep = func(context.Context, time.Duration) { cancel() }
	require.False(t, p.process(ctx, record()))
}

func TestClassification(t *testing.T) {
	base := errors.New("x")
	require.True(t, IsPermanent(Permanent(base)))
	require.True(t, IsTransient(Transient(base)))
	require.False(t, IsPermanent(base))
	require.ErrorIs(t, Permanent(base), base, "wrapping keeps the cause visible")
	require.ErrorIs(t, Transient(base), base)
	require.Nil(t, Permanent(nil))
	require.Nil(t, Transient(nil))
}

func TestDeadRecordTruncatesAndReplacesOldMetadata(t *testing.T) {
	r := record()
	r.Headers = append(r.Headers, kgo.RecordHeader{Key: HeaderReason, Value: []byte("old")}, kgo.RecordHeader{Key: HeaderReplays, Value: []byte("2")})
	r.Topic = ReplayTopic("order.events", "notification")
	d := deadRecord(Config{Topic: "order.events", Group: "notification"}, r, errors.New(strings.Repeat("e", 2000)), ReasonExhausted, 5, time.Now())
	require.Len(t, header(d, HeaderError), maxErrorInHeader)
	require.Equal(t, ReasonExhausted, header(d, HeaderReason))
	require.Equal(t, "2", header(d, HeaderReplays), "the replay count survives, so a loop is visible")
	require.Equal(t, "order.events.notification.replay", header(d, HeaderSource))
	require.Equal(t, "order.events", header(d, HeaderTopic))
	count := 0
	for _, h := range d.Headers {
		if h.Key == HeaderReason {
			count++
		}
	}
	require.Equal(t, 1, count)
}

func TestReplayRecordGoesToTheGroupsOwnTopicWithCleanHeaders(t *testing.T) {
	dead := deadRecord(Config{Topic: "order.events", Group: "payment"}, record(), errors.New("x"), ReasonPermanent, 1, time.Now())
	r := replayRecord("order.events", "payment", dead)
	require.Equal(t, "order.events.payment.replay", r.Topic)
	require.Equal(t, "e1", header(r, "event_id"))
	require.Empty(t, header(r, HeaderReason))
	require.Equal(t, "1", header(r, HeaderReplays))
	require.Equal(t, "2", header(replayRecord("order.events", "payment", r), HeaderReplays))
}
