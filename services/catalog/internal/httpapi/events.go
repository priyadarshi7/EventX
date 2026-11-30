package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

type Store interface {
	GetEvent(ctx context.Context, id uuid.UUID) (db.Event, error)
	CreateEvent(ctx context.Context, arg db.CreateEventParams) (db.Event, error)
	ListEvents(ctx context.Context, arg db.ListEventsParams) ([]db.Event, error)
	DeleteEvent(ctx context.Context, arg db.DeleteEventParams) (int64, error)
	ListEventsByOrganiser(ctx context.Context, owner *uuid.UUID) ([]db.Event, error)
	GetOwnEvent(ctx context.Context, arg db.GetOwnEventParams) (db.Event, error)
}

type Handler struct {
	store  Store
	images *Images // nil in tests that have no pictures
	auth   Middleware
}

func New(store Store) *Handler {
	return &Handler{store: store, auth: noAuth}
}

// WithAuth guards the write routes (create, delete) with mw.
func (h *Handler) WithAuth(mw Middleware) *Handler { h.auth = mw; return h }

// WithImages removes an event's picture files when the event is deleted.
func (h *Handler) WithImages(i *Images) *Handler { h.images = i; return h }

func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.With(h.auth).Get("/mine", h.mine) // before /{id}
	r.Get("/{id}", h.getEvent)
	r.With(h.auth).Post("/", h.createEvent)
	r.With(h.auth).Delete("/{id}", h.deleteEvent)
	r.Get("/", h.listEvents)
	return r
}

type CreateEventRequest struct {
	Title           string  `json:"title"`
	Description     *string `json:"description"`
	Category        string  `json:"category"`
	Language        string  `json:"language"`
	DurationMinutes int32   `json:"duration_minutes"`
	// No poster here: pictures are uploaded afterwards (images.go) and reviewed. A link would
	// let whoever hosts it change the picture after approval.
}

var validCategories = map[string]bool{
	"movie":      true,
	"concert":    true,
	"sports":     true,
	"theatre":    true,
	"comedy":     true,
	"conference": true,
	"other":      true,
}

// Get event from event_id
func (h *Handler) getEvent(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}

	ev, err := h.store.GetEvent(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "event not found")
		return
	}

	if err != nil {
		slog.Error("get event", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	writeJSON(w, http.StatusOK, ev)
}

// create event
func (h *Handler) createEvent(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req CreateEventRequest

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	// check json decode errors
	if err := decoder.Decode(&req); err != nil {
		var maxByteErrors *http.MaxBytesError

		if errors.As(err, &maxByteErrors) {
			writeError(w, http.StatusRequestEntityTooLarge,
				"body_too_large", "request body exceeds 1 MB")
			return
		}

		writeError(w, http.StatusBadRequest,
			"invalid_json", "invalid request body")
		return

	}

	// reject multiple json bodys
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest,
			"invalid_json", "request body must contain only one JSON object")
		return
	}

	// validation errors
	var validationErrors []string

	if strings.TrimSpace(req.Title) == "" {
		validationErrors = append(validationErrors, "title is required")
	} else if utf8.RuneCountInString(req.Title) > 255 {
		validationErrors = append(validationErrors, "title must not exceed 255 characters")
	}

	if !validCategories[req.Category] {
		validationErrors = append(validationErrors, "invalid category")
	}

	if strings.TrimSpace(req.Language) == "" {
		validationErrors = append(validationErrors, "language is required")
	}

	if req.DurationMinutes < 1 || req.DurationMinutes > 1440 {
		validationErrors = append(validationErrors, "duration must be between 1 and 1440 minutes")
	}

	if len(validationErrors) > 0 {
		writeError(w, http.StatusUnprocessableEntity,
			"validation_failed", strings.Join(validationErrors, ", "))
		return
	}

	// Movies are curated content: only admins add them. Partners and organisers
	// add live events (concerts, comedy, sports...).
	if req.Category == "movie" && callerRole(r.Context()) != RoleAdmin {
		writeError(w, http.StatusForbidden, "forbidden", "only an admin can add movies")
		return
	}

	// A partner's listing waits for an admin's review; an admin's own (movies) is trusted.
	status := "pending"
	if callerRole(r.Context()) == RoleAdmin {
		status = "approved"
	}

	// The owner is whoever the token says, never anything in the body.
	ev, err := h.store.CreateEvent(r.Context(), db.CreateEventParams{
		Status:          status,
		OrganiserID:     callerID(r.Context()),
		Title:           req.Title,
		Description:     req.Description,
		Category:        req.Category,
		Language:        req.Language,
		DurationMinutes: req.DurationMinutes,
	})

	if err != nil {
		slog.Error("create event", "error", err)
		writeError(w, http.StatusInternalServerError,
			"internal", "internal error")
		return
	}

	writeJSON(w, http.StatusCreated, ev)

}

