package provider

import (
	"context"
	"fmt"
	"sync"

	"github.com/google/uuid"
)

// Mock is an in-memory gateway for development and tests: same signatures, same
// "already refunded" behaviour, no network. The development "pay" button drives it
// through the same settlement code a real webhook would reach.
type Mock struct {
	mu            sync.Mutex
	secret        string
	orders        map[string]int64  // provider order id -> amount
	captured      map[string]string // provider order id -> payment id
	refunded      map[string]string // payment id -> refund id
	RefundFailure error             // tests: make the next refunds fail
	CreateFailure error
}

func NewMock(secret string) *Mock {
	return &Mock{secret: secret, orders: map[string]int64{}, captured: map[string]string{}, refunded: map[string]string{}}
}

func (m *Mock) Name() string      { return "mock" }
func (m *Mock) PublicKey() string { return "mock_key" }

func (m *Mock) CreateOrder(_ context.Context, amountPaise int64, _ string, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.CreateFailure != nil {
		return "", m.CreateFailure
	}
	id := "order_mock_" + uuid.NewString()[:12]
	m.orders[id] = amountPaise
	return id, nil
}

func (m *Mock) VerifyCheckout(orderID, paymentID, signature string) bool {
	return signature != "" && equal(sign(m.secret, []byte(orderID+"|"+paymentID)), signature)
}
func (m *Mock) VerifyWebhook(body []byte, signature string) bool {
	return signature != "" && equal(sign(m.secret, body), signature)
}

// SignCheckout and SignWebhook are what the gateway would have computed: used by tests and the dev button.
func (m *Mock) SignCheckout(orderID, paymentID string) string {
	return sign(m.secret, []byte(orderID+"|"+paymentID))
}
func (m *Mock) SignWebhook(body []byte) string { return sign(m.secret, body) }

// Capture records that the customer paid. Returns the new payment id.
func (m *Mock) Capture(orderID string) (string, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	amount, ok := m.orders[orderID]
	if !ok {
		return "", 0, fmt.Errorf("unknown mock order %q", orderID)
	}
	if id, done := m.captured[orderID]; done {
		return id, amount, nil
	}
	id := "pay_mock_" + uuid.NewString()[:12]
	m.captured[orderID] = id
	return id, amount, nil
}

func (m *Mock) PaidForOrder(_ context.Context, orderID string) (*PaidPayment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.captured[orderID]; ok {
		return &PaidPayment{ID: id, AmountPaise: m.orders[orderID]}, nil
	}
	return nil, nil
}

func (m *Mock) Refund(_ context.Context, paymentID string, _ int64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.RefundFailure != nil {
		return "", m.RefundFailure
	}
	if _, done := m.refunded[paymentID]; done {
		return "", ErrAlreadyRefunded
	}
	id := "rfnd_mock_" + uuid.NewString()[:12]
	m.refunded[paymentID] = id
	return id, nil
}

// Refunds is how many payments were refunded (tests assert "exactly once").
func (m *Mock) Refunds() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.refunded)
}
