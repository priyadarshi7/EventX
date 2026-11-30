package outbox

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

// DefaultRetention is how long a row stays after it was written. It is also the longest the
// pipeline can be broken beyond repair and still be rebuilt from the table, so keep it far longer
// than any outage you would tolerate.
const DefaultRetention = 7 * 24 * time.Hour

// Cleaner deletes old outbox rows. The rule is "never delete what may not have been sent":
// in poll mode only rows marked published go; in cdc mode rows are not marked, so nothing at all
// is deleted unless Debezium is connected and its slot is intact.
type Cleaner struct {
	pool      *pgxpool.Pool
	mode      Mode
	retention time.Duration
	read      func(context.Context) (Slot, error) // how the slot is inspected; tests replace it
}

func NewCleaner(pool *pgxpool.Pool, mode Mode, slot string, retention time.Duration) *Cleaner {
	c := &Cleaner{pool: pool, mode: mode, retention: retention}
	c.read = func(ctx context.Context) (Slot, error) { return ReadSlot(ctx, pool, slot) }
	return c
}

// RunOnce deletes up to batch old rows and reports how many went.
func (c *Cleaner) RunOnce(ctx context.Context, batch int) (int, error) {
	if c.mode == ModeCDC {
		s, err := c.read(ctx)
		if err != nil {
			return 0, err
		}
		if !s.Healthy() {
			return 0, nil // keep everything: these rows may be needed to rebuild the pipeline
		}
	}
	n, err := db.New(c.pool).DeleteOldEvents(ctx, db.DeleteOldEventsParams{
		AgeSecs: c.retention.Seconds(), PublishedOnly: c.mode == ModePoll, Batch: int32(batch),
	})
	return int(n), err
}

// Run cleans every interval until ctx is cancelled.
func (c *Cleaner) Run(ctx context.Context, every time.Duration, batch int) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		total := 0
		for ctx.Err() == nil {
			n, err := c.RunOnce(ctx, batch)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("outbox cleanup failed", "error", err)
				}
				break
			}
			total += n
			if n < batch {
				break
			}
		}
		if total > 0 {
			slog.Info("outbox cleanup", "deleted", total)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
