package httpapi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/catalog/internal/jwtverify"
)

// stubStore embeds the interface (nil): any method not defined here panics,
// which would show a handler reaching the store when it must not. The writes
// counter proves refused requests never reach it.
type stubStore struct {
	httpapi.FullStore
	writes int
}

func (s *stubStore) GetEvent(context.Context, uuid.UUID) (db.Event, error) {
	return db.Event{}, pgx.ErrNoRows
}
func (s *stubStore) GetVenue(context.Context, uuid.UUID) (db.Venue, error) {
	return db.Venue{}, pgx.ErrNoRows
}
func (s *stubStore) ListCities(context.Context) ([]db.City, error) { return nil, nil }
func (s *stubStore) ListUpcomingShows(context.Context, uuid.UUID) ([]db.ListUpcomingShowsRow, error) {
	return nil, nil
}
func (s *stubStore) GetScreen(_ context.Context, id uuid.UUID) (db.Screen, error) {
	return db.Screen{ID: id, Layout: []byte(`[{"row":"A","seats":5,"tier":"prime"}]`)}, nil
}
func (s *stubStore) CreateEvent(context.Context, db.CreateEventParams) (db.Event, error) {
	s.writes++
	return db.Event{ID: uuid.New()}, nil
}
func (s *stubStore) DeleteEvent(context.Context, db.DeleteEventParams) (int64, error) {
	s.writes++
	return 1, nil
}
func (s *stubStore) ListEventImages(context.Context, uuid.UUID) ([]db.EventImage, error) {
	return nil, nil // read before a delete, to know which files go with the event
}
func (s *stubStore) CreateCity(context.Context, db.CreateCityParams) (db.City, error) {
	s.writes++
	return db.City{}, nil
}
func (s *stubStore) CreateVenue(context.Context, db.CreateVenueParams) (db.Venue, error) {
	s.writes++
	return db.Venue{}, nil
}
func (s *stubStore) CreateScreen(context.Context, db.CreateScreenParams) (db.Screen, error) {
	s.writes++
	return db.Screen{}, nil
}
func (s *stubStore) CreateShow(context.Context, db.CreateShowParams) (db.CreateShowRow, error) {
	s.writes++
	return db.CreateShowRow{}, nil
}

type keys struct {
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

func newKeys(t *testing.T) keys {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return keys{pub, priv}
}

func (k keys) auth(t *testing.T) httpapi.Auth {
	v, err := jwtverify.New(base64.StdEncoding.EncodeToString(k.pub))
	require.NoError(t, err)
	return httpapi.NewAuth(v)
}

func (k keys) token(t *testing.T, user uuid.UUID, role string, exp time.Time) string {
	s, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"sub": user.String(), "role": role, "exp": exp.Unix()}).SignedString(k.priv)
	require.NoError(t, err)
	return s
}

func request(h http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRoleGating(t *testing.T) {
	k := newKeys(t)
	other := newKeys(t)
	store := &stubStore{}
	srv := httpapi.NewRouter(store, k.auth(t))
	hour := time.Now().Add(time.Hour)

	admin := k.token(t, uuid.New(), "admin", hour)
	partner := k.token(t, uuid.New(), "partner", hour)
	user := k.token(t, uuid.New(), "user", hour)
	expired := k.token(t, uuid.New(), "admin", time.Now().Add(-time.Minute))
	forged := other.token(t, uuid.New(), "admin", hour)

	id := uuid.NewString()
	concert := `{"title":"T","category":"concert","language":"en","duration_minutes":90}`
	movie := `{"title":"T","category":"movie","language":"en","duration_minutes":90}`
	city := `{"name":"Goa","state":"Goa"}`
	venue := `{"name":"V","city_id":"` + uuid.NewString() + `","address":"A"}`
	screen := `{"name":"Audi 1","layout":[{"row":"A","seats":5,"tier":"prime"}]}`
	show := `{"screen_id":"` + uuid.NewString() + `","starts_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) +
		`","language":"Hindi","format":"2d","prices":{"prime":25000}}`

	type route struct{ method, path, body string }
	partnerRoutes := []route{
		{"POST", "/events/", concert},
		{"DELETE", "/events/" + id, ""},
		{"POST", "/venues/", venue},
		{"POST", "/venues/" + id + "/screens", screen},
		{"POST", "/events/" + id + "/shows", show},
	}
	adminOnly := []route{{"POST", "/cities/", city}}
	all := append(append([]route{}, partnerRoutes...), adminOnly...)

	// Nobody unauthenticated, nobody with a bad token, and plain users never write.
	for _, w := range all {
		name := w.method + " " + w.path
		require.Equal(t, 401, request(srv, w.method, w.path, w.body, "").Code, name+" no token")
		require.Equal(t, 401, request(srv, w.method, w.path, w.body, "junk").Code, name+" junk")
		require.Equal(t, 401, request(srv, w.method, w.path, w.body, expired).Code, name+" expired")
		require.Equal(t, 401, request(srv, w.method, w.path, w.body, forged).Code, name+" forged")
		require.Equal(t, 403, request(srv, w.method, w.path, w.body, user).Code, name+" user")
	}
	// Partners may not manage cities, and may not add movies.
	for _, w := range adminOnly {
		require.Equal(t, 403, request(srv, w.method, w.path, w.body, partner).Code, "partner on "+w.path)
	}
	require.Equal(t, 403, request(srv, "POST", "/events/", movie, partner).Code, "partner adding a movie")
	require.Zero(t, store.writes, "no refused request may reach the store")

	for _, w := range partnerRoutes {
		for _, tok := range []string{partner, admin} {
			code := request(srv, w.method, w.path, w.body, tok).Code
			require.Contains(t, []int{201, 204}, code, w.method+" "+w.path)
		}
	}
	require.Equal(t, 201, request(srv, "POST", "/cities/", city, admin).Code)
	require.Equal(t, 201, request(srv, "POST", "/events/", movie, admin).Code, "admin may add movies")

	// Reads stay public.
	require.Equal(t, 404, request(srv, "GET", "/events/"+id, "", "").Code)
	require.Equal(t, 200, request(srv, "GET", "/events/"+id+"/shows", "", "").Code)
	require.Equal(t, 404, request(srv, "GET", "/venues/"+id, "", "").Code)
	require.Equal(t, 200, request(srv, "GET", "/cities/", "", "").Code)
}
