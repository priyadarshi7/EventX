// Package service decides what an incoming order event means for the customer.
//
// Contract with the consumer (libs/kafkax): Handle returns nil when the event is DONE (sent,
// skipped or not ours). Otherwise the error says what the consumer should do:
//
//	kafkax.Transient  a dependency is down (auth, catalog, database, mail server): retry
//	kafkax.Permanent  retrying cannot help (unreadable event, address rejected): dead-letter it,
//	                  so a person can look and, once the cause is fixed, replay it
//
// A "failed" ledger row is NOT a finished event: replaying it processes it again.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/libs/kafkax"
	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/notification/internal/directory"
	"github.com/priyadarshi7/eventx/services/notification/internal/mail"
	"github.com/priyadarshi7/eventx/services/notification/internal/render"
)

const (
	StatusSent    = "sent"
	StatusSkipped = "skipped"
	StatusFailed  = "failed"

	KindTicket = "ticket"
)

// Envelope and orderData are this service's OWN reading of the booking event: it takes
// only the fields it needs and ignores the rest, so booking can add fields without
// breaking the consumer.
type Envelope struct {
	EventID    uuid.UUID       `json:"event_id"`
	Type       string          `json:"type"`
	OccurredAt time.Time       `json:"occurred_at"`
	RequestID  string          `json:"request_id"`
	Data       json.RawMessage `json:"data"`
}

type orderData struct {
	OrderID    uuid.UUID `json:"order_id"`
	UserID     uuid.UUID `json:"user_id"`
	CatalogID  uuid.UUID `json:"event_id"`
	Venue      string    `json:"venue"`
	StartsAt   time.Time `json:"starts_at"`
	TotalPaise int64     `json:"total_paise"`
	Seats      []struct {
		Label      string `json:"label"`
		PricePaise int    `json:"price_paise"`
	} `json:"seats"`
}

type Record struct {
	EventID, OrderID, UserID uuid.UUID
	Kind, Status, Detail     string
}

// Ledger remembers which events were handled (the idempotency key is the event id). Seen is true
// only for finished events (sent or skipped); Record may later overwrite a "failed" row.
type Ledger interface {
	Seen(ctx context.Context, eventID uuid.UUID) (bool, error)
	Record(ctx context.Context, r Record) error
}

type Service struct {
	Ledger Ledger
	Users  directory.Users
	Events directory.Events
	Mailer mail.Mailer
	// MaxAge: an event older than this is recorded as skipped instead of mailed. It bounds
	// what a replay (new consumer group, reset offsets, long outage) can send. 0 = no limit.
	MaxAge time.Duration
}

func (s *Service) Handle(ctx context.Context, raw []byte) error {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.EventID == uuid.Nil {
		handled.WithLabelValues("unreadable").Inc()
		if err == nil {
			err = errors.New("the event has no event_id")
		}
		return kafkax.Permanent(fmt.Errorf("unreadable event: %w", err)) // moved aside, not dropped
	}
	// Carry the id of the request that caused this event: every log line below (and any call
	// we make) can then be matched to the payment webhook or checkout that triggered it.
	if obs.ValidRequestID(env.RequestID) {
		ctx = obs.WithRequestID(ctx, env.RequestID)
	}
	switch env.Type {
	case "order.confirmed":
		err := s.sendTicket(ctx, env)
		if err != nil && !kafkax.IsPermanent(err) {
			handled.WithLabelValues("retry").Inc()
		}
		return err
	default:
		handled.WithLabelValues("ignored").Inc()
		return nil // created / cancelled / expired: nothing to tell the customer (yet)
	}
}

