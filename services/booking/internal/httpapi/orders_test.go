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
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/booking/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/booking/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

type fake struct {
	gotReserve reservation.ReserveParams
	reserveErr error
	cancelErr  error
	getErr     error
}

func (f *fake) Reserve(_ context.Context, p reservation.ReserveParams) (reservation.Order, error) {
	f.gotReserve = p
	return reservation.Order{ID: uuid.New(), ShowID: p.ShowID, Status: "pending",
		TotalPaise: 1000, ExpiresAt: time.Now().Add(time.Minute), SeatIDs: p.SeatIDs}, f.reserveErr
}
func (f *fake) Get(context.Context, uuid.UUID, uuid.UUID) (reservation.Order, error) {
	return reservation.Order{ID: uuid.New(), Status: "pending"}, f.getErr
}
func (f *fake) Cancel(context.Context, uuid.UUID, uuid.UUID) error { return f.cancelErr }
func (f *fake) ListSeats(context.Context, uuid.UUID) ([]reservation.Seat, error) {
	return []reservation.Seat{{ID: uuid.New(), Label: "A1", PricePaise: 500, Status: "available"}}, nil
}

func (f *fake) BeginPayment(context.Context, uuid.UUID, uuid.UUID, time.Duration) (reservation.Order, error) {
	return reservation.Order{}, nil
}
func (f *fake) Confirm(context.Context, uuid.UUID) (reservation.Order, error) {
	return reservation.Order{}, nil
}
func (f *fake) ListByUser(context.Context, uuid.UUID, *time.Time, *uuid.UUID, int32) ([]reservation.OrderSummary, error) {
	return nil, nil
}

type env struct {
	srv   http.Handler
	f     *fake
	priv  ed25519.PrivateKey
	user  uuid.UUID
	token string
}

func sign(t *testing.T, sub string, exp time.Time, method jwt.SigningMethod, key any) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, jwt.MapClaims{"sub": sub, "role": "user", "exp": exp.Unix()}).SignedString(key)
	require.NoError(t, err)
	return s
}

func newEnv(t *testing.T) *env {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	v, err := jwtverify.New(base64.StdEncoding.EncodeToString(pub))
	require.NoError(t, err)
	f := &fake{}
	user := uuid.New()
	return &env{
		srv:   httpapi.New(httpapi.Deps{Reservations: f, Verifier: v, HoldFor: 10 * time.Minute}).Routes(),
		f:     f,
		priv:  priv,
		user:  user,
		token: sign(t, user.String(), time.Now().Add(time.Hour), jwt.SigningMethodEdDSA, priv),
	}
}

func (e *env) do(method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

func (e *env) authed(key string) map[string]string {
	h := map[string]string{"Authorization": "Bearer " + e.token}
	if key != "" {
		h["Idempotency-Key"] = key
	}
	return h
}

func bearer(tok, key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + tok, "Idempotency-Key": key}
}

func body(show uuid.UUID, seats ...uuid.UUID) string {
	s := `{"show_id":"` + show.String() + `","seat_ids":[`
	for i, id := range seats {
		if i > 0 {
			s += ","
		}
		s += `"` + id.String() + `"`
	}
	return s + `]}`
}

func TestAuth_Rejections(t *testing.T) {
	e := newEnv(t)
	b := body(uuid.New(), uuid.New())

	require.Equal(t, 401, e.do("POST", "/orders", b, map[string]string{"Idempotency-Key": "k"}).Code, "no token")
	require.Equal(t, 401, e.do("POST", "/orders", b, bearer("junk", "k")).Code)

	expired := sign(t, e.user.String(), time.Now().Add(-time.Minute), jwt.SigningMethodEdDSA, e.priv)
	require.Equal(t, 401, e.do("POST", "/orders", b, bearer(expired, "k")).Code)

	// A token signed with someone else's key must not verify.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	forged := sign(t, e.user.String(), time.Now().Add(time.Hour), jwt.SigningMethodEdDSA, otherPriv)
	require.Equal(t, 401, e.do("POST", "/orders", b, bearer(forged, "k")).Code)

	// alg=none must be refused.
	none := sign(t, e.user.String(), time.Now().Add(time.Hour), jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType)
	require.Equal(t, 401, e.do("POST", "/orders", b, bearer(none, "k")).Code)
}

