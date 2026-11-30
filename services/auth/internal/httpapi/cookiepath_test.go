package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

// Behind the Next.js proxy the browser reaches auth at /api/auth, so the
// refresh cookie must be scoped to that prefix or the browser never sends it.
func TestRefreshCookiePathIsConfigurable(t *testing.T) {
	tm, err := token.NewManager("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	require.NoError(t, err)
	svc := &fakeSvc{user: db.User{ID: uuid.New(), Email: "a@b.com", Name: "A", Role: "user"}}
	h := httpapi.New(httpapi.Deps{
		Service: svc, Tokens: tm, Limiter: &fakeLimiter{}, Denylist: &fakeDenylist{},
		SecureCookies: true, CookiePath: "/api/auth",
	}).Routes()

	rec := post(h, "/login", `{"email":"a@b.com","password":"correct-horse"}`)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var found *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "refresh_token" {
			found = c
		}
	}
	require.NotNil(t, found)
	require.Equal(t, "/api/auth", found.Path)
	require.True(t, found.HttpOnly)
	require.Equal(t, http.SameSiteStrictMode, found.SameSite)

	// Logout must clear the cookie at the SAME path, or it would linger.
	rec = post(h, "/logout", "", found)
	for _, c := range rec.Result().Cookies() {
		if c.Name == "refresh_token" {
			require.Equal(t, "/api/auth", c.Path)
			require.Equal(t, -1, c.MaxAge)
		}
	}
}
