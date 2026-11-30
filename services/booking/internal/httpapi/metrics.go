package httpapi

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Why the waiting room's gate turned someone away. A fixed, short list: it is a metric label.
const (
	refusedSignedOut     = "signed_out"
	refusedNoPass        = "no_pass"       // everyone's first look at a queued show
	refusedExpired       = "expired"       // everyday: a turn ran out
	refusedInvalid       = "invalid"       // forged, damaged, or booking holds the wrong public key
	refusedWrongAccount  = "wrong_account" // a borrowed pass
	refusedWrongEvent    = "wrong_event"
	refusedNotConfigured = "not_configured" // booking has no pass key at all
)

var (
	passesAccepted = promauto.NewCounter(prometheus.CounterOpts{
		Name: "eventx_booking_passes_accepted_total",
		Help: "Requests to a queued show that carried a good admission pass.",
	})
	gateRefusals = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "eventx_booking_gate_refusals_total",
		Help: "Requests to a queued show that were refused, by reason.",
	}, []string{"reason"})
	gateLookupFailures = promauto.NewCounter(prometheus.CounterOpts{
		Name: "eventx_booking_gate_lookup_failures_total",
		Help: "Times booking could not tell whether a show is queued, and so refused (503).",
	})
	ticketLimitHits = promauto.NewCounter(prometheus.CounterOpts{
		Name: "eventx_booking_ticket_limit_total",
		Help: "Orders refused because the account reached the sale's ticket cap.",
	})
)

func init() {
	// Every series exists from the start, at zero: a rate over a series that is not there yet
	// returns nothing, and an alert comparing nothing never fires.
	for _, reason := range []string{refusedSignedOut, refusedNoPass, refusedExpired, refusedInvalid, refusedWrongAccount, refusedWrongEvent, refusedNotConfigured} {
		gateRefusals.WithLabelValues(reason)
	}
}
