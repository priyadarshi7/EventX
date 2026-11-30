package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/booking/internal/provision"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

// Reservations is what the handlers need; *reservation.Store satisfies it.
// Defined here, at the consumer, so tests can fake it.
type Reservations interface {
	Reserve(ctx context.Context, p reservation.ReserveParams) (reservation.Order, error)
	Get(ctx context.Context, orderID, userID uuid.UUID) (reservation.Order, error)
	Cancel(ctx context.Context, orderID, userID uuid.UUID) error
	ListSeats(ctx context.Context, showID uuid.UUID) ([]reservation.Seat, error)
	ListByUser(ctx context.Context, userID uuid.UUID, afterAt *time.Time, afterID *uuid.UUID, limit int32) ([]reservation.OrderSummary, error)
}

// Provisioner makes sure a show exists in booking (created from catalog on first
// use). Optional: nil means shows must already exist.
type Provisioner interface {
	Ensure(ctx context.Context, showID uuid.UUID) error
}

type Deps struct {
	Provisioner  Provisioner
	Reservations Reservations
	Verifier     TokenVerifier
	HoldFor      time.Duration
	Gates        Gates        // nil: no show is gated
	Passes       PassVerifier // nil: nobody can pass a gate, and none can be created
}

type Handler struct{ d Deps }

func New(d Deps) *Handler { return &Handler{d: d} }

const maxKeyLen = 128

func (h *Handler) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/shows/{id}/seats", h.listSeats) // public, unless the show is behind the waiting room
	r.Group(func(r chi.Router) {
		r.Use(RequireAuth(h.d.Verifier), requireAdmin)
		r.Get("/internal/gates", h.listGates)
		r.Put("/internal/gates/{id}", h.putGate)
		r.Delete("/internal/gates/{id}", h.deleteGate)
	})
	r.Group(func(r chi.Router) {
		r.Use(RequireAuth(h.d.Verifier))
		r.Post("/orders", h.createOrder)
		r.Get("/orders", h.listOrders)
		r.Get("/orders/{id}", h.getOrder)
		r.Post("/orders/{id}/cancel", h.cancelOrder)
	})
	return r
}

type orderResponse struct {
	ID         uuid.UUID   `json:"id"`
	ShowID     uuid.UUID   `json:"show_id"`
	Status     string      `json:"status"`
	TotalPaise int64       `json:"total_paise"`
	ExpiresAt  time.Time   `json:"expires_at"`
	SeatIDs    []uuid.UUID `json:"seat_ids"`
	SeatLabels []string    `json:"seat_labels,omitempty"` // GET /orders/{id} only
}

func toResponse(o reservation.Order) orderResponse {
	return orderResponse{o.ID, o.ShowID, o.Status, o.TotalPaise, o.ExpiresAt, o.SeatIDs, o.SeatLabels}
}

type createOrderRequest struct {
	ShowID  uuid.UUID   `json:"show_id"`
	SeatIDs []uuid.UUID `json:"seat_ids"`
}

func (h *Handler) createOrder(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > maxKeyLen {
		writeError(w, http.StatusBadRequest, "invalid_idempotency_key",
			"Idempotency-Key header is required (max 128 chars)")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req createOrderRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "request body is not valid JSON")
		return
	}

	if !h.ensureShow(w, r, req.ShowID) {
		return
	}
	limit, ok := h.mayHold(w, r, req.ShowID)
	if !ok {
		return
	}

	o, err := h.d.Reservations.Reserve(r.Context(), reservation.ReserveParams{
		UserID:         claimsFrom(r.Context()).UserID,
		ShowID:         req.ShowID,
		SeatIDs:        req.SeatIDs,
		IdempotencyKey: key,
		HoldFor:        h.d.HoldFor,
		Limit:          limit,
	})
	switch {
	case errors.Is(err, reservation.ErrTicketLimit):
		ticketLimitHits.Inc()
		writeError(w, http.StatusConflict, "ticket_limit_reached",
			"this sale allows "+strconv.Itoa(limit.Max)+" tickets per account")
	case err == nil:
		writeJSON(w, http.StatusCreated, toResponse(o))
	case errors.Is(err, reservation.ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid_request",
			"choose 1 to 10 distinct seats")
	case errors.Is(err, reservation.ErrSeatsUnavailable):
		writeError(w, http.StatusConflict, "seats_unavailable",
			"one or more seats are no longer available")
	case errors.Is(err, reservation.ErrIdempotencyConflict):
		writeError(w, http.StatusUnprocessableEntity, "idempotency_conflict",
			"this Idempotency-Key was already used with a different request")
	default:
		slog.Error("reserve failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
	}
}

