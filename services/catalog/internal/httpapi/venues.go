package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/layout"
)

type VenueStore interface {
	CreateVenue(ctx context.Context, arg db.CreateVenueParams) (db.Venue, error)
	GetVenue(ctx context.Context, id uuid.UUID) (db.Venue, error)
	CreateScreen(ctx context.Context, arg db.CreateScreenParams) (db.Screen, error)
	GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error)
	ListScreens(ctx context.Context, venueID uuid.UUID) ([]db.Screen, error)
	ListVenuesByOwner(ctx context.Context, owner *uuid.UUID) ([]db.Venue, error)
	ListVenueShows(ctx context.Context, arg db.ListVenueShowsParams) ([]db.ListVenueShowsRow, error)
}

type Venues struct {
	store VenueStore
	auth  Middleware
}

func NewVenues(s VenueStore) *Venues { return &Venues{store: s, auth: noAuth} }

func (h *Venues) WithAuth(mw Middleware) *Venues { h.auth = mw; return h }

func (h *Venues) Routes() http.Handler {
	r := chi.NewRouter()
	r.With(h.auth).Post("/", h.create)
	r.With(h.auth).Get("/mine", h.mine) // before /{id}: "mine" is not a UUID
	r.Get("/{id}", h.get)
	r.With(h.auth).Post("/{id}/screens", h.createScreen)
	r.Get("/{id}/screens", h.listScreens)
	r.With(h.auth).Get("/{id}/shows", h.venueShows)
	return r
}

type createVenueRequest struct {
	Name    string    `json:"name"`
	CityID  uuid.UUID `json:"city_id"`
	Address string    `json:"address"`
	// Admin only: create the venue on behalf of a partner (onboarding).
	PartnerID *uuid.UUID `json:"partner_id"`
}

func (h *Venues) create(w http.ResponseWriter, r *http.Request) {
	var req createVenueRequest
	if !decodeBody(w, r, &req) {
		return
	}
	var problems []string
	if strings.TrimSpace(req.Name) == "" || utf8.RuneCountInString(req.Name) > 255 {
		problems = append(problems, "name is required (max 255 characters)")
	}
	if req.CityID == uuid.Nil {
		problems = append(problems, "city_id is required")
	}
	if strings.TrimSpace(req.Address) == "" {
		problems = append(problems, "address is required")
	}
	if len(problems) > 0 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", strings.Join(problems, ", "))
		return
	}

	// A venue belongs to whoever the token says. Only an admin may name another owner.
	owner := callerID(r.Context())
	if req.PartnerID != nil {
		if callerRole(r.Context()) != RoleAdmin {
			writeError(w, http.StatusForbidden, "forbidden", "only an admin can set partner_id")
			return
		}
		owner = req.PartnerID
	}

	// A partner's venue waits for an admin to verify it; an admin's own is trusted.
	status := "pending"
	if callerRole(r.Context()) == RoleAdmin {
		status = "approved"
	}
	v, err := h.store.CreateVenue(r.Context(), db.CreateVenueParams{
		Name: req.Name, CityID: req.CityID, Address: req.Address, PartnerID: owner, Status: status,
	})
	switch {
	case pgCode(err) == pgUniqueViolation:
		writeError(w, http.StatusConflict, "venue_exists", "a venue with this name already exists in this city")
	case pgCode(err) == pgForeignKeyViolated:
		writeError(w, http.StatusUnprocessableEntity, "unknown_city", "city_id does not exist")
	case err != nil:
		slog.Error("create venue", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusCreated, v)
	}
}

func (h *Venues) get(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	v, err := h.store.GetVenue(r.Context(), id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "not_found", "venue not found")
	case err != nil:
		slog.Error("get venue", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		// The public sees a venue, not its owner's account id.
		writeJSON(w, http.StatusOK, struct {
			ID      uuid.UUID `json:"id"`
			Name    string    `json:"name"`
			Address string    `json:"address"`
			CityID  uuid.UUID `json:"city_id"`
		}{v.ID, v.Name, v.Address, v.CityID})
	}
}

type createScreenRequest struct {
	Name   string       `json:"name"`
	Layout []layout.Row `json:"layout"`
}

func (h *Venues) createScreen(w http.ResponseWriter, r *http.Request) {
	venueID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	var req createScreenRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" || utf8.RuneCountInString(req.Name) > 100 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "name is required (max 100 characters)")
		return
	}
	capacity, err := layout.Validate(req.Layout)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_layout", err.Error())
		return
	}
	raw, err := json.Marshal(req.Layout)
	if err != nil {
		slog.Error("marshal layout", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	sc, err := h.store.CreateScreen(r.Context(), db.CreateScreenParams{
		VenueID: venueID, Name: req.Name, Layout: raw, Capacity: int32(capacity),
		Owner: ownerScope(r.Context()),
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows): // no such venue, or not the caller's (deliberately the same)
		writeError(w, http.StatusNotFound, "not_found", "venue not found")
	case pgCode(err) == pgUniqueViolation:
		writeError(w, http.StatusConflict, "screen_exists", "this venue already has a screen with that name")
	case err != nil:
		slog.Error("create screen", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusCreated, sc)
	}
}

func (h *Venues) listScreens(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	screens, err := h.store.ListScreens(r.Context(), id)
	if err != nil {
		slog.Error("list screens", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if screens == nil {
		screens = []db.Screen{}
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.Screen `json:"items"`
	}{screens})
}

// GetScreen serves GET /screens/{id}.
func (h *Venues) GetScreen(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	sc, err := h.store.GetScreen(r.Context(), id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "not_found", "screen not found")
	case err != nil:
		slog.Error("get screen", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusOK, sc)
	}
}

// mine lists the caller's venues (an admin sees all). Private and per-caller, so it is
// never cached; the dashboard needs it right after a venue is created.
func (h *Venues) mine(w http.ResponseWriter, r *http.Request) {
	venues, err := h.store.ListVenuesByOwner(r.Context(), ownerScope(r.Context()))
	if err != nil {
		slog.Error("list my venues", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if venues == nil {
		venues = []db.Venue{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, struct {
		Items []db.Venue `json:"items"`
	}{venues})
}

// venueShows lists the shows on one of the caller's venues (admin: any).
func (h *Venues) venueShows(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	shows, err := h.store.ListVenueShows(r.Context(), db.ListVenueShowsParams{VenueID: id, Owner: ownerScope(r.Context())})
	if err != nil {
		slog.Error("list venue shows", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if shows == nil {
		shows = []db.ListVenueShowsRow{}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, struct {
		Items []db.ListVenueShowsRow `json:"items"`
	}{shows})
}
