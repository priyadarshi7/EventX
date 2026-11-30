package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

// Per-IP limits are only worth something if "IP" is the real caller. Behind the gateway
// the TCP peer is always the gateway, so without this every user would share one bucket.
func TestRateLimitKeyIsTheRealClientBehindATrustedProxy(t *testing.T) {
	tm, err := token.NewManager("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	require.NoError(t, err)
	svc := &fakeSvc{user: db.User{ID: uuid.New(), Email: "a@b.com", Name: "A", Role: "user"}}

	keyFor := func(trusted []netip.Prefix, peer, xff string) string {
		lim := &fakeLimiter{}
		h := httpapi.New(httpapi.Deps{Service: svc, Tokens: tm, Limiter: lim, Denylist: &fakeDenylist{}, TrustedProxies: trusted}).Routes()
		r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"email":"a@b.com","password":"x"}`))
		r.RemoteAddr = peer
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		for _, k := range lim.keys {
			if strings.HasPrefix(k, "rl:login:ip:") {
				return strings.TrimPrefix(k, "rl:login:ip:")
			}
		}
		t.Fatalf("no ip-keyed limit was consulted: %v", lim.keys)
		return ""
	}

	gateway := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	require.Equal(t, "198.51.100.7", keyFor(gateway, "10.0.0.5:4000", "198.51.100.7"), "the gateway vouches for the real client")
	require.Equal(t, "198.51.100.7", keyFor(gateway, "10.0.0.5:4000", "1.1.1.1, 198.51.100.7"), "a forged left side is ignored")
	require.Equal(t, "203.0.113.9", keyFor(gateway, "203.0.113.9:4000", "1.1.1.1"), "a direct caller cannot pick its own bucket")
	require.Equal(t, "10.0.0.5", keyFor(nil, "10.0.0.5:4000", "198.51.100.7"), "no trusted proxies configured: the header is never believed")
}
