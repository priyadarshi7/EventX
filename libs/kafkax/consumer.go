// Package kafkax is the Kafka consumer every eventX service shares: manual commits, retries with
// backoff, delayed-retry topics, and a dead-letter topic so one bad record cannot block a
// partition forever.
//
// The ordering that makes it safe: a record's offset is committed only after the record was
// handled, or after a copy of it was durably written to a retry or dead-letter topic. A crash at
// any point replays the record (at-least-once); it is never silently lost.
//
// What happens to a failed record is decided by the handler:
//
//	kafkax.Permanent(err)  retrying cannot help (unreadable event, address rejected): dead-letter now
//	kafkax.Transient(err)  a dependency is down: retry. With Config.RetryDelays the record moves to a
//	                       delayed-retry topic after a few quick attempts, so records behind it are
//	                       not blocked; without it the partition waits. Dead-lettered only after
//	                       Config.MaxTransient (0 = never): moving records aside as "dead" during an
//	                       outage would dead-letter EVERY record.
//	any other error        unknown (a bug, a panic): retry Config.MaxAttempts times, then dead-letter
//
// Each consumer group has its own retry, dead-letter and replay topics, so one group's failures
// are never re-delivered to the other groups reading the same source topic.
package kafkax

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Handler returns nil when the record is finished (even if it was ignored) and an error otherwise.
type Handler func(ctx context.Context, key, value []byte) error

type Config struct {
	Brokers string
	Topic   string
	Group   string
	// MaxAttempts bounds retries of UNCLASSIFIED errors. Default 5.
	MaxAttempts int
	// MaxTransient bounds how long one record may keep failing transiently (counted across retry
	// topics) before it is dead-lettered. 0 = never give up.
	MaxTransient time.Duration
	// RetryDelays are the delayed-retry tiers, shortest first, e.g. {time.Minute, 10*time.Minute}.
	// A record that keeps failing moves to the next tier and stays in the last one. Empty: wait in
	// place (the partition is blocked, and order is preserved).
	RetryDelays []time.Duration
	// InPlaceAttempts is how many transient failures are retried in place before a record moves to
	// the first tier. Default 3. Ignored without RetryDelays.
	InPlaceAttempts int
	// DeadLetterRetention is how long the broker keeps dead letters. Default 30 days.
	DeadLetterRetention time.Duration
	// Backoff is the in-place pause after the n-th failed attempt. Default: 2s, 4s, ... capped at 1m.
	Backoff func(n int) time.Duration
}

const (
	defaultMaxAttempts     = 5
	defaultInPlaceAttempts = 3
	defaultRetention       = 30 * 24 * time.Hour
)

func (c Config) withDefaults() Config {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = defaultMaxAttempts
	}
	if c.InPlaceAttempts <= 0 {
		c.InPlaceAttempts = defaultInPlaceAttempts
	}
	if c.DeadLetterRetention <= 0 {
		c.DeadLetterRetention = defaultRetention
	}
	if c.Backoff == nil {
		c.Backoff = func(n int) time.Duration { return min(time.Duration(n)*2*time.Second, time.Minute) }
	}
	return c
}

// Dead-letter record headers (prefix dlq-) and retry headers (prefix retry-). A replay strips both,
// so a replayed record starts with a fresh budget.
const (
	dlqPrefix        = "dlq-"
	retryPrefix      = "retry-"
	HeaderTopic      = "dlq-original-topic"
	HeaderSource     = "dlq-source-topic"
	HeaderPartition  = "dlq-partition"
	HeaderOffset     = "dlq-offset"
	HeaderGroup      = "dlq-group"
	HeaderReason     = "dlq-reason" // permanent | exhausted | transient_timeout
	HeaderError      = "dlq-error"
	HeaderAttempts   = "dlq-attempts"
	HeaderFailedAt   = "dlq-failed-at"
	HeaderReplays    = "replay-count"       // kept across dead-letter/replay cycles
	headerDue        = "retry-due"          // unix ms: do not process before this
	headerFirstFail  = "retry-first-failed" // unix ms of the first transient failure
	headerTries      = "retry-attempts"     // attempts made before this copy
	maxErrorInHeader = 500
)

const (
	ReasonPermanent = "permanent"
	ReasonExhausted = "exhausted"
	ReasonTimeout   = "transient_timeout"
)

