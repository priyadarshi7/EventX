package httpapi

// The waiting room's gate, as booking enforces it. For a show behind the queue, seeing the seat
// map and holding seats both need a pass issued to this account for this event. Paying for
// seats already held needs none: the hold is the proof.

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/libs/admission"
	"github.com/priyadarshi7/eventx/services/booking/internal/gate"
	"github.com/priyadarshi7/eventx/services/booking/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

// Gates is which shows are behind the waiting room; *gate.Store satisfies it.
type Gates interface {
	ForShow(ctx context.Context, showID uuid.UUID) (gate.Rule, bool, error)
	Put(ctx context.Context, eventID uuid.UUID, maxTickets int, expiresAt time.Time) error
	Remove(ctx context.Context, eventID uuid.UUID) error
	List(ctx context.Context) ([]gate.Listed, error)
}

// PassVerifier checks admission passes; *admission.Verifier satisfies it.
type PassVerifier interface {
	Verify(string) (admission.Pass, error)
}

// gateFor looks up the show's rule. It writes the error response itself.
func (h *Handler) gateFor(w http.ResponseWriter, r *http.Request, showID uuid.UUID) (rule gate.Rule, gated, ok bool) {
	if h.d.Gates == nil {
		return gate.Rule{}, false, true
	}
	rule, gated, err := h.d.Gates.ForShow(r.Context(), showID)
	if err != nil {
		// Unknown is not open.
		gateLookupFailures.Inc()
		slog.Error("gate lookup failed", "show", showID, "error", err)
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusServiceUnavailable, "gate_unavailable", "please retry shortly")
		return gate.Rule{}, false, false
	}
	return rule, gated, true
}

// admitted reports whether the request carries a pass for this account and this event. It
// writes the refusal itself. With no verifier configured nobody passes.
func (h *Handler) admitted(w http.ResponseWriter, r *http.Request, user uuid.UUID, rule gate.Rule) bool {
	reason := h.passProblem(r.Header.Get(admission.Header), user, rule.EventID)
	if reason == "" {
		passesAccepted.Inc()
		return true
	}
	gateRefusals.WithLabelValues(reason).Inc()
	// The event id lets the web page send the buyer to the right queue.
	writeJSON(w, http.StatusForbidden, struct {
		errorBody
		EventID uuid.UUID `json:"event_id"`
	}{errorBody{errorDetail{"admission_required", "this sale has a queue: join it to choose seats"}}, rule.EventID})
	return false
}

// passProblem is "" for a good pass, otherwise why not. The reason is only ever counted: the
// caller is told the same thing whatever it is.
func (h *Handler) passProblem(raw string, user, event uuid.UUID) string {
	if h.d.Passes == nil {
		return refusedNotConfigured
	}
	if raw == "" {
		return refusedNoPass
	}
	p, err := h.d.Passes.Verify(raw)
	switch {
	case errors.Is(err, admission.ErrExpired):
		return refusedExpired
	case err != nil:
		return refusedInvalid
	case p.User != user:
		return refusedWrongAccount
	case p.Event != event:
		return refusedWrongEvent
	}
	return ""
}

// mayViewSeats guards the seat map. Open shows stay public. A gated one needs a signed-in
// buyer as well as the pass, so a pass shared with others is useless to them.
func (h *Handler) mayViewSeats(w http.ResponseWriter, r *http.Request, showID uuid.UUID) bool {
	rule, gated, ok := h.gateFor(w, r, showID)
	if !ok || !gated {
		return ok
	}
	w.Header().Set("Cache-Control", "private, no-store") // no shared cache may hand this to others
	c, ok := h.bearer(r)
	if !ok {
		gateRefusals.WithLabelValues(refusedSignedOut).Inc()
		writeError(w, http.StatusUnauthorized, "unauthorized", "sign in to see these seats")
		return false
	}
	return h.admitted(w, r, c.UserID, rule)
}

// mayHold guards a new order, and returns the ticket cap that goes with the gate.
func (h *Handler) mayHold(w http.ResponseWriter, r *http.Request, showID uuid.UUID) (*reservation.TicketLimit, bool) {
	rule, gated, ok := h.gateFor(w, r, showID)
	if !ok || !gated {
		return nil, ok
	}
	if !h.admitted(w, r, claimsFrom(r.Context()).UserID, rule) {
		return nil, false
	}
	return &reservation.TicketLimit{EventID: rule.EventID, Max: rule.MaxTickets}, true
}

func (h *Handler) bearer(r *http.Request) (jwtverify.Claims, bool) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" || h.d.Verifier == nil {
		return jwtverify.Claims{}, false
	}
	c, err := h.d.Verifier.Verify(raw)
	return c, err == nil
}

// ---- switching gates on and off -----------------------------------------------
//
// Called by the waiting room, forwarding the admin's own token. The path starts with /internal,
// which the gateway never routes, and it still demands an admin.

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if claimsFrom(r.Context()).Role != "admin" {
			writeError(w, http.StatusForbidden, "forbidden", "you may not do this")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// listGates answers "which events are closed right now?", so the admin screen can show a gate
// whose queue has gone missing.
func (h *Handler) listGates(w http.ResponseWriter, r *http.Request) {
	items := []gate.Listed{}
	if h.d.Gates != nil {
		got, err := h.d.Gates.List(r.Context())
		if err != nil {
			slog.Error("list gates failed", "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
			return
		}
		items = append(items, got...)
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type gateBody struct {
	MaxTickets int       `json:"max_tickets"`
	ExpiresAt  time.Time `json:"expires_at"`
}

func (h *Handler) putGate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	// A gate nobody could ever pass would close the event: refuse to create one.
	if h.d.Gates == nil || h.d.Passes == nil {
		writeError(w, http.StatusServiceUnavailable, "gates_not_configured", "booking cannot check admission passes")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var body gateBody
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "request body is not valid")
		return
	}
	if body.MaxTickets < 1 || body.MaxTickets > reservation.MaxSeatsPerOrder || !body.ExpiresAt.After(time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid_gate", "max_tickets must be 1 to 10 and expires_at in the future")
		return
	}
	if err := h.d.Gates.Put(r.Context(), id, body.MaxTickets, body.ExpiresAt); err != nil {
		slog.Error("put gate failed", "event", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
		return
	}
	slog.Info("event gated", "event", id, "max_tickets", body.MaxTickets, "until", body.ExpiresAt, "by", claimsFrom(r.Context()).UserID)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) deleteGate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	if h.d.Gates != nil {
		if err := h.d.Gates.Remove(r.Context(), id); err != nil {
			slog.Error("delete gate failed", "event", id, "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
			return
		}
	}
	slog.Info("event opened", "event", id, "by", claimsFrom(r.Context()).UserID)
	w.WriteHeader(http.StatusNoContent)
}
