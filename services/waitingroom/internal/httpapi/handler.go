// Package httpapi is the waiting room's HTTP surface.
//
//	POST   /queues/{eventID}/join     signed in    take a place (safe to repeat)
//	GET    /queues/{eventID}/me       signed in    where do I stand?
//	PUT    /admin/queues/{eventID}    admin        switch on, or change settings
//	GET    /admin/queues              admin        every queue, and where booking disagrees
//	GET    /admin/queues/{eventID}    admin        settings and how many are waiting
//	DELETE /admin/queues/{eventID}    admin        switch off
//
// An admitted buyer's answer carries a signed pass; booking asks for it on the seat map and on
// holds. Switching a queue on or off tells booking first.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/libs/admission"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/bookinggate"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/waitingroom/internal/queue"
)

// Queue is what the handlers need; *queue.Store satisfies it.
type Queue interface {
	Join(ctx context.Context, event, user uuid.UUID) (queue.Place, error)
	Status(ctx context.Context, event, user uuid.UUID) (queue.Place, error)
	Configure(ctx context.Context, event uuid.UUID, c queue.Config) error
	Config(ctx context.Context, event uuid.UUID) (queue.Config, bool, error)
	Counts(ctx context.Context, event uuid.UUID) (waiting, admitted int64, err error)
	Remove(ctx context.Context, event uuid.UUID) error
	List(ctx context.Context) ([]queue.Summary, error)
}

type TokenVerifier interface {
	Verify(string) (jwtverify.Claims, error)
}

// Gate is booking's door; *bookinggate.Client satisfies it.
type Gate interface {
	Require(ctx context.Context, adminToken string, event uuid.UUID, maxTickets int, until time.Time) error
	Lift(ctx context.Context, adminToken string, event uuid.UUID) error
	List(ctx context.Context, adminToken string) ([]bookinggate.Gate, error)
}

// PassSigner makes admission passes; *admission.Signer satisfies it.
type PassSigner interface {
	Sign(admission.Pass) (string, error)
}

type Handler struct {
	q      Queue
	v      TokenVerifier
	gate   Gate
	passes PassSigner
	now    func() time.Time
}

func New(q Queue, v TokenVerifier, gate Gate, passes PassSigner) *Handler {
	return &Handler{q: q, v: v, gate: gate, passes: passes, now: time.Now}
}

func (h *Handler) Routes() http.Handler {
	r := chi.NewRouter()
	r.Group(func(r chi.Router) {
		r.Use(h.requireRole("")) // any signed-in user
		r.Post("/queues/{eventID}/join", h.buyer(h.q.Join))
		r.Get("/queues/{eventID}/me", h.buyer(h.q.Status))
	})
	r.With(h.requireRole("admin")).Get("/admin/queues", h.list)
	r.Route("/admin/queues/{eventID}", func(r chi.Router) {
		r.Use(h.requireRole("admin"))
		r.Put("/", h.configure)
		r.Get("/", h.show)
		r.Delete("/", h.remove)
	})
	return r
}

type (
	userKey  struct{}
	tokenKey struct{} // the caller's own token, to forward to booking
)

// requireRole verifies the bearer token, and the role if one is named.
func (h *Handler) requireRole(role string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || raw == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}
			c, err := h.v.Verify(raw)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}
			if role != "" && c.Role != role {
				writeError(w, http.StatusForbidden, "forbidden", "you may not do this")
				return
			}
			ctx := context.WithValue(context.WithValue(r.Context(), userKey{}, c.UserID), tokenKey{}, raw)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type placeResponse struct {
	State             queue.State `json:"state"`
	Position          int         `json:"position,omitempty"`
	ApproxWaitSeconds int         `json:"approx_wait_seconds,omitempty"`
	OpensAt           *time.Time  `json:"opens_at,omitempty"`
	SaleStartsAt      *time.Time  `json:"sale_starts_at,omitempty"`
	AdmittedUntil     *time.Time  `json:"admitted_until,omitempty"`
	// Admitted only: send Pass to booking in the X-Admission-Pass header.
	Pass       string `json:"pass,omitempty"`
	MaxTickets int    `json:"max_tickets,omitempty"`
	// The server decides how often to be asked: rarely when far from the front, often when near.
	PollAfterSeconds int `json:"poll_after_seconds,omitempty"`
}

// The longest pause we ask for stays well inside queue.IdleLimit, or obedient buyers would be
// dropped as absent.
const (
	minPoll = 2
	maxPoll = 30
)

func clamp(v, low, high int) int { return min(max(v, low), high) }

func (h *Handler) respond(p queue.Place, perMinute int) placeResponse {
	res := placeResponse{State: p.State}
	until := func(t time.Time) int { return int(math.Ceil(t.Sub(h.now()).Seconds())) }
	switch p.State {
	case queue.NotOpen:
		res.OpensAt, res.PollAfterSeconds = &p.At, clamp(until(p.At), minPoll, maxPoll)
	case queue.None:
		res.PollAfterSeconds = maxPoll
	case queue.Lobby:
		res.SaleStartsAt, res.PollAfterSeconds = &p.At, clamp(until(p.At), 1, maxPoll/2)
	case queue.Queued:
		res.Position = p.Position
		if perMinute > 0 {
			res.ApproxWaitSeconds = int(math.Ceil(float64(p.Position) * 60 / float64(perMinute)))
		}
		res.PollAfterSeconds = clamp(res.ApproxWaitSeconds/10, minPoll, maxPoll)
	case queue.Admitted:
		res.AdmittedUntil = &p.At
	}
	return res
}