func DeadLetterTopic(topic, group string) string { return topic + "." + group + ".dlq" }
func ReplayTopic(topic, group string) string     { return topic + "." + group + ".replay" }
func RetryTopic(topic, group string, delay time.Duration) string {
	return topic + "." + group + ".retry." + shortDuration(delay)
}

// retryGroup: each tier has its own consumer group, because its consumer sleeps and must not hold
// up the main group.
func retryGroup(group string, delay time.Duration) string {
	return group + ".retry-" + shortDuration(delay)
}

// shortDuration renders 10m as "10m" (time.Duration prints "10m0s").
func shortDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	case d%time.Minute == 0:
		return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	case d%time.Second == 0:
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
}

type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

type transientError struct{ error }

func (e transientError) Unwrap() error { return e.error }

// Permanent marks an error that retrying cannot fix.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// Transient marks an error caused by something that is expected to come back.
func Transient(err error) error {
	if err == nil {
		return nil
	}
	return transientError{err}
}

func IsPermanent(err error) bool { var e permanentError; return errors.As(err, &e) }
func IsTransient(err error) bool { var e transientError; return errors.As(err, &e) }

type publisher interface {
	publish(ctx context.Context, r *kgo.Record) error
}

type processor struct {
	cfg    Config
	handle Handler
	pub    publisher
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration)
}

func newProcessor(cfg Config, h Handler, pub publisher) *processor {
	return &processor{cfg: cfg.withDefaults(), handle: h, pub: pub, now: time.Now, sleep: sleepContext}
}

func sleepContext(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// tier says which retry tier a record was read from (-1: the source or replay topic).
func (p *processor) tier(topic string) int {
	for i, d := range p.cfg.RetryDelays {
		if topic == RetryTopic(p.cfg.Topic, p.cfg.Group, d) {
			return i
		}
	}
	return -1
}

// process works on one record until it is FINISHED (true: its offset may be committed) or the
// consumer is shutting down (false: leave the offset, the record will be delivered again).
func (p *processor) process(ctx context.Context, r *kgo.Record) bool {
	tier := p.tier(r.Topic)
	earlier := int(headerInt(r, headerTries))
	var transientSince time.Time
	if ms := headerInt(r, headerFirstFail); ms > 0 {
		transientSince = time.UnixMilli(ms)
	}
	strikes, transientTries := 0, 0

	for attempt := 1; ctx.Err() == nil; attempt++ {
		err := p.safeHandle(ctx, r)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false // the failure may just be our own cancellation: never move it on shutdown
		}
		total := earlier + attempt
		reason := ""
		switch {
		case IsPermanent(err):
			reason = ReasonPermanent
		case IsTransient(err):
			if transientSince.IsZero() {
				transientSince = p.now()
			}
			transientTries++
			switch {
			case p.cfg.MaxTransient > 0 && p.now().Sub(transientSince) >= p.cfg.MaxTransient:
				reason = ReasonTimeout
			case len(p.cfg.RetryDelays) > 0 && (tier >= 0 || transientTries >= p.cfg.InPlaceAttempts):
				next := min(tier+1, len(p.cfg.RetryDelays)-1)
				return p.delay(ctx, r, next, err, total, transientSince)
			}
		default:
			strikes++
			if strikes >= p.cfg.MaxAttempts {
				reason = ReasonExhausted
			}
		}
		if reason != "" {
			return p.deadLetter(ctx, r, err, reason, total)
		}
		retries.WithLabelValues(p.cfg.Group, p.cfg.Topic).Inc()
		wait := p.cfg.Backoff(attempt)
		slog.Error("handling failed, will retry", "topic", r.Topic, "partition", r.Partition, "offset", r.Offset,
			"attempt", total, "retry_in", wait, "transient", IsTransient(err), "error", err)
		p.sleep(ctx, wait)
	}
	return false
}

// safeHandle turns a panic into an ordinary (unclassified) error: one record that crashes the
// handler must end up dead-lettered, not crash-loop the whole service.
func (p *processor) safeHandle(ctx context.Context, r *kgo.Record) (err error) {
	defer func() {
		if v := recover(); v != nil {
			slog.Error("event handler panicked", "panic", v, "stack", string(debug.Stack()))
			err = fmt.Errorf("handler panicked: %v", v)
		}
	}()
	return p.handle(ctx, r.Key, r.Value)
}

