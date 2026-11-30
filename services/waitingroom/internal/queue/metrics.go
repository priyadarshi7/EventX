package queue

// What to watch during a sale. Two kinds of number, aggregated differently:
//
//   - counters of things THIS copy did (admitted, skipped): add them across copies with sum();
//   - gauges describing the shared queue in Redis (waiting, choosing): every copy reports the
//     same value, so take max(), never sum().
//
// The event label is safe only because queues are few and admin-made. A label per buyer would
// create a time series per buyer.

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	admissions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_waitingroom_admissions_total",
		Help: "Buyers let in by this copy.",
	}, []string{"event"})
	skippedAbsent = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_waitingroom_skipped_total",
		Help: "Places dropped because the buyer was gone when their turn came.",
	}, []string{"event"})
	failedRounds = promauto.NewCounter(prometheus.CounterOpts{
		Name: "eventx_waitingroom_admission_failures_total",
		Help: "Admission rounds that failed (usually Redis).",
	})

	waitingDesc = prometheus.NewDesc("eventx_waitingroom_waiting", "Buyers holding a place.", []string{"event"}, nil)
	insideDesc  = prometheus.NewDesc("eventx_waitingroom_admitted", "Buyers whose turn is running now.", []string{"event"}, nil)
	sellingDesc = prometheus.NewDesc("eventx_waitingroom_selling", "1 once the sale has started.", []string{"event"}, nil)
	rateDesc    = prometheus.NewDesc("eventx_waitingroom_admit_per_minute", "The rate the admin chose.", []string{"event"}, nil)
	redisDesc   = prometheus.NewDesc("eventx_waitingroom_redis_up", "1 if the queues could be read.", nil, nil)
)

const scrapeTimeout = 3 * time.Second

// collector reads the queues when Prometheus asks, so the numbers are never stale and nothing
// has to remember to update them.
type collector struct{ s *Store }

func (c collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{waitingDesc, insideDesc, sellingDesc, rateDesc, redisDesc} {
		ch <- d
	}
}

func (c collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), scrapeTimeout)
	defer cancel()
	gauge := func(d *prometheus.Desc, v float64, labels ...string) {
		ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	queues, err := c.s.List(ctx)
	if err != nil {
		gauge(redisDesc, 0) // say so, rather than letting the other series silently vanish
		return
	}
	gauge(redisDesc, 1)
	for _, q := range queues {
		event := q.Event.String()
		selling := 0.0
		if !c.s.time().Before(q.Config.SaleStartsAt) {
			selling = 1
		}
		gauge(waitingDesc, float64(q.Waiting), event)
		gauge(insideDesc, float64(q.Admitted), event)
		gauge(sellingDesc, selling, event)
		gauge(rateDesc, float64(q.Config.AdmitPerMinute), event)
	}
}

// Collector exposes a store's queues; RegisterMetrics adds it to the default registry.
func Collector(s *Store) prometheus.Collector { return collector{s} }

func RegisterMetrics(s *Store) { prometheus.MustRegister(Collector(s)) }
