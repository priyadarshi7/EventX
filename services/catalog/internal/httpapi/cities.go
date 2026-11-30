package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

type CityStore interface {
	CreateCity(ctx context.Context, arg db.CreateCityParams) (db.City, error)
	ListCities(ctx context.Context) ([]db.City, error)
	ListCityEvents(ctx context.Context, arg db.ListCityEventsParams) ([]db.Event, error)
	ListCityVenues(ctx context.Context, cityID uuid.UUID) ([]db.ListCityVenuesRow, error)
}

type Cities struct {
	store CityStore
	auth  Middleware
}

func NewCities(s CityStore) *Cities { return &Cities{store: s, auth: noAuth} }

func (h *Cities) WithAuth(mw Middleware) *Cities { h.auth = mw; return h }

func (h *Cities) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/", h.list)
	r.With(h.auth).Post("/", h.create)
	r.Get("/{id}/events", h.events)
	r.Get("/{id}/venues", h.venues)
	return r
}

type createCityRequest struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

func (h *Cities) create(w http.ResponseWriter, r *http.Request) {
	var req createCityRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" || utf8.RuneCountInString(req.Name) > 100 ||
		strings.TrimSpace(req.State) == "" || utf8.RuneCountInString(req.State) > 100 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "name and state are required (max 100 characters)")
		return
	}
	c, err := h.store.CreateCity(r.Context(), db.CreateCityParams{Name: strings.TrimSpace(req.Name), State: strings.TrimSpace(req.State)})
	switch {
	case pgCode(err) == pgUniqueViolation:
		writeError(w, http.StatusConflict, "city_exists", "city already exists")
	case err != nil:
		slog.Error("create city", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusCreated, c)
	}
}

func (h *Cities) list(w http.ResponseWriter, r *http.Request) {
	cities, err := h.store.ListCities(r.Context())
	if err != nil {
		slog.Error("list cities", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if cities == nil {
		cities = []db.City{}
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.City `json:"items"`
	}{cities})
}

// events lists titles with upcoming shows in a city: "Movies in Mumbai".
func (h *Cities) events(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	var category *string
	if v := r.URL.Query().Get("category"); v != "" {
		if !validCategories[v] {
			writeError(w, http.StatusBadRequest, "invalid_category", "invalid category")
			return
		}
		category = &v
	}
	events, err := h.store.ListCityEvents(r.Context(), db.ListCityEventsParams{CityID: id, Category: category})
	if err != nil {
		slog.Error("list city events", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if events == nil {
		events = []db.Event{}
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.Event `json:"items"`
	}{events})
}

// venues lists the venues in a city (with how many screens each has).
func (h *Cities) venues(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	venues, err := h.store.ListCityVenues(r.Context(), id)
	if err != nil {
		slog.Error("list city venues", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	if venues == nil {
		venues = []db.ListCityVenuesRow{}
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.ListCityVenuesRow `json:"items"`
	}{venues})
}
