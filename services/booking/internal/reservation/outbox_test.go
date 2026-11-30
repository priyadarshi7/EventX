package reservation_test

// The outbox contract: every order state change writes exactly one event in the SAME
// transaction, and the relay delivers them in order, at least once, and only when the
// bus accepted them.

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/booking/internal/outbox"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

func eventTypes(t *testing.T, order uuid.UUID) []string {
	t.Helper()
	rows, err := testPool(t).Query(context.Background(),
		`SELECT type FROM outbox_events WHERE key = $1 ORDER BY id`, order.String())
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestOutbox_EveryTransitionWritesOneEvent(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 4, 500)

	paid, err := s.Reserve(ctx, params(show, seats[0], seats[1]))
	require.NoError(t, err)
	_, err = s.Confirm(ctx, paid.ID)
	require.NoError(t, err)
	_, err = s.Confirm(ctx, paid.ID) // duplicate webhook: nothing new happened, so nothing new is announced
	require.NoError(t, err)
	require.Equal(t, []string{"order.created", "order.confirmed"}, eventTypes(t, paid.ID))

	gone, err := s.Reserve(ctx, params(show, seats[2]))
	require.NoError(t, err)
	require.NoError(t, s.Cancel(ctx, gone.ID, gone.UserID))
	require.NoError(t, s.Cancel(ctx, gone.ID, gone.UserID)) // repeat cancel: no second event
	require.Equal(t, []string{"order.created", "order.cancelled"}, eventTypes(t, gone.ID))

	lapsing, err := s.Reserve(ctx, shortHold(params(show, seats[3])))
	require.NoError(t, err)
	lapse()
	_, err = s.ExpireStale(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, []string{"order.created", "order.expired"}, eventTypes(t, lapsing.ID))
}

func TestOutbox_PayloadIsASnapshotOfTheOrder(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	show, seats := seed(t, 2, 750)
	o, err := s.Reserve(context.Background(), params(show, seats[0], seats[1]))
	require.NoError(t, err)
	_, err = s.Confirm(context.Background(), o.ID)
	require.NoError(t, err)

	var raw []byte
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT payload FROM outbox_events WHERE key=$1 AND type='order.confirmed'`, o.ID.String()).Scan(&raw))
	var p struct {
		OrderID    uuid.UUID `json:"order_id"`
		UserID     uuid.UUID `json:"user_id"`
		Status     string    `json:"status"`
		TotalPaise int64     `json:"total_paise"`
		Venue      string    `json:"venue"`
		Seats      []struct {
			Label      string `json:"label"`
			PricePaise int    `json:"price_paise"`
		} `json:"seats"`
	}
	require.NoError(t, json.Unmarshal(raw, &p))
	require.Equal(t, o.ID, p.OrderID)
	require.Equal(t, o.UserID, p.UserID)
	require.Equal(t, "confirmed", p.Status, "taken after the status change, so it describes the new state")
	require.EqualValues(t, 1500, p.TotalPaise)
	require.Equal(t, "PVR", p.Venue)
	require.Len(t, p.Seats, 2)
	require.Equal(t, 750, p.Seats[0].PricePaise)
}

func TestOutbox_FailedReserveLeavesNoEvent(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	show, seats := seed(t, 1, 500)
	_, err := s.Reserve(context.Background(), params(show, seats[0]))
	require.NoError(t, err)

	var before int
	require.NoError(t, testPool(t).QueryRow(context.Background(), `SELECT count(*) FROM outbox_events`).Scan(&before))
	_, err = s.Reserve(context.Background(), params(show, seats[0])) // taken: rolled back
	require.ErrorIs(t, err, reservation.ErrSeatsUnavailable)
	var after int
	require.NoError(t, testPool(t).QueryRow(context.Background(), `SELECT count(*) FROM outbox_events`).Scan(&after))
	require.Equal(t, before, after, "the order vanished, so its announcement must too")
}

type fakeBus struct {
	mu   sync.Mutex
	fail error
	got  []outbox.Message
}

func (b *fakeBus) Publish(_ context.Context, m []outbox.Message) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fail != nil {
		return b.fail
	}
	b.got = append(b.got, m...)
	return nil
}

func (b *fakeBus) typesFor(order uuid.UUID) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, m := range b.got {
		if m.Key == order.String() {
			out = append(out, m.Type)
		}
	}
	return out
}

func drain(t *testing.T, r *outbox.Relay) {
	t.Helper()
	for {
		n, err := r.RunOnce(context.Background())
		require.NoError(t, err)
		if n == 0 {
			return
		}
	}
}

func TestRelay_PublishesInOrderAndMarksPublished(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	show, seats := seed(t, 1, 500)
	o, err := s.Reserve(context.Background(), params(show, seats[0]))
	require.NoError(t, err)
	_, err = s.Confirm(context.Background(), o.ID)
	require.NoError(t, err)

	bus := &fakeBus{}
	drain(t, outbox.New(testPool(t), bus, 10))
	require.Equal(t, []string{"order.created", "order.confirmed"}, bus.typesFor(o.ID))

	var env outbox.Envelope
	for _, m := range bus.got {
		if m.Key == o.ID.String() && m.Type == "order.confirmed" {
			require.NoError(t, json.Unmarshal(m.Value, &env))
		}
	}
	require.Equal(t, "order.confirmed", env.Type)
	require.NotEqual(t, uuid.Nil, env.EventID)

	var pending int
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_events WHERE key=$1 AND published_at IS NULL`, o.ID.String()).Scan(&pending))
	require.Zero(t, pending)

	again := &fakeBus{}
	drain(t, outbox.New(testPool(t), again, 10))
	require.Empty(t, again.typesFor(o.ID), "published events are not sent twice in normal running")
}