// buyer serves join and status, which differ only in which store method answers.
func (h *Handler) buyer(ask func(context.Context, uuid.UUID, uuid.UUID) (queue.Place, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		event, ok := eventID(w, r)
		if !ok {
			return
		}
		user, _ := r.Context().Value(userKey{}).(uuid.UUID) // from the token, never from the request body
		p, err := ask(r.Context(), event, user)
		if err != nil {
			unavailable(w, err)
			return
		}
		var c queue.Config
		if p.State == queue.Queued || p.State == queue.Admitted {
			// Only for the estimate and the displayed cap (booking enforces its own copy), so
			// failing to read it is not an error.
			if got, found, err := h.q.Config(r.Context(), event); err == nil && found {
				c = got
			}
		}
		res := h.respond(p, c.AdmitPerMinute)
		if p.State == queue.Admitted {
			// Signed afresh on every ask, always with the same end: asking again buys no time.
			if res.Pass, err = h.passes.Sign(admission.Pass{User: user, Event: event, Expires: p.At}); err != nil {
				unavailable(w, err)
				return
			}
			res.MaxTickets = c.MaxTickets
		}
		writeJSON(w, http.StatusOK, res)
	}
}

type configBody struct {
	SaleStartsAt   time.Time `json:"sale_starts_at"`
	AdmitPerMinute int       `json:"admit_per_minute"`
	WindowSeconds  int       `json:"window_seconds"`
	MaxTickets     int       `json:"max_tickets"`
}

func (h *Handler) configure(w http.ResponseWriter, r *http.Request) {
	event, ok := eventID(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields() // a misspelled setting must not silently become the default
	var body configBody
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "request body is not valid")
		return
	}
	c := queue.Config{
		SaleStartsAt: body.SaleStartsAt.UTC(), AdmitPerMinute: body.AdmitPerMinute,
		Window: time.Duration(body.WindowSeconds) * time.Second, MaxTickets: body.MaxTickets,
	}
	if body.WindowSeconds == 0 {
		c.Window = queue.DefaultWindow
	}
	if body.MaxTickets == 0 {
		c.MaxTickets = queue.DefaultMaxTickets
	}
	if err := c.Validate(h.now()); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}
	// Door first, queue second. If the second step fails the event is shut until the admin
	// retries; the other order could leave a queue running with the seats open to everyone.
	token, _ := r.Context().Value(tokenKey{}).(string)
	if err := h.gate.Require(r.Context(), token, event, c.MaxTickets, c.ExpiresAt()); err != nil {
		gateFailed(w, err, "booking could not be told: nothing was changed, please retry")
		return
	}
	err := h.q.Configure(r.Context(), event, c)
	switch {
	case errors.Is(err, queue.ErrInvalidConfig):
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
	case err != nil:
		unavailable(w, err)
	default:
		slog.Info("queue configured", "event", event, "sale_starts_at", c.SaleStartsAt, "per_minute", c.AdmitPerMinute,
			"by", r.Context().Value(userKey{}))
		writeJSON(w, http.StatusOK, toBody(c))
	}
}

func toBody(c queue.Config) configBody {
	return configBody{c.SaleStartsAt, c.AdmitPerMinute, int(c.Window.Seconds()), c.MaxTickets}
}

func (h *Handler) show(w http.ResponseWriter, r *http.Request) {
	event, ok := eventID(w, r)
	if !ok {
		return
	}
	c, found, err := h.q.Config(r.Context(), event)
	if err != nil {
		unavailable(w, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "this event has no queue")
		return
	}
	waiting, admitted, err := h.q.Counts(r.Context(), event)
	if err != nil {
		unavailable(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		configBody
		Waiting  int64 `json:"waiting"`
		Admitted int64 `json:"admitted"`
	}{toBody(c), waiting, admitted})
}

func (h *Handler) remove(w http.ResponseWriter, r *http.Request) {
	event, ok := eventID(w, r)
	if !ok {
		return
	}
	// Door first again: when Redis is broken, this still lets an admin open the sale.
	token, _ := r.Context().Value(tokenKey{}).(string)
	if err := h.gate.Lift(r.Context(), token, event); err != nil {
		gateFailed(w, err, "booking could not be told: the queue is still on, please retry")
		return
	}
	if err := h.q.Remove(r.Context(), event); err != nil {
		slog.Warn("booking is open but the queue remains", "event", event)
		unavailable(w, err)
		return
	}
	slog.Info("queue switched off", "event", event, "by", r.Context().Value(userKey{}))
	w.WriteHeader(http.StatusNoContent)
}

func eventID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "eventID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return uuid.Nil, false
	}
	return id, true
}

func gateFailed(w http.ResponseWriter, err error, message string) {
	slog.Error("booking gate failed", "error", err)
	w.Header().Set("Retry-After", "2")
	writeError(w, http.StatusBadGateway, "booking_unavailable", message)
}

// unavailable: the queue lives in Redis, so a failure here means "ask again", never "you lost
// your place".
func unavailable(w http.ResponseWriter, err error) {
	slog.Error("queue unavailable", "error", err)
	w.Header().Set("Retry-After", "2")
	writeError(w, http.StatusServiceUnavailable, "queue_unavailable", "please retry shortly")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("failed to encode JSON", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]map[string]string{"error": {"code": code, "message": msg}})
}
