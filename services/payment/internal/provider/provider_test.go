package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/payment/internal/provider"
)

// Known-answer vectors computed independently (Python hmac), so the test does not
// merely repeat the implementation back to itself.
const (
	checkoutSig = "52115a0d3400de9e86aade1f1b6eba9e8974604f4e267a9e9a16633a4c8dd2cb" // HMAC("secret", "order_1|pay_1")
	webhookSig  = "4673dd707ef4c41b987cb7fefe1583142dc702388c93145b7814b9ad3d3c183e" // HMAC("whsec", body)
)

func TestRazorpay_SignatureVerification(t *testing.T) {
	rz := provider.NewRazorpay("rzp_key", "secret", "whsec", "")

	require.True(t, rz.VerifyCheckout("order_1", "pay_1", checkoutSig))
	require.False(t, rz.VerifyCheckout("order_1", "pay_2", checkoutSig), "signature binds the payment id")
	require.False(t, rz.VerifyCheckout("order_2", "pay_1", checkoutSig), "and the order id")
	require.False(t, rz.VerifyCheckout("order_1", "pay_1", ""))
	require.False(t, rz.VerifyCheckout("order_1", "pay_1", checkoutSig[:10]))

	body := []byte(`{"event":"payment.captured"}`)
	require.True(t, rz.VerifyWebhook(body, webhookSig))
	require.False(t, rz.VerifyWebhook([]byte(`{"event":"payment.captured" }`), webhookSig), "one extra space and it no longer verifies: sign the RAW body")
	require.False(t, rz.VerifyWebhook(body, ""))
	require.False(t, provider.NewRazorpay("k", "secret", "", "").VerifyWebhook(body, webhookSig), "no webhook secret configured: refuse everything")
	require.Equal(t, "rzp_key", rz.PublicKey(), "only the key id is public")
}

// fakeRazorpay records what we send, so the test can check the wire format.
func fakeRazorpay(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *provider.Razorpay {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		require.True(t, ok, "basic auth is required")
		require.Equal(t, "rzp_key", user)
		require.Equal(t, "secret", pass)
		b, _ := io.ReadAll(r.Body)
		handler(w, r, b)
	}))
	t.Cleanup(srv.Close)
	return provider.NewRazorpay("rzp_key", "secret", "whsec", srv.URL)
}

func TestRazorpay_CreateOrderSendsIntegerPaise(t *testing.T) {
	rz := fakeRazorpay(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		require.Equal(t, "POST", r.Method)
		require.Equal(t, "/orders", r.URL.Path)
		var got map[string]any
		require.NoError(t, json.Unmarshal(body, &got))
		require.EqualValues(t, 180000, got["amount"], "paise, as an integer")
		require.Equal(t, "INR", got["currency"])
		require.Equal(t, "pay-123", got["receipt"])
		_, _ = w.Write([]byte(`{"id":"order_ABC","status":"created"}`))
	})
	id, err := rz.CreateOrder(context.Background(), 180000, "INR", "pay-123")
	require.NoError(t, err)
	require.Equal(t, "order_ABC", id)
}

func TestRazorpay_ErrorsCarryTheGatewaysReason(t *testing.T) {
	rz := fakeRazorpay(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"BAD_REQUEST_ERROR","description":"Order amount less than minimum amount allowed"}}`))
	})
	_, err := rz.CreateOrder(context.Background(), 1, "INR", "r")
	var he *provider.HTTPError
	require.True(t, errors.As(err, &he))
	require.Equal(t, 400, he.Status)
	require.Contains(t, he.Error(), "minimum amount")
}

func TestRazorpay_PaidForOrderFindsTheCapturedPayment(t *testing.T) {
	rz := fakeRazorpay(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
		require.Equal(t, "/orders/order_ABC/payments", r.URL.Path)
		_, _ = w.Write([]byte(`{"items":[{"id":"pay_failed","amount":500,"status":"failed"},{"id":"pay_ok","amount":500,"status":"captured"}]}`))
	})
	p, err := rz.PaidForOrder(context.Background(), "order_ABC")
	require.NoError(t, err)
	require.Equal(t, &provider.PaidPayment{ID: "pay_ok", AmountPaise: 500}, p, "a failed attempt is not a payment")

	none := fakeRazorpay(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		_, _ = w.Write([]byte(`{"items":[{"id":"pay_failed","amount":500,"status":"failed"}]}`))
	})
	p, err = none.PaidForOrder(context.Background(), "order_ABC")
	require.NoError(t, err)
	require.Nil(t, p)
}

func TestRazorpay_RefundAndTheAlreadyRefundedCase(t *testing.T) {
	calls := 0
	rz := fakeRazorpay(t, func(w http.ResponseWriter, r *http.Request, body []byte) {
		require.Equal(t, "/payments/pay_1/refund", r.URL.Path)
		var got map[string]any
		require.NoError(t, json.Unmarshal(body, &got))
		require.EqualValues(t, 500, got["amount"])
		calls++
		if calls == 1 {
			_, _ = w.Write([]byte(`{"id":"rfnd_1"}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"BAD_REQUEST_ERROR","description":"The payment has been fully refunded already"}}`))
	})
	id, err := rz.Refund(context.Background(), "pay_1", 500)
	require.NoError(t, err)
	require.Equal(t, "rfnd_1", id)
	_, err = rz.Refund(context.Background(), "pay_1", 500)
	require.ErrorIs(t, err, provider.ErrAlreadyRefunded, "a second refund is reported, not retried forever")
}

func TestRazorpay_NetworkFailureIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := provider.NewRazorpay("k", "s", "w", url).CreateOrder(context.Background(), 100, "INR", "r")
	require.Error(t, err)
}

func TestMock_BehavesLikeAGateway(t *testing.T) {
	m := provider.NewMock("s")
	ctx := context.Background()
	order, err := m.CreateOrder(ctx, 1000, "INR", "r")
	require.NoError(t, err)

	p, err := m.PaidForOrder(ctx, order)
	require.NoError(t, err)
	require.Nil(t, p, "nothing captured yet")

	pay, amount, err := m.Capture(order)
	require.NoError(t, err)
	require.EqualValues(t, 1000, amount)
	again, _, _ := m.Capture(order)
	require.Equal(t, pay, again, "capturing twice is the same payment")
	require.True(t, m.VerifyCheckout(order, pay, m.SignCheckout(order, pay)))
	require.False(t, m.VerifyCheckout(order, "other", m.SignCheckout(order, pay)))

	_, err = m.Refund(ctx, pay, 1000)
	require.NoError(t, err)
	_, err = m.Refund(ctx, pay, 1000)
	require.ErrorIs(t, err, provider.ErrAlreadyRefunded)
	require.Equal(t, 1, m.Refunds())
}
