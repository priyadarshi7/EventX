// Package provision makes sure a show exists in booking before anyone books
// it. Catalog owns shows; booking owns seats. The first time booking sees a
// show id it fetches the show from catalog (pull), builds one seat per layout
// position priced by tier, and stores it. The booking show id IS the catalog
// show id.
//
// This is the interim design. In Phase 6 catalog will publish a ShowCreated
// event (outbox + Kafka) and booking will provision on receipt; Ensure then
// remains as the safety net.
package provision

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/singleflight"

	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

var (
	ErrShowNotFound       = errors.New("show not found")
	ErrCatalogUnavailable = errors.New("catalog unavailable")
	ErrInvalidShow        = errors.New("catalog returned an invalid show")
)

const (
	provisionTimeout = 10 * time.Second
	knownTTL         = 5 * time.Minute
	missingTTL       = 30 * time.Second
	cacheCap         = 10000

	maxRows     = 60
	maxPerRow   = 80
	maxCapacity = 3000
	maxPrice    = 10_000_000
)

// Detail is what catalog says about a show (GET /shows/{id}).
type Detail struct {
	ID        uuid.UUID
	EventID   uuid.UUID
	VenueName string
	Screen    string
	StartsAt  time.Time
	Layout    []LayoutRow
	Prices    map[string]int32 // tier -> paise
}

type LayoutRow struct {
	Row   string `json:"row"`
	Seats int    `json:"seats"`
	Tier  string `json:"tier"`
}

// Catalog fetches a show. It returns ErrShowNotFound for an unknown id and
// ErrCatalogUnavailable for anything else that goes wrong.
type Catalog interface {
	FetchShow(ctx context.Context, id uuid.UUID) (Detail, error)
}

type Seat struct {
	Label string
	Tier  string
	Price int32
}

var rowLabel = regexp.MustCompile(`^[A-Z]{1,2}$`)

// BuildSeats turns a layout and tier prices into seats: row "A", 3 seats,
// tier "prime" becomes A1, A2, A3 priced at prices["prime"]. Catalog already
// validates, but booking money depends on this, so it verifies again.
func BuildSeats(layout []LayoutRow, prices map[string]int32) ([]Seat, error) {
	if len(layout) == 0 || len(layout) > maxRows {
		return nil, fmt.Errorf("%w: %d rows", ErrInvalidShow, len(layout))
	}
	seen := map[string]bool{}
	var out []Seat
	for _, r := range layout {
		if !rowLabel.MatchString(r.Row) || seen[r.Row] {
			return nil, fmt.Errorf("%w: bad or duplicate row %q", ErrInvalidShow, r.Row)
		}
		seen[r.Row] = true
		if r.Seats < 1 || r.Seats > maxPerRow {
			return nil, fmt.Errorf("%w: row %s has %d seats", ErrInvalidShow, r.Row, r.Seats)
		}
		p, ok := prices[r.Tier]
		if !ok || p < 1 || p > maxPrice {
			return nil, fmt.Errorf("%w: tier %q has no valid price", ErrInvalidShow, r.Tier)
		}
		for n := 1; n <= r.Seats; n++ {
			out = append(out, Seat{Label: r.Row + strconv.Itoa(n), Tier: r.Tier, Price: p})
		}
		if len(out) > maxCapacity {
			return nil, fmt.Errorf("%w: capacity over %d", ErrInvalidShow, maxCapacity)
		}
	}
	return out, nil
}

type Service struct {
	pool    *pgxpool.Pool
	q       *db.Queries
	catalog Catalog
	known   *ttlSet
	group   singleflight.Group

	// Protection for catalog. Shared loads stop duplicate fetches of ONE show;
	// these stop a flood of DIFFERENT shows (a big on-sale) from overwhelming
	// catalog, and stop requests queueing behind a catalog that is down.
	slots       chan struct{} // at most cap(slots) fetches in flight
	acquireWait time.Duration // how long to wait for a slot before shedding
	br          *breaker
}

const (
	defaultMaxFetches  = 20
	defaultAcquireWait = 500 * time.Millisecond
	defaultThreshold   = 5
	defaultOpenFor     = 5 * time.Second
)

func New(pool *pgxpool.Pool, c Catalog) *Service {
	s := &Service{pool: pool, q: db.New(pool), catalog: c, known: newTTLSet(cacheCap)}
	s.Tune(defaultMaxFetches, defaultAcquireWait, defaultThreshold, defaultOpenFor)
	return s
}

// Tune overrides the catalog protection settings (tests, config).
func (s *Service) Tune(maxFetches int, acquireWait time.Duration, threshold int, openFor time.Duration) {
	s.slots = make(chan struct{}, maxFetches)
	s.acquireWait = acquireWait
	s.br = newBreaker(threshold, openFor)
}

