package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
	"github.com/priyadarshi7/eventx/services/auth/internal/token"
)

// AuthService is what the handlers need from the business layer.
type AuthService interface {
	Register(ctx context.Context, email, name, pw string) (db.User, error)
	Login(ctx context.Context, email, pw string) (db.User, error)
	IssueRefresh(ctx context.Context, userID uuid.UUID, m service.Meta) (string, error)
	Refresh(ctx context.Context, rawToken string, m service.Meta) (db.User, string, error)
	Logout(ctx context.Context, rawToken string) error
	LoginWithGoogle(ctx context.Context, subject, email, name string) (db.User, error)
}

const refreshCookie = "refresh_token"

// TokenManager issues and verifies access tokens (*token.Manager satisfies it).
type TokenManager interface {
	Issue(userID uuid.UUID, role string) (string, error)
	Verify(tokenStr string) (*token.Claims, error)
}

// Deps are everything the handlers need; a struct keeps New readable as it grows.
type Deps struct {
	Service       AuthService
	Tokens        TokenManager
	Limiter       Limiter
	Denylist      Denylist
	SecureCookies bool // false only for plain-http local development
	// CookiePath scopes the refresh cookie to the URL prefix the browser uses to
	// reach this service (default "/auth"; "/api/auth" behind the Next.js proxy).
	CookiePath string

	// Partners may be nil (feature disabled): routes are not mounted.
	Partners PartnerService

	// TrustedProxies are the addresses of OUR proxies (the gateway). Only requests whose TCP
	// peer is one of them may name the real client in X-Forwarded-For; empty = nobody may.
	TrustedProxies []netip.Prefix

	// Google sign-in. Google may be nil (feature disabled): routes are not mounted.
	Google      GoogleProvider
	OAuthState  OAuthStateStore
	FrontendURL string // where the browser lands after the Google callback
	RedirectURL string // the callback address registered with Google
}

type Handler struct {
	service       AuthService
	tokens        TokenManager
	limiter       Limiter
	denylist      Denylist
	secureCookies bool
	cookiePath    string

	partners    PartnerService
	trusted     []netip.Prefix
	google      GoogleProvider
	oauthState  OAuthStateStore
	frontendURL string
	statePath   string
}

func New(d Deps) *Handler {
	return &Handler{
		service: d.Service, tokens: d.Tokens, limiter: d.Limiter, denylist: d.Denylist,
		secureCookies: d.SecureCookies, cookiePath: cookiePathOrDefault(d.CookiePath), partners: d.Partners, trusted: d.TrustedProxies,
		google: d.Google, oauthState: d.OAuthState, frontendURL: d.FrontendURL, statePath: stateCookiePath(d.RedirectURL),
	}
}

// setRefreshCookie: HttpOnly hides it from JavaScript (XSS cannot read it),
// SameSite=Strict stops cross-site sends (CSRF), Path limits where it travels.
func (h *Handler) setRefreshCookie(w http.ResponseWriter, raw string) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookie,
		Value:    raw,
		Path:     h.cookiePath,
		MaxAge:   int(token.RefreshTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

func (h *Handler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookie,
		Path:     h.cookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.secureCookies,
		SameSite: http.SameSiteStrictMode,
	})
}

