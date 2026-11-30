package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

type HostingStore interface {
	GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error)
	CreateHostingRequest(ctx context.Context, arg db.CreateHostingRequestParams) (db.HostingRequest, error)
	ListHostingRequests(ctx context.Context, arg db.ListHostingRequestsParams) ([]db.ListHostingRequestsRow, error)
	GetHostingRequest(ctx context.Context, arg db.GetHostingRequestParams) (db.HostingRequest, error)
	ApproveHostingRequest(ctx context.Context, arg db.ApproveHostingRequestParams) (db.HostingRequest, error)
	RejectHostingRequest(ctx context.Context, arg db.RejectHostingRequestParams) (db.HostingRequest, error)
	CancelHostingRequest(ctx context.Context, arg db.CancelHostingRequestParams) (db.HostingRequest, error)
}

// Hosting is the consent flow for live events: the organiser asks, the venue owner decides.
type Hosting struct {
	store HostingStore
	auth  Middleware
	now   func() time.Time
}

func NewHosting(s HostingStore) *Hosting { return &Hosting{store: s, auth: noAuth, now: time.Now} }

func (h *Hosting) WithAuth(mw Middleware) *Hosting { h.auth = mw; return h }

// Register adds POST /events/{id}/hosting-requests to the events router.
func (h *Hosting) Register(r chi.Router) {
	r.With(h.auth).Post("/{id}/hosting-requests", h.create)
}

// Routes serves /hosting-requests.
func (h *Hosting) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(h.auth)
	r.Get("/", h.list)
	r.Post("/{id}/decision", h.decide)
	r.Post("/{id}/cancel", h.cancel)
	return r
}

type createHostingRequest struct{ slot }

func (h *Hosting) create(w http.ResponseWriter, r *http.Request) {
	eventID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	var req createHostingRequest
	if !decodeBody(w, r, &req) {
		return
	}
	prices, ok := validateSlot(w, r.Context(), h.store, &req.slot, h.now())
	if !ok {
		return
	}
	hr, err := h.store.CreateHostingRequest(r.Context(), db.CreateHostingRequestParams{
		EventID: eventID, ScreenID: req.ScreenID, StartsAt: req.StartsAt.UTC(), Language: req.Language,
		Format: req.Format, Prices: prices, RequestedBy: *callerID(r.Context()), Owner: ownerScope(r.Context()),
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows): // no such event, not yours, or a movie (deliberately the same)
		writeError(w, http.StatusNotFound, "not_found", "event not found")
	case pgCode(err) == pgUniqueViolation:
		writeError(w, http.StatusConflict, "already_requested", "you already asked this venue for that screen and time")
	case err != nil:
		slog.Error("create hosting request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusCreated, hr)
	}
}

func (h *Hosting) list(w http.ResponseWriter, r *http.Request) {
	box := r.URL.Query().Get("box")
	if box != "incoming" && box != "outgoing" {
		writeError(w, http.StatusBadRequest, "invalid_box", "box must be incoming or outgoing")
		return
	}
	var status *string
	if v := r.URL.Query().Get("status"); v != "" {
		if v != "pending" && v != "approved" && v != "rejected" && v != "cancelled" {
			writeError(w, http.StatusBadRequest, "invalid_status", "status must be pending, approved, rejected or cancelled")
			return
		}
		status = &v
	}
	rows, err := h.store.ListHostingRequests(r.Context(), db.ListHostingRequestsParams{
		Status: status, Box: box, Owner: ownerScope(r.Context()), Me: *callerID(r.Context()),
	})
	if err != nil {
		slog.Error("list hosting requests", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if rows == nil {
		rows = []db.ListHostingRequestsRow{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, struct {
		Items []db.ListHostingRequestsRow `json:"items"`
	}{rows})
}

type decisionRequest struct {
	Approve *bool   `json:"approve"`
	Note    *string `json:"note"`
	// ImageIDs: when approving an event, the pictures the admin was looking at. Ignored elsewhere.
	ImageIDs []uuid.UUID `json:"image_ids"`
}

func (h *Hosting) decide(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	var req decisionRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Approve == nil {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "approve (true or false) is required")
		return
	}
	if req.Note != nil && utf8.RuneCountInString(*req.Note) > 500 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "note must not exceed 500 characters")
		return
	}
	owner := ownerScope(r.Context())

	var hr db.HostingRequest
	if *req.Approve {
		hr, err = h.store.ApproveHostingRequest(r.Context(), db.ApproveHostingRequestParams{ID: id, Owner: owner, Note: req.Note})
	} else {
		hr, err = h.store.RejectHostingRequest(r.Context(), db.RejectHostingRequestParams{ID: id, Owner: owner, Note: req.Note})
	}
	switch {
	case pgCode(err) == pgExclusionViolation:
		// The screen got another show in the meantime. The request stays pending (nothing was written).
		writeError(w, http.StatusConflict, "screen_busy", "the screen already has a show overlapping this time")
	case errors.Is(err, pgx.ErrNoRows):
		h.explainMiss(w, r, id)
	case err != nil:
		slog.Error("decide hosting request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusOK, hr)
	}
}

// explainMiss: the decision matched no row. Either it is not the caller to decide
// (or it does not exist): 404. Or it is theirs to decide and was already decided
// (409), or it is still pending but the start time has passed (422).
func (h *Hosting) explainMiss(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	me := *callerID(r.Context())
	existing, err := h.store.GetHostingRequest(r.Context(), db.GetHostingRequestParams{
		ID: id, Owner: ownerScope(r.Context()), Me: me,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "not_found", "request not found")
	case err != nil:
		slog.Error("get hosting request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	case existing.RequestedBy == me && callerRole(r.Context()) != RoleAdmin:
		// The requester may see their own request, but only the venue decides it.
		// (A venue owner asking for their own screen is not special-cased: use a direct show.)
		writeError(w, http.StatusNotFound, "not_found", "request not found")
	case existing.Status != "pending":
		writeError(w, http.StatusConflict, "already_decided", "this request was already "+existing.Status)
	default:
		writeError(w, http.StatusUnprocessableEntity, "start_passed", "the requested start time has already passed")
	}
}

func (h *Hosting) cancel(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	hr, err := h.store.CancelHostingRequest(r.Context(), db.CancelHostingRequestParams{ID: id, Me: *callerID(r.Context())})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "not_found", "request not found or no longer pending")
	case err != nil:
		slog.Error("cancel hosting request", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusOK, hr)
	}
}
