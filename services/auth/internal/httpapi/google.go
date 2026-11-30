package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

const (
	stateCookie = "oauth_state"
	stateTTL    = 10 * time.Minute
)

// GoogleClaims is the verified identity Google vouches for.
type GoogleClaims struct {
	Subject       string // stable Google user id: the ONLY key we link on
	Email         string
	EmailVerified bool
	Name          string
}

// GoogleProvider hides oauth2 + OIDC so handlers can be tested without Google.
type GoogleProvider interface {
	AuthCodeURL(state, verifier string) string
	// Exchange trades the code for tokens AND verifies the ID token
	// (signature, issuer, audience, expiry) before returning claims.
	Exchange(ctx context.Context, code, verifier string) (GoogleClaims, error)
}

// OAuthStateStore remembers state -> PKCE verifier, single use.
type OAuthStateStore interface {
	Put(ctx context.Context, state, verifier string, ttl time.Duration) error
	// Take atomically reads and deletes. found=false if unknown/expired/used.
	Take(ctx context.Context, state string) (verifier string, found bool, err error)
}

func randomString(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// The state cookie is SameSite=Lax, not Strict: the browser comes back from
// google.com (a cross-site navigation) and Strict cookies are not sent then.
func (h *Handler) newStateCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: stateCookie, Value: value, Path: h.statePath,
		MaxAge: maxAge, HttpOnly: true, Secure: h.secureCookies, SameSite: http.SameSiteLaxMode,
	}
}

// stateCookiePath is the folder of the callback address as the BROWSER sees it, which depends on
// how it reaches us: "/auth/google" directly, "/api/auth/google" through the web app. A cookie
// whose path does not cover the callback is never sent back, and every sign-in would fail.
func stateCookiePath(redirectURL string) string {
	u, err := url.Parse(redirectURL)
	if err != nil || !strings.HasPrefix(u.Path, "/") {
		return "/auth/google"
	}
	return path.Dir(u.Path)
}

// fail sends the browser back to the frontend with a machine-readable reason.
// This is a browser navigation, not an API call, so JSON would be useless.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, h.frontendURL+"/login?error="+url.QueryEscape(reason), http.StatusFound)
}

func (h *Handler) googleLogin(w http.ResponseWriter, r *http.Request) {
	state, err := randomString(32)
	if err != nil {
		slog.Error("google login: state", "error", err)
		h.fail(w, r, "internal")
		return
	}
	verifier := oauth2.GenerateVerifier() // PKCE secret

	// 1. Server side: state -> verifier, single use.
	if err := h.oauthState.Put(r.Context(), state, verifier, stateTTL); err != nil {
		slog.Error("google login: store state", "error", err)
		h.fail(w, r, "internal")
		return
	}
	// 2. Browser side: bind the state to THIS browser.
	http.SetCookie(w, h.newStateCookie(state, int(stateTTL.Seconds())))

	http.Redirect(w, r, h.google.AuthCodeURL(state, verifier), http.StatusFound)
}

func (h *Handler) googleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")

	// Whatever happens next, the state cookie is single-use.
	cookie, cerr := r.Cookie(stateCookie)
	http.SetCookie(w, h.newStateCookie("", -1))

	// The cookie proves it is the same browser that started the flow;
	// constant-time compare because it is a secret.
	if cerr != nil || state == "" || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		h.fail(w, r, "invalid_state")
		return
	}

	// Redis proves WE issued this state, recently, and it was not used before.
	verifier, found, err := h.oauthState.Take(r.Context(), state)
	if err != nil {
		slog.Error("google callback: take state", "error", err)
		h.fail(w, r, "internal")
		return
	}
	if !found {
		h.fail(w, r, "invalid_state")
		return
	}

	if q.Get("error") != "" { // user pressed "deny" (or Google refused)
		h.fail(w, r, "denied")
		return
	}
	code := q.Get("code")
	if code == "" {
		h.fail(w, r, "google_failed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	claims, err := h.google.Exchange(ctx, code, verifier)
	if err != nil {
		slog.Warn("google callback: exchange", "error", err)
		h.fail(w, r, "google_failed")
		return
	}
	if claims.Subject == "" || !claims.EmailVerified || !validEmail(claims.Email) {
		h.fail(w, r, "unverified_email")
		return
	}

	u, err := h.service.LoginWithGoogle(r.Context(), claims.Subject, claims.Email, claims.Name)
	if errors.Is(err, service.ErrAccountExists) {
		h.fail(w, r, "account_exists")
		return
	}
	if err != nil {
		slog.Error("google callback: login", "error", err)
		h.fail(w, r, "internal")
		return
	}

	// Sets the refresh cookie. Tokens never travel in a URL: the frontend calls
	// POST /auth/refresh after this redirect to obtain its first access token.
	if _, err := h.startSession(w, r, u); err != nil {
		slog.Error("google callback: start session", "error", err)
		h.fail(w, r, "internal")
		return
	}
	http.Redirect(w, r, h.frontendURL+"/auth/callback", http.StatusFound)
}