// metaFrom records who asked. Behind a proxy RemoteAddr is the proxy; the
// gateway lesson will switch this to a trusted X-Forwarded-For.
func metaFrom(r *http.Request) service.Meta {
	var m service.Meta
	if ua := r.UserAgent(); ua != "" {
		m.UserAgent = &ua
	}
	if ap, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		ip := ap.Addr()
		m.IP = &ip
	}
	return m
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(refreshCookie)
	if err != nil || c.Value == "" {
		writeError(w, http.StatusUnauthorized, "invalid_refresh", "invalid refresh token")
		return
	}

	u, newRaw, err := h.service.Refresh(r.Context(), c.Value, metaFrom(r))
	if errors.Is(err, service.ErrInvalidRefresh) {
		h.clearRefreshCookie(w)
		writeError(w, http.StatusUnauthorized, "invalid_refresh", "invalid refresh token")
		return
	}
	if err != nil {
		slog.Error("refresh", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	access, err := h.tokens.Issue(u.ID, u.Role)
	if err != nil {
		slog.Error("issue token", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	h.setRefreshCookie(w, newRaw)
	writeJSON(w, http.StatusOK, LoginResponse{
		AccessToken: access,
		TokenType:   "Bearer",
		ExpiresIn:   int(token.AccessTTL.Seconds()),
		User:        toUserResponse(u),
	})
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(refreshCookie); err == nil && c.Value != "" {
		if err := h.service.Logout(r.Context(), c.Value); err != nil {
			slog.Error("logout", "error", err)
			writeError(w, http.StatusInternalServerError, "internal", "internal error")
			return
		}
	}
	// If the caller also presents a still-valid access token, deny its jti so
	// logout takes effect immediately instead of in up to 15 minutes. Best
	// effort: the refresh family is already revoked, so failure is not fatal.
	if raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if claims, err := h.tokens.Verify(raw); err == nil && claims.ExpiresAt != nil {
			if err := h.denylist.Deny(r.Context(), claims.ID, time.Until(claims.ExpiresAt.Time)); err != nil {
				slog.Error("deny access token", "error", err)
			}
		}
	}

	h.clearRefreshCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

// Routes are relative: main mounts them under /auth.
func (h *Handler) Routes() http.Handler {
	r := chi.NewRouter()
	// Per-IP limits. Register and login cost an argon2 hash per call, so they
	// are also a CPU-exhaustion target, not just a guessing target.
	r.With(RateLimit(h.limiter, "register:ip", 10, time.Minute, h.clientIP)).Post("/register", h.registerUser)
	r.With(RateLimit(h.limiter, "login:ip", 20, time.Minute, h.clientIP)).Post("/login", h.loginUser)
	r.With(RateLimit(h.limiter, "refresh:ip", 30, time.Minute, h.clientIP)).Post("/refresh", h.refresh)
	r.Post("/logout", h.logout)
	r.With(RequireAuth(h.tokens, h.denylist)).Get("/me", h.me)
	if h.partners != nil {
		h.partnerRoutes(r)
	}
	if h.google != nil {
		r.With(RateLimit(h.limiter, "google:ip", 20, time.Minute, h.clientIP)).Get("/google/login", h.googleLogin)
		r.With(RateLimit(h.limiter, "google:ip", 20, time.Minute, h.clientIP)).Get("/google/callback", h.googleCallback)
	}
	return r
}

type LoginResponse struct {
	// Token fields are omitted when empty: register falls back to a user-only
	// body if the session could not be started.
	AccessToken string       `json:"access_token,omitempty"`
	TokenType   string       `json:"token_type,omitempty"`
	ExpiresIn   int          `json:"expires_in,omitempty"` // seconds
	User        UserResponse `json:"user"`
}

// me returns the identity proven by the verified token (no database hit).
func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	c, ok := ClaimsFrom(r.Context())
	if !ok { // RequireAuth guarantees this; defensive against misrouting
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         c.Subject,
		"role":       c.Role,
		"expires_at": c.ExpiresAt.Time,
	})
}

type RegisterUserRequest struct {
	Email    string `json:"email"`
	Name     string `json:"name"`
	Password string `json:"password"`
}

type LoginUserRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// UserResponse is the ONLY shape of a user that leaves the service. It is a
// separate type so a future column (like password_hash) can never leak by
// being added to db.User.
type UserResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func toUserResponse(u db.User) UserResponse {
	return UserResponse{
		ID:        u.ID.String(),
		Email:     u.Email,
		Name:      u.Name,
		Role:      u.Role,
		CreatedAt: u.CreatedAt,
	}
}

// decodeJSON reads exactly one JSON object into dst with the standard
// hardening. It writes the error response itself and returns false on failure.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body exceeds 1 MB")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid request body")
		return false
	}

	// Reject a second JSON object or trailing non-whitespace data.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must contain only one JSON object")
		return false
	}
	return true
}