// list filtered events
func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	// default page size
	limit := int32(20)

	// Parse limit
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)

		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest,
				"invalid_limit", "limit must be between 1 and 100")
			return
		}

		limit = int32(parsed)
	}

	// Opaque cursor from a previous page's next_cursor.
	var cursorAt *time.Time
	var cursorID *uuid.UUID
	if value := query.Get("cursor"); value != "" {
		at, id, err := decodeCursor(value)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "cursor is invalid")
			return
		}
		cursorAt, cursorID = &at, &id
	}

	var category *string

	if value := query.Get("category"); value != "" {
		category = &value
	}

	if category != nil && !validCategories[*category] {
		writeError(w, http.StatusBadRequest,
			"invalid_category", "invalid category")
		return
	}

	// Ask for one extra row: if it exists, there is a next page.
	events, err := h.store.ListEvents(r.Context(), db.ListEventsParams{
		Limit:           limit + 1,
		Category:        category,
		CursorCreatedAt: cursorAt,
		CursorID:        cursorID,
	})

	if err != nil {
		slog.Error("list events", "error", err)
		writeError(w, http.StatusInternalServerError,
			"internal", "internal error")
		return
	}

	var nextCursor *string
	if len(events) > int(limit) {
		events = events[:limit]
		last := events[len(events)-1]
		c := encodeCursor(last.CreatedAt, last.ID)
		nextCursor = &c
	}

	if events == nil {
		events = []db.Event{}
	}

	writeJSON(w, http.StatusOK, struct {
		Items      []db.Event `json:"items"`
		Limit      int32      `json:"limit"`
		NextCursor *string    `json:"next_cursor,omitempty"`
	}{
		Items:      events,
		Limit:      limit,
		NextCursor: nextCursor,
	})

}

// delete a event
func (h *Handler) deleteEvent(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))

	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}

	removeFiles := func() {}
	if h.images != nil {
		removeFiles = h.images.forEvent(r.Context(), id)
	}

	rowsAffected, err := h.store.DeleteEvent(r.Context(), db.DeleteEventParams{ID: id, Owner: ownerScope(r.Context())})

	if err != nil {
		slog.Error("delete event", "error", err)
		writeError(w, http.StatusInternalServerError,
			"internal", "internal error")
		return
	}

	if rowsAffected == 0 {
		// Missing or not yours -> 404. Yours but it has shows -> 409: shows may hold
		// bookings, which live in another service, so they must be wound down first.
		if _, err := h.store.GetOwnEvent(r.Context(), db.GetOwnEventParams{ID: id, Owner: ownerScope(r.Context())}); err == nil {
			writeError(w, http.StatusConflict, "event_has_shows", "this event has shows, so it cannot be deleted")
			return
		}
		writeError(w, http.StatusNotFound,
			"not_found", "event not found")
		return
	}

	removeFiles() // only now: the event, and with it the picture rows, is gone
	if h.images != nil {
		h.images.changed(id)
	}
	w.WriteHeader(http.StatusNoContent)

}

// mine lists the caller's events (admin: all, newest first). Private, never cached.
func (h *Handler) mine(w http.ResponseWriter, r *http.Request) {
	events, err := h.store.ListEventsByOrganiser(r.Context(), ownerScope(r.Context()))
	if err != nil {
		slog.Error("list my events", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if events == nil {
		events = []db.Event{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, struct {
		Items []db.Event `json:"items"`
	}{events})
}
