// Package seatcache is a tiny in-process cache for seat maps.
//
// The seat map is the hottest read in the system: everyone browsing a show
// polls it, and when a popular show opens thousands do at once. Each read
// would otherwise scan and sort every seat of the show in Postgres.
//
// Safety: this cache is only for DISPLAY. Reserving seats never consults it;
// the conditional UPDATE in Postgres decides who gets a seat. A map that is a
// second or two stale just means a user may click a seat that was taken a
// moment ago and get a clean 409.
//
// Design: a few seconds of TTL (not Redis: no extra dependency or network hop,
// and N replicas cost at most N loads per TTL per show), shared loads so a
// stampede costs one query, a hard entry cap so memory cannot grow without
// bound, and errors are never cached.
package seatcache

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

const (
	DefaultTTL  = 1500 * time.Millisecond
	DefaultMax  = 500 // shows; a 3000-seat map is ~300 KB, so worst case ~150 MB
	loadTimeout = 5 * time.Second
)

// Backend is the reservation store (or anything with the same shape).
type Backend interface {
	Reserve(ctx context.Context, p reservation.ReserveParams) (reservation.Order, error)
	Get(ctx context.Context, orderID, userID uuid.UUID) (reservation.Order, error)
	Cancel(ctx context.Context, orderID, userID uuid.UUID) error
	ListSeats(ctx context.Context, showID uuid.UUID) ([]reservation.Seat, error)
	BeginPayment(ctx context.Context, orderID, userID uuid.UUID, window time.Duration) (reservation.Order, error)
	PaymentReceived(ctx context.Context, orderID, paymentID uuid.UUID, amountPaise int64) (reservation.Decision, error)
	ListByUser(ctx context.Context, userID uuid.UUID, afterAt *time.Time, afterID *uuid.UUID, limit int32) ([]reservation.OrderSummary, error)
}

type entry struct {
	seats []reservation.Seat
	until time.Time
}

// Store decorates a Backend: ListSeats is cached, everything else passes
// through. It satisfies the same interface the HTTP handlers use.
type Store struct {
	Backend
	ttl time.Duration
	max int
	now func() time.Time

	mu    sync.Mutex
	m     map[uuid.UUID]entry
	group singleflight.Group
}

func New(b Backend, ttl time.Duration, max int) *Store {
	return &Store{Backend: b, ttl: ttl, max: max, now: time.Now, m: map[uuid.UUID]entry{}}
}

// ListSeats returns the seat map. The returned slice is shared between
// callers and must be treated as read-only.
func (s *Store) ListSeats(ctx context.Context, showID uuid.UUID) ([]reservation.Seat, error) {
	if seats, ok := s.lookup(showID); ok {
		return seats, nil
	}

	// One load per show at a time, detached from the first caller's cancellation.
	ch := s.group.DoChan(showID.String(), func() (any, error) {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		seats, err := s.Backend.ListSeats(lctx, showID)
		if err != nil {
			return nil, err // never cached
		}
		s.store(showID, seats)
		return seats, nil
	})

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]reservation.Seat), nil
	}
}

// Reserve passes through, then drops this replica's cached map for the show so
// the buyer's own next view is fresh. (Other replicas catch up within the TTL.)
//
// A refusal because seats were taken invalidates too: it proves the cached map
// is stale (it still showed those seats as free), and the client's very next
// action is to re-read the map. Without this it could be handed the same stale
// map again for up to a TTL.
func (s *Store) Reserve(ctx context.Context, p reservation.ReserveParams) (reservation.Order, error) {
	o, err := s.Backend.Reserve(ctx, p)
	if err == nil || errors.Is(err, reservation.ErrSeatsUnavailable) {
		s.Invalidate(p.ShowID)
	}
	return o, err
}

// Cancel releases the order's seats, so the cached map for its show is now
// wrong in the other direction (it still shows them held). The order is read
// first only to learn which show to invalidate; cancels are rare, so the extra
// read is cheap. If that read fails the cancel still proceeds: the TTL heals it.
func (s *Store) Cancel(ctx context.Context, orderID, userID uuid.UUID) error {
	o, getErr := s.Backend.Get(ctx, orderID, userID)
	err := s.Backend.Cancel(ctx, orderID, userID)
	if err == nil && getErr == nil {
		s.Invalidate(o.ShowID)
	}
	return err
}

// PaymentReceived books the seats (or frees them): either way the cached map is out of date.
func (s *Store) PaymentReceived(ctx context.Context, orderID, paymentID uuid.UUID, amountPaise int64) (reservation.Decision, error) {
	d, err := s.Backend.PaymentReceived(ctx, orderID, paymentID, amountPaise)
	if err == nil {
		s.Invalidate(d.Order.ShowID)
	}
	return d, err
}

func (s *Store) Invalidate(showID uuid.UUID) {
	s.mu.Lock()
	delete(s.m, showID)
	s.mu.Unlock()
}

func (s *Store) lookup(id uuid.UUID) ([]reservation.Seat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[id]
	if !ok {
		return nil, false
	}
	if !s.now().Before(e.until) {
		delete(s.m, id)
		return nil, false
	}
	return e.seats, true
}

func (s *Store) store(id uuid.UUID, seats []reservation.Seat) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.m[id]; !exists && len(s.m) >= s.max {
		now := s.now()
		for k, e := range s.m { // first drop what has already expired
			if !now.Before(e.until) {
				delete(s.m, k)
			}
		}
		if len(s.m) >= s.max {
			s.m = map[uuid.UUID]entry{} // still full: crude but strictly bounded
		}
	}
	s.m[id] = entry{seats: seats, until: s.now().Add(s.ttl)}
}

// Len is the number of cached shows (tests, metrics).
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}
