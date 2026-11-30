package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Razorpay talks to https://razorpay.com/docs/api/ with HTTP basic auth (key id : key secret).
// Amounts are integers in paise, exactly what we store.
type Razorpay struct {
	keyID, keySecret, webhookSecret string
	baseURL                         string
	http                            *http.Client
}

const razorpayBase = "https://api.razorpay.com/v1"

// NewRazorpay builds the real gateway client. baseURL "" means the live API;
// tests point it at an httptest server.
func NewRazorpay(keyID, keySecret, webhookSecret, baseURL string) *Razorpay {
	if baseURL == "" {
		baseURL = razorpayBase
	}
	return &Razorpay{
		keyID: keyID, keySecret: keySecret, webhookSecret: webhookSecret,
		baseURL: strings.TrimRight(baseURL, "/"),
		// A gateway call sits inside a request or a reconciler pass: bound it.
		http: &http.Client{Timeout: 10 * time.Second},
	}
}

func (r *Razorpay) Name() string      { return "razorpay" }
func (r *Razorpay) PublicKey() string { return r.keyID }

// VerifyCheckout: signature = HMAC_SHA256(key_secret, order_id + "|" + payment_id).
func (r *Razorpay) VerifyCheckout(orderID, paymentID, signature string) bool {
	return signature != "" && equal(sign(r.keySecret, []byte(orderID+"|"+paymentID)), signature)
}

// VerifyWebhook: signature = HMAC_SHA256(webhook_secret, raw_body). Raw bytes, not re-encoded JSON:
// re-marshalling changes whitespace and key order and the signature would never match.
func (r *Razorpay) VerifyWebhook(body []byte, signature string) bool {
	return r.webhookSecret != "" && signature != "" && equal(sign(r.webhookSecret, body), signature)
}

type apiError struct {
	Error struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	} `json:"error"`
}

func (r *Razorpay) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.baseURL+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(r.keyID, r.keySecret)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return fmt.Errorf("razorpay %s %s: %w", method, path, err) // network: outcome unknown
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		var e apiError
		_ = json.Unmarshal(raw, &e)
		return &HTTPError{Status: resp.StatusCode, Code: e.Error.Code, Description: e.Error.Description}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// HTTPError is a gateway answer with an error status. 4xx means "no": do not retry blindly.
type HTTPError struct {
	Status      int
	Code        string
	Description string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("razorpay returned %d %s: %s", e.Status, e.Code, e.Description)
}

func (r *Razorpay) CreateOrder(ctx context.Context, amountPaise int64, currency, receipt string) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := r.do(ctx, http.MethodPost, "/orders", map[string]any{
		"amount": amountPaise, "currency": currency, "receipt": receipt,
	}, &out)
	if err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("razorpay returned an order without an id")
	}
	return out.ID, nil
}

func (r *Razorpay) PaidForOrder(ctx context.Context, orderID string) (*PaidPayment, error) {
	var out struct {
		Items []struct {
			ID     string `json:"id"`
			Amount int64  `json:"amount"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := r.do(ctx, http.MethodGet, "/orders/"+orderID+"/payments", nil, &out); err != nil {
		return nil, err
	}
	for _, p := range out.Items {
		if p.Status == "captured" {
			return &PaidPayment{ID: p.ID, AmountPaise: p.Amount}, nil
		}
	}
	return nil, nil
}

func (r *Razorpay) Refund(ctx context.Context, paymentID string, amountPaise int64) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := r.do(ctx, http.MethodPost, "/payments/"+paymentID+"/refund", map[string]any{"amount": amountPaise}, &out)
	var he *HTTPError
	if errors.As(err, &he) && he.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(he.Description), "fully refunded") {
		return "", ErrAlreadyRefunded
	}
	if err != nil {
		return "", err
	}
	return out.ID, nil
}
