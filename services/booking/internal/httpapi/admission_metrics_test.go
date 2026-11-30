package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// counters reads the gate's metrics; refusals are keyed by reason.
func counters(t *testing.T) map[string]float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			switch f.GetName() {
			case "eventx_booking_gate_refusals_total":
				out[m.GetLabel()[0].GetValue()] = m.GetCounter().GetValue()
			case "eventx_booking_passes_accepted_total":
				out["accepted"] = m.GetCounter().GetValue()
			case "eventx_booking_ticket_limit_total":
				out["limit"] = m.GetCounter().GetValue()
			case "eventx_booking_gate_lookup_failures_total":
				out["lookup"] = m.GetCounter().GetValue()
			}
		}
	}
	return out
}

func TestGate_EveryOutcomeIsCountedByItsReason(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	show, event, seats := g.gatedShow(t, 4, 1)
	me := uuid.New()
	tok := tokenFor(t, me)
	path := "/shows/" + show.String() + "/seats"
	forger := gatedAPI(t, time.Minute)

	for _, reason := range []string{"signed_out", "no_pass", "expired", "invalid", "wrong_account", "wrong_event", "not_configured"} {
		_, present := counters(t)[reason]
		require.True(t, present, "%s must exist before it first happens", reason)
	}

	cases := []struct{ want, token, pass string }{
		{"signed_out", "", ""},
		{"no_pass", tok, ""},
		{"expired", tok, g.pass(t, me, event, -time.Minute)},
		{"invalid", tok, forger.pass(t, me, event, time.Minute)},
		{"wrong_account", tok, g.pass(t, uuid.New(), event, time.Minute)},
		{"wrong_event", tok, g.pass(t, me, uuid.New(), time.Minute)},
		{"accepted", tok, g.pass(t, me, event, time.Minute)},
	}
	for _, c := range cases {
		before := counters(t)
		send(g.h, "GET", path, "", c.token, c.pass, "")
		after := counters(t)
		for name := range after {
			want := before[name]
			if name == c.want {
				want++
			}
			require.Equal(t, want, after[name], "case %s, counter %s", c.want, name)
		}
	}

	before := counters(t)
	rec := send(g.h, "POST", "/orders", body(show, seats[0], seats[1]), tok, g.pass(t, me, event, time.Minute), uuid.NewString())
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, before["limit"]+1, counters(t)["limit"])
}

func TestGate_AdminCanListWhatIsClosed(t *testing.T) {
	g := gatedAPI(t, time.Minute)
	_, event, _ := g.gatedShow(t, 1, 3)
	expired := uuid.New()
	require.NoError(t, g.gates.Put(context.Background(), expired, 4, time.Now().Add(-time.Second)))

	require.Equal(t, http.StatusUnauthorized, send(g.h, "GET", "/internal/gates", "", "", "", "").Code)
	require.Equal(t, http.StatusForbidden, send(g.h, "GET", "/internal/gates", "", signRole(t, "partner"), "", "").Code)
	rec := send(g.h, "GET", "/internal/gates", "", signRole(t, "admin"), "", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var out struct {
		Items []struct {
			EventID    uuid.UUID `json:"event_id"`
			MaxTickets int       `json:"max_tickets"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	found := map[uuid.UUID]int{}
	for _, it := range out.Items {
		found[it.EventID] = it.MaxTickets
	}
	require.Equal(t, 3, found[event])
	require.NotContains(t, found, expired, "a lapsed gate is not in force")
}