// move writes a copy elsewhere. If that fails it keeps trying: moving on without the copy would
// lose the event.
func (p *processor) move(ctx context.Context, rec *kgo.Record) bool {
	for n := 1; ctx.Err() == nil; n++ {
		err := p.pub.publish(ctx, rec)
		if err == nil {
			return true
		}
		slog.Error("could not write the record's copy; the partition waits", "to", rec.Topic, "error", err)
		p.sleep(ctx, p.cfg.Backoff(n))
	}
	return false
}

func (p *processor) delay(ctx context.Context, r *kgo.Record, tier int, cause error, attempts int, since time.Time) bool {
	wait := p.cfg.RetryDelays[tier]
	rec := delayedRecord(p.cfg, r, wait, attempts, since, p.now())
	if !p.move(ctx, rec) {
		return false
	}
	delayed.WithLabelValues(p.cfg.Group, p.cfg.Topic, shortDuration(wait)).Inc()
	slog.Warn("still failing: parked for a later retry", "retry_topic", rec.Topic, "partition", r.Partition, "offset", r.Offset,
		"attempts", attempts, "error", cause)
	return true
}

func (p *processor) deadLetter(ctx context.Context, r *kgo.Record, cause error, reason string, attempts int) bool {
	rec := deadRecord(p.cfg, r, cause, reason, attempts, p.now())
	if !p.move(ctx, rec) {
		return false
	}
	deadLettered.WithLabelValues(p.cfg.Group, p.cfg.Topic, reason).Inc()
	slog.Error("record moved to the dead-letter topic: needs a human", "dead_letter_topic", rec.Topic,
		"topic", r.Topic, "partition", r.Partition, "offset", r.Offset, "reason", reason, "attempts", attempts, "error", cause)
	return true
}

func headerValue(r *kgo.Record, key string) string {
	for _, h := range r.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func headerInt(r *kgo.Record, key string) int64 {
	n, _ := strconv.ParseInt(headerValue(r, key), 10, 64)
	return n
}

// ownHeaders returns the record's headers without the ones this package added.
func ownHeaders(in []kgo.RecordHeader) []kgo.RecordHeader {
	out := make([]kgo.RecordHeader, 0, len(in)+10)
	for _, h := range in {
		if !strings.HasPrefix(h.Key, dlqPrefix) && !strings.HasPrefix(h.Key, retryPrefix) {
			out = append(out, h)
		}
	}
	return out
}

func with(headers []kgo.RecordHeader, k, v string) []kgo.RecordHeader {
	return append(headers, kgo.RecordHeader{Key: k, Value: []byte(v)})
}

func delayedRecord(cfg Config, r *kgo.Record, wait time.Duration, attempts int, since, now time.Time) *kgo.Record {
	h := ownHeaders(r.Headers)
	h = with(h, headerDue, strconv.FormatInt(now.Add(wait).UnixMilli(), 10))
	h = with(h, headerFirstFail, strconv.FormatInt(since.UnixMilli(), 10))
	h = with(h, headerTries, strconv.Itoa(attempts))
	return &kgo.Record{Topic: RetryTopic(cfg.Topic, cfg.Group, wait), Key: r.Key, Value: r.Value, Headers: h}
}

// deadRecord keeps key, value and the original headers (so a replay is faithful) and adds why and
// where it failed.
func deadRecord(cfg Config, r *kgo.Record, cause error, reason string, attempts int, at time.Time) *kgo.Record {
	msg := strings.Join(strings.Fields(cause.Error()), " ") // one line
	if len(msg) > maxErrorInHeader {
		msg = msg[:maxErrorInHeader]
	}
	h := ownHeaders(r.Headers)
	h = with(h, HeaderTopic, cfg.Topic)
	h = with(h, HeaderSource, r.Topic) // differs from the original when a replayed or delayed copy fails
	h = with(h, HeaderPartition, strconv.Itoa(int(r.Partition)))
	h = with(h, HeaderOffset, strconv.FormatInt(r.Offset, 10))
	h = with(h, HeaderGroup, cfg.Group)
	h = with(h, HeaderReason, reason)
	h = with(h, HeaderError, msg)
	h = with(h, HeaderAttempts, strconv.Itoa(attempts))
	h = with(h, HeaderFailedAt, at.UTC().Format(time.RFC3339))
	return &kgo.Record{Topic: DeadLetterTopic(cfg.Topic, cfg.Group), Key: r.Key, Value: r.Value, Headers: h}
}

type kafkaPublisher struct{ cl *kgo.Client }

func (k kafkaPublisher) publish(ctx context.Context, r *kgo.Record) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return k.cl.ProduceSync(ctx, r).FirstErr() // acks from all in-sync replicas (franz-go default)
}

