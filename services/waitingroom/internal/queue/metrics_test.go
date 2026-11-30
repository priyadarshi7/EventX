package queue_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/waitingroom/internal/queue"
)

// metric reads one series for an event from a registry; ok is false if there is none.
func metric(t *testing.T, g prometheus.Gatherer, name, event string) (float64, bool) {
	t.Helper()
	families, err := g.Gather()
	require.NoError(t, err)
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			match := event == ""
			for _, l := range m.GetLabel() {
				match = match || l.GetName() == "event" && l.GetValue() == event
			}
			if match {
				return m.GetGauge().GetValue() + m.GetCounter().GetValue(), true
			}
		}
	}
	return 0, false
}

func TestMetricsDescribeTheQueueAndCountWhatHappened(t *testing.T) {
	f := setup(t, 60)
	ctx := context.Background()
	reg := prometheus.NewRegistry()
	reg.MustRegister(queue.Collector(f.q))
	event := f.event.String()
	read := func(name string) float64 {
		v, ok := metric(t, reg, name, event)
		require.True(t, ok, name)
		return v
	}

	gone, here := uuid.New(), uuid.New()
	for _, u := range []uuid.UUID{gone, here} {
		_, err := f.q.Join(ctx, f.event, u)
		require.NoError(t, err)
	}
	require.EqualValues(t, 2, read("eventx_waitingroom_waiting"))
	require.EqualValues(t, 0, read("eventx_waitingroom_selling"))
	require.EqualValues(t, 60, read("eventx_waitingroom_admit_per_minute"))

	// Half an hour passes; only one of the two is still asking when the sale starts.
	f.clock.to(f.sale.Add(3 * time.Second))
	_, err := f.q.Status(ctx, f.event, here)
	require.NoError(t, err)
	for range 3 {
		_, err = f.q.Admit(ctx, f.event)
		require.NoError(t, err)
		f.clock.pass(time.Second)
	}
	require.EqualValues(t, 1, read("eventx_waitingroom_selling"))
	require.EqualValues(t, 0, read("eventx_waitingroom_waiting"))
	require.EqualValues(t, 1, read("eventx_waitingroom_admitted"))
	for name, want := range map[string]float64{"eventx_waitingroom_admissions_total": 1, "eventx_waitingroom_skipped_total": 1} {
		got, ok := metric(t, prometheus.DefaultGatherer, name, event)
		require.True(t, ok, name)
		require.Equal(t, want, got, name)
	}

	stray := uuid.New()
	_, err = f.q.Admit(ctx, stray)
	require.NoError(t, err)
	_, ok := metric(t, prometheus.DefaultGatherer, "eventx_waitingroom_admissions_total", stray.String())
	require.False(t, ok, "an id with no queue must not create a series")
}

func TestMetricsSayWhenRedisIsGone(t *testing.T) {
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 200 * time.Millisecond})
	defer dead.Close()
	require.NoError(t, testutil.CollectAndCompare(queue.Collector(queue.New(dead)), strings.NewReader(`
# HELP eventx_waitingroom_redis_up 1 if the queues could be read.
# TYPE eventx_waitingroom_redis_up gauge
eventx_waitingroom_redis_up 0
`)))
}

func TestListIsSortedAndForgetsWhatIsGone(t *testing.T) {
	f := setup(t, 60)
	ctx := context.Background()
	sooner := uuid.New()
	require.NoError(t, f.q.Configure(ctx, sooner, queue.Config{SaleStartsAt: f.sale.Add(-time.Minute), AdmitPerMinute: 5, Window: time.Minute, MaxTickets: 2}))
	_, err := f.q.Join(ctx, f.event, uuid.New())
	require.NoError(t, err)

	mine := func() []queue.Summary {
		all, err := f.q.List(ctx)
		require.NoError(t, err)
		var out []queue.Summary
		for _, q := range all { // other tests share this Redis
			if q.Event == f.event || q.Event == sooner {
				out = append(out, q)
			}
		}
		return out
	}
	got := mine()
	require.Len(t, got, 2)
	require.Equal(t, sooner, got[0].Event, "soonest sale first")
	require.EqualValues(t, 1, got[1].Waiting)
	require.Equal(t, 2, got[0].Config.MaxTickets)

	require.NoError(t, f.q.Remove(ctx, sooner))
	require.Len(t, mine(), 1)
}
