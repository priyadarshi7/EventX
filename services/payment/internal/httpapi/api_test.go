package httpapi_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/payment/internal/db"
	"github.com/priyadarshi7/eventx/services/payment/internal/httpapi"
	"github.com/priyadarshi7/eventx/services/payment/internal/jwtverify"
	"github.com/priyadarshi7/eventx/services/payment/internal/provider"
	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

type fakePayments struct {
	createErr, getErr, verifyErr, webhookErr error
	payment                                  db.Payment
	gotUser                                  uuid.UUID
	gotOrder                                 uuid.UUID
	webhookID                                string
	webhookBody                              []byte
	webhookCalls                             int
	captured                                 []int64
	failed                                   int
}

func (f *fakePayments) Create(_ context.Context, u, o uuid.UUID) (db.Payment, error) {
	f.gotUser, f.gotOrder = u, o
	return f.payment, f.createErr
}
func (f *fakePayments) Get(_ context.Context, u, _ uuid.UUID) (db.Payment, error) {
	f.gotUser = u
	return f.payment, f.getErr
}
func (f *fakePayments) Verify(_ context.Context, _, _ uuid.UUID, _, _ string) (db.Payment, error) {
	return f.payment, f.verifyErr
}
func (f *fakePayments) OnCaptured(_ context.Context, _, _ string, amount int64) error {
	f.captured = append(f.captured, amount)
	return nil
}
func (f *fakePayments) OnFailed(context.Context, string, string) error { f.failed++; return nil }
func (f *fakePayments) HandleWebhook(_ context.Context, id string, body []byte) error {
	f.webhookCalls++
	f.webhookID, f.webhookBody = id, body
	return f.webhookErr
}

type env struct {
	h     http.Handler
	f     *fakePayments
	gw    *provider.Mock
	user  uuid.UUID
	token string
}

func newEnv(t *testing.T, withMock bool) *env {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	v, err := jwtverify.New(base64.StdEncoding.EncodeToString(pub))
	require.NoError(t, err)
	user := uuid.New()
	tok, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{"sub": user.String(), "role": "user", "exp": time.Now().Add(time.Hour).Unix()}).SignedString(priv)
	require.NoError(t, err)
	gw := provider.NewMock("s")
	f := &fakePayments{payment: db.Payment{ID: uuid.New(), OrderID: uuid.New(), Status: "created", AmountPaise: 5000, Currency: "INR", Provider: "mock", ProviderOrderID: "order_mock_1", CreatedAt: time.Now()}}
	d := httpapi.Deps{Payments: f, Gateway: gw, Verifier: v}
	if withMock {
		d.Mock = gw
	}
	return &env{h: httpapi.New(d).Routes(), f: f, gw: gw, user: user, token: tok}
}

func (e *env) do(method, path, body, token string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestEveryPaymentRouteNeedsALogin(t *testing.T) {
	e := newEnv(t, true)
	id := e.f.payment.ID.String()
	for _, c := range [][2]string{{"POST", "/payments"}, {"GET", "/payments/" + id}, {"POST", "/payments/" + id + "/verify"}, {"POST", "/payments/" + id + "/mock-pay"}} {
		require.Equal(t, 401, e.do(c[0], c[1], `{}`, "", nil).Code, c[0]+" "+c[1])
		require.Equal(t, 401, e.do(c[0], c[1], `{}`, "garbage", nil).Code)
	}
}

func TestCreate_PassesTheTokenUserNotAnythingFromTheBody(t *testing.T) {
	e := newEnv(t, false)
	order := uuid.New()
	rec := e.do("POST", "/payments", `{"order_id":"`+order.String()+`"}`, e.token, nil)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Equal(t, e.user, e.f.gotUser, "the payer is whoever the token says")
	require.Equal(t, order, e.f.gotOrder)

	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "mock_key", got["key_id"], "the browser gets the PUBLIC key id")
	for _, secret := range []string{"provider_payment_id", "refund_id", "user_id", "last_error"} {
		require.NotContains(t, got, secret)
	}

	// An attempt to name the amount or the payer is refused, not silently ignored.
	require.Equal(t, 400, e.do("POST", "/payments", `{"order_id":"`+order.String()+`","amount_paise":1}`, e.token, nil).Code)
	require.Equal(t, 400, e.do("POST", "/payments", `{"order_id":"`+order.String()+`","user_id":"`+uuid.NewString()+`"}`, e.token, nil).Code)
	require.Equal(t, 400, e.do("POST", "/payments", `{}`, e.token, nil).Code)
	require.Equal(t, 400, e.do("POST", "/payments", `not json`, e.token, nil).Code)
}