// CatalogCircuitOpen reports whether provisioning is currently refusing to call catalog.
func (s *Service) CatalogCircuitOpen() bool { return s.br.isOpen() }

// fetch calls catalog behind the circuit breaker and the concurrency cap.
func (s *Service) fetch(ctx context.Context, id uuid.UUID) (Detail, error) {
	if !s.br.allow() {
		return Detail{}, fmt.Errorf("%w: circuit open", ErrCatalogUnavailable)
	}
	// Wait briefly for a slot, then shed load: a fast 503 beats a long queue.
	wait := time.NewTimer(s.acquireWait)
	defer wait.Stop()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-wait.C:
		s.br.neutral() // we did not call catalog, so we learned nothing about it
		return Detail{}, fmt.Errorf("%w: too many lookups in flight", ErrCatalogUnavailable)
	case <-ctx.Done():
		s.br.neutral()
		return Detail{}, fmt.Errorf("%w: %v", ErrCatalogUnavailable, ctx.Err())
	}

	d, err := s.catalog.FetchShow(ctx, id)
	switch {
	case err == nil, errors.Is(err, ErrShowNotFound), errors.Is(err, ErrInvalidShow):
		s.br.success() // catalog answered; what it said is a different matter
	default:
		s.br.failure()
	}
	return d, err
}

// Ensure returns nil once the show exists in booking, provisioning it from
// catalog if needed. It is safe to call concurrently and repeatedly.
func (s *Service) Ensure(ctx context.Context, id uuid.UUID) error {
	if exists, hit := s.known.get(id); hit {
		if exists {
			return nil
		}
		return ErrShowNotFound
	}

	// One provisioning per show at a time; the work gets its own timeout so
	// one impatient caller cannot fail everyone waiting on it.
	_, err, _ := s.group.Do(id.String(), func() (any, error) {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), provisionTimeout)
		defer cancel()
		return nil, s.ensure(pctx, id)
	})
	return err
}

func (s *Service) ensure(ctx context.Context, id uuid.UUID) error {
	exists, err := s.q.ShowExists(ctx, id)
	if err != nil {
		return fmt.Errorf("check show: %w", err)
	}
	if exists {
		s.known.set(id, true, knownTTL)
		return nil
	}

	d, err := s.fetch(ctx, id)
	switch {
	case errors.Is(err, ErrShowNotFound):
		s.known.set(id, false, missingTTL) // stops random ids from reaching catalog every time
		return ErrShowNotFound
	case err != nil:
		return err // not cached: catalog may be back in a second
	}
	seats, err := BuildSeats(d.Layout, d.Prices)
	if err != nil {
		return err
	}
	if err := s.store(ctx, d, seats); err != nil {
		return err
	}
	s.known.set(id, true, knownTTL)
	return nil
}

// store writes the show and all its seats in ONE transaction: a show never
// exists without its seats. A concurrent provisioner (another replica) loses
// the ON CONFLICT and leaves the winner's rows untouched.
func (s *Service) store(ctx context.Context, d Detail, seats []Seat) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = s.q.WithTx(tx).ProvisionShow(ctx, db.ProvisionShowParams{
		ID: d.ID, EventID: d.EventID, Venue: d.VenueName + " / " + d.Screen, StartsAt: d.StartsAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // someone else provisioned it first (their tx committed before ours proceeded)
	}
	if err != nil {
		return fmt.Errorf("insert show: %w", err)
	}

	rows := make([][]any, len(seats))
	for i, st := range seats {
		rows[i] = []any{d.ID, st.Label, st.Price, st.Tier}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"seats"},
		[]string{"show_id", "label", "price_paise", "tier"}, pgx.CopyFromRows(rows)); err != nil {
		return fmt.Errorf("copy seats: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// ttlSet remembers, briefly and with a hard size cap, which show ids are
// known to exist (true) or not to exist (false).
type ttlSet struct {
	mu  sync.Mutex
	cap int
	m   map[uuid.UUID]entry
	now func() time.Time
}

type entry struct {
	exists bool
	until  time.Time
}

func newTTLSet(cap int) *ttlSet { return &ttlSet{cap: cap, m: map[uuid.UUID]entry{}, now: time.Now} }

func (t *ttlSet) get(id uuid.UUID) (exists, hit bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.m[id]
	if !ok || !t.now().Before(e.until) {
		delete(t.m, id)
		return false, false
	}
	return e.exists, true
}

func (t *ttlSet) set(id uuid.UUID, exists bool, ttl time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.m) >= t.cap {
		t.m = map[uuid.UUID]entry{} // crude but bounded: memory can never grow without limit
	}
	t.m[id] = entry{exists: exists, until: t.now().Add(ttl)}
}
