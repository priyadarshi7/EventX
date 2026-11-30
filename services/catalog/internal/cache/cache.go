// Package cache is a small cache-aside layer over Redis with defences against
// the cache hurting more than it helps:
//
//   - stampede protection: concurrent misses on one key share ONE database
//     load (singleflight) instead of each hitting Postgres;
//   - TTL jitter: keys written together do not all expire together;
//   - negative caching: "this id does not exist" is remembered briefly, so a
//     scanner asking for random ids cannot bypass the cache;
//   - a circuit breaker: a sick Redis is skipped, not waited on.
//
// Redis is an optimisation, never a dependency: if it is down, reads go
// straight to the loader (fail open).
package cache

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

// ErrNotFound is returned by a loader to say "the thing does not exist".
// It is cached briefly (negative caching) and returned to every caller.
var ErrNotFound = errors.New("not found")

var errBreakerOpen = errors.New("cache: circuit open")

const (
	negativeTTL  = 30 * time.Second
	loadTimeout  = 5 * time.Second
	jitterFactor = 0.1 // TTL is varied by +-10%
	// A value no JSON document can equal, so it can never collide with real data.
	negativeMarker = "\x00nf"

	defaultBreakerThreshold = 5
	defaultBreakerOpenFor   = 5 * time.Second
)

type Cache struct {
	rdb   *redis.Client
	group singleflight.Group
	br    *breaker
	// secondDelete is how long after a write we delete the keys AGAIN. A reader
	// that loaded the old row just before the commit can SET it just after our
	// first DEL; the second DEL removes that stale entry. It must exceed a
	// typical load time. Zero disables it.
	secondDelete time.Duration
}

func New(rdb *redis.Client) *Cache {
	return &Cache{
		rdb:          rdb,
		br:           newBreaker(defaultBreakerThreshold, defaultBreakerOpenFor),
		secondDelete: time.Second,
	}
}

// WithSecondDelete overrides the delayed second invalidation (tests).
func (c *Cache) WithSecondDelete(d time.Duration) *Cache { c.secondDelete = d; return c }

// WithBreaker overrides the circuit breaker settings (tests).
func (c *Cache) WithBreaker(threshold int, openFor time.Duration) *Cache {
	c.br = newBreaker(threshold, openFor)
	return c
}

// BreakerOpen reports whether Redis is currently being skipped.
func (c *Cache) BreakerOpen() bool { return c.br.isOpen() }

// GetOrLoad returns the cached value for key, or runs load, caches the result
// for about ttl and returns it. (A function, not a method: Go methods cannot
// have their own type parameters.)
func GetOrLoad[T any](ctx context.Context, c *Cache, key string, ttl time.Duration,
	load func(context.Context) (T, error)) (T, error) {

	var zero T

	// 1. Cache hit?
	raw, err := c.get(ctx, key)
	switch {
	case err == nil:
		if raw == negativeMarker {
			return zero, ErrNotFound
		}
		var v T
		if jerr := json.Unmarshal([]byte(raw), &v); jerr == nil {
			return v, nil
		}
		slog.Warn("cache: undecodable value, reloading", "key", key) // treat as a miss
	case errors.Is(err, redis.Nil):
		// plain miss
	case errors.Is(err, errBreakerOpen):
		// Redis is being skipped; go straight to the loader without log noise.
	default:
		slog.Warn("cache: redis unavailable, reading through", "key", key, "error", err)
	}

	// 2. Miss: one loader per key at a time. The shared load must not die just
	// because the FIRST caller's request was cancelled, so it gets its own
	// context (values kept, cancellation removed) with a timeout.
	ch := c.group.DoChan(key, func() (any, error) {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()

		v, err := load(lctx)
		switch {
		case errors.Is(err, ErrNotFound):
			c.set(lctx, key, negativeMarker, negativeTTL)
			return nil, ErrNotFound
		case err != nil:
			return nil, err // errors are never cached
		}
		if b, merr := json.Marshal(v); merr == nil {
			c.set(lctx, key, string(b), jitter(ttl))
		}
		return v, nil
	})

	// 3. Wait for the shared result, but let THIS caller give up on its own.
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return zero, res.Err
		}
		return res.Val.(T), nil
	}
}

// Invalidate drops keys after the underlying data changed. Call it AFTER the
// database commit. A failure is logged, not returned: the TTL still bounds
// how stale the entry can get. The keys are deleted a second time shortly
// after (delayed double delete) to remove a stale value a racing reader may
// have written back in between.
//
// While the circuit is open the delete is skipped (it could not succeed
// quickly anyway): entries written before the outage may then survive until
// their TTL. That bound is the price of not blocking writers on a dead Redis.
func (c *Cache) Invalidate(ctx context.Context, keys ...string) {
	c.del(ctx, keys)
	if c.secondDelete > 0 {
		// Detached from the request: it must still run after the response is sent.
		time.AfterFunc(c.secondDelete, func() {
			dctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			c.del(dctx, keys)
		})
	}
}

func (c *Cache) get(ctx context.Context, key string) (string, error) {
	if !c.br.allow() {
		return "", errBreakerOpen
	}
	raw, err := c.rdb.Get(ctx, key).Result()
	c.br.record(err)
	return raw, err
}

func (c *Cache) set(ctx context.Context, key, val string, ttl time.Duration) {
	if !c.br.allow() {
		return
	}
	err := c.rdb.Set(ctx, key, val, ttl).Err()
	c.br.record(err)
	if err != nil {
		slog.Warn("cache: set failed", "key", key, "error", err)
	}
}

func (c *Cache) del(ctx context.Context, keys []string) {
	if !c.br.allow() {
		slog.Warn("cache: circuit open, invalidate skipped; entries expire by TTL", "keys", keys)
		return
	}
	err := c.rdb.Del(ctx, keys...).Err()
	c.br.record(err)
	if err != nil {
		slog.Warn("cache: invalidate failed; entry will expire by TTL", "keys", keys, "error", err)
	}
}

// jitter spreads ttl over [0.9*ttl, 1.1*ttl].
func jitter(ttl time.Duration) time.Duration {
	delta := (rand.Float64()*2 - 1) * jitterFactor
	return time.Duration(float64(ttl) * (1 + delta))
}
