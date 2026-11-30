// Package limiter counts requests per key in a fixed window.
//
// Redis is the source of truth so that EVERY gateway replica shares one count. If Redis
// is unreachable the gateway falls back to a per-process counter instead of either
// refusing all traffic or allowing unlimited traffic: with N replicas the effective
// limit becomes N times looser, which is the right trade for a short outage.
package limiter

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"
)

var fallbacks = promauto.NewCounter(prometheus.CounterOpts{
	Name: "eventx_gateway_limiter_fallback_total",
	Help: "Rate-limit checks answered by the per-process counter because Redis failed.",
})

type Limiter interface {
	// Allow counts one request. It reports whether it is within limit and, when not, how
	// long until the window resets.
	Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error)
}

// Atomic in Redis: INCR and PEXPIRE cannot be separated by a crash, and a counter that
// somehow lost its TTL is repaired here, so no one is locked out forever.
var script = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if n == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {n, ttl}
`)

type Redis struct{ rdb *redis.Client }

func NewRedis(rdb *redis.Client) *Redis { return &Redis{rdb} }

func (l *Redis) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	// A slow Redis must not make every request slow: give up fast and let the fallback answer.
	ctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	res, err := script.Run(ctx, l.rdb, []string{key}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return false, 0, fmt.Errorf("rate limit script: %w", err)
	}
	return res[0] <= int64(limit), time.Duration(res[1]) * time.Millisecond, nil
}

// Local is an in-process fixed-window counter.
type Local struct {
	mu  sync.Mutex
	m   map[string]*window
	now func() time.Time
}

type window struct {
	n   int
	end time.Time
}

func NewLocal() *Local { return &Local{m: map[string]*window{}, now: time.Now} }

func (l *Local) Allow(_ context.Context, key string, limit int, win time.Duration) (bool, time.Duration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.m) > 50_000 { // bound memory: drop expired windows when the map grows
		for k, w := range l.m {
			if !now.Before(w.end) {
				delete(l.m, k)
			}
		}
	}
	w := l.m[key]
	if w == nil || !now.Before(w.end) {
		w = &window{end: now.Add(win)}
		l.m[key] = w
	}
	w.n++
	return w.n <= limit, w.end.Sub(now), nil
}

// Fallback asks Primary and, if it fails, Backup.
type Fallback struct {
	Primary, Backup Limiter
	lastLog         time.Time
	mu              sync.Mutex
}

func (f *Fallback) Allow(ctx context.Context, key string, limit int, win time.Duration) (bool, time.Duration, error) {
	ok, retry, err := f.Primary.Allow(ctx, key, limit, win)
	if err == nil {
		return ok, retry, nil
	}
	fallbacks.Inc()
	f.mu.Lock()
	if time.Since(f.lastLog) > 30*time.Second { // one line per outage burst, not one per request
		f.lastLog = time.Now()
		slog.Error("shared rate limiter unavailable, using per-process counts", "error", err)
	}
	f.mu.Unlock()
	return f.Backup.Allow(ctx, key, limit, win)
}