// consumerClient builds a group consumer that commits only by hand.
func consumerClient(brokers, group string, extra []kgo.Opt, topics ...string) (*kgo.Client, error) {
	// A partition the group has never committed on starts at its OLDEST record. Starting at
	// the newest would silently skip every event that arrived while the service was down
	// (for any partition that had not yet received a message after the group was created).
	// Replaying old history is made harmless by the handler (dedupe + maximum event age).
	return newClient(brokers, append([]kgo.Opt{
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topics...),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(), // we commit by hand, after handling
		kgo.AllowAutoTopicCreation(),
	}, extra...)...)
}

// Run consumes the topic, this group's replay topic and its retry tiers until ctx is cancelled.
func Run(ctx context.Context, cfg Config, handle Handler) error {
	cfg = cfg.withDefaults()
	// BlockRebalanceOnPoll: no partition is taken away while we are mid-record.
	main, err := consumerClient(cfg.Brokers, cfg.Group, []kgo.Opt{kgo.BlockRebalanceOnPoll()}, cfg.Topic, ReplayTopic(cfg.Topic, cfg.Group))
	if err != nil {
		return fmt.Errorf("kafka client: %w", err)
	}
	defer main.Close()
	p := newProcessor(cfg, handle, kafkaPublisher{main})

	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wg.Add(1)
	go func() { defer wg.Done(); keepTopicsConfigured(ctx, cfg) }()
	for _, d := range cfg.RetryDelays {
		cl, err := consumerClient(cfg.Brokers, retryGroup(cfg.Group, d), nil, RetryTopic(cfg.Topic, cfg.Group, d))
		if err != nil {
			return fmt.Errorf("kafka retry client: %w", err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer cl.Close()
			consumeDelayed(ctx, cl, p)
		}()
	}

	slog.Info("consuming", "topic", cfg.Topic, "group", cfg.Group, "dead_letter_topic", DeadLetterTopic(cfg.Topic, cfg.Group), "retry_delays", cfg.RetryDelays)
	for ctx.Err() == nil {
		fetches := main.PollRecords(ctx, 50)
		if fetches.IsClientClosed() {
			return nil
		}
		logFetchErrors(fetches)
		// Records of one partition arrive in order and are handled in order.
		fetches.EachRecord(func(r *kgo.Record) {
			if ctx.Err() != nil || !p.process(ctx, r) {
				return // not finished: leave the offset where it was
			}
			commit(ctx, main, r)
		})
		main.AllowRebalance()
	}
	return nil
}

// consumeDelayed processes one retry tier. Every record in a tier waits the same time, so they fall
// due in the order they arrived; sleeping for the earliest one delays nothing else. It does not
// block rebalances while sleeping: if the partition moves meanwhile, the record is simply delivered
// again (handlers are idempotent).
func consumeDelayed(ctx context.Context, cl *kgo.Client, p *processor) {
	for ctx.Err() == nil {
		fetches := cl.PollRecords(ctx, 50)
		if fetches.IsClientClosed() {
			return
		}
		logFetchErrors(fetches)
		records := fetches.Records()
		slices.SortStableFunc(records, func(a, b *kgo.Record) int { return int(headerInt(a, headerDue) - headerInt(b, headerDue)) })
		for _, r := range records {
			p.sleep(ctx, time.UnixMilli(headerInt(r, headerDue)).Sub(p.now()))
			if ctx.Err() != nil || !p.process(ctx, r) {
				return
			}
			commit(ctx, cl, r)
		}
	}
}

func commit(ctx context.Context, cl *kgo.Client, r *kgo.Record) {
	if err := cl.CommitRecords(ctx, r); err != nil {
		slog.Error("commit failed (the record may be delivered again)", "error", err)
	}
}

func logFetchErrors(fetches kgo.Fetches) {
	fetches.EachError(func(t string, part int32, err error) {
		if !errors.Is(err, context.Canceled) {
			slog.Error("fetch error", "topic", t, "partition", part, "error", err)
		}
	})
}
