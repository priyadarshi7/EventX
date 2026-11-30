package kafkax

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/twmb/franz-go/pkg/kadm"
)

var (
	retries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_consumer_retries_total",
		Help: "Records that failed and were tried again in place.",
	}, []string{"group", "topic"})

	delayed = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_consumer_delayed_total",
		Help: "Records parked in a delayed-retry topic, by tier.",
	}, []string{"group", "topic", "tier"})

	deadLettered = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_consumer_dead_lettered_total",
		Help: "Records moved to a dead-letter topic, by reason.",
	}, []string{"group", "topic", "reason"})

	lagDesc = prometheus.NewDesc("eventx_consumer_group_lag",
		"Records the consumer group has not finished yet (end offset minus committed offset). For retry groups this is the number waiting for their retry.",
		[]string{"group", "topic"}, nil)

	pendingDesc = prometheus.NewDesc("eventx_dead_letter_pending",
		"Dead-lettered records nobody has replayed or discarded yet. Anything above 0 needs a human.",
		[]string{"group", "topic"}, nil)

	expiringDesc = prometheus.NewDesc("eventx_dead_letter_expiring",
		"Pending dead letters older than 75% of the retention: the broker will delete them unhandled.",
		[]string{"group", "topic"}, nil)
)

// RegisterMetrics exposes consumer lag and the dead-letter backlog, asked of the brokers at scrape
// time, so the numbers stay true even when the consumer itself is stuck or dead.
func RegisterMetrics(cfg Config) error {
	cl, err := newClient(cfg.Brokers)
	if err != nil {
		return err
	}
	prometheus.MustRegister(&collector{adm: kadm.NewClient(cl), cfg: cfg.withDefaults()})
	return nil
}

type collector struct {
	adm *kadm.Client
	cfg Config
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- lagDesc
	ch <- pendingDesc
	ch <- expiringDesc
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	groups := []string{c.cfg.Group}
	for _, d := range c.cfg.RetryDelays {
		groups = append(groups, retryGroup(c.cfg.Group, d))
	}
	if lags, err := c.adm.Lag(ctx, groups...); err == nil { // no sample rather than a wrong one
		for _, l := range lags {
			if l.Error() != nil {
				continue
			}
			for topic, total := range l.Lag.TotalByTopic() {
				ch <- prometheus.MustNewConstMetric(lagDesc, prometheus.GaugeValue, float64(total.Lag), l.Group, topic)
			}
		}
	}

	warnAfter := c.cfg.DeadLetterRetention * 3 / 4
	pending, expiring, err := backlog(ctx, c.adm, c.cfg.Topic, c.cfg.Group, time.Now().Add(-warnAfter))
	if err == nil {
		ch <- prometheus.MustNewConstMetric(pendingDesc, prometheus.GaugeValue, float64(pending), c.cfg.Group, c.cfg.Topic)
		ch <- prometheus.MustNewConstMetric(expiringDesc, prometheus.GaugeValue, float64(expiring), c.cfg.Group, c.cfg.Topic)
	}
}

// backlog counts pending dead letters, and how many of them were written before olderThan.
func backlog(ctx context.Context, adm *kadm.Client, topic, group string, olderThan time.Time) (pending, old int64, err error) {
	ranges, err := pendingRanges(ctx, adm, topic, group)
	if err != nil || len(ranges) == 0 {
		return 0, 0, err
	}
	dlq := DeadLetterTopic(topic, group)
	// For each partition: the first offset written at or after the cutoff (the end offset if none).
	after, err := adm.ListOffsetsAfterMilli(ctx, olderThan.UnixMilli(), dlq)
	if err != nil {
		return 0, 0, err
	}
	for p, r := range ranges {
		pending += r.end - r.from
		if o, ok := after.Lookup(dlq, p); ok && o.Err == nil && o.Offset > r.from {
			old += min(o.Offset, r.end) - r.from
		}
	}
	return pending, old, nil
}
