package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

func (f *fakeSvc) LoginWithGoogle(context.Context, string, string, string) (db.User, error) {
	return f.user, f.googleErr
}

func TestRegister_StartsSession(t *testing.T) {
	good := `{"email":"a@b.com","name":"Asha","password":"correct-horse"}`

	t.Run("returns tokens and cookie", func(t *testing.T) {
		h, tm := setup(t, &fakeSvc{})
		rec := post(h, "/register", good)
		require.Equal(t, 201, rec.Code)

		var resp httpapi.LoginResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		_, err := tm.Verify(resp.AccessToken)
		require.NoError(t, err)
		require.Len(t, rec.Result().Cookies(), 1)
	})

	// The account already exists: a session failure must not become a 500
	// (a retry would only get 409 for an account the user cannot enter).
	t.Run("session failure is not fatal", func(t *testing.T) {
		h, _ := setup(t, &fakeSvc{sessionErr: errors.New("db blip")})
		rec := post(h, "/register", good)
		require.Equal(t, 201, rec.Code)
		require.NotContains(t, rec.Body.String(), "access_token")
		require.Contains(t, rec.Body.String(), `"email":"a@b.com"`)
		require.Empty(t, rec.Result().Cookies())
	})
}

type fakeGoogle struct {
	claims      httpapi.GoogleClaims
	err         error
	gotCode     string
	gotVerifier string
}

func (f *fakeGoogle) AuthCodeURL(state, verifier string) string {
	return "https://accounts.google.test/auth?state=" + state
}
func (f *fakeGoogle) Exchange(_ context.Context, code, verifier string) (httpapi.GoogleClaims, error) {
	f.gotCode, f.gotVerifier = code, verifier
	return f.claims, f.err
}

type fakeStates struct {
	mu sync.Mutex
	m  map[string]string
}

func (f *fakeStates) Put(_ context.Context, s, v string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[s] = v
	return nil
}

func (f *fakeStates) Take(_ context.Context, s string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.m[s]
	delete(f.m, s) // single use
	return v, ok, nil
}

const frontend = "http://localhost:3000"