func TestErrorsMapToTheRightStatus(t *testing.T) {
	e := newEnv(t, false)
	body := `{"order_id":"` + uuid.NewString() + `"}`
	for err, want := range map[error]int{
		service.ErrOrderNotFound:  404,
		service.ErrHoldExpired:    409,
		service.ErrAlreadyPaid:    409,
		service.ErrGatewayFailure: 502,
		errors.New("boom"):        503,
	} {
		e.f.createErr = err
		rec := e.do("POST", "/payments", body, e.token, nil)
		require.Equal(t, want, rec.Code, err.Error())
		require.NotContains(t, rec.Body.String(), "boom", "internals are never shown")
	}
	e.f.createErr = nil
	e.f.getErr = service.ErrNotFound
	require.Equal(t, 404, e.do("GET", "/payments/"+uuid.NewString(), "", e.token, nil).Code, "another user's payment")
	require.Equal(t, 404, e.do("GET", "/payments/nope", "", e.token, nil).Code)
	e.f.verifyErr = service.ErrBadSignature
	require.Equal(t, 400, e.do("POST", "/payments/"+uuid.NewString()+"/verify", `{"provider_payment_id":"p","signature":"s"}`, e.token, nil).Code)
	require.Equal(t, 400, e.do("POST", "/payments/"+uuid.NewString()+"/verify", `{"signature":"s"}`, e.token, nil).Code)
}

func TestGetIsNeverCached(t *testing.T) {
	e := newEnv(t, false)
	require.Equal(t, "no-store", e.do("GET", "/payments/"+e.f.payment.ID.String(), "", e.token, nil).Header().Get("Cache-Control"))
}

func TestWebhook_RejectsAnythingNotSignedByTheGateway(t *testing.T) {
	e := newEnv(t, false)
	body := `{"event":"payment.captured"}`
	require.Equal(t, 401, e.do("POST", "/webhooks/razorpay", body, "", nil).Code, "no signature")
	require.Equal(t, 401, e.do("POST", "/webhooks/razorpay", body, "", map[string]string{"X-Razorpay-Signature": "deadbeef"}).Code, "forged signature")
	// A user's JWT is not a webhook credential either.
	require.Equal(t, 401, e.do("POST", "/webhooks/razorpay", body, e.token, nil).Code)
	require.Zero(t, e.f.webhookCalls, "nothing unsigned ever reaches the settlement code")
}

func TestWebhook_VerifiedBodyIsPassedOnByteForByte(t *testing.T) {
	e := newEnv(t, false)
	body := `{"event":"payment.captured",  "payload":{ }}` // odd spacing on purpose
	sig := e.gw.SignWebhook([]byte(body))
	rec := e.do("POST", "/webhooks/razorpay", body, "", map[string]string{"X-Razorpay-Signature": sig, "X-Razorpay-Event-Id": "evt_1"})
	require.Equal(t, 200, rec.Code)
	require.Equal(t, "evt_1", e.f.webhookID)
	require.Equal(t, body, string(e.f.webhookBody), "the exact bytes that were signed")

	// A processing failure answers 500 so the gateway retries; a malformed signed body answers 400 (retrying is pointless).
	e.f.webhookErr = errors.New("db down")
	require.Equal(t, 500, e.do("POST", "/webhooks/razorpay", body, "", map[string]string{"X-Razorpay-Signature": sig}).Code)
	e.f.webhookErr = service.ErrBadWebhook
	require.Equal(t, 400, e.do("POST", "/webhooks/razorpay", body, "", map[string]string{"X-Razorpay-Signature": sig}).Code)
}

func TestMockPay_OnlyExistsInDevelopment(t *testing.T) {
	prod := newEnv(t, false)
	require.Equal(t, 404, prod.do("POST", "/payments/"+prod.f.payment.ID.String()+"/mock-pay", `{"outcome":"success"}`, prod.token, nil).Code, "the route is not even mounted")

	dev := newEnv(t, true)
	order, err := dev.gw.CreateOrder(context.Background(), 5000, "INR", "r")
	require.NoError(t, err)
	dev.f.payment.ProviderOrderID = order
	path := "/payments/" + dev.f.payment.ID.String() + "/mock-pay"

	require.Equal(t, 400, dev.do("POST", path, `{"outcome":"maybe"}`, dev.token, nil).Code)
	require.Equal(t, 200, dev.do("POST", path, `{"outcome":"success"}`, dev.token, nil).Code)
	require.Equal(t, []int64{5000}, dev.f.captured, "goes through the same settlement entry as a webhook")
	require.Equal(t, 200, dev.do("POST", path, `{"outcome":"fail"}`, dev.token, nil).Code)
	require.Equal(t, 1, dev.f.failed)

	dev.f.payment.Status = "confirmed"
	require.Equal(t, 409, dev.do("POST", path, `{"outcome":"success"}`, dev.token, nil).Code, "a settled payment cannot be paid again")
}
