// Package provider is the seam between our payment logic and a payment gateway.
// The service only knows this interface, so Razorpay can be swapped for another
// gateway, or for the in-memory Mock used in development and tests, without the
// settlement logic changing.
package provider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

var (
	// ErrAlreadyRefunded is a success for our purposes: the money is already back with the customer.
	ErrAlreadyRefunded = errors.New("payment already refunded")
	ErrBadSignature    = errors.New("invalid signature")
)

// PaidPayment is a payment the gateway says it captured.
type PaidPayment struct {
	ID          string
	AmountPaise int64
}

type Provider interface {
	// Name is stored on each payment ("razorpay", "mock").
	Name() string
	// PublicKey is what the browser's checkout needs. It is not a secret.
	PublicKey() string

	// CreateOrder opens a payable order at the gateway for exactly this amount.
	// receipt is our reference (the payment id) so reconciliation can find it later.
	CreateOrder(ctx context.Context, amountPaise int64, currency, receipt string) (providerOrderID string, err error)

	// VerifyCheckout checks the signature the browser relays after a successful checkout.
	// It proves the gateway authorised THIS payment id for THIS order id.
	VerifyCheckout(providerOrderID, providerPaymentID, signature string) bool
	// VerifyWebhook checks a webhook body against the signature header, over the RAW bytes.
	VerifyWebhook(body []byte, signature string) bool

	// PaidForOrder asks the gateway whether any payment on this order was captured.
	// It is how reconciliation recovers from a lost webhook and a closed browser tab.
	PaidForOrder(ctx context.Context, providerOrderID string) (*PaidPayment, error)

	// Refund returns the full amount. It returns ErrAlreadyRefunded if it was done before.
	Refund(ctx context.Context, providerPaymentID string, amountPaise int64) (refundID string, err error)
}

// sign is HMAC-SHA256 as lowercase hex, the scheme Razorpay uses everywhere.
func sign(secret string, msg []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(msg)
	return hex.EncodeToString(m.Sum(nil))
}

// equal compares signatures in constant time, so response timing cannot be used to guess one.
func equal(a, b string) bool {
	return hmac.Equal([]byte(a), []byte(b))
}
