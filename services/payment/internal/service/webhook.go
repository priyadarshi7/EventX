package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/priyadarshi7/eventx/services/payment/internal/db"
)

// The parts of a Razorpay webhook we use. Everything else in the body is ignored.
type webhookEvent struct {
	Event   string `json:"event"`
	Payload struct {
		Payment struct {
			Entity struct {
				ID               string `json:"id"`
				OrderID          string `json:"order_id"`
				Amount           int64  `json:"amount"`
				Status           string `json:"status"`
				ErrorDescription string `json:"error_description"`
			} `json:"entity"`
		} `json:"payment"`
		Refund struct {
			Entity struct {
				ID        string `json:"id"`
				PaymentID string `json:"payment_id"`
			} `json:"entity"`
		} `json:"refund"`
	} `json:"payload"`
}

// HandleWebhook applies one gateway event. The caller has already verified the signature.
//
// Gateways deliver at least once and retry on any non-2xx, so the same event arrives more than
// once. The event id is recorded first; a repeat is a no-op. If applying the event fails, the
// record is removed again so the gateway's retry is processed instead of being skipped as a duplicate.
func (s *Service) HandleWebhook(ctx context.Context, eventID string, body []byte) error {
	var ev webhookEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return fmt.Errorf("%w: %v", ErrBadWebhook, err)
	}
	if eventID == "" {
		sum := sha256.Sum256(body) // no id header: the body itself identifies the delivery
		eventID = "body-" + hex.EncodeToString(sum[:])
	}
	n, err := s.q.RecordWebhook(ctx, db.RecordWebhookParams{EventID: eventID, Kind: ev.Event})
	if err != nil {
		return err
	}
	if n == 0 {
		slog.Info("duplicate webhook ignored", "event_id", eventID, "event", ev.Event)
		return nil
	}

	pay := ev.Payload.Payment.Entity
	switch ev.Event {
	case "payment.captured", "order.paid":
		err = s.OnCaptured(ctx, pay.OrderID, pay.ID, pay.Amount)
	case "payment.failed":
		err = s.OnFailed(ctx, pay.OrderID, orDefault(pay.ErrorDescription, "payment failed"))
	case "refund.processed":
		r := ev.Payload.Refund.Entity
		err = s.OnRefundProcessed(ctx, r.PaymentID, r.ID)
	default:
		slog.Debug("webhook event ignored", "event", ev.Event) // acknowledged so it is not retried
	}
	if err != nil {
		_ = s.q.ForgetWebhook(ctx, eventID)
		return err
	}
	return nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