func validEmail(s string) bool {
	if s == "" || len(s) > 254 {
		return false
	}
	a, err := mail.ParseAddress(s)
	// ParseAddress accepts "Name <a@b.c>"; require the bare address only.
	return err == nil && a.Address == s
}

func (h *Handler) registerUser(w http.ResponseWriter, r *http.Request) {
	var req RegisterUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	req.Email = strings.TrimSpace(req.Email)
	req.Name = strings.TrimSpace(req.Name)

	var problems []string
	if !validEmail(req.Email) {
		problems = append(problems, "email is invalid")
	}
	if n := utf8.RuneCountInString(req.Name); n < 1 || n > 100 {
		problems = append(problems, "name must be 1 to 100 characters")
	}
	// Upper bound matters: argon2 cost is paid per request, so unbounded
	// passwords would be a cheap denial-of-service lever.
	if len(req.Password) < 8 || len(req.Password) > 128 {
		problems = append(problems, "password must be 8 to 128 bytes")
	}
	if len(problems) > 0 {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", strings.Join(problems, ", "))
		return
	}

	u, err := h.service.Register(r.Context(), req.Email, req.Name, req.Password)
	if errors.Is(err, service.ErrEmailTaken) {
		writeError(w, http.StatusConflict, "email_taken", "email already registered")
		return
	}
	if err != nil {
		slog.Error("register user", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	// Sign the new user in. The account already exists, so a session failure
	// must NOT turn this into a 500 (a retry would only get 409): log it and
	// return 201 with the user but no tokens; the client falls back to /login.
	resp, err := h.startSession(w, r, u)
	if err != nil {
		slog.Error("start session after register", "error", err)
		resp = LoginResponse{User: toUserResponse(u)}
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Handler) loginUser(w http.ResponseWriter, r *http.Request) {
	var req LoginUserRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	req.Email = strings.TrimSpace(req.Email)

	// Anything that cannot possibly be a valid login gets the SAME answer as a
	// wrong password. Login must not reveal the password policy or which
	// inputs are "almost" right.
	if !validEmail(req.Email) || req.Password == "" || len(req.Password) > 128 {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
		return
	}

	// Per-account limit stops many IPs from hammering one account. Keyed by
	// email only (lowercased: emails are case-insensitive). Trade-off: an
	// attacker can lock a victim out for 15 minutes; we accept that.
	if ok, retry := allow(r.Context(), h.limiter, "rl:login:acct:"+strings.ToLower(req.Email), 5, 15*time.Minute); !ok {
		tooManyRequests(w, retry)
		return
	}

	u, err := h.service.Login(r.Context(), req.Email, req.Password)
	if errors.Is(err, service.ErrInvalidCredentials) {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid email or password")
		return
	}
	if err != nil {
		slog.Error("login user", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}

	resp, err := h.startSession(w, r, u)
	if err != nil {
		slog.Error("start session", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// startSession is the ONE place a login becomes a session: it mints the access
// token, starts a new refresh-token family and sets the cookie. Password
// login, registration and Google login all go through it.
func (h *Handler) startSession(w http.ResponseWriter, r *http.Request, u db.User) (LoginResponse, error) {
	access, err := h.tokens.Issue(u.ID, u.Role)
	if err != nil {
		return LoginResponse{}, fmt.Errorf("issue access token: %w", err)
	}
	rawRefresh, err := h.service.IssueRefresh(r.Context(), u.ID, metaFrom(r))
	if err != nil {
		return LoginResponse{}, fmt.Errorf("issue refresh token: %w", err)
	}
	h.setRefreshCookie(w, rawRefresh)
	return LoginResponse{
		AccessToken: access,
		TokenType:   "Bearer",
		ExpiresIn:   int(token.AccessTTL.Seconds()),
		User:        toUserResponse(u),
	}, nil
}

func cookiePathOrDefault(p string) string {
	if p == "" {
		return "/auth"
	}
	return p
}
