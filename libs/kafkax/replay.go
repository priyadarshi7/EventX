package kafkax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

// The operator's side of a dead-letter topic: look, replay, or discard. Progress is stored as the
// committed offset of a bookkeeping group ("<group>-dlq-replay"), so "pending" means "not yet
// replayed or discarded", and nothing is ever deleted from the topic itself.

func replayGroup(group string) string { return group + "-dlq-replay" }

// DeadLetter is one pending record.
type DeadLetter struct {
	Partition int32
	Offset    int64
	Key       []byte
	Value     []byte
	Headers   map[string]string
}

type span struct{ from, end int64 }

// pendingRanges returns, per dead-letter partition, the offsets not yet dealt with.
func pendingRanges(ctx context.Context, adm *kadm.Client, topic, group string) (map[int32]span, error) {
	dlq := DeadLetterTopic(topic, group)
	ends, err := adm.ListEndOffsets(ctx, dlq)
	if err != nil {
		return nil, err
	}
	starts, err := adm.ListStartOffsets(ctx, dlq)
	if err != nil {
		return nil, err
	}
	committed, err := adm.FetchOffsets(ctx, replayGroup(group))
	if err != nil && !errors.Is(err, kerr.GroupIDNotFound) {
		return nil, err
	}
	out := map[int32]span{}
	for _, e := range ends[dlq] {
		if e.Err != nil {
			if errors.Is(e.Err, kerr.UnknownTopicOrPartition) {
				return out, nil // nothing was ever dead-lettered
			}
			return nil, e.Err
		}
		from := int64(0)
		if s, ok := starts.Lookup(dlq, e.Partition); ok {
			from = s.Offset
		}
		if c, ok := committed.Lookup(dlq, e.Partition); ok && c.At > from {
			from = c.At
		}
		if e.Offset > from {
			out[e.Partition] = span{from, e.Offset}
		}
	}
	return out, nil
}

func admin(brokers string) (*kgo.Client, *kadm.Client, error) {
	cl, err := newClient(brokers, kgo.AllowAutoTopicCreation())
	if err != nil {
		return nil, nil, err
	}
	return cl, kadm.NewClient(cl), nil
}

// fetchPending reads up to limit pending records, each partition's oldest first.
func fetchPending(ctx context.Context, brokers, topic, group string, limit int) ([]*kgo.Record, error) {
	cl, adm, err := admin(brokers)
	if err != nil {
		return nil, err
	}
	defer cl.Close()
	ranges, err := pendingRanges(ctx, adm, topic, group)
	if err != nil || len(ranges) == 0 || limit <= 0 {
		return nil, err
	}
	dlq := DeadLetterTopic(topic, group)
	partitions := map[int32]kgo.Offset{}
	want := 0
	for p, s := range ranges {
		partitions[p] = kgo.NewOffset().At(s.from)
		want += int(s.end - s.from)
	}
	want = min(want, limit)

	reader, err := newClient(brokers, kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{dlq: partitions}))
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out []*kgo.Record
	for len(out) < want {
		fetches := reader.PollRecords(ctx, want-len(out))
		if err := fetches.Err(); err != nil {
			return nil, fmt.Errorf("read dead letters: %w", err)
		}
		out = append(out, fetches.Records()...)
	}
	return out, nil
}

// List shows pending dead letters without changing anything.
func List(ctx context.Context, brokers, topic, group string, limit int) ([]DeadLetter, error) {
	records, err := fetchPending(ctx, brokers, topic, group, limit)
	if err != nil {
		return nil, err
	}
	out := make([]DeadLetter, len(records))
	for i, r := range records {
		headers := map[string]string{}
		for _, h := range r.Headers {
			headers[h.Key] = string(h.Value)
		}
		out[i] = DeadLetter{Partition: r.Partition, Offset: r.Offset, Key: r.Key, Value: r.Value, Headers: headers}
	}
	return out, nil
}

// AuditTopic records every replay and discard: who, what, when.
const AuditTopic = "eventx.dlq.audit"

