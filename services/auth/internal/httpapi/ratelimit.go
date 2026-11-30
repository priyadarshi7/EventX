package httpapi

import (
	"context"
	"github.com/priyadarshi7/eventx/services/auth/internal/clientip"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"
)

type Limiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error)
}

// allow consults the limiter and FAILS OPEN: if Redis is unreachable we log
// and let the request through. Losing rate limits briefly is better than
// taking authentication down with Redis.
func allow(ctx context.Context, l Limiter, key string, limit int, window time.Duration) (bool, time.Duration) {
	ok, retry, err := l.Allow(ctx, key, limit, window)
	if err != nil {
		slog.Error("rate limiter unavailable, failing open", "error", err)
		return true, 0
	}
	return ok, retry
}

func tooManyRequests(w http.ResponseWriter, retry time.Duration) {
	// Round UP so a 0.4s wait is "1", not "0" (which would invite instant retries).
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(retry.Seconds()))))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
}

// RateLimit allows `limit` requests per `window` per key built by keyFn.
func RateLimit(l Limiter, name string, limit int, window time.Duration, keyFn func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ok, retry := allow(r.Context(), l, "rl:"+name+":"+keyFn(r), limit, window)
			if !ok {
				tooManyRequests(w, retry)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// clientIP is who the rate limits are counted against: the TCP peer, unless that peer is
// one of our own proxies, in which case the address it vouches for (see package clientip).
func (h *Handler) clientIP(r *http.Request) string {
	return clientip.RateKey(clientip.Resolve(r, h.trusted))
}
