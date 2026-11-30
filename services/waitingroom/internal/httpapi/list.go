package httpapi

// The admin's overview. Two services hold half the truth each: the queue lives in Redis here,
// and the gate that enforces it lives in booking's database. Either can be lost or changed
// without the other, so the list shows both and names every disagreement.

import (
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/waitingroom/internal/queue"
)

const (
	stateScheduled = "scheduled" // the waiting room has not opened
	stateLobby     = "lobby"     // buyers are gathering
	stateSelling   = "selling"
	stateUnguarded = "unguarded" // a queue booking does not enforce: seats are open to anyone
	stateStranded  = "stranded"  // booking is closed and there is no queue: nobody can buy
	stateUnknown   = "unknown"   // booking is closed and the queue cannot be read
)

type listItem struct {
	EventID        uuid.UUID  `json:"event_id"`
	State          string     `json:"state"`
	SaleStartsAt   *time.Time `json:"sale_starts_at,omitempty"`
	ClosesAt       time.Time  `json:"closes_at"` // when the queue and gate lapse by themselves
	AdmitPerMinute int        `json:"admit_per_minute,omitempty"`
	WindowSeconds  int        `json:"window_seconds,omitempty"`
	MaxTickets     int        `json:"max_tickets"`
	Waiting        int64      `json:"waiting"`
	Admitted       int64      `json:"admitted"`
}

func (h *Handler) phase(sale time.Time) string {
	now := h.now()
	switch {
	case !now.Before(sale):
		return stateSelling
	case !now.Before(sale.Add(-queue.LobbyLead)):
		return stateLobby
	}
	return stateScheduled
}

// list answers with whatever can be read. One side being down is exactly when an admin needs to
// see the other.
func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	token, _ := r.Context().Value(tokenKey{}).(string)
	queues, queueErr := h.q.List(r.Context())
	gates, gateErr := h.gate.List(r.Context(), token)
	if queueErr != nil && gateErr != nil {
		unavailable(w, queueErr)
		return
	}

	unreachable := []string{}
	if queueErr != nil {
		unreachable, queues = append(unreachable, "queue"), nil
	}
	gated := map[uuid.UUID]bool{}
	if gateErr != nil {
		unreachable, gates = append(unreachable, "booking"), nil
	}
	for _, g := range gates {
		gated[g.EventID] = true
	}

	items := []listItem{}
	queued := map[uuid.UUID]bool{}
	for _, q := range queues {
		queued[q.Event] = true
		sale := q.Config.SaleStartsAt
		item := listItem{
			EventID: q.Event, State: h.phase(sale), SaleStartsAt: &sale, ClosesAt: q.Config.ExpiresAt(),
			AdmitPerMinute: q.Config.AdmitPerMinute, WindowSeconds: int(q.Config.Window.Seconds()),
			MaxTickets: q.Config.MaxTickets, Waiting: q.Waiting, Admitted: q.Admitted,
		}
		if gateErr == nil && !gated[q.Event] {
			item.State = stateUnguarded
		}
		items = append(items, item)
	}
	for _, g := range gates {
		if queued[g.EventID] {
			continue
		}
		state := stateStranded
		if queueErr != nil {
			state = stateUnknown
		}
		items = append(items, listItem{EventID: g.EventID, State: state, ClosesAt: g.ExpiresAt, MaxTickets: g.MaxTickets})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "unreachable": unreachable})
}