func TestRelay_BusDownMeansNothingIsLostOrMarked(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	show, seats := seed(t, 1, 500)
	o, err := s.Reserve(context.Background(), params(show, seats[0]))
	require.NoError(t, err)

	down := &fakeBus{fail: errors.New("broker unreachable")}
	_, err = outbox.New(testPool(t), down, 10).RunOnce(context.Background())
	require.Error(t, err)
	require.Empty(t, down.got)

	var pending int
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM outbox_events WHERE key=$1 AND published_at IS NULL`, o.ID.String()).Scan(&pending))
	require.Equal(t, 1, pending, "still waiting for the bus")

	up := &fakeBus{}
	drain(t, outbox.New(testPool(t), up, 10))
	require.Equal(t, []string{"order.created"}, up.typesFor(o.ID), "delivered once the bus is back")
}

func TestRelay_OnlyOneRelayPublishesAtATime(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	show, seats := seed(t, 3, 500)
	var orders []uuid.UUID
	for _, seat := range seats {
		o, err := s.Reserve(context.Background(), params(show, seat))
		require.NoError(t, err)
		orders = append(orders, o.ID)
	}
	bus := &fakeBus{}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := outbox.New(testPool(t), bus, 100)
			for j := 0; j < 3; j++ {
				_, _ = r.RunOnce(context.Background())
			}
		}()
	}
	wg.Wait()
	drain(t, outbox.New(testPool(t), bus, 100))
	for _, id := range orders {
		require.Equal(t, []string{"order.created"}, bus.typesFor(id), "no duplicates from racing replicas")
	}
}

func TestOutbox_EventRemembersTheRequestThatCausedIt(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	show, seats := seed(t, 1, 500)

	ctx := obs.WithRequestID(context.Background(), "req-from-gateway")
	o, err := s.Reserve(ctx, params(show, seats[0]))
	require.NoError(t, err)
	_, err = s.Confirm(obs.WithRequestID(context.Background(), "req-from-webhook"), o.ID)
	require.NoError(t, err)

	rows, err := testPool(t).Query(context.Background(), `SELECT type, request_id FROM outbox_events WHERE key=$1 ORDER BY id`, o.ID.String())
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var typ, rid string
		require.NoError(t, rows.Scan(&typ, &rid))
		got[typ] = rid
	}
	require.Equal(t, map[string]string{"order.created": "req-from-gateway", "order.confirmed": "req-from-webhook"}, got,
		"each event carries the request that triggered it, so a ticket email can be traced to the payment webhook")

	bus := &fakeBus{}
	drain(t, outbox.New(testPool(t), bus, 50))
	var env outbox.Envelope
	for _, m := range bus.got {
		if m.Key == o.ID.String() && m.Type == "order.confirmed" {
			require.Equal(t, "req-from-webhook", m.RequestID)
			require.NoError(t, json.Unmarshal(m.Value, &env))
		}
	}
	require.Equal(t, "req-from-webhook", env.RequestID)
}
