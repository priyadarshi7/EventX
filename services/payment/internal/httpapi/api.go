package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/services/payment/internal/db"
	"github.com/priyadarshi7/eventx/services/payment/internal/provider"
	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

// Payments is what the handlers need from the service. Defined here, at the consumer, so tests can fake it.
type Payments interface {
	Create(ctx context.Context, userID, orderID uuid.UUID) (db.Payment, error)
	Get(ctx context.Context, userID, id uuid.UUID) (db.Payment, error)
	Verify(ctx context.Context, userID, id uuid.UUID, providerPaymentID, signature string) (db.Payment, error)
	OnCaptured(ctx context.Context, providerOrderID, providerPaymentID string, amountPaise int64) error
	OnFailed(ctx context.Context, providerOrderID, reason string) error
	HandleWebhook(ctx context.Context, eventID string, body []byte) error
}

type Deps struct {
	Payments Payments
	Gateway  provider.Provider
	Verifier TokenVerifier
	// Mock is non-nil only in development: it adds a fake "pay" endpoint that drives the same
	// settlement code a real webhook reaches. Production never mounts it.
	Mock *provider.Mock
}

type Handler struct{ d Deps }

func New(d Deps) *Handler { return &Handler{d: d} }

func (h *Handler) Routes() http.Handler {
	r := chi.NewRouter()
	r.Group(func(r chi.Router) {
		r.Use(RequireAuth(h.d.Verifier))
		r.Post("/payments", h.create)
		r.Get("/payments/{id}", h.get)
		r.Post("/payments/{id}/verify", h.verify)
		if h.d.Mock != nil {
			r.Post("/payments/{id}/mock-pay", h.mockPay)
		}
	})
	// The gateway calls this, not a browser: no JWT. The body's signature is the credential.
	r.Post("/webhooks/razorpay", h.webhook)
	return r
}

// paymentView is what the browser sees. It carries the gateway's PUBLIC key (checkout needs it) and
// nothing that could move money on its own.
type paymentView struct {
	ID              uuid.UUID `json:"id"`
	OrderID         uuid.UUID `json:"order_id"`
	Status          string    `json:"status"`
	AmountPaise     int64     `json:"amount_paise"`
	Currency        string    `json:"currency"`
	Provider        string    `json:"provider"`
	ProviderOrderID string    `json:"provider_order_id"`
	KeyID           string    `json:"key_id"`
	FailureReason   *string   `json:"failure_reason,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func (h *Handler) view(p db.Payment) paymentView {
	return paymentView{p.ID, p.OrderID, p.Status, p.AmountPaise, p.Currency, p.Provider, p.ProviderOrderID,
		h.d.Gateway.PublicKey(), p.FailureReason, p.CreatedAt}
}

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "request body is not valid JSON")
		return false
	}
	return true
}

func (h *Handler) writeServiceError(w http.ResponseWriter, err error, what string) {
	switch {
	case errors.Is(err, service.ErrNotFound), errors.Is(err, service.ErrOrderNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, service.ErrHoldExpired):
		writeError(w, http.StatusConflict, "hold_expired", "your hold lapsed, please choose seats again")
	case errors.Is(err, service.ErrAlreadyPaid):
		writeError(w, http.StatusConflict, "already_paid", "this booking is already paid")
	case errors.Is(err, service.ErrBadSignature):
		writeError(w, http.StatusBadRequest, "invalid_signature", "payment could not be verified")
	case errors.Is(err, service.ErrGatewayFailure):
		writeError(w, http.StatusBadGateway, "gateway_unavailable", "the payment provider is unavailable, try again")
	default:
		slog.Error("payment call failed", "what", what, "error", err)
		// Booking being down looks like any other upstream failure to the customer: try again shortly.
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "unavailable", "something went wrong, please try again")
	}
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrderID uuid.UUID `json:"order_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.OrderID == uuid.Nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "order_id is required")
		return
	}
	p, err := h.d.Payments.Create(r.Context(), claimsFrom(r.Context()).UserID, req.OrderID)
	if err != nil {
		h.writeServiceError(w, err, "create")
		return
	}
	writeJSON(w, http.StatusOK, h.view(p))
}

func pathID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return uuid.Nil, false
	}
	return id, true
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := h.d.Payments.Get(r.Context(), claimsFrom(r.Context()).UserID, id)
	if err != nil {
		h.writeServiceError(w, err, "get")
		return
	}
	// The browser polls this while settlement finishes.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, h.view(p))
}

func (h *Handler) verify(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		ProviderPaymentID string `json:"provider_payment_id"`
		Signature         string `json:"signature"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.ProviderPaymentID == "" || req.Signature == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "provider_payment_id and signature are required")
		return
	}
	p, err := h.d.Payments.Verify(r.Context(), claimsFrom(r.Context()).UserID, id, req.ProviderPaymentID, req.Signature)
	if err != nil {
		h.writeServiceError(w, err, "verify")
		return
	}
	writeJSON(w, http.StatusOK, h.view(p))
}

// mockPay is the development stand-in for the customer finishing (or failing) checkout.
func (h *Handler) mockPay(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Outcome string `json:"outcome"`
	}
	if !decode(w, r, &req) || (req.Outcome != "success" && req.Outcome != "fail") {
		if req.Outcome != "success" && req.Outcome != "fail" {
			writeError(w, http.StatusBadRequest, "invalid_request", "outcome must be success or fail")
		}
		return
	}
	uid := claimsFrom(r.Context()).UserID
	p, err := h.d.Payments.Get(r.Context(), uid, id)
	if err != nil {
		h.writeServiceError(w, err, "mock get")
		return
	}
	if p.Status != "created" {
		writeError(w, http.StatusConflict, "not_payable", "this payment is already "+p.Status)
		return
	}
	if req.Outcome == "success" {
		payID, amount, err := h.d.Mock.Capture(p.ProviderOrderID)
		if err == nil {
			err = h.d.Payments.OnCaptured(r.Context(), p.ProviderOrderID, payID, amount)
		}
		if err != nil {
			h.writeServiceError(w, err, "mock capture")
			return
		}
	} else if err := h.d.Payments.OnFailed(r.Context(), p.ProviderOrderID, "declined (simulated)"); err != nil {
		h.writeServiceError(w, err, "mock fail")
		return
	}
	p, err = h.d.Payments.Get(r.Context(), uid, id)
	if err != nil {
		h.writeServiceError(w, err, "mock reload")
		return
	}
	writeJSON(w, http.StatusOK, h.view(p))
}

// webhook receives the gateway's events. It answers 2xx only once the event is safely applied (or
// is a duplicate / not ours), because a non-2xx is how the gateway learns it must retry.
func (h *Handler) webhook(w http.ResponseWriter, r *http.Request) {
	// The signature covers the RAW bytes: read them once, verify them, then parse those same bytes.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "webhook body too large")
		return
	}
	if !h.d.Gateway.VerifyWebhook(body, r.Header.Get("X-Razorpay-Signature")) {
		writeError(w, http.StatusUnauthorized, "invalid_signature", "invalid webhook signature")
		return
	}
	if err := h.d.Payments.HandleWebhook(r.Context(), r.Header.Get("X-Razorpay-Event-Id"), body); err != nil {
		if errors.Is(err, service.ErrBadWebhook) { // signed but malformed: retrying will never help
			writeError(w, http.StatusBadRequest, "invalid_body", "unreadable webhook body")
			return
		}
		slog.Error("webhook processing failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal", "could not process the event")
		return
	}
	w.WriteHeader(http.StatusOK)
}
