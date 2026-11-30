// Package ratelimit is a fixed-window rate limiter backed by Redis.
package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// The script runs atomically inside Redis: INCR and PEXPIRE can never be
// separated by a crash. If a key somehow has no TTL (PTTL < 0) it is repaired
// here, so a counter can never become immortal and lock someone out forever.
// Returns {count, ttl_ms}.
var script = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
local ttl = redis.call('PTTL', KEYS[1])
if n == 1 or ttl < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {n, ttl}
`)

type Limiter struct {
	rdb *redis.Client
}

func New(rdb *redis.Client) *Limiter { return &Limiter{rdb: rdb} }

// Allow counts one attempt for key. It reports whether the attempt is within
// limit and, when it is not, how long until the window resets.
func (l *Limiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	res, err := script.Run(ctx, l.rdb, []string{key}, window.Milliseconds()).Int64Slice()
	if err != nil {
		return false, 0, fmt.Errorf("rate limit script: %w", err)
	}
	count, ttl := res[0], time.Duration(res[1])*time.Millisecond
	return count <= int64(limit), ttl, nil
}