func googleSetup(t *testing.T, svc *fakeSvc, g *fakeGoogle) (http.Handler, *fakeStates) {
	t.Helper()
	svc.user = db.User{ID: uuid.New(), Email: "a@b.com", Name: "Asha", Role: "user", CreatedAt: time.Now()}
	tm, err := token.NewManager("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	require.NoError(t, err)
	st := &fakeStates{}
	h := httpapi.New(httpapi.Deps{
		Service: svc, Tokens: tm, Limiter: &fakeLimiter{}, Denylist: &fakeDenylist{}, SecureCookies: true,
		Google: g, OAuthState: st, FrontendURL: frontend,
	}).Routes()
	return h, st
}

func get(h http.Handler, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The cookie must come back on the callback, so its path follows the address Google redirects to.
func TestGoogleLogin_StateCookieCoversTheCallback(t *testing.T) {
	for redirect, want := range map[string]string{
		"": "/auth/google",
		"http://localhost:8081/auth/google/callback":      "/auth/google",
		"https://eventx.test/api/auth/google/callback":    "/api/auth/google",
		"https://eventx.test/app/v2/auth/google/callback": "/app/v2/auth/google",
	} {
		tm, err := token.NewManager("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
		require.NoError(t, err)
		h := httpapi.New(httpapi.Deps{
			Service: &fakeSvc{}, Tokens: tm, Limiter: &fakeLimiter{}, Denylist: &fakeDenylist{},
			Google: &fakeGoogle{}, OAuthState: &fakeStates{}, FrontendURL: frontend, RedirectURL: redirect,
		}).Routes()
		state, cookie := startFlow(t, h)
		require.Equal(t, want, cookie.Path, redirect)

		// Finishing the flow removes the cookie at the same path, or the browser would keep it.
		back := get(h, "/google/callback?state="+state+"&error=access_denied", cookie)
		require.Equal(t, want, back.Result().Cookies()[0].Path, redirect)
	}
}

// startFlow runs /google/login and returns the state and the browser's cookie.
func startFlow(t *testing.T, h http.Handler) (string, *http.Cookie) {
	t.Helper()
	rec := get(h, "/google/login")
	require.Equal(t, http.StatusFound, rec.Code)
	cs := rec.Result().Cookies()
	require.Len(t, cs, 1)
	return cs[0].Value, cs[0]
}

func TestGoogleLogin_RedirectsAndBindsStateToBrowser(t *testing.T) {
	h, st := googleSetup(t, &fakeSvc{}, &fakeGoogle{})
	rec := get(h, "/google/login")

	require.Equal(t, http.StatusFound, rec.Code)
	c := rec.Result().Cookies()[0]
	require.Equal(t, "oauth_state", c.Name)
	require.True(t, c.HttpOnly)
	require.Equal(t, http.SameSiteLaxMode, c.SameSite, "Strict would be dropped on the redirect back from Google")
	require.Equal(t, "/auth/google", c.Path)
	require.GreaterOrEqual(t, len(c.Value), 40, "state must be long and random")

	require.Contains(t, rec.Header().Get("Location"), "accounts.google.test")
	require.Contains(t, rec.Header().Get("Location"), c.Value)
	require.Contains(t, st.m, c.Value, "server-side copy exists for the single-use check")
}

func TestGoogleCallback_Success(t *testing.T) {
	g := &fakeGoogle{claims: httpapi.GoogleClaims{Subject: "sub-1", Email: "a@b.com", EmailVerified: true, Name: "Asha"}}
	h, st := googleSetup(t, &fakeSvc{}, g)
	state, cookie := startFlow(t, h)
	verifier := st.m[state]

	rec := get(h, "/google/callback?code=abc&state="+state, cookie)
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, frontend+"/auth/callback", rec.Header().Get("Location"))
	require.Equal(t, "abc", g.gotCode)
	require.Equal(t, verifier, g.gotVerifier, "the PKCE verifier from login must be used at exchange")

	names := map[string]*http.Cookie{}
	for _, c := range rec.Result().Cookies() {
		names[c.Name] = c
	}
	require.Contains(t, names, "refresh_token")
	require.True(t, names["refresh_token"].HttpOnly)
	require.Equal(t, -1, names["oauth_state"].MaxAge, "state cookie is single-use")
}

func TestGoogleCallback_Rejections(t *testing.T) {
	ok := httpapi.GoogleClaims{Subject: "sub-1", Email: "a@b.com", EmailVerified: true, Name: "Asha"}

	cases := []struct {
		name   string
		g      *fakeGoogle
		svc    *fakeSvc
		url    func(state string) string
		cookie func(real *http.Cookie) *http.Cookie
		reason string
	}{
		{"no cookie", &fakeGoogle{claims: ok}, &fakeSvc{},
			func(s string) string { return "/google/callback?code=x&state=" + s },
			func(*http.Cookie) *http.Cookie { return nil }, "invalid_state"},
		{"cookie from another flow", &fakeGoogle{claims: ok}, &fakeSvc{},
			func(s string) string { return "/google/callback?code=x&state=" + s },
			func(*http.Cookie) *http.Cookie { return &http.Cookie{Name: "oauth_state", Value: "someone-elses"} }, "invalid_state"},
		{"forged state", &fakeGoogle{claims: ok}, &fakeSvc{},
			func(string) string { return "/google/callback?code=x&state=forged" },
			func(*http.Cookie) *http.Cookie { return &http.Cookie{Name: "oauth_state", Value: "forged"} }, "invalid_state"},
		{"user denied", &fakeGoogle{claims: ok}, &fakeSvc{},
			func(s string) string { return "/google/callback?error=access_denied&state=" + s },
			func(c *http.Cookie) *http.Cookie { return c }, "denied"},
		{"missing code", &fakeGoogle{claims: ok}, &fakeSvc{},
			func(s string) string { return "/google/callback?state=" + s },
			func(c *http.Cookie) *http.Cookie { return c }, "google_failed"},
		{"exchange fails", &fakeGoogle{err: errors.New("bad token")}, &fakeSvc{},
			func(s string) string { return "/google/callback?code=x&state=" + s },
			func(c *http.Cookie) *http.Cookie { return c }, "google_failed"},
		{"email not verified", &fakeGoogle{claims: httpapi.GoogleClaims{Subject: "s", Email: "a@b.com"}}, &fakeSvc{},
			func(s string) string { return "/google/callback?code=x&state=" + s },
			func(c *http.Cookie) *http.Cookie { return c }, "unverified_email"},
		{"email belongs to a password account", &fakeGoogle{claims: ok}, &fakeSvc{googleErr: service.ErrAccountExists},
			func(s string) string { return "/google/callback?code=x&state=" + s },
			func(c *http.Cookie) *http.Cookie { return c }, "account_exists"},
		{"internal error", &fakeGoogle{claims: ok}, &fakeSvc{googleErr: errors.New("db down")},
			func(s string) string { return "/google/callback?code=x&state=" + s },
			func(c *http.Cookie) *http.Cookie { return c }, "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := googleSetup(t, tc.svc, tc.g)
			state, real := startFlow(t, h)

			var cookies []*http.Cookie
			if c := tc.cookie(real); c != nil {
				cookies = append(cookies, c)
			}
			rec := get(h, tc.url(state), cookies...)

			require.Equal(t, http.StatusFound, rec.Code)
			require.Equal(t, frontend+"/login?error="+tc.reason, rec.Header().Get("Location"))
			for _, c := range rec.Result().Cookies() {
				require.NotEqual(t, "refresh_token", c.Name, "a failed login must not start a session")
			}
		})
	}
}

// Replaying a valid callback URL (browser back button, or an attacker who saw
// it) must fail: the first use consumed the state.
func TestGoogleCallback_StateIsSingleUse(t *testing.T) {
	g := &fakeGoogle{claims: httpapi.GoogleClaims{Subject: "s", Email: "a@b.com", EmailVerified: true}}
	h, _ := googleSetup(t, &fakeSvc{}, g)
	state, cookie := startFlow(t, h)

	first := get(h, "/google/callback?code=x&state="+state, cookie)
	require.Equal(t, frontend+"/auth/callback", first.Header().Get("Location"))

	second := get(h, "/google/callback?code=x&state="+state, cookie)
	require.Equal(t, frontend+"/login?error=invalid_state", second.Header().Get("Location"))
}

func TestGoogleRoutes_AbsentWhenNotConfigured(t *testing.T) {
	h, _ := setup(t, &fakeSvc{}) // no Google dependency
	require.Equal(t, 404, get(h, "/google/login").Code)
}
