package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

type ReviewStore interface {
	ListVenuesForReview(ctx context.Context, status string) ([]db.ListVenuesForReviewRow, error)
	ListEventsForReview(ctx context.Context, status string) ([]db.Event, error)
	ReviewVenue(ctx context.Context, arg db.ReviewVenueParams) (db.Venue, error)
	ReviewEvent(ctx context.Context, arg db.ReviewEventParams) (db.Event, error)
}

// An event has at most 12 pictures; many more ids than that is not a real request.
const maxDecidedImages = 20

// Reviews is the admin (ops team) side: partners' venues and live events start
// pending and only go public once decided here.
type Reviews struct {
	store  ReviewStore
	images *Images // nil in tests that review only venues and events
	auth   Middleware
}

func NewReviews(s ReviewStore) *Reviews { return &Reviews{store: s, auth: noAuth} }

func (h *Reviews) WithAuth(mw Middleware) *Reviews { h.auth = mw; return h }

// WithImages adds picture review, and lets an event approval cover the pictures shown with it.
func (h *Reviews) WithImages(i *Images) *Reviews { h.images = i; return h }

func (h *Reviews) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(h.auth)
	r.Get("/venues", h.listVenues)
	r.Post("/venues/{id}", h.decideVenue)
	r.Get("/events", h.listEvents)
	r.Post("/events/{id}", h.decideEvent)
	if h.images != nil {
		r.Get("/images", h.images.listForReview)
		r.Post("/images/{id}", h.images.decide)
	}
	return r
}

func reviewStatus(w http.ResponseWriter, r *http.Request) (string, bool) {
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "pending"
	}
	if status != "pending" && status != "approved" && status != "rejected" {
		writeError(w, http.StatusBadRequest, "invalid_status", "status must be pending, approved or rejected")
		return "", false
	}
	return status, true
}

func (h *Reviews) listVenues(w http.ResponseWriter, r *http.Request) {
	status, ok := reviewStatus(w, r)
	if !ok {
		return
	}
	rows, err := h.store.ListVenuesForReview(r.Context(), status)
	if err != nil {
		slog.Error("list venues for review", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if rows == nil {
		rows = []db.ListVenuesForReviewRow{}
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.ListVenuesForReviewRow `json:"items"`
	}{rows})
}

func (h *Reviews) listEvents(w http.ResponseWriter, r *http.Request) {
	status, ok := reviewStatus(w, r)
	if !ok {
		return
	}
	rows, err := h.store.ListEventsForReview(r.Context(), status)
	if err != nil {
		slog.Error("list events for review", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if rows == nil {
		rows = []db.Event{}
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.Event `json:"items"`
	}{rows})
}

// decision parses {approve, note, image_ids}. Rejecting without a reason would leave the partner guessing.
func decision(w http.ResponseWriter, r *http.Request) (id uuid.UUID, status string, note *string, images []uuid.UUID, ok bool) {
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
	if !*req.Approve && (req.Note == nil || len(*req.Note) == 0) {
		writeError(w, http.StatusUnprocessableEntity, "note_required", "say why it was rejected so the partner can fix it")
		return
	}
	if len(req.ImageIDs) > maxDecidedImages {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "too many image_ids")
		return
	}
	status = "approved"
	if !*req.Approve {
		status = "rejected"
	}
	return id, status, req.Note, req.ImageIDs, true
}

func (h *Reviews) decideVenue(w http.ResponseWriter, r *http.Request) {
	id, status, note, _, ok := decision(w, r)
	if !ok {
		return
	}
	v, err := h.store.ReviewVenue(r.Context(), db.ReviewVenueParams{ID: id, Status: status, ReviewNote: note})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusConflict, "not_pending", "this venue is not waiting for review (already decided, or it does not exist)")
	case err != nil:
		slog.Error("review venue", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusOK, v)
	}
}

func (h *Reviews) decideEvent(w http.ResponseWriter, r *http.Request) {
	id, status, note, imageIDs, ok := decision(w, r)
	if !ok {
		return
	}
	e, err := h.store.ReviewEvent(r.Context(), db.ReviewEventParams{ID: id, Status: status, ReviewNote: note})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusConflict, "not_pending", "this event is not waiting for review (already decided, or it does not exist)")
	case err != nil:
		slog.Error("review event", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		if status == "approved" && h.images != nil {
			h.images.approveShown(r.Context(), e.ID, imageIDs)
			h.images.changed(e.ID) // after the pictures, so the website reads the finished state
		}
		writeJSON(w, http.StatusOK, e)
	}
}
