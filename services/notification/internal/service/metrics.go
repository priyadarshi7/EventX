package service

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	handled = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_notification_events_total",
		Help: "Order events handled, by outcome: sent, skipped, failed, duplicate, ignored, unreadable, retry (a temporary failure that will be tried again).",
	}, []string{"outcome"})

	delay = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "eventx_ticket_delay_seconds",
		Help:    "Seconds from the booking being confirmed to the ticket email being accepted by the mail provider.",
		Buckets: []float64{.5, 1, 2, 5, 10, 30, 60, 300, 900, 3600},
	})
)
