package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

type TokenVerifier interface {
	Verify(string) (*token.Claims, error)
}

// AccessLog logs one structured line per request after it completes.
// It must be installed after middleware.RequestID so the id is available.
func AccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// WrapResponseWriter lets us observe the status and bytes written.
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		next.ServeHTTP(ww, r)

		slog.Info("request",
			"request_id", middleware.GetReqID(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"status", ww.Status(),
			"bytes", ww.BytesWritten(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// ctxKey is a private type, so no other package can create a colliding key.
type ctxKey struct{}

// ClaimsFrom returns the verified claims that RequireAuth stored on the request.
func ClaimsFrom(ctx context.Context) (*token.Claims, bool) {
	c, ok := ctx.Value(ctxKey{}).(*token.Claims)
	return c, ok
}

// RequireAuth rejects requests without a valid "Authorization: Bearer <jwt>".
// Denylist holds revoked access-token IDs until they would have expired.
type Denylist interface {
	Deny(ctx context.Context, jti string, ttl time.Duration) error
	IsDenied(ctx context.Context, jti string) (bool, error)
}

func RequireAuth(tm TokenVerifier, dl Denylist) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || raw == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}

			claims, err := tm.Verify(raw)
			if err != nil {
				// Same message as above: never reveal why a token failed.
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}

			// Logged-out token? Fail open if Redis is down (see allow()).
			denied, err := dl.IsDenied(r.Context(), claims.ID)
			if err != nil {
				slog.Error("denylist unavailable, failing open", "error", err)
			} else if denied {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}

			ctx := context.WithValue(r.Context(), ctxKey{}, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
