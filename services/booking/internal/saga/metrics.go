package saga

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

var (
	sagasDesc   = prometheus.NewDesc("eventx_sagas", "Booking sagas by state.", []string{"state"}, nil)
	pendingDesc = prometheus.NewDesc("eventx_saga_refunds_pending", "Refunds ordered but not yet settled.", nil, nil)
	oldestDesc  = prometheus.NewDesc("eventx_saga_oldest_refund_seconds", "Age of the oldest unsettled refund: how long a customer has been waiting.", nil, nil)
	stuckDesc   = prometheus.NewDesc("eventx_saga_refunds_stuck", "Refunds that failed so often that a person must look.", nil, nil)
)

// RegisterMetrics reads the saga tables at scrape time, so the numbers stay true even when the
// worker is the thing that is broken.
func RegisterMetrics(pool *pgxpool.Pool) { prometheus.MustRegister(collector{pool}) }

type collector struct{ pool *pgxpool.Pool }

func (c collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- sagasDesc
	ch <- pendingDesc
	ch <- oldestDesc
	ch <- stuckDesc
}

func (c collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	q := db.New(c.pool)
	if rows, err := q.SagaCounts(ctx); err == nil { // no sample rather than a wrong one
		for _, r := range rows {
			ch <- prometheus.MustNewConstMetric(sagasDesc, prometheus.GaugeValue, float64(r.Total), r.State)
		}
	}
	if b, err := q.RefundBacklog(ctx, StuckAfter); err == nil {
		ch <- prometheus.MustNewConstMetric(pendingDesc, prometheus.GaugeValue, float64(b.Pending))
		ch <- prometheus.MustNewConstMetric(oldestDesc, prometheus.GaugeValue, b.OldestSeconds)
		ch <- prometheus.MustNewConstMetric(stuckDesc, prometheus.GaugeValue, float64(b.Stuck))
	}
}
