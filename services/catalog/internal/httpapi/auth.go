package httpapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/catalog/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/catalog/internal/media"
)

const (
	RoleAdmin   = "admin"
	RolePartner = "partner"
)

type TokenVerifier interface {
	Verify(string) (jwtverify.Claims, error)
}

// Middleware is the shape chi expects from r.With / r.Use.
type Middleware = func(http.Handler) http.Handler

type principalKey struct{}

// RequireRoles: 401 if the bearer token is missing/invalid/expired, 403 if it
// is valid but its role is not one of roles. On success the verified claims
// are stored in the request context for ownership checks. The role comes from
// the signed token, so it can be up to one access-token life (15 min) stale
// after a demotion (known, accepted).
func RequireRoles(v TokenVerifier, roles ...string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || raw == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}
			c, err := v.Verify(raw)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid token")
				return
			}
			if !slices.Contains(roles, c.Role) {
				writeError(w, http.StatusForbidden, "forbidden", "insufficient role")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, c)))
		})
	}
}

func noAuth(next http.Handler) http.Handler { return next }

// callerRole is the authenticated role, or "" when there is none.
func callerRole(ctx context.Context) string {
	c, _ := ctx.Value(principalKey{}).(jwtverify.Claims)
	return c.Role
}

// callerID is the authenticated user, or nil when there is none.
func callerID(ctx context.Context) *uuid.UUID {
	c, ok := ctx.Value(principalKey{}).(jwtverify.Claims)
	if !ok {
		return nil
	}
	id := c.UserID
	return &id
}

// ownerScope turns the caller into the "owner" query filter:
//   - admin           -> nil  (no restriction)
//   - anyone else     -> their own id (only their rows match)
//   - no principal    -> uuid.Nil (matches nothing: fail closed)
func ownerScope(ctx context.Context) *uuid.UUID {
	c, ok := ctx.Value(principalKey{}).(jwtverify.Claims)
	if !ok {
		nobody := uuid.Nil
		return &nobody
	}
	if c.Role == RoleAdmin {
		return nil
	}
	id := c.UserID
	return &id
}

// Auth holds the permission levels the routes use.
type Auth struct {
	Partner Middleware // partner or admin: manage own venues, screens, shows, live events
	Admin   Middleware // admin only: cities, movies
}

func NewAuth(v TokenVerifier) Auth {
	return Auth{
		Partner: RequireRoles(v, RolePartner, RoleAdmin),
		Admin:   RequireRoles(v, RoleAdmin),
	}
}

// FullStore is everything the catalog API reads and writes.
type FullStore interface {
	Store
	CityStore
	VenueStore
	ShowStore
	HostingStore
	ReviewStore
	ImageStore
}

// Option changes how NewRouter assembles the API.
type Option func(*options)

type options struct {
	media        media.Store
	storageLimit int64
	refresher    Refresher
}

// Refresher is told when something the public sees about an event has changed, so a saved
// copy elsewhere (the website) can be dropped. It must not block.
type Refresher interface{ EventChanged(id uuid.UUID) }

// WithRefresher sends those changes to r.
func WithRefresher(r Refresher) Option { return func(o *options) { o.refresher = r } }

// WithMedia turns picture uploads on. Without it they answer 503.
func WithMedia(m media.Store) Option { return func(o *options) { o.media = m } }

// WithStorageLimit sets how many bytes of pictures one partner may store.
func WithStorageLimit(bytes int64) Option { return func(o *options) { o.storageLimit = bytes } }

// NewRouter assembles every catalog API route. Main and the tests both use it,
// so what is tested is what is deployed.
func NewRouter(store FullStore, a Auth, opts ...Option) http.Handler {
	o := options{storageLimit: DefaultStorageLimit}
	for _, set := range opts {
		set(&o)
	}
	images := NewImages(store, o.media).WithAuth(a.Partner)
	images.quota = o.storageLimit
	images.refresher = o.refresher
	events := New(store).WithAuth(a.Partner).WithImages(images)
	shows := NewShows(store).WithAuth(a.Partner)
	venues := NewVenues(store).WithAuth(a.Partner)
	hosting := NewHosting(store).WithAuth(a.Partner)
	reviews := NewReviews(store).WithAuth(a.Admin).WithImages(images)
	cities := NewCities(store).WithAuth(a.Admin)

	evRoutes := events.Routes()
	shows.Register(evRoutes)
	hosting.Register(evRoutes)
	images.Register(evRoutes)

	r := chi.NewRouter()
	r.Mount("/events", evRoutes)
	r.Mount("/cities", cities.Routes())
	r.Mount("/venues", venues.Routes())
	r.Get("/screens/{id}", venues.GetScreen)
	r.Mount("/shows", shows.Routes())
	r.Mount("/hosting-requests", hosting.Routes())
	r.Mount("/admin/reviews", reviews.Routes())
	return r
}
