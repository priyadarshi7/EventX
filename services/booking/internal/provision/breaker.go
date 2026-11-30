package provision

import (
	"sync"
	"time"
)

// breaker protects booking from a sick catalog. After `threshold` consecutive
// failures it OPENS for `openFor`: provisioning fails immediately instead of
// every request waiting out a timeout. Then ONE probe is allowed through;
// success closes it, failure re-opens it. (Same state machine as the Redis
// breaker in catalog; the services are separate modules, so it is copied
// until a shared library is worth its weight.)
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

func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() {
		return true
	}
	if b.now().Before(b.openUntil) || b.probing {
		return false
	}
	b.probing = true
	return true
}

// success: the dependency answered (even "not found" is an answer).
func (b *breaker) success() {
	b.mu.Lock()
	b.fails, b.openUntil, b.probing = 0, time.Time{}, false
	b.mu.Unlock()
}

// failure: the dependency was unreachable, slow or broken.
func (b *breaker) failure() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails++
	if b.probing || b.fails >= b.threshold {
		b.openUntil = b.now().Add(b.openFor)
		b.fails, b.probing = 0, false
	}
}

// neutral: we never actually called the dependency (e.g. we were shedding
// load), so release a probe slot without judging its health.
func (b *breaker) neutral() {
	b.mu.Lock()
	b.probing = false
	b.mu.Unlock()
}

func (b *breaker) isOpen() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.openUntil.IsZero() && b.now().Before(b.openUntil)
}
