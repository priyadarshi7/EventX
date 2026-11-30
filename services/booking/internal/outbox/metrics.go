package outbox

import (
	"context"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

var (
	published = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_outbox_events_published_total",
		Help: "Events the polling relay delivered to Kafka, by type (poll mode only).",
	}, []string{"type"})

	publishFailures = promauto.NewCounter(prometheus.CounterOpts{
		Name: "eventx_outbox_publish_failures_total",
		Help: "Relay rounds that failed to publish (Kafka down or slow). Events stay queued; nothing is lost.",
	})
)

// RegisterMetrics exposes the state of publishing. Everything is read from the database when
// Prometheus scrapes, so it stays true even when the publisher itself is what died.
//
// Both modes: how many events were written lately. Poll mode: the backlog and the age of the
// oldest event (the number to alert on). CDC mode: the replication slot, and how long since
// Debezium last confirmed progress.
func RegisterMetrics(q db.DBTX, mode Mode, slot string) {
	prometheus.MustRegister(NewCollector(q, mode, slot))
}

var (
	recentDesc  = prometheus.NewDesc("eventx_outbox_events_recent", "Order events written in the last 5 minutes, by type: the order funnel.", []string{"type"}, nil)
	pendingDesc = prometheus.NewDesc("eventx_outbox_pending_events", "Outbox events not yet published to Kafka (poll mode).", nil, nil)
	oldestDesc  = prometheus.NewDesc("eventx_outbox_oldest_pending_seconds", "Age of the oldest unpublished outbox event, 0 when none (poll mode).", nil, nil)

	presentDesc  = prometheus.NewDesc("eventx_cdc_slot_present", "1 if Debezium's replication slot exists.", nil, nil)
	activeDesc   = prometheus.NewDesc("eventx_cdc_slot_active", "1 if a reader is connected to the slot.", nil, nil)
	lostDesc     = prometheus.NewDesc("eventx_cdc_slot_lost", "1 if Postgres discarded log the slot still needed: the pipeline must be rebuilt.", nil, nil)
	lagDesc      = prometheus.NewDesc("eventx_cdc_slot_lag_bytes", "Write-ahead log produced since the position Debezium last confirmed.", nil, nil)
	retainedDesc = prometheus.NewDesc("eventx_cdc_slot_retained_bytes", "Write-ahead log Postgres keeps on disk for the slot.", nil, nil)
	progressDesc = prometheus.NewDesc("eventx_cdc_seconds_since_progress", "Seconds since Debezium's confirmed position last moved. A heartbeat moves it even when no orders happen.", nil, nil)
)

// Collector is exported so tests can scrape it without the global registry.
type Collector struct {
	q    db.DBTX
	mode Mode
	slot string
	now  func() time.Time

	mu     sync.Mutex
	at     time.Time
	cached []prometheus.Metric
	// progress tracking (cdc): the last confirmed position seen, and when it last changed.
	confirmed string
	movedAt   time.Time
}

func NewCollector(q db.DBTX, mode Mode, slot string) *Collector {
	return &Collector{q: q, mode: mode, slot: slot, now: time.Now}
}

func (c *Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- recentDesc
	if c.mode == ModePoll {
		ch <- pendingDesc
		ch <- oldestDesc
		return
	}
	for _, d := range []*prometheus.Desc{presentDesc, activeDesc, lostDesc, lagDesc, retainedDesc, progressDesc} {
		ch <- d
	}
}

func (c *Collector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cached == nil || c.now().Sub(c.at) > 2*time.Second { // several scrapers must not multiply the queries
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		m, err := c.read(ctx)
		if err != nil {
			return // no sample is more honest than a stale one: absent data trips "up"/staleness alerts
		}
		c.cached, c.at = m, c.now()
	}
	for _, m := range c.cached {
		ch <- m
	}
}

func (c *Collector) read(ctx context.Context) ([]prometheus.Metric, error) {
	gauge := func(d *prometheus.Desc, v float64, labels ...string) prometheus.Metric {
		return prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
	}
	flag := func(d *prometheus.Desc, b bool) prometheus.Metric {
		if b {
			return gauge(d, 1)
		}
		return gauge(d, 0)
	}

	q := db.New(c.q)
	recent, err := q.RecentEventCounts(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{"order.created": 0, "order.confirmed": 0, "order.cancelled": 0, "order.expired": 0}
	for _, r := range recent {
		counts[r.Type] = r.N
	}
	var out []prometheus.Metric
	for typ, n := range counts {
		out = append(out, gauge(recentDesc, float64(n), typ))
	}

	if c.mode == ModePoll {
		s, err := q.OutboxStats(ctx)
		if err != nil {
			return nil, err
		}
		return append(out, gauge(pendingDesc, float64(s.Pending)), gauge(oldestDesc, s.OldestSeconds)), nil
	}

	s, err := ReadSlot(ctx, c.q, c.slot)
	if err != nil {
		return nil, err
	}
	out = append(out, flag(presentDesc, s.Present), flag(activeDesc, s.Active), flag(lostDesc, s.WALStatus == "lost"))
	if !s.Present {
		c.confirmed, c.movedAt = "", time.Time{}
		return out, nil
	}
	if s.Confirmed != c.confirmed || c.movedAt.IsZero() {
		c.confirmed, c.movedAt = s.Confirmed, c.now()
	}
	return append(out,
		gauge(lagDesc, s.LagBytes),
		gauge(retainedDesc, s.RetainedBytes),
		gauge(progressDesc, c.now().Sub(c.movedAt).Seconds()),
	), nil
}
