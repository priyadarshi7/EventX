package outbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

// Mode says who copies the outbox to Kafka.
type Mode string

const (
	ModeCDC  Mode = "cdc"  // Debezium reads the write-ahead log
	ModePoll Mode = "poll" // the Relay in this package reads the table
)

// DefaultSlot is the replication slot named in deploy/debezium/booking-outbox.json.
const DefaultSlot = "eventx_booking_outbox"

// ParseMode reads OUTBOX_PUBLISHER; empty means cdc. A typo is an error rather than a guess,
// because guessing wrong means either nobody publishes or everybody does.
func ParseMode(v string) (Mode, error) {
	switch Mode(v) {
	case "", ModeCDC:
		return ModeCDC, nil
	case ModePoll:
		return ModePoll, nil
	}
	return "", fmt.Errorf("OUTBOX_PUBLISHER must be %q or %q, not %q", ModeCDC, ModePoll, v)
}

// Slot is what Postgres knows about Debezium's reading position.
type Slot struct {
	Present bool
	Active  bool // a reader is connected right now
	// WALStatus "lost" means Postgres discarded log the reader had not read: the slot is useless.
	WALStatus string
	// LagBytes: log written since the position the reader last confirmed.
	LagBytes float64
	// RetainedBytes: log Postgres is keeping on disk for this slot.
	RetainedBytes float64
	Confirmed     string // the confirmed position (an LSN), to detect progress
}

// Healthy means events are being read.
func (s Slot) Healthy() bool { return s.Present && s.Active && s.WALStatus != "lost" }

// ReadSlot asks Postgres about a logical replication slot. A missing slot is not an error.
func ReadSlot(ctx context.Context, q db.DBTX, name string) (Slot, error) {
	s := Slot{Present: true}
	err := q.QueryRow(ctx, `
		SELECT active,
		       coalesce(wal_status, ''),
		       coalesce(pg_wal_lsn_diff(pg_current_wal_lsn(), confirmed_flush_lsn), 0)::float8,
		       coalesce(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn), 0)::float8,
		       coalesce(confirmed_flush_lsn::text, '')
		FROM pg_replication_slots
		WHERE slot_name = $1 AND database = current_database()`, name).
		Scan(&s.Active, &s.WALStatus, &s.LagBytes, &s.RetainedBytes, &s.Confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return Slot{}, nil
	}
	if err != nil {
		return Slot{}, fmt.Errorf("read replication slot %s: %w", name, err)
	}
	return s, nil
}

// CheckSlot logs, at startup, whether anyone is going to publish the events.
func CheckSlot(ctx context.Context, q db.DBTX, name string) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	s, err := ReadSlot(ctx, q, name)
	switch {
	case err != nil:
		slog.Warn("could not check the Debezium replication slot", "error", err)
	case !s.Present:
		slog.Warn("OUTBOX_PUBLISHER=cdc but the replication slot does not exist: order events are NOT reaching Kafka. Run: python scripts/cdc.py setup", "slot", name)
	case !s.Healthy():
		slog.Warn("Debezium is not reading: order events wait until it does. Check: python scripts/cdc.py status", "slot", name, "active", s.Active, "wal_status", s.WALStatus)
	default:
		slog.Info("order events are published by Debezium", "slot", name)
	}
}
