package reservation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

const (
	MaxSeatsPerOrder = 10
	maxAttempts      = 5
)

var (
	ErrSeatsUnavailable    = errors.New("one or more seats are unavailable")
	ErrIdempotencyConflict = errors.New("idempotency key reused with a different request")
	ErrInvalidRequest      = errors.New("invalid reservation request")
	// ErrTicketLimit: this purchase would take the account over the event's cap.
	ErrTicketLimit = errors.New("ticket limit for this event reached")
)

type ReserveParams struct {
	UserID, ShowID uuid.UUID
	SeatIDs        []uuid.UUID
	IdempotencyKey string
	HoldFor        time.Duration
	Limit          *TicketLimit // nil: no cap beyond MaxSeatsPerOrder
}

// TicketLimit caps what one account may hold or own across all shows of an event.
type TicketLimit struct {
	EventID uuid.UUID
	Max     int
}

type Order struct {
	ID, UserID, ShowID uuid.UUID
	Status             string
	TotalPaise         int64
	ExpiresAt          time.Time
	SeatIDs            []uuid.UUID
	SeatLabels         []string // filled by Get only
}

// DefaultCancelCutoff is how long before a show starts a confirmed booking stops being
// cancellable by the customer.
const DefaultCancelCutoff = 2 * time.Hour

type Store struct {
	pool         *pgxpool.Pool
	q            *db.Queries
	cancelCutoff time.Duration
}

// Option configures a Store. Options are variadic so NewStore(pool) keeps working.
type Option func(*Store)

// WithCancelCutoff sets how long before the show a confirmed booking can still be cancelled.
func WithCancelCutoff(d time.Duration) Option {
	return func(s *Store) { s.cancelCutoff = d }
}

func NewStore(p *pgxpool.Pool, opts ...Option) *Store {
	s := &Store{pool: p, q: db.New(p), cancelCutoff: DefaultCancelCutoff}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Reserve atomically holds all requested seats for the user, or none.
func (s *Store) Reserve(ctx context.Context, p ReserveParams) (Order, error) {
	if err := validate(p); err != nil {
		return Order{}, err
	}
	// Sorted copy: the caller's slice is never mutated.
	ids := slices.Clone(p.SeatIDs)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	p.SeatIDs = ids

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		o, err := s.reserveOnce(ctx, p)
		if err == nil || !retryable(err) {
			return o, err
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return Order{}, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 5 * time.Millisecond):
		}
	}
	return Order{}, fmt.Errorf("reserve: giving up after %d attempts: %w", maxAttempts, lastErr)
}

func validate(p ReserveParams) error {
	n := len(p.SeatIDs)
	switch {
	case n == 0, n > MaxSeatsPerOrder, p.IdempotencyKey == "", p.HoldFor <= 0:
		return ErrInvalidRequest
	}
	seen := make(map[uuid.UUID]struct{}, n)
	for _, id := range p.SeatIDs {
		if _, dup := seen[id]; dup {
			return ErrInvalidRequest
		}
		seen[id] = struct{}{}
	}
	return nil
}

// 40P01 deadlock_detected, 40001 serialization_failure: the DB aborted us
// before anything committed, so trying again is safe.
func retryable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40P01" || pgErr.Code == "40001")
}

func (s *Store) reserveOnce(ctx context.Context, p ReserveParams) (Order, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Order{}, err
	}
	defer tx.Rollback(ctx) // no-op after Commit; undoes the order on any error path
	q := s.q.WithTx(tx)

	// Taken before anything else: the count below is only true while no other purchase by this
	// account for this event can commit.
	if p.Limit != nil {
		if err := q.LockBuyerForEvent(ctx, p.UserID.String()+p.Limit.EventID.String()); err != nil {
			return Order{}, fmt.Errorf("lock buyer: %w", err)
		}
	}

	ord, err := q.CreateOrder(ctx, db.CreateOrderParams{
		UserID:         p.UserID,
		ShowID:         p.ShowID,
		HoldSecs:       p.HoldFor.Seconds(),
		IdempotencyKey: p.IdempotencyKey,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.replay(ctx, q, p)
	}
	if err != nil {
		return Order{}, fmt.Errorf("create order: %w", err)
	}

	// After the replay branch above, so a retried request is never refused for its own seats.
	if p.Limit != nil {
		have, err := q.CountOpenTickets(ctx, db.CountOpenTicketsParams{UserID: p.UserID, EventID: p.Limit.EventID})
		if err != nil {
			return Order{}, fmt.Errorf("count tickets: %w", err)
		}
		if int(have)+len(p.SeatIDs) > p.Limit.Max {
			return Order{}, ErrTicketLimit // deferred Rollback removes the new order
		}
	}

	rows, err := q.ReserveSeats(ctx, db.ReserveSeatsParams{
		ShowID: p.ShowID, SeatIds: p.SeatIDs, OrderID: &ord.ID,
	})
	if err != nil {
		return Order{}, fmt.Errorf("reserve seats: %w", err)
	}
	if len(rows) != len(p.SeatIDs) {
		return Order{}, ErrSeatsUnavailable // deferred Rollback removes the order too
	}
	var total int64
	for _, r := range rows {
		total += int64(r.PricePaise)
	}
	if err := q.AddOrderItems(ctx, db.AddOrderItemsParams{OrderID: ord.ID, SeatIds: p.SeatIDs}); err != nil {
		return Order{}, fmt.Errorf("add order items: %w", err)
	}
	if err := q.SetOrderTotal(ctx, db.SetOrderTotalParams{ID: ord.ID, TotalPaise: total}); err != nil {
		return Order{}, fmt.Errorf("set total: %w", err)
	}
	if err := q.StartSaga(ctx, ord.ID); err != nil {
		return Order{}, fmt.Errorf("start saga: %w", err)
	}
	// Same transaction as the order: the announcement exists iff the order does.
	if err := emit(ctx, q, ord.ID, EventOrderCreated); err != nil {
		return Order{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Order{}, fmt.Errorf("commit: %w", err)
	}
	return Order{
		ID: ord.ID, UserID: ord.UserID, ShowID: ord.ShowID, Status: ord.Status,
		TotalPaise: total, ExpiresAt: ord.ExpiresAt, SeatIDs: p.SeatIDs,
	}, nil
}

// replay serves a retried request: same key + same payload returns the
// original order; same key + different payload is a client bug.
func (s *Store) replay(ctx context.Context, q *db.Queries, p ReserveParams) (Order, error) {
	ord, err := q.GetOrderByIdempotencyKey(ctx, db.GetOrderByIdempotencyKeyParams{
		UserID: p.UserID, IdempotencyKey: p.IdempotencyKey,
	})
	if err != nil {
		return Order{}, fmt.Errorf("load existing order: %w", err)
	}
	seatIDs, err := q.ListOrderSeatIDs(ctx, ord.ID)
	if err != nil {
		return Order{}, fmt.Errorf("load order seats: %w", err)
	}
	if ord.ShowID != p.ShowID || !slices.Equal(seatIDs, p.SeatIDs) {
		return Order{}, ErrIdempotencyConflict
	}
	return Order{
		ID: ord.ID, UserID: ord.UserID, ShowID: ord.ShowID, Status: ord.Status,
		TotalPaise: ord.TotalPaise, ExpiresAt: ord.ExpiresAt, SeatIDs: seatIDs,
	}, nil
}
