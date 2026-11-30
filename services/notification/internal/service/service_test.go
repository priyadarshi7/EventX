package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/libs/kafkax"
	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/notification/internal/directory"
	"github.com/priyadarshi7/eventx/services/notification/internal/mail"
	"github.com/priyadarshi7/eventx/services/notification/internal/service"
)

type ledger struct {
	rec map[uuid.UUID]service.Record
}

func (l *ledger) Seen(_ context.Context, id uuid.UUID) (bool, error) {
	r, ok := l.rec[id]
	return ok && r.Status != service.StatusFailed, nil
}
func (l *ledger) Record(_ context.Context, r service.Record) error {
	if old, ok := l.rec[r.EventID]; !ok || old.Status == service.StatusFailed {
		l.rec[r.EventID] = r
	}
	return nil
}

type users struct {
	u   directory.User
	err error
}

func (f users) User(context.Context, uuid.UUID) (directory.User, error) { return f.u, f.err }

type events struct {
	title string
	err   error
}

func (f events) Title(context.Context, uuid.UUID) (string, error) { return f.title, f.err }

type mailer struct {
	sent []mail.Message
	err  error
	rid  string // request id found on the context of the last send
}

func (m *mailer) Send(ctx context.Context, msg mail.Message) error {
	m.rid = obs.RequestID(ctx)
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, msg)
	return nil
}

type fx struct {
	svc  *service.Service
	led  *ledger
	mail *mailer
}

func setup(u users, e events) fx {
	l, m := &ledger{rec: map[uuid.UUID]service.Record{}}, &mailer{}
	return fx{&service.Service{Ledger: l, Users: u, Events: e, Mailer: m}, l, m}
}

func okUsers() users { return users{u: directory.User{Email: "asha@example.dev", Name: "Asha"}} }

func event(typ string, id uuid.UUID) []byte {
	data, _ := json.Marshal(map[string]any{
		"order_id": uuid.New(), "user_id": uuid.New(), "event_id": uuid.New(), "venue": "PVR Juhu",
		"starts_at": time.Now().Add(48 * time.Hour), "total_paise": 60000,
		"seats": []map[string]any{{"label": "A4", "price_paise": 30000}, {"label": "A5", "price_paise": 30000}},
	})
	b, _ := json.Marshal(map[string]any{"event_id": id, "type": typ, "occurred_at": time.Now(), "data": json.RawMessage(data)})
	return b
}

func TestConfirmedSendsTheTicketOnce(t *testing.T) {
	f := setup(okUsers(), events{title: "Chai & Chaos"})
	id := uuid.New()
	raw := event("order.confirmed", id)
	require.NoError(t, f.svc.Handle(context.Background(), raw))
	require.Len(t, f.mail.sent, 1)
	require.Equal(t, "asha@example.dev", f.mail.sent[0].To)
	require.Contains(t, f.mail.sent[0].Subject, "Chai & Chaos")
	require.Equal(t, id.String(), f.mail.sent[0].MessageID)
	require.Equal(t, service.StatusSent, f.led.rec[id].Status)

	require.NoError(t, f.svc.Handle(context.Background(), raw)) // Kafka delivered it again
	require.Len(t, f.mail.sent, 1, "a duplicate delivery must not send a second ticket")
}

func TestOtherEventTypesAreIgnored(t *testing.T) {
	f := setup(okUsers(), events{title: "x"})
	for _, typ := range []string{"order.created", "order.cancelled", "order.expired", "something.new"} {
		require.NoError(t, f.svc.Handle(context.Background(), event(typ, uuid.New())))
	}
	require.Empty(t, f.mail.sent)
	require.Empty(t, f.led.rec)
}

func TestTemporaryFailuresAreRetriedNotRecorded(t *testing.T) {
	boom := errors.New("connection refused")
	cases := map[string]fx{
		"auth down":    setup(users{err: boom}, events{title: "x"}),
		"catalog down": setup(okUsers(), events{err: boom}),
	}
	smtpDown := setup(okUsers(), events{title: "x"})
	smtpDown.mail.err = boom
	cases["smtp down"] = smtpDown
	for name, f := range cases {
		err := f.svc.Handle(context.Background(), event("order.confirmed", uuid.New()))
		require.Error(t, err, name)
		require.True(t, kafkax.IsTransient(err), "%s is an outage: it must be waited out, not dead-lettered", name)
		require.Empty(t, f.led.rec, "%s: nothing may be recorded, or the retry would be skipped as a duplicate", name)
	}
}

