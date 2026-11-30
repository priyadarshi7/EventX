package reservation_test

// L34 contract: a customer may cancel a CONFIRMED booking until a cutoff before the show.
//
//   reservation.NewStore(pool, reservation.WithCancelCutoff(d))   // variadic options, default 2h
//   Store.Cancel(ctx, orderID, userID) error                      // same signature as before
//   reservation.ErrTooLateToCancel                                // new error
//
// Rules the tests below pin down:
//   1. confirmed + show starts later than the cutoff  -> order "cancelled", seats "available"
//      (order_id and held_until NULL), exactly ONE order.cancelled event.
//   2. inside the cutoff -> ErrTooLateToCancel, nothing changes, no event.
//   3. repeating the cancel is a no-op (nil error, still ONE event).
//   4. someone else's order -> ErrOrderNotFound, nothing changes.
//   5. 20 concurrent cancels of one order -> one wins, the rest see "already cancelled" (nil).
//   6. the freed seats can be reserved by someone else immediately.
// The cutoff is judged by the DATABASE clock (one clock rule): starts_at - now() < cutoff.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

// confirmedOrder books and confirms one order for `n` seats in a show starting in a day.
func confirmedOrder(t *testing.T, s *reservation.Store, n int) (reservation.ReserveParams, reservation.Order, []uuid.UUID, uuid.UUID) {
	t.Helper()
	show, seats := seed(t, n, 500)
	p := params(show, seats...)
	o, err := s.Reserve(context.Background(), p)
	require.NoError(t, err)
	_, err = s.Confirm(context.Background(), o.ID)
	require.NoError(t, err)
	return p, o, seats, show
}

func startShowIn(t *testing.T, show uuid.UUID, d time.Duration) {
	t.Helper()
	_, err := testPool(t).Exec(context.Background(),
		`UPDATE shows SET starts_at = now() + make_interval(secs => $2) WHERE id = $1`, show, d.Seconds())
	require.NoError(t, err)
}

func TestCancelConfirmed_ReleasesSeatsAndEmitsOnce(t *testing.T) {
	s := reservation.NewStore(testPool(t)) // default cutoff 2h, show is a day away
	p, o, seats, _ := confirmedOrder(t, s, 2)

	require.NoError(t, s.Cancel(context.Background(), o.ID, p.UserID))

	require.Equal(t, "cancelled", orderStatus(t, o.ID))
	for _, id := range seats {
		st := seatState(t, id)
		require.Equal(t, "available", st.Status)
	}
	var stuck int
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM seats WHERE id = ANY($1) AND (order_id IS NOT NULL OR held_until IS NOT NULL)`, seats).Scan(&stuck))
	require.Zero(t, stuck, "a freed seat must not keep order_id or held_until (the CHECK constraint would also refuse it)")

	require.Equal(t, []string{"order.created", "order.confirmed", "order.cancelled"}, eventTypes(t, o.ID))
}

func TestCancelConfirmed_InsideCutoffIsRefused(t *testing.T) {
	s := reservation.NewStore(testPool(t), reservation.WithCancelCutoff(2*time.Hour))
	p, o, seats, show := confirmedOrder(t, s, 1)
	startShowIn(t, show, 30*time.Minute)

	err := s.Cancel(context.Background(), o.ID, p.UserID)
	require.ErrorIs(t, err, reservation.ErrTooLateToCancel)

	require.Equal(t, "confirmed", orderStatus(t, o.ID))
	require.Equal(t, "booked", seatState(t, seats[0]).Status)
	require.Equal(t, []string{"order.created", "order.confirmed"}, eventTypes(t, o.ID), "a refused cancel must emit nothing")
}

func TestCancelConfirmed_CutoffIsConfigurable(t *testing.T) {
	strict := reservation.NewStore(testPool(t), reservation.WithCancelCutoff(48*time.Hour)) // show is 24h away
	p, o, _, _ := confirmedOrder(t, strict, 1)
	require.ErrorIs(t, strict.Cancel(context.Background(), o.ID, p.UserID), reservation.ErrTooLateToCancel)

	lenient := reservation.NewStore(testPool(t), reservation.WithCancelCutoff(time.Minute))
	require.NoError(t, lenient.Cancel(context.Background(), o.ID, p.UserID))
}

func TestCancelConfirmed_RepeatIsANoOp(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	p, o, _, _ := confirmedOrder(t, s, 1)
	require.NoError(t, s.Cancel(context.Background(), o.ID, p.UserID))
	require.NoError(t, s.Cancel(context.Background(), o.ID, p.UserID))
	require.Equal(t, []string{"order.created", "order.confirmed", "order.cancelled"}, eventTypes(t, o.ID))
}

func TestCancelConfirmed_OnlyTheOwner(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	_, o, seats, _ := confirmedOrder(t, s, 1)

	err := s.Cancel(context.Background(), o.ID, uuid.New())
	require.ErrorIs(t, err, reservation.ErrOrderNotFound)
	require.Equal(t, "confirmed", orderStatus(t, o.ID))
	require.Equal(t, "booked", seatState(t, seats[0]).Status)
}

func TestCancelConfirmed_ConcurrentCancelsEmitOneEvent(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	p, o, _, _ := confirmedOrder(t, s, 3)

	var wg sync.WaitGroup
	errs := make([]error, 20)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = s.Cancel(context.Background(), o.ID, p.UserID) }()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.Equal(t, []string{"order.created", "order.confirmed", "order.cancelled"}, eventTypes(t, o.ID))
}

func TestCancelConfirmed_FreedSeatsCanBeBoughtAgain(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	p, o, seats, show := confirmedOrder(t, s, 2)
	require.NoError(t, s.Cancel(context.Background(), o.ID, p.UserID))

	next, err := s.Reserve(context.Background(), params(show, seats...))
	require.NoError(t, err)
	require.Equal(t, "pending", next.Status)
}
