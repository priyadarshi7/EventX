// Package queue is the waiting room for a high-demand sale.
//
// The rules, modelled on what BookMyShow tells its buyers:
//   - a waiting room opens an hour before the sale, and arriving early buys nothing;
//   - when the sale starts, everyone in it is in a random order;
//   - whoever arrives later joins the back, first come first served;
//   - buyers are let in at a steady rate, and get a few minutes to choose seats;
//   - one place per account (our choice): a refresh or a second device keeps it.
//
// All state is in Redis, so any number of copies of the service can answer. Each decision is a
// single Lua script (see scripts/), which Redis runs without interruption.
//
// Keys of one event share the hash tag {event}, so a Redis Cluster keeps them on one node,
// which a script touching several keys requires. All of them expire a day after the sale starts.
package queue

import (
	"cmp"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	LobbyLead = time.Hour       // the waiting room opens this long before the sale
	IdleLimit = 2 * time.Minute // not heard from for this long when your turn comes: the place is dropped
	keptFor   = 24 * time.Hour  // after the sale starts, then Redis forgets the queue
	burst     = 5               // seconds of unused allowance that may be spent at once
	scanLimit = 500             // places one admit call may look at
	index     = "wr:events"     // which events have a queue
)

// Defaults reported for a high-demand BookMyShow release.
const (
	DefaultWindow     = 4 * time.Minute
	DefaultMaxTickets = 4
)

var ErrInvalidConfig = errors.New("invalid queue settings")

// Config is what the admin sets when switching a queue on.
type Config struct {
	SaleStartsAt   time.Time
	AdmitPerMinute int
	Window         time.Duration // how long an admitted buyer has to choose seats
	MaxTickets     int           // per buyer; booking enforces it
}

// ExpiresAt is when the queue, and booking's gate with it, ends.
func (c Config) ExpiresAt() time.Time { return c.SaleStartsAt.Add(keptFor) }

// Validate reports whether these settings can be used at the given time.
func (c Config) Validate(now time.Time) error {
	switch {
	case c.SaleStartsAt.IsZero() || c.ExpiresAt().Before(now):
		return fmt.Errorf("%w: sale start is missing or more than a day ago", ErrInvalidConfig)
	case c.AdmitPerMinute < 1 || c.AdmitPerMinute > 60_000:
		return fmt.Errorf("%w: admit per minute must be 1 to 60000", ErrInvalidConfig)
	case c.Window < 30*time.Second || c.Window > 30*time.Minute:
		return fmt.Errorf("%w: window must be 30 seconds to 30 minutes", ErrInvalidConfig)
	case c.MaxTickets < 1 || c.MaxTickets > 10:
		return fmt.Errorf("%w: max tickets must be 1 to 10", ErrInvalidConfig)
	}
	return nil
}

type State string

const (
	NoQueue  State = "no_queue" // nothing to wait for: go straight to the seats
	NotOpen  State = "not_open" // the waiting room has not opened yet
	None     State = "none"     // the room is open and this buyer has not joined
	Lobby    State = "lobby"    // waiting for the sale to start; no position yet
	Queued   State = "queued"
	Admitted State = "admitted"
)

// Place is where one buyer stands.
type Place struct {
	State    State
	Position int       // Queued: 1 is next
	At       time.Time // NotOpen: when the room opens; Lobby: when the sale starts; Admitted: until when
}

//go:embed scripts/place.lua
var placeSource string

//go:embed scripts/admit.lua
var admitSource string

var (
	placeScript = redis.NewScript(placeSource)
	admitScript = redis.NewScript(admitSource)
)

type Store struct {
	rdb redis.UniversalClient
	now func() time.Time // nil: Redis's own clock decides
}

type Option func(*Store)

// WithClock replaces Redis's clock, so tests can move time.
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

func New(rdb redis.UniversalClient, opts ...Option) *Store {
	s := &Store{rdb: rdb}
	for _, o := range opts {
		o(s)
	}
	return s
}

type keys struct{ cfg, line, seen, admitted, seq, bucket string }