func TestRetryAfterRecoverySendsExactlyOnce(t *testing.T) {
	f := setup(okUsers(), events{title: "x"})
	f.mail.err = errors.New("smtp timeout")
	raw := event("order.confirmed", uuid.New())
	require.Error(t, f.svc.Handle(context.Background(), raw))
	f.mail.err = nil
	require.NoError(t, f.svc.Handle(context.Background(), raw))
	require.NoError(t, f.svc.Handle(context.Background(), raw))
	require.Len(t, f.mail.sent, 1)
}

func TestHopelessEventsAreRecordedAndDoNotBlock(t *testing.T) {
	gone := setup(users{err: directory.ErrNotFound}, events{title: "x"})
	id := uuid.New()
	require.NoError(t, gone.svc.Handle(context.Background(), event("order.confirmed", id)))
	require.Equal(t, service.StatusSkipped, gone.led.rec[id].Status)

	bounced := setup(okUsers(), events{title: "x"})
	bounced.mail.err = mail.ErrPermanent
	id2 := uuid.New()
	err := bounced.svc.Handle(context.Background(), event("order.confirmed", id2))
	require.True(t, kafkax.IsPermanent(err), "a rejected address is dead-lettered, not retried")
	require.Equal(t, service.StatusFailed, bounced.led.rec[id2].Status)

	for _, poison := range []string{"not json at all", `{}`, `{"type":"order.confirmed"}`} {
		err := gone.svc.Handle(context.Background(), []byte(poison))
		require.True(t, kafkax.IsPermanent(err), "poison %q goes to the dead-letter topic: never dropped, never retried forever", poison)
	}
}

// The dead-letter workflow: an event fails for good, a person fixes the cause, and the replayed
// event is processed although the ledger already has a row for it.
func TestAReplayedDeadLetterIsProcessedAgain(t *testing.T) {
	f := setup(okUsers(), events{title: "x"})
	f.mail.err = mail.ErrPermanent
	id := uuid.New()
	raw := event("order.confirmed", id)
	require.True(t, kafkax.IsPermanent(f.svc.Handle(context.Background(), raw)))
	require.Equal(t, service.StatusFailed, f.led.rec[id].Status)

	f.mail.err = nil // the address was fixed
	require.NoError(t, f.svc.Handle(context.Background(), raw))
	require.Len(t, f.mail.sent, 1)
	require.Equal(t, service.StatusSent, f.led.rec[id].Status)

	require.NoError(t, f.svc.Handle(context.Background(), raw)) // replayed twice by mistake
	require.Len(t, f.mail.sent, 1, "a sent ticket is never sent again")
}

func TestMissingEventTitleStillSendsTheTicket(t *testing.T) {
	f := setup(okUsers(), events{err: directory.ErrNotFound})
	require.NoError(t, f.svc.Handle(context.Background(), event("order.confirmed", uuid.New())))
	require.Len(t, f.mail.sent, 1)
	require.Contains(t, f.mail.sent[0].Subject, "Your event")
}

func TestStaleEventsAreSkippedNotMailed(t *testing.T) {
	f := setup(okUsers(), events{title: "x"})
	f.svc.MaxAge = time.Hour
	id := uuid.New()
	raw := event("order.confirmed", id)
	var env map[string]any
	require.NoError(t, json.Unmarshal(raw, &env))
	env["occurred_at"] = time.Now().Add(-3 * time.Hour)
	old, _ := json.Marshal(env)
	require.NoError(t, f.svc.Handle(context.Background(), old))
	require.Empty(t, f.mail.sent)
	require.Equal(t, service.StatusSkipped, f.led.rec[id].Status)

	require.NoError(t, f.svc.Handle(context.Background(), event("order.confirmed", uuid.New())))
	require.Len(t, f.mail.sent, 1, "a fresh event is still mailed")
}

func TestTheRequestThatCausedTheEventFollowsIntoTheTicket(t *testing.T) {
	f := setup(okUsers(), events{title: "x"})
	var env map[string]any
	require.NoError(t, json.Unmarshal(event("order.confirmed", uuid.New()), &env))
	env["request_id"] = "req-from-webhook"
	raw, _ := json.Marshal(env)
	require.NoError(t, f.svc.Handle(context.Background(), raw))
	require.Equal(t, "req-from-webhook", f.mail.rid)

	env["event_id"], env["request_id"] = uuid.New(), "bad id with spaces"
	raw, _ = json.Marshal(env)
	require.NoError(t, f.svc.Handle(context.Background(), raw))
	require.Empty(t, f.mail.rid, "an unusable id is dropped, never put in logs")
}