// Action describes an operator acting on dead letters. Replay and Discard refuse to run without an
// operator identity.
type Action struct {
	Brokers, Topic, Group string
	Operator              string // a person or an authenticated principal, never empty
	Limit                 int
}

type auditEntry struct {
	Operator string    `json:"operator"`
	Action   string    `json:"action"`
	Topic    string    `json:"topic"`
	Group    string    `json:"group"`
	Records  []string  `json:"records"` // "partition@offset" in the dead-letter topic
	At       time.Time `json:"at"`
}

// Replay sends up to limit pending records to the group's replay topic, where the service consumes
// them like any other record. Do it AFTER fixing the cause. A record is marked done only once its
// copy is safely written, so a crash can repeat a replay (handlers are idempotent) but not lose it.
func Replay(ctx context.Context, a Action) (int, error) {
	return settle(ctx, a, "replay", func(ctx context.Context, cl *kgo.Client, r *kgo.Record) error {
		return cl.ProduceSync(ctx, replayRecord(a.Topic, a.Group, r)).FirstErr()
	})
}

// Discard marks up to limit pending records as dealt with WITHOUT processing them. The records stay
// in the topic until its retention removes them, but they are no longer pending.
func Discard(ctx context.Context, a Action) (int, error) {
	return settle(ctx, a, "discard", func(context.Context, *kgo.Client, *kgo.Record) error { return nil })
}

func replayRecord(topic, group string, r *kgo.Record) *kgo.Record {
	count := 0
	var headers []kgo.RecordHeader
	for _, h := range ownHeaders(r.Headers) {
		if h.Key == HeaderReplays {
			count, _ = strconv.Atoi(string(h.Value))
			continue
		}
		headers = append(headers, h)
	}
	headers = append(headers, kgo.RecordHeader{Key: HeaderReplays, Value: []byte(strconv.Itoa(count + 1))})
	return &kgo.Record{Topic: ReplayTopic(topic, group), Key: r.Key, Value: r.Value, Headers: headers}
}

func settle(ctx context.Context, a Action, name string, act func(context.Context, *kgo.Client, *kgo.Record) error) (int, error) {
	if strings.TrimSpace(a.Operator) == "" {
		return 0, errors.New("an operator identity is required to replay or discard")
	}
	records, err := fetchPending(ctx, a.Brokers, a.Topic, a.Group, a.Limit)
	if err != nil || len(records) == 0 {
		return 0, err
	}
	cl, adm, err := admin(a.Brokers)
	if err != nil {
		return 0, err
	}
	defer cl.Close()

	ensureAuditTopic(ctx, adm)
	// The audit entry is written BEFORE acting: if it cannot be recorded, nothing happens.
	if err := audit(ctx, cl, a, name, records); err != nil {
		return 0, fmt.Errorf("could not write the audit entry, nothing was changed: %w", err)
	}

	done := kadm.Offsets{}
	n := 0
	var failed error
	for _, r := range records {
		if failed = act(ctx, cl, r); failed != nil {
			break // keep per-partition order: stop at the first failure
		}
		done.Add(kadm.Offset{Topic: r.Topic, Partition: r.Partition, At: r.Offset + 1, LeaderEpoch: -1})
		n++
	}
	if n > 0 {
		resp, err := adm.CommitOffsets(ctx, replayGroup(a.Group), done)
		if err == nil {
			err = resp.Error()
		}
		if err != nil {
			return 0, fmt.Errorf("record progress (these may be processed again): %w", err)
		}
	}
	return n, failed
}

func audit(ctx context.Context, cl *kgo.Client, a Action, name string, records []*kgo.Record) error {
	e := auditEntry{Operator: a.Operator, Action: name, Topic: a.Topic, Group: a.Group, At: time.Now().UTC()}
	for _, r := range records {
		e.Records = append(e.Records, fmt.Sprintf("%d@%d", r.Partition, r.Offset))
	}
	value, err := json.Marshal(e)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return cl.ProduceSync(ctx, &kgo.Record{Topic: AuditTopic, Key: []byte(a.Group), Value: value}).FirstErr()
}
