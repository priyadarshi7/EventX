package reservation

import (
	"time"

	"context"
	"errors"
	"github.com/priyadarshi7/eventx/services/booking/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type Seat struct {
	ID         uuid.UUID `json:"id"`
	Label      string    `json:"label"`
	PricePaise int32     `json:"price_paise"`
	Tier       string    `json:"tier,omitempty"`
	Status     string    `json:"status"` // available | held | booked
}

// Get returns the caller's own order; other users' orders look nonexistent.
func (s *Store) Get(ctx context.Context, orderID, userID uuid.UUID) (Order, error) {
	ord, err := s.q.GetOrder(ctx, orderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrOrderNotFound
	}
	if err != nil {
		return Order{}, err
	}
	if ord.UserID != userID {
		return Order{}, ErrOrderNotFound
	}
	ids, err := s.q.ListOrderSeatIDs(ctx, ord.ID)
	if err != nil {
		return Order{}, err
	}
	labels, err := s.q.ListOrderSeatLabels(ctx, ord.ID)
	if err != nil {
		return Order{}, err
	}
	out := toOrder(ord, ids)
	out.SeatLabels = labels
	return out, nil
}

func (s *Store) ListSeats(ctx context.Context, showID uuid.UUID) ([]Seat, error) {
	rows, err := s.q.ListShowSeats(ctx, showID)
	if err != nil {
		return nil, err
	}
	out := make([]Seat, len(rows))
	for i, r := range rows {
		out[i] = Seat{ID: r.ID, Label: r.Label, PricePaise: r.PricePaise, Tier: deref(r.Tier), Status: r.Status}
	}
	return out, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// OrderSummary is one row of "my bookings": no seat ids, just how many.
type OrderSummary struct {
	ID         uuid.UUID `json:"id"`
	ShowID     uuid.UUID `json:"show_id"`
	Status     string    `json:"status"`
	TotalPaise int64     `json:"total_paise"`
	ExpiresAt  time.Time `json:"expires_at"`
	CreatedAt  time.Time `json:"created_at"`
	SeatCount  int32     `json:"seat_count"`
}

// ListByUser returns the user's orders newest first, strictly after the cursor
// (nil cursor = first page). Always scoped by user id in SQL.
func (s *Store) ListByUser(ctx context.Context, userID uuid.UUID, afterAt *time.Time, afterID *uuid.UUID, limit int32) ([]OrderSummary, error) {
	rows, err := s.q.ListUserOrders(ctx, db.ListUserOrdersParams{UserID: userID, CursorAt: afterAt, CursorID: afterID, RowLimit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]OrderSummary, len(rows))
	for i, r := range rows {
		out[i] = OrderSummary{r.ID, r.ShowID, r.Status, r.TotalPaise, r.ExpiresAt, r.CreatedAt, r.SeatCount}
	}
	return out, nil
}
