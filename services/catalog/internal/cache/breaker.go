package cache

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// breaker stops us from asking a sick Redis. After `threshold` consecutive
// failures it OPENS for `openFor`: callers skip Redis entirely and go straight
// to the database (cost: nothing). When the time is up it lets exactly ONE
// request through as a probe; success closes it, failure re-opens it.
//
// Without it, a dead Redis taxes every request with its full timeout, and a
// cache meant to speed things up becomes the slowest part of the system.
type breaker struct {
	mu        sync.Mutex
	threshold int
	openFor   time.Duration
	now       func() time.Time

	fails     int
	openUntil time.Time
	probing   bool
}

func newBreaker(threshold int, openFor time.Duration) *breaker {
	return &breaker{threshold: threshold, openFor: openFor, now: time.Now}
}

// allow reports whether Redis may be called right now.
func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return true // closed
	}
	if b.now().Before(b.openUntil) {
		return false // open
	}
	if b.probing {
		return false // half-open: a probe is already in flight
	}
	b.probing = true
	return true
}

// record reports the outcome of a call that allow() permitted.
func (b *breaker) record(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch {
	case err == nil || errors.Is(err, redis.Nil): // Nil is a healthy "no such key"
		b.fails, b.openUntil, b.probing = 0, time.Time{}, false
	case errors.Is(err, context.Canceled):
		b.probing = false // the caller left; says nothing about Redis health
	default:
		b.fails++
		if b.probing || b.fails >= b.threshold {
			b.openUntil = b.now().Add(b.openFor)
			b.fails, b.probing = 0, false
		}
	}
}

func (b *breaker) isOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.openUntil.IsZero() && b.now().Before(b.openUntil)
}
