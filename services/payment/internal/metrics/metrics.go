// Package metrics exposes what only the database knows about payments.
package metrics

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	stuckDesc = prometheus.NewDesc("eventx_payments_unsettled",
		"Payments where money has arrived (or must be returned) but the booking is not settled, and that have waited over 5 minutes. Should be 0.",
		[]string{"status"}, nil)
	ageDesc = prometheus.NewDesc("eventx_payments_oldest_unsettled_seconds",
		"How long the oldest paid / refund_pending payment has been waiting to settle (0 when none).", nil, nil)
)

// Register adds a scrape-time collector. These are the states where a customer has paid and
// is waiting: the reconciler retries them with backoff, and this is how a human learns it is
// not working. Computed at scrape time, so it is right even when the reconciler is the thing
// that has died.
func Register(pool *pgxpool.Pool) { prometheus.MustRegister(&collector{pool: pool}) }

type collector struct {
	pool *pgxpool.Pool

	mu    sync.Mutex
	at    time.Time
	stuck map[string]float64
	age   float64
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) { ch <- stuckDesc; ch <- ageDesc }

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) > 2*time.Second {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		rows, err := c.pool.Query(ctx, `
			SELECT status, count(*) FILTER (WHERE updated_at < now() - interval '5 minutes'),
			       coalesce(max(extract(epoch FROM now() - updated_at)), 0)::float8
			FROM payments WHERE status IN ('paid', 'refund_pending') GROUP BY status`)
		if err != nil {
			return
		}
		stuck, age := map[string]float64{"paid": 0, "refund_pending": 0}, 0.0
		for rows.Next() {
			var st string
			var n int64
			var a float64
			if rows.Scan(&st, &n, &a) != nil {
				rows.Close()
				return
			}
			stuck[st] = float64(n)
			age = max(age, a)
		}
		rows.Close()
		if rows.Err() != nil {
			return
		}
		c.stuck, c.age, c.at = stuck, age, time.Now()
	}
	for st, n := range c.stuck {
		ch <- prometheus.MustNewConstMetric(stuckDesc, prometheus.GaugeValue, n, st)
	}
	ch <- prometheus.MustNewConstMetric(ageDesc, prometheus.GaugeValue, c.age)
}
