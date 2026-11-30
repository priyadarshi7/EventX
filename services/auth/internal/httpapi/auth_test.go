package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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

type fakeSvc struct {
	registerErr error
	loginErr    error
	refreshErr  error
	sessionErr  error
	googleErr   error
	user        db.User
}

func (f *fakeSvc) Register(_ context.Context, _, _, _ string) (db.User, error) {
	return f.user, f.registerErr
}
func (f *fakeSvc) Login(_ context.Context, _, _ string) (db.User, error) {
	return f.user, f.loginErr
}
func (f *fakeSvc) IssueRefresh(context.Context, uuid.UUID, service.Meta) (string, error) {
	return "raw-refresh-1", f.sessionErr
}
func (f *fakeSvc) Refresh(context.Context, string, service.Meta) (db.User, string, error) {
	return f.user, "raw-refresh-2", f.refreshErr
}
func (f *fakeSvc) Logout(context.Context, string) error { return nil }

// fakeLimiter records the keys it saw and answers with a canned result.
type fakeLimiter struct {
	deny  func(key string) bool // nil = allow everything
	err   error
	mu    sync.Mutex
	keys  []string
	retry time.Duration
}

func (f *fakeLimiter) Allow(_ context.Context, key string, _ int, _ time.Duration) (bool, time.Duration, error) {
	f.mu.Lock()
	f.keys = append(f.keys, key)
	f.mu.Unlock()
	if f.err != nil {
		return false, 0, f.err
	}
	if f.deny != nil && f.deny(key) {
		return false, f.retry, nil
	}
	return true, 0, nil
}

type fakeDenylist struct {
	denied map[string]time.Duration // jti -> ttl it was denied with
	err    error
}

func (f *fakeDenylist) Deny(_ context.Context, jti string, ttl time.Duration) error {
	if f.denied == nil {
		f.denied = map[string]time.Duration{}
	}
	f.denied[jti] = ttl
	return f.err
}
func (f *fakeDenylist) IsDenied(_ context.Context, jti string) (bool, error) {
	_, ok := f.denied[jti]
	return ok, f.err
}

func setup(t *testing.T, f *fakeSvc) (http.Handler, *token.Manager) {
	t.Helper()
	h, tm, _, _ := setupWith(t, f, &fakeLimiter{}, &fakeDenylist{})
	return h, tm
}