func (s *Service) sendTicket(ctx context.Context, env Envelope) error {
	if done, err := s.Ledger.Seen(ctx, env.EventID); err != nil {
		return kafkax.Transient(fmt.Errorf("read ledger: %w", err))
	} else if done {
		handled.WithLabelValues("duplicate").Inc()
		return nil // duplicate delivery: the ticket already went out
	}

	var d orderData
	if s.MaxAge > 0 && !env.OccurredAt.IsZero() && time.Since(env.OccurredAt) > s.MaxAge {
		_ = json.Unmarshal(env.Data, &d) // best effort: only for the audit row
		return s.finish(ctx, env, d, StatusSkipped, "stale event (older than the maximum age)")
	}
	if err := json.Unmarshal(env.Data, &d); err != nil || d.OrderID == uuid.Nil || d.UserID == uuid.Nil {
		return s.reject(ctx, env, d, "unreadable order data", errors.New("order_id or user_id is missing"))
	}

	user, err := s.Users.User(ctx, d.UserID)
	if errors.Is(err, directory.ErrNotFound) {
		return s.finish(ctx, env, d, StatusSkipped, "user no longer exists")
	}
	if err != nil {
		return kafkax.Transient(fmt.Errorf("look up user: %w", err)) // auth down: retry
	}

	title, err := s.Events.Title(ctx, d.CatalogID)
	switch {
	case errors.Is(err, directory.ErrNotFound):
		title = "Your event" // the ticket matters more than a perfect title
	case err != nil:
		return kafkax.Transient(fmt.Errorf("look up event: %w", err))
	}

	t := render.Ticket{
		OrderID: d.OrderID.String(), Name: user.Name, Title: title, Venue: d.Venue,
		StartsAt: d.StartsAt, TotalPaise: d.TotalPaise,
	}
	for _, st := range d.Seats {
		t.Seats = append(t.Seats, render.Seat{Label: st.Label, PricePaise: st.PricePaise})
	}
	subject, text, html, err := render.Confirmed(t)
	if err != nil {
		return s.reject(ctx, env, d, "could not render the ticket", err)
	}

	err = s.Mailer.Send(ctx, mail.Message{
		To: user.Email, ToName: user.Name, Subject: subject, Text: text, HTML: html, MessageID: env.EventID.String(),
	})
	switch {
	case errors.Is(err, mail.ErrPermanent):
		// The server's reply can quote the address, so only the class of failure travels onwards.
		return s.reject(ctx, env, d, "mail rejected permanently", mail.ErrPermanent)
	case err != nil:
		return kafkax.Transient(fmt.Errorf("send mail: %w", err)) // retry
	}
	if err := s.finish(ctx, env, d, StatusSent, ""); err != nil {
		return err
	}
	// The number that matters to a customer: how long after paying did the ticket leave?
	if !env.OccurredAt.IsZero() {
		delay.Observe(time.Since(env.OccurredAt).Seconds())
	}
	slog.Info("ticket sent", "request_id", obs.RequestID(ctx), "order_id", d.OrderID, "event_id", env.EventID)
	return nil
}

func (s *Service) finish(ctx context.Context, env Envelope, d orderData, status, detail string) error {
	handled.WithLabelValues(status).Inc()
	if status != StatusSent {
		slog.Warn("notification not sent", "request_id", obs.RequestID(ctx), "event_id", env.EventID, "order_id", d.OrderID, "status", status, "detail", detail)
	}
	err := s.Ledger.Record(ctx, Record{
		EventID: env.EventID, OrderID: d.OrderID, UserID: d.UserID, Kind: KindTicket, Status: status, Detail: detail,
	})
	if err != nil {
		return kafkax.Transient(fmt.Errorf("write ledger: %w", err))
	}
	return nil
}

// reject records a hopeless event for the audit trail and hands it to the dead-letter topic, so it
// can be replayed after the cause is fixed.
func (s *Service) reject(ctx context.Context, env Envelope, d orderData, detail string, cause error) error {
	if err := s.finish(ctx, env, d, StatusFailed, detail); err != nil {
		return err
	}
	return kafkax.Permanent(fmt.Errorf("%s: %w", detail, cause))
}
