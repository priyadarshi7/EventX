package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/layout"
)

// slot is "this screen, at this time, in this language and format, at these
// prices": the body of both a direct show and a hosting request.
type slot struct {
	ScreenID uuid.UUID        `json:"screen_id"`
	StartsAt time.Time        `json:"starts_at"`
	Language string           `json:"language"`
	Format   string           `json:"format"`
	Prices   map[string]int32 `json:"prices"` // tier -> paise
}

type screenReader interface {
	GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error)
}

// validateSlot checks the slot, writes the error response itself, and returns the
// prices as JSON. Prices must cover exactly the tiers the screen layout uses: no
// tier left unpriced (unsellable seats), no invented tier.
func validateSlot(w http.ResponseWriter, ctx context.Context, store screenReader, s *slot, now time.Time) ([]byte, bool) {
	if s.Format == "" {
		s.Format = "standard"
	}
	var problems []string
	if s.ScreenID == uuid.Nil {
		problems = append(problems, "screen_id is required")
	}
	if !s.StartsAt.After(now) {
		problems = append(problems, "starts_at must be in the future")
	}
	if strings.TrimSpace(s.Language) == "" || utf8.RuneCountInString(s.Language) > 50 {
		problems = append(problems, "language is required (max 50 characters)")
	}
	if !slices.Contains(validFormats, s.Format) {
		problems = append(problems, "format must be one of "+strings.Join(validFormats, ", "))
	}
	if len(problems) > 0 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", strings.Join(problems, ", "))
		return nil, false
	}

	screen, err := store.GetScreen(ctx, s.ScreenID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "screen_not_found", "screen not found")
		return nil, false
	}
	if err != nil {
		slog.Error("get screen", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return nil, false
	}
	rows, err := layout.Parse(screen.Layout)
	if err != nil {
		slog.Error("parse stored layout", "screen", screen.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return nil, false
	}
	if err := checkPrices(layout.Tiers(rows), s.Prices); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_prices", err.Error())
		return nil, false
	}
	prices, err := json.Marshal(s.Prices)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return nil, false
	}
	return prices, true
}