func keysFor(event uuid.UUID) keys {
	p := "wr:{" + event.String() + "}:"
	return keys{p + "cfg", p + "line", p + "seen", p + "in", p + "seq", p + "bucket"}
}

// clockArg is "" in production, which makes the scripts ask Redis for the time.
func (s *Store) clockArg() string {
	if s.now == nil {
		return ""
	}
	return strconv.FormatInt(s.now().UnixMilli(), 10)
}

func (s *Store) time() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now()
}

// Configure switches a queue on, or changes its settings while it runs. Places already
// taken are kept.
func (s *Store) Configure(ctx context.Context, event uuid.UUID, c Config) error {
	if err := c.Validate(s.time()); err != nil {
		return err
	}
	k := keysFor(event)
	expires := c.ExpiresAt()
	_, err := s.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, k.cfg, "sale_at", c.SaleStartsAt.UnixMilli(), "per_minute", c.AdmitPerMinute,
			"window_ms", c.Window.Milliseconds(), "max_tickets", c.MaxTickets, "expires_at", expires.UnixMilli())
		for _, key := range []string{k.cfg, k.line, k.seen, k.admitted, k.seq, k.bucket} {
			p.PExpireAt(ctx, key, expires) // a no-op for keys that do not exist yet
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.rdb.SAdd(ctx, index, event.String()).Err() // another slot in a cluster: not part of the transaction
}

// Config returns the settings of an event's queue; ok is false if it has none.
func (s *Store) Config(ctx context.Context, event uuid.UUID) (c Config, ok bool, err error) {
	m, err := s.rdb.HGetAll(ctx, keysFor(event).cfg).Result()
	if err != nil || len(m) == 0 {
		return Config{}, false, err
	}
	n := func(key string) int64 {
		v, e := strconv.ParseInt(m[key], 10, 64)
		if e != nil {
			err = fmt.Errorf("queue %s has a bad %s: %w", event, key, e)
		}
		return v
	}
	c = Config{
		SaleStartsAt:   time.UnixMilli(n("sale_at")).UTC(),
		AdmitPerMinute: int(n("per_minute")),
		Window:         time.Duration(n("window_ms")) * time.Millisecond,
		MaxTickets:     int(n("max_tickets")),
	}
	return c, err == nil, err
}

// Remove switches a queue off: everyone may go straight to the seats.
func (s *Store) Remove(ctx context.Context, event uuid.UUID) error {
	k := keysFor(event)
	if err := s.rdb.Del(ctx, k.cfg, k.line, k.seen, k.admitted, k.seq, k.bucket).Err(); err != nil {
		return err
	}
	return s.rdb.SRem(ctx, index, event.String()).Err()
}

// Counts is how many are waiting and how many are choosing seats right now.
func (s *Store) Counts(ctx context.Context, event uuid.UUID) (waiting, admitted int64, err error) {
	k := keysFor(event)
	if waiting, err = s.rdb.ZCard(ctx, k.line).Result(); err != nil {
		return 0, 0, err
	}
	now := strconv.FormatInt(s.time().UnixMilli(), 10)
	admitted, err = s.rdb.ZCount(ctx, k.admitted, "("+now, "+inf").Result()
	return waiting, admitted, err
}

// Join gives the buyer a place if they have none, and reports it. Safe to repeat.
func (s *Store) Join(ctx context.Context, event, user uuid.UUID) (Place, error) {
	return s.place(ctx, event, user, true)
}

// Status reports the buyer's place. It also tells the queue they are still there.
func (s *Store) Status(ctx context.Context, event, user uuid.UUID) (Place, error) {
	return s.place(ctx, event, user, false)
}

