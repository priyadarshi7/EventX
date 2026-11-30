package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

type ShowStore interface {
	CreateShow(ctx context.Context, arg db.CreateShowParams) (db.CreateShowRow, error)
	GetShowDetail(ctx context.Context, id uuid.UUID) (db.GetShowDetailRow, error)
	ListShowPrices(ctx context.Context, showID uuid.UUID) ([]db.ShowPrice, error)
	ListUpcomingShows(ctx context.Context, eventID uuid.UUID) ([]db.ListUpcomingShowsRow, error)
	GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error)
}

type Shows struct {
	store ShowStore
	auth  Middleware
	now   func() time.Time // injectable for tests
}

func NewShows(s ShowStore) *Shows { return &Shows{store: s, auth: noAuth, now: time.Now} }

func (h *Shows) WithAuth(mw Middleware) *Shows { h.auth = mw; return h }

// Register adds /events/{id}/shows to the events router.
func (h *Shows) Register(r chi.Router) {
	r.Get("/{id}/shows", h.list)
	r.With(h.auth).Post("/{id}/shows", h.create)
}

// Routes serves /shows/{id}.
func (h *Shows) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/{id}", h.get)
	return r
}

var validFormats = []string{"standard", "2d", "3d", "imax", "4dx"}

const maxPricePaise = 10_000_000 // Rs 1,00,000

type createShowRequest struct{ slot }

func (h *Shows) create(w http.ResponseWriter, r *http.Request) {
	eventID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	var req createShowRequest
	if !decodeBody(w, r, &req) {
		return
	}
	prices, ok := validateSlot(w, r.Context(), h.store, &req.slot, h.now())
	if !ok {
		return
	}

	sh, err := h.store.CreateShow(r.Context(), db.CreateShowParams{
		EventID: eventID, ScreenID: req.ScreenID, StartsAt: req.StartsAt.UTC(),
		Language: req.Language, Format: req.Format, Prices: prices,
		Owner: ownerScope(r.Context()),
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows): // no such event, or the caller may not schedule it (deliberately the same)
		writeError(w, http.StatusNotFound, "not_found", "event not found")
	case pgCode(err) == pgExclusionViolation:
		writeError(w, http.StatusConflict, "screen_busy", "the screen already has a show overlapping this time")
	case err != nil:
		slog.Error("create show", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	default:
		writeJSON(w, http.StatusCreated, sh)
	}
}

func checkPrices(tiers []string, prices map[string]int32) error {
	var missing, extra []string
	for _, t := range tiers {
		if _, ok := prices[t]; !ok {
			missing = append(missing, t)
		}
	}
	for t, p := range prices {
		if !slices.Contains(tiers, t) {
			extra = append(extra, t)
		}
		if p < 1 || p > maxPricePaise {
			return fmt.Errorf("price for %q must be between 1 and %d paise", t, maxPricePaise)
		}
	}
	sort.Strings(extra)
	switch {
	case len(missing) > 0:
		return fmt.Errorf("missing prices for tiers: %s", strings.Join(missing, ", "))
	case len(extra) > 0:
		return fmt.Errorf("unknown tiers: %s (screen has: %s)", strings.Join(extra, ", "), strings.Join(tiers, ", "))
	}
	return nil
}

// ist: showtimes are filtered by calendar day in India time.
var ist = time.FixedZone("IST", 5*3600+1800)

// list returns upcoming shows for an event, optionally narrowed by ?city=<id>
// and ?date=YYYY-MM-DD. The cached list is per event; filtering happens here,
// so one cache key per event is enough (and one invalidation).
func (h *Shows) list(w http.ResponseWriter, r *http.Request) {
	eventID, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	q := r.URL.Query()
	var city uuid.UUID
	if v := q.Get("city"); v != "" {
		if city, err = uuid.Parse(v); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_city", "city must be a UUID")
			return
		}
	}
	var dayStart, dayEnd time.Time
	if v := q.Get("date"); v != "" {
		d, err := time.ParseInLocation("2006-01-02", v, ist)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_date", "date must be YYYY-MM-DD")
			return
		}
		dayStart, dayEnd = d, d.AddDate(0, 0, 1)
	}

	rows, err := h.store.ListUpcomingShows(r.Context(), eventID)
	if err != nil {
		slog.Error("list shows", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	out := make([]db.ListUpcomingShowsRow, 0, len(rows))
	for _, s := range rows {
		if city != uuid.Nil && s.CityID != city {
			continue
		}
		if !dayStart.IsZero() && (s.StartsAt.Before(dayStart) || !s.StartsAt.Before(dayEnd)) {
			continue
		}
		out = append(out, s)
	}
	writeJSON(w, http.StatusOK, struct {
		Items []db.ListUpcomingShowsRow `json:"items"`
	}{out})
}

// get returns one show with its prices and its screen layout: everything the
// seat-map page (and the booking service) needs.
func (h *Shows) get(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a UUID")
		return
	}
	sh, err := h.store.GetShowDetail(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "show not found")
		return
	}
	if err == nil {
		var prices []db.ShowPrice
		var screen db.Screen
		if prices, err = h.store.ListShowPrices(r.Context(), id); err == nil {
			if screen, err = h.store.GetScreen(r.Context(), sh.ScreenID); err == nil {
				writeJSON(w, http.StatusOK, struct {
					db.GetShowDetailRow
					Prices []db.ShowPrice  `json:"prices"`
					Layout json.RawMessage `json:"layout"`
				}{sh, prices, screen.Layout})
				return
			}
		}
	}
	slog.Error("get show", "error", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}