func (h *Handler) getOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	o, err := h.d.Reservations.Get(r.Context(), id, claimsFrom(r.Context()).UserID)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, toResponse(o))
	case errors.Is(err, reservation.ErrOrderNotFound):
		writeError(w, http.StatusNotFound, "not_found", "order not found")
	default:
		slog.Error("get order failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
	}
}

func (h *Handler) cancelOrder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	err := h.d.Reservations.Cancel(r.Context(), id, claimsFrom(r.Context()).UserID)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, reservation.ErrOrderNotFound):
		writeError(w, http.StatusNotFound, "not_found", "order not found")
	case errors.Is(err, reservation.ErrTooLateToCancel):
		writeError(w, http.StatusConflict, "too_late_to_cancel", "this booking can no longer be cancelled because the show starts soon")
	case errors.Is(err, reservation.ErrNotCancellable):
		writeError(w, http.StatusConflict, "not_cancellable", "this order can no longer be cancelled")
	default:
		slog.Error("cancel failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
	}
}

func (h *Handler) listSeats(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	if !h.ensureShow(w, r, id) {
		return
	}
	if !h.mayViewSeats(w, r, id) {
		return
	}
	seats, err := h.d.Reservations.ListSeats(r.Context(), id)
	if err != nil {
		slog.Error("list seats failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"seats": seats})
}

func pathUUID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return uuid.Nil, false
	}
	return id, true
}

// ensureShow provisions the show from catalog if booking has not seen it yet.
// It writes the error response itself and reports whether to continue.
func (h *Handler) ensureShow(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	if h.d.Provisioner == nil {
		return true
	}
	err := h.d.Provisioner.Ensure(r.Context(), id)
	switch {
	case err == nil:
		return true
	case errors.Is(err, provision.ErrShowNotFound):
		writeError(w, http.StatusNotFound, "show_not_found", "show not found")
	case errors.Is(err, provision.ErrCatalogUnavailable):
		slog.Warn("catalog unavailable while provisioning show", "show", id, "error", err)
		w.Header().Set("Retry-After", "2")
		writeError(w, http.StatusServiceUnavailable, "catalog_unavailable", "please retry shortly")
	default:
		slog.Error("provision show", "show", id, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
	}
	return false
}

// ---- My bookings ------------------------------------------------------------

const (
	defaultOrderPage = 20
	maxOrderPage     = 50
)

// The cursor is the last row's (created_at, id), opaque to clients.
func encodeOrderCursor(at time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id.String()))
}

func decodeOrderCursor(c string) (time.Time, uuid.UUID, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, uuid.Nil, errors.New("malformed cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	u, err := uuid.Parse(id)
	return t, u, err
}

// listOrders is GET /orders?limit=&cursor=: the caller's own bookings, newest first.
func (h *Handler) listOrders(w http.ResponseWriter, r *http.Request) {
	limit := defaultOrderPage
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxOrderPage {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be between 1 and 50")
			return
		}
		limit = n
	}
	var afterAt *time.Time
	var afterID *uuid.UUID
	if v := r.URL.Query().Get("cursor"); v != "" {
		at, id, err := decodeOrderCursor(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "cursor is invalid")
			return
		}
		afterAt, afterID = &at, &id
	}

	// Ask for one extra row: if it exists there is a next page.
	rows, err := h.d.Reservations.ListByUser(r.Context(), claimsFrom(r.Context()).UserID, afterAt, afterID, int32(limit+1))
	if err != nil {
		slog.Error("list orders failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
		return
	}
	var next *string
	if len(rows) > limit {
		rows = rows[:limit]
		c := encodeOrderCursor(rows[limit-1].CreatedAt, rows[limit-1].ID)
		next = &c
	}
	if rows == nil {
		rows = []reservation.OrderSummary{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, struct {
		Items      []reservation.OrderSummary `json:"items"`
		NextCursor *string                    `json:"next_cursor,omitempty"`
	}{rows, next})
}
