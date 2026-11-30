package httpapi_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/booking/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/booking/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/booking/internal/provision"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

type fakeProvisioner struct {
	err   error
	calls []uuid.UUID
}

func (f *fakeProvisioner) Ensure(_ context.Context, id uuid.UUID) error {
	f.calls = append(f.calls, id)
	return f.err
}

func TestProvisionerErrorsMapToHTTP(t *testing.T) {
	e := newEnv(t)
	fp := &fakeProvisioner{}
	v, err := jwtverify.New(base64.StdEncoding.EncodeToString(e.priv.Public().(ed25519.PublicKey)))
	require.NoError(t, err)
	h := httpapi.New(httpapi.Deps{Provisioner: fp, Reservations: e.f, Verifier: v, HoldFor: time.Minute}).Routes()

	show := uuid.New()
	orderBody := body(show, uuid.New())
	do := func(method, path, b string, hdr map[string]string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		if b != "" {
			req = httptest.NewRequest(method, path, strings.NewReader(b))
		}
		for k, val := range hdr {
			req.Header.Set(k, val)
		}
		h.ServeHTTP(rec, req)
		return rec
	}

	// Happy path: the show id is provisioned before the order is created.
	rec := do("POST", "/orders", orderBody, e.authed("k1"))
	require.Equal(t, 201, rec.Code, rec.Body.String())
	require.Equal(t, []uuid.UUID{show}, fp.calls)

	// Unknown show: 404 on both the order and the public seat map.
	fp.err = provision.ErrShowNotFound
	require.Equal(t, 404, do("POST", "/orders", orderBody, e.authed("k2")).Code)
	require.Equal(t, 404, do("GET", "/shows/"+show.String()+"/seats", "", nil).Code)

	// Catalog down: 503 with Retry-After, not a 500, and no detail leaked.
	fp.err = provision.ErrCatalogUnavailable
	rec = do("GET", "/shows/"+show.String()+"/seats", "", nil)
	require.Equal(t, 503, rec.Code)
	require.Equal(t, "2", rec.Header().Get("Retry-After"))
	require.NotContains(t, rec.Body.String(), "connection")

	// Anything else: generic 500.
	fp.err = context.DeadlineExceeded
	rec = do("POST", "/orders", orderBody, e.authed("k3"))
	require.Equal(t, 500, rec.Code)
	require.NotContains(t, rec.Body.String(), "deadline")
}

// A catalog stand-in for the end-to-end test below.
type stubCatalog struct{ detail provision.Detail }

func (s stubCatalog) FetchShow(_ context.Context, id uuid.UUID) (provision.Detail, error) {
	d := s.detail
	d.ID = id
	return d, nil
}

// The whole path against a real database: unknown show -> seat map provisions
// it from catalog -> a user books a seat on it.
func TestE2E_ShowIsProvisionedOnFirstView(t *testing.T) {
	pool(t)
	v, err := jwtverify.New(base64.StdEncoding.EncodeToString(keyPub))
	require.NoError(t, err)
	cat := stubCatalog{provision.Detail{
		EventID: uuid.New(), VenueName: "PVR", Screen: "Audi 1", StartsAt: time.Now().Add(time.Hour),
		Layout: []provision.LayoutRow{{Row: "A", Seats: 3, Tier: "prime"}, {Row: "B", Seats: 2, Tier: "recliner"}},
		Prices: map[string]int32{"prime": 25000, "recliner": 60000},
	}}
	h := httpapi.New(httpapi.Deps{
		Provisioner:  provision.New(pool(t), cat),
		Reservations: reservation.NewStore(pool(t)), Verifier: v, HoldFor: time.Minute,
	}).Routes()

	show := uuid.New() // exists nowhere in booking yet
	rec := call(h, "GET", "/shows/"+show.String()+"/seats", "", "", "")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var out struct {
		Seats []struct {
			ID         uuid.UUID `json:"id"`
			Label      string    `json:"label"`
			Tier       string    `json:"tier"`
			PricePaise int       `json:"price_paise"`
			Status     string    `json:"status"`
		} `json:"seats"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Seats, 5)

	byLabel := map[string]int{}
	for i, s := range out.Seats {
		byLabel[s.Label] = i
		require.Equal(t, "available", s.Status)
	}
	require.Equal(t, "prime", out.Seats[byLabel["A1"]].Tier)
	require.Equal(t, 60000, out.Seats[byLabel["B2"]].PricePaise)

	user := uuid.New()
	a1, b1 := out.Seats[byLabel["A1"]].ID, out.Seats[byLabel["B1"]].ID
	rec = call(h, "POST", "/orders", body(show, a1, b1), tokenFor(t, user), "key-1")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"total_paise":85000`, "25000 prime + 60000 recliner")
}