func setupWith(t *testing.T, f *fakeSvc, lim *fakeLimiter, dl *fakeDenylist) (http.Handler, *token.Manager, *fakeLimiter, *fakeDenylist) {
	t.Helper()
	f.user = db.User{ID: uuid.New(), Email: "a@b.com", Name: "Asha", Role: "user", PasswordHash: ptr("SECRET-HASH"), CreatedAt: time.Now()}
	tm, err := token.NewManager("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	require.NoError(t, err)
	h := httpapi.New(httpapi.Deps{Service: f, Tokens: tm, Limiter: lim, Denylist: dl, SecureCookies: true}).Routes()
	return h, tm, lim, dl
}

func post(h http.Handler, path, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRegister(t *testing.T) {
	good := `{"email":"a@b.com","name":"Asha","password":"correct-horse"}`
	cases := []struct {
		name   string
		body   string
		svcErr error
		status int
		code   string
	}{
		{"created", good, nil, 201, ""},
		{"duplicate", good, service.ErrEmailTaken, 409, "email_taken"},
		{"bad email", `{"email":"nope","name":"A","password":"correct-horse"}`, nil, 422, "validation_failed"},
		{"short password", `{"email":"a@b.com","name":"A","password":"short"}`, nil, 422, "validation_failed"},
		{"long password", `{"email":"a@b.com","name":"A","password":"` + strings.Repeat("x", 129) + `"}`, nil, 422, "validation_failed"},
		{"empty name", `{"email":"a@b.com","name":" ","password":"correct-horse"}`, nil, 422, "validation_failed"},
		{"unknown field", `{"email":"a@b.com","name":"A","password":"correct-horse","role":"admin"}`, nil, 400, "invalid_json"},
		{"two objects", good + good, nil, 400, "invalid_json"},
		{"not json", `hello`, nil, 400, "invalid_json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := setup(t, &fakeSvc{registerErr: tc.svcErr})
			rec := post(h, "/register", tc.body)
			require.Equal(t, tc.status, rec.Code)
			require.NotContains(t, rec.Body.String(), "SECRET-HASH", "password hash must never leave the service")
			if tc.code != "" {
				require.Contains(t, rec.Body.String(), `"code":"`+tc.code+`"`)
			}
		})
	}
}

func TestLogin_SetsTokenAndHttpOnlyCookie(t *testing.T) {
	h, tm := setup(t, &fakeSvc{})
	rec := post(h, "/login", `{"email":"a@b.com","password":"correct-horse"}`)
	require.Equal(t, 200, rec.Code)
	require.NotContains(t, rec.Body.String(), "SECRET-HASH")
	require.NotContains(t, rec.Body.String(), "raw-refresh", "refresh token must be cookie-only, not in JSON")

	var resp httpapi.LoginResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	claims, err := tm.Verify(resp.AccessToken)
	require.NoError(t, err)
	require.Equal(t, "user", claims.Role)

	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	c := cookies[0]
	require.Equal(t, "refresh_token", c.Name)
	require.True(t, c.HttpOnly)
	require.True(t, c.Secure)
	require.Equal(t, http.SameSiteStrictMode, c.SameSite)
	require.Equal(t, "/auth", c.Path)
}

func TestLogin_UniformFailures(t *testing.T) {
	h, _ := setup(t, &fakeSvc{loginErr: service.ErrInvalidCredentials})
	for name, body := range map[string]string{
		"wrong password": `{"email":"a@b.com","password":"correct-horse"}`,
		"bad email":      `{"email":"nope","password":"correct-horse"}`,
		"empty password": `{"email":"a@b.com","password":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := post(h, "/login", body)
			require.Equal(t, 401, rec.Code)
			require.Contains(t, rec.Body.String(), "invalid_credentials")
		})
	}
}

func TestRefresh(t *testing.T) {
	t.Run("no cookie", func(t *testing.T) {
		h, _ := setup(t, &fakeSvc{})
		require.Equal(t, 401, post(h, "/refresh", "").Code)
	})
	t.Run("invalid token clears cookie", func(t *testing.T) {
		h, _ := setup(t, &fakeSvc{refreshErr: service.ErrInvalidRefresh})
		rec := post(h, "/refresh", "", &http.Cookie{Name: "refresh_token", Value: "x"})
		require.Equal(t, 401, rec.Code)
		cs := rec.Result().Cookies()
		require.Len(t, cs, 1)
		require.Equal(t, -1, cs[0].MaxAge)
	})
	t.Run("success rotates cookie", func(t *testing.T) {
		h, _ := setup(t, &fakeSvc{})
		rec := post(h, "/refresh", "", &http.Cookie{Name: "refresh_token", Value: "x"})
		require.Equal(t, 200, rec.Code)
		cs := rec.Result().Cookies()
		require.Len(t, cs, 1)
		require.Equal(t, "raw-refresh-2", cs[0].Value)
	})
}

func TestMe_RequiresValidAccessToken(t *testing.T) {
	h, tm := setup(t, &fakeSvc{})
	id := uuid.New()
	good, err := tm.Issue(id, "admin")
	require.NoError(t, err)

	get := func(auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/me", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	require.Equal(t, 401, get("").Code)
	require.Equal(t, 401, get("Bearer garbage").Code)
	require.Equal(t, 401, get("Basic "+good).Code)

	rec := get("Bearer " + good)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), id.String())
	require.Contains(t, rec.Body.String(), `"role":"admin"`)
}

func TestLogout_AlwaysClearsCookie(t *testing.T) {
	h, _ := setup(t, &fakeSvc{})
	rec := post(h, "/logout", "")
	require.Equal(t, 204, rec.Code)
	cs := rec.Result().Cookies()
	require.Len(t, cs, 1)
	require.Equal(t, -1, cs[0].MaxAge)
}

func TestRateLimit_BlocksWith429AndRetryAfter(t *testing.T) {
	lim := &fakeLimiter{deny: func(string) bool { return true }, retry: 2400 * time.Millisecond}
	h, _, _, _ := setupWith(t, &fakeSvc{}, lim, &fakeDenylist{})

	for _, path := range []string{"/register", "/login", "/refresh"} {
		rec := post(h, path, `{}`)
		require.Equal(t, 429, rec.Code, path)
		require.Equal(t, "3", rec.Header().Get("Retry-After"), "must round UP, never to 0")
		require.Contains(t, rec.Body.String(), "rate_limited")
	}
}

func TestRateLimit_FailsOpenWhenRedisDown(t *testing.T) {
	lim := &fakeLimiter{err: errors.New("redis down")}
	h, _, _, _ := setupWith(t, &fakeSvc{}, lim, &fakeDenylist{})

	rec := post(h, "/login", `{"email":"a@b.com","password":"correct-horse"}`)
	require.Equal(t, 200, rec.Code, "an outage of the limiter must not take login down")
}

func TestLogin_PerAccountLimitUsesLowercasedEmail(t *testing.T) {
	lim := &fakeLimiter{deny: func(k string) bool { return strings.HasPrefix(k, "rl:login:acct:") }}
	h, _, _, _ := setupWith(t, &fakeSvc{}, lim, &fakeDenylist{})

	rec := post(h, "/login", `{"email":"Asha@Example.COM","password":"correct-horse"}`)
	require.Equal(t, 429, rec.Code)
	require.Contains(t, lim.keys, "rl:login:acct:asha@example.com")
	require.Contains(t, lim.keys, "rl:login:ip:192.0.2.1", "httptest peer address is 192.0.2.1")
}

func TestMe_DeniedTokenRejected(t *testing.T) {
	dl := &fakeDenylist{}
	h, tm, _, _ := setupWith(t, &fakeSvc{}, &fakeLimiter{}, dl)
	tok, _ := tm.Issue(uuid.New(), "user")
	claims, _ := tm.Verify(tok)

	get := func() int {
		req := httptest.NewRequest(http.MethodGet, "/me", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	require.Equal(t, 200, get())
	dl.denied = map[string]time.Duration{claims.ID: time.Minute}
	require.Equal(t, 401, get())

	// Redis down: fail open rather than reject every user.
	dl.denied, dl.err = nil, errors.New("redis down")
	require.Equal(t, 200, get())
}

func TestLogout_DeniesPresentedAccessToken(t *testing.T) {
	dl := &fakeDenylist{}
	h, tm, _, _ := setupWith(t, &fakeSvc{}, &fakeLimiter{}, dl)
	tok, _ := tm.Issue(uuid.New(), "user")
	claims, _ := tm.Verify(tok)

	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	require.Equal(t, 204, rec.Code)
	ttl, ok := dl.denied[claims.ID]
	require.True(t, ok)
	require.InDelta(t, token.AccessTTL.Seconds(), ttl.Seconds(), 5, "deny until the token would have expired")

	// A garbage bearer must not break logout.
	req = httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.Header.Set("Authorization", "Bearer garbage")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, 204, rec.Code)
}

func ptr[T any](v T) *T { return &v }