func TestCreateOrder_RequiresIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	require.Equal(t, 400, e.do("POST", "/orders", body(uuid.New(), uuid.New()), e.authed("")).Code)
	require.Equal(t, 400, e.do("POST", "/orders", body(uuid.New(), uuid.New()), e.authed(strings.Repeat("x", 129))).Code)
}

func TestCreateOrder_BadBodies(t *testing.T) {
	e := newEnv(t)
	for name, b := range map[string]string{
		"not json":      `nope`,
		"unknown field": `{"show_id":"` + uuid.NewString() + `","seat_ids":[],"user_id":"x"}`,
		"bad uuid":      `{"show_id":"zzz","seat_ids":[]}`,
	} {
		require.Equal(t, 400, e.do("POST", "/orders", b, e.authed("k")).Code, name)
	}
}

func TestCreateOrder_UserComesFromTokenNotBody(t *testing.T) {
	e := newEnv(t)
	show, seat := uuid.New(), uuid.New()
	rec := e.do("POST", "/orders", body(show, seat), e.authed("key-1"))
	require.Equal(t, 201, rec.Code, rec.Body.String())
	require.Equal(t, e.user, e.f.gotReserve.UserID)
	require.Equal(t, show, e.f.gotReserve.ShowID)
	require.Equal(t, "key-1", e.f.gotReserve.IdempotencyKey)
	require.Equal(t, 10*time.Minute, e.f.gotReserve.HoldFor)
	require.Contains(t, rec.Body.String(), `"total_paise":1000`)
}

func TestCreateOrder_ErrorMapping(t *testing.T) {
	e := newEnv(t)
	for err, want := range map[error]int{
		reservation.ErrInvalidRequest:      400,
		reservation.ErrSeatsUnavailable:    409,
		reservation.ErrIdempotencyConflict: 422,
		context.DeadlineExceeded:           500,
	} {
		e.f.reserveErr = err
		rec := e.do("POST", "/orders", body(uuid.New(), uuid.New()), e.authed("k"))
		require.Equal(t, want, rec.Code, err.Error())
		if want == 500 {
			require.NotContains(t, rec.Body.String(), "deadline", "internal errors must not leak")
		}
	}
}

func TestGetAndCancel(t *testing.T) {
	e := newEnv(t)
	id := uuid.NewString()

	require.Equal(t, 200, e.do("GET", "/orders/"+id, "", e.authed("")).Code)
	require.Equal(t, 404, e.do("GET", "/orders/not-a-uuid", "", e.authed("")).Code)
	require.Equal(t, 401, e.do("GET", "/orders/"+id, "", nil).Code)

	e.f.getErr = reservation.ErrOrderNotFound
	require.Equal(t, 404, e.do("GET", "/orders/"+id, "", e.authed("")).Code)

	require.Equal(t, 204, e.do("POST", "/orders/"+id+"/cancel", "", e.authed("")).Code)
	e.f.cancelErr = reservation.ErrNotCancellable
	require.Equal(t, 409, e.do("POST", "/orders/"+id+"/cancel", "", e.authed("")).Code)
	e.f.cancelErr = reservation.ErrOrderNotFound
	require.Equal(t, 404, e.do("POST", "/orders/"+id+"/cancel", "", e.authed("")).Code)
}

func TestSeatMapIsPublic(t *testing.T) {
	rec := newEnv(t).do("GET", "/shows/"+uuid.NewString()+"/seats", "", nil)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"label":"A1"`)
}