func (s *Store) place(ctx context.Context, event, user uuid.UUID, join bool) (Place, error) {
	k := keysFor(event)
	flag := "0"
	if join {
		flag = "1"
	}
	res, err := placeScript.Run(ctx, s.rdb, []string{k.cfg, k.line, k.seen, k.admitted, k.seq},
		user.String(), flag, randomFraction(), LobbyLead.Milliseconds(), s.clockArg()).Slice()
	if err != nil {
		return Place{}, err
	}
	if len(res) != 2 {
		return Place{}, fmt.Errorf("place script returned %v", res)
	}
	state, ok1 := res[0].(string)
	n, ok2 := res[1].(int64)
	if !ok1 || !ok2 {
		return Place{}, fmt.Errorf("place script returned %v", res)
	}
	p := Place{State: State(state)}
	switch p.State {
	case Queued:
		p.Position = int(n)
	case NotOpen, Lobby, Admitted:
		p.At = time.UnixMilli(n).UTC()
	}
	return p, nil
}

// randomFraction is a number in [0,1) nobody can predict or influence: it decides the order of
// the waiting room, so it comes from the operating system's secure source, never from the client.
func randomFraction() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // never fails (Go 1.24+)
	f := float64(binary.BigEndian.Uint64(b[:])>>11) / (1 << 53)
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// Admit lets in as many buyers as the rate allows now. It reports -1 if there is no queue.
func (s *Store) Admit(ctx context.Context, event uuid.UUID) (int, error) {
	k := keysFor(event)
	res, err := admitScript.Run(ctx, s.rdb, []string{k.cfg, k.line, k.seen, k.admitted, k.bucket},
		IdleLimit.Milliseconds(), burst, scanLimit, s.clockArg()).Int64Slice()
	if err != nil {
		return 0, err
	}
	if len(res) != 2 {
		return 0, fmt.Errorf("admit script returned %v", res)
	}
	if res[0] >= 0 {
		// Counted only for queues that exist, so a stray id cannot create a metric series.
		admissions.WithLabelValues(event.String()).Add(float64(res[0]))
		skippedAbsent.WithLabelValues(event.String()).Add(float64(res[1]))
	}
	return int(res[0]), nil
}

// Summary is one queue as an admin sees it.
type Summary struct {
	Event             uuid.UUID
	Config            Config
	Waiting, Admitted int64
}

// List returns every queue that exists, soonest sale first.
func (s *Store) List(ctx context.Context) ([]Summary, error) {
	ids, err := s.rdb.SMembers(ctx, index).Result()
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(ids))
	for _, id := range ids {
		event, err := uuid.Parse(id)
		if err != nil {
			continue // AdmitAll tidies the index
		}
		c, found, err := s.Config(ctx, event)
		if err != nil {
			return nil, fmt.Errorf("event %s: %w", event, err)
		}
		if !found {
			continue // expired
		}
		q := Summary{Event: event, Config: c}
		if q.Waiting, q.Admitted, err = s.Counts(ctx, event); err != nil {
			return nil, fmt.Errorf("event %s: %w", event, err)
		}
		out = append(out, q)
	}
	slices.SortFunc(out, func(a, b Summary) int {
		return cmp.Or(a.Config.SaleStartsAt.Compare(b.Config.SaleStartsAt), cmp.Compare(a.Event.String(), b.Event.String()))
	})
	return out, nil
}

// AdmitAll runs one admission round for every queue.
func (s *Store) AdmitAll(ctx context.Context) error {
	ids, err := s.rdb.SMembers(ctx, index).Result()
	if err != nil {
		return err
	}
	var failed []error
	for _, id := range ids {
		event, err := uuid.Parse(id)
		if err != nil {
			failed = append(failed, s.rdb.SRem(ctx, index, id).Err())
			continue
		}
		n, err := s.Admit(ctx, event)
		switch {
		case err != nil:
			failed = append(failed, fmt.Errorf("event %s: %w", event, err))
		case n < 0: // the queue expired
			failed = append(failed, s.rdb.SRem(ctx, index, id).Err())
		case n > 0:
			slog.Info("buyers admitted", "event", event, "count", n)
		}
	}
	return errors.Join(failed...)
}

// Run admits buyers every interval until ctx ends. If Redis is unreachable nobody is admitted,
// and it carries on when Redis returns.
func (s *Store) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.AdmitAll(ctx); err != nil && ctx.Err() == nil {
				failedRounds.Inc()
				slog.Warn("admission round failed", "error", err)
			}
		}
	}
}
