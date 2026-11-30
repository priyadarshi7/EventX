package reservation

import (
	"context"
	"log/slog"
	"time"
)

// RunSweeper expires lapsed holds every interval until ctx is cancelled.
// It is housekeeping only (lazy expiry already decides who may book), so a
// failed tick is logged and retried on the next one.
func RunSweeper(ctx context.Context, s *Store, interval time.Duration, batch int) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			// Drain: keep going while batches come back full.
			for {
				n, err := s.ExpireStale(ctx, batch)
				if err != nil {
					slog.Error("sweeper failed", "error", err)
					break
				}
				if n > 0 {
					slog.Info("expired stale orders", "count", n)
				}
				if n < batch {
					break
				}
			}
		}
	}
}
