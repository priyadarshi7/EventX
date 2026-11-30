// Package gate knows which shows are behind the waiting room.
//
// The waiting room tells booking when a queue is switched on or off, and booking keeps the rule
// in its own database. So enforcement does not depend on the waiting room or Redis being up.
//
// Every seat map request asks "is this show gated?", so the answer is cached for a moment. A
// change therefore takes up to the TTL to reach every replica, which is harmless for a queue
// that is set up before a sale.
package gate

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

const (
	DefaultTTL  = 2 * time.Second
	maxEntries  = 10_000
	loadTimeout = 3 * time.Second
)

// Rule is what applies to a show that is behind the waiting room.
type Rule struct {
	EventID    uuid.UUID
	MaxTickets int
}

type entry struct {
	rule  Rule
	gated bool
	until time.Time
}

type Store struct {
	q     *db.Queries
	ttl   time.Duration
	now   func() time.Time
	group singleflight.Group

	mu sync.Mutex
	m  map[uuid.UUID]entry // by show
}

func New(pool *pgxpool.Pool, ttl time.Duration) *Store {
	return &Store{q: db.New(pool), ttl: ttl, now: time.Now, m: map[uuid.UUID]entry{}}
}

// ForShow reports whether the show is gated. An error means "unknown", and the caller must
// refuse: guessing "open" would drop the gate exactly when the database is struggling.
func (s *Store) ForShow(ctx context.Context, showID uuid.UUID) (Rule, bool, error) {
	if e, ok := s.lookup(showID); ok {
		return e.rule, e.gated, nil
	}
	// One load per show at a time, detached from the first caller's cancellation.
	ch := s.group.DoChan(showID.String(), func() (any, error) {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		row, err := s.q.GateForShow(lctx, showID)
		var e entry
		switch {
		case errors.Is(err, pgx.ErrNoRows): // open: worth remembering too, most shows are
		case err != nil:
			return nil, err // never cached
		default:
			e = entry{rule: Rule{EventID: row.EventID, MaxTickets: int(row.MaxTickets)}, gated: true}
		}
		s.store(showID, e)
		return e, nil
	})
	select {
	case <-ctx.Done():
		return Rule{}, false, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return Rule{}, false, res.Err
		}
		e := res.Val.(entry)
		return e.rule, e.gated, nil
	}
}

// Listed is a gate as an admin sees it.
type Listed struct {
	EventID    uuid.UUID `json:"event_id"`
	MaxTickets int       `json:"max_tickets"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// List returns the gates in force, read fresh.
func (s *Store) List(ctx context.Context) ([]Listed, error) {
	rows, err := s.q.ListGates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Listed, len(rows))
	for i, r := range rows {
		out[i] = Listed{EventID: r.EventID, MaxTickets: int(r.MaxTickets), ExpiresAt: r.ExpiresAt}
	}
	return out, nil
}

// Put gates every show of an event until expiresAt. Safe to repeat.
func (s *Store) Put(ctx context.Context, eventID uuid.UUID, maxTickets int, expiresAt time.Time) error {
	err := s.q.PutGate(ctx, db.PutGateParams{EventID: eventID, MaxTickets: int32(maxTickets), ExpiresAt: expiresAt})
	if err == nil {
		s.forget()
	}
	return err
}

// Remove opens the event again. Safe to repeat.
func (s *Store) Remove(ctx context.Context, eventID uuid.UUID) error {
	err := s.q.DeleteGate(ctx, eventID)
	if err == nil {
		s.forget()
	}
	return err
}

// forget empties this replica's cache; others catch up within the TTL. Gate changes are rare.
func (s *Store) forget() {
	s.mu.Lock()
	s.m = map[uuid.UUID]entry{}
	s.mu.Unlock()
}

func (s *Store) lookup(id uuid.UUID) (entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[id]
	return e, ok && s.now().Before(e.until)
}

func (s *Store) store(id uuid.UUID, e entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.m) >= maxEntries {
		s.m = map[uuid.UUID]entry{} // crude but bounded
	}
	e.until = s.now().Add(s.ttl)
	s.m[id] = e
}
