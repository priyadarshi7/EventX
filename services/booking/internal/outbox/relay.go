// Package outbox is about getting the events booking wrote in its own transactions to Kafka.
//
// There are two publishers. In "cdc" mode (the default) Debezium reads the new rows from the
// write-ahead log; this package then only watches the replication slot and deletes old rows. In
// "poll" mode the Relay below does the copying; it remains as the way back.
//
// Delivery is AT LEAST ONCE either way: a publisher that dies between sending and recording that it
// sent will send again. Consumers must therefore be idempotent; every message carries a stable
// event_id (also a header) to de-duplicate on.
package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

// Message is one event ready to be put on the bus.
type Message struct {
	Topic string
	Key   string // partition key: events with the same key keep their order
	Value []byte // the JSON envelope
	ID    uuid.UUID
	Type  string
	// RequestID is the HTTP request that caused the event ("" for background work).
	RequestID string
}

// Publisher puts a batch on the bus and returns only when ALL of it is durably accepted.
type Publisher interface {
	Publish(ctx context.Context, msgs []Message) error
}

// Envelope is what consumers receive. The database builds it (a trigger on outbox_events), so this
// type only describes it. The payload is decoded by whoever knows the type.
type Envelope struct {
	EventID    uuid.UUID       `json:"event_id"`
	Type       string          `json:"type"`
	RequestID  string          `json:"request_id,omitempty"`
	OccurredAt time.Time       `json:"occurred_at"`
	Data       json.RawMessage `json:"data"`
}

type Relay struct {
	pool  *pgxpool.Pool
	pub   Publisher
	batch int32
}

func New(pool *pgxpool.Pool, pub Publisher, batch int) *Relay {
	return &Relay{pool: pool, pub: pub, batch: int32(batch)}
}

// RunOnce publishes up to one batch and reports how many events went out.
//
// The whole thing runs in ONE transaction that first takes an advisory lock, so only one
// relay in the whole fleet publishes at a time. That is what keeps events in id order
// (SKIP LOCKED workers would let a later event of an order overtake an earlier one).
// Publishing happens while the transaction is open: simple and correct, and the batch and
// the publisher's own timeout bound how long it is held.
func (r *Relay) RunOnce(ctx context.Context) (int, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)

	got, err := q.TryLockRelay(ctx)
	if err != nil {
		return 0, err
	}
	if !got {
		return 0, nil // another replica is relaying
	}
	rows, err := q.PickUnpublished(ctx, r.batch)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}

	msgs := make([]Message, len(rows))
	ids := make([]int64, len(rows))
	for i, row := range rows {
		msgs[i] = Message{Topic: row.Topic, Key: row.Key, Value: row.Envelope, ID: row.EventID, Type: row.Type, RequestID: row.RequestID}
		ids[i] = row.ID
	}
	if err := r.pub.Publish(ctx, msgs); err != nil {
		publishFailures.Inc()
		return 0, fmt.Errorf("publish: %w", err) // nothing marked: the same rows are retried next round
	}
	if err := q.MarkPublished(ctx, ids); err != nil {
		return 0, err // sent but not marked: they will be re-sent (at-least-once)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	for _, m := range msgs {
		published.WithLabelValues(m.Type).Inc()
	}
	return len(rows), nil
}

// Run relays until ctx is cancelled: back to back while there is a backlog, otherwise
// polling gently. Failures back off so a Kafka outage does not become a hot loop.
func (r *Relay) Run(ctx context.Context, idle time.Duration) {
	failures := 0
	for ctx.Err() == nil {
		n, err := r.RunOnce(ctx)
		wait := idle
		switch {
		case err != nil && !errors.Is(err, context.Canceled):
			failures++
			wait = min(time.Duration(failures)*time.Second, 30*time.Second)
			slog.Error("outbox relay failed", "error", err, "consecutive", failures, "retry_in", wait)
		case err == nil:
			failures = 0
			if n > 0 {
				wait = 0 // more may be waiting
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
