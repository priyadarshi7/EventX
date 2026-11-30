package reservation_test

// Contract tests for the order lifecycle after Reserve:
//   Confirm(ctx, orderID) (Order, error)       held -> booked      (payment succeeded)
//   Cancel(ctx, orderID, userID) error         held -> available   (user gave up)
//   ExpireStale(ctx, batch) (int, error)       sweeper: lapsed holds -> available
// Errors: ErrOrderNotFound, ErrHoldExpired, ErrNotCancellable.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

func orderStatus(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var s string
	require.NoError(t, testPool(t).QueryRow(context.Background(),
		`SELECT status FROM orders WHERE id = $1`, id).Scan(&s))
	return s
}

func shortHold(p reservation.ReserveParams) reservation.ReserveParams {
	p.HoldFor = 200 * time.Millisecond
	return p
}

func lapse() { time.Sleep(350 * time.Millisecond) }

func TestConfirm_BooksSeatsAndIsIdempotent(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 3, 500)
	o, err := s.Reserve(ctx, params(show, seats[0], seats[1]))
	require.NoError(t, err)

	c, err := s.Confirm(ctx, o.ID)
	require.NoError(t, err)
	require.Equal(t, "confirmed", c.Status)
	require.Equal(t, o.TotalPaise, c.TotalPaise)
	for _, id := range seats[:2] {
		require.Equal(t, "booked", seatState(t, id).Status)
	}
	var heldUntilNull int
	require.NoError(t, testPool(t).QueryRow(ctx,
		`SELECT count(*) FROM seats WHERE order_id=$1 AND held_until IS NULL`, o.ID).Scan(&heldUntilNull))
	require.Equal(t, 2, heldUntilNull)

	// A duplicate payment webhook must be harmless.
	c2, err := s.Confirm(ctx, o.ID)
	require.NoError(t, err)
	require.Equal(t, "confirmed", c2.Status)
}

func TestConfirm_UnknownOrder(t *testing.T) {
	_, err := reservation.NewStore(testPool(t)).Confirm(context.Background(), uuid.New())
	require.ErrorIs(t, err, reservation.ErrOrderNotFound)
}

// Money arrived late, but nobody took the seats: the customer keeps them.
func TestConfirm_LateButSeatsStillOurs(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 2, 500)
	o, err := s.Reserve(ctx, shortHold(params(show, seats[0])))
	require.NoError(t, err)
	lapse()

	c, err := s.Confirm(ctx, o.ID)
	require.NoError(t, err)
	require.Equal(t, "confirmed", c.Status)
	require.Equal(t, "booked", seatState(t, seats[0]).Status)
}

// Hold lapsed AND someone else took the seat: confirm must fail, and must not
// disturb the new owner. (The payment layer will refund.)
func TestConfirm_LapsedAndStolen(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 2, 500)
	old, err := s.Reserve(ctx, shortHold(params(show, seats[0])))
	require.NoError(t, err)
	lapse()
	thief, err := s.Reserve(ctx, params(show, seats[0]))
	require.NoError(t, err)

	_, err = s.Confirm(ctx, old.ID)
	require.ErrorIs(t, err, reservation.ErrHoldExpired)
	st := seatState(t, seats[0])
	require.Equal(t, "held", st.Status)
	require.Equal(t, thief.ID, *st.OrderID)
	require.NotEqual(t, "confirmed", orderStatus(t, old.ID))
}

func TestCancel(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 2, 500)
	p := params(show, seats[0], seats[1])
	o, err := s.Reserve(ctx, p)
	require.NoError(t, err)

	require.ErrorIs(t, s.Cancel(ctx, o.ID, uuid.New()), reservation.ErrOrderNotFound, "another user's order looks nonexistent")
	require.Equal(t, "held", seatState(t, seats[0]).Status)

	require.NoError(t, s.Cancel(ctx, o.ID, p.UserID))
	require.Equal(t, "cancelled", orderStatus(t, o.ID))
	for _, id := range seats {
		st := seatState(t, id)
		require.Equal(t, "available", st.Status)
		require.Nil(t, st.OrderID)
	}
	require.NoError(t, s.Cancel(ctx, o.ID, p.UserID), "cancel twice is fine")

	// Freed seats are immediately bookable again.
	_, err = s.Reserve(ctx, params(show, seats[0], seats[1]))
	require.NoError(t, err)
}

func TestExpireStale(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 4, 500)
	lapsing, err := s.Reserve(ctx, shortHold(params(show, seats[0])))
	require.NoError(t, err)
	stolenFrom, err := s.Reserve(ctx, shortHold(params(show, seats[1])))
	require.NoError(t, err)
	fresh, err := s.Reserve(ctx, params(show, seats[2])) // 5 min hold
	require.NoError(t, err)
	lapse()
	thief, err := s.Reserve(ctx, params(show, seats[1])) // takes the lapsed seat
	require.NoError(t, err)

	_, err = s.ExpireStale(ctx, 100)
	require.NoError(t, err)

	require.Equal(t, "expired", orderStatus(t, lapsing.ID))
	require.Equal(t, "available", seatState(t, seats[0]).Status)

	require.Equal(t, "expired", orderStatus(t, stolenFrom.ID))
	st := seatState(t, seats[1])
	require.Equal(t, "held", st.Status, "sweeper must not free a seat that now belongs to someone else")
	require.Equal(t, thief.ID, *st.OrderID)

	require.Equal(t, "pending", orderStatus(t, fresh.ID))
	require.Equal(t, "held", seatState(t, seats[2]).Status)
}

func TestExpireStale_NeverTouchesConfirmed(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 1, 500)
	o, err := s.Reserve(ctx, shortHold(params(show, seats[0])))
	require.NoError(t, err)
	_, err = s.Confirm(ctx, o.ID)
	require.NoError(t, err)
	lapse()
	_, err = s.ExpireStale(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, "confirmed", orderStatus(t, o.ID))
	require.Equal(t, "booked", seatState(t, seats[0]).Status)
}

// Several sweeper replicas at once: no errors, no deadlocks, correct end state.
func TestExpireStale_ConcurrentSweepers(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	show, seats := seed(t, 30, 500)
	var orders []reservation.Order
	for _, id := range seats {
		o, err := s.Reserve(ctx, shortHold(params(show, id)))
		require.NoError(t, err)
		orders = append(orders, o)
	}
	lapse()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 8; j++ {
				if _, err := s.ExpireStale(ctx, 7); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	for i, o := range orders {
		require.Equal(t, "expired", orderStatus(t, o.ID))
		require.Equal(t, "available", seatState(t, seats[i]).Status)
	}
}

// Confirm and Cancel racing on one order: the end state must be coherent,
// never "confirmed order with available seats" or "cancelled order with booked seats".
func TestConfirmVsCancel_Race(t *testing.T) {
	s := reservation.NewStore(testPool(t))
	ctx := context.Background()
	for i := 0; i < 40; i++ {
		show, seats := seed(t, 1, 500)
		p := params(show, seats[0])
		o, err := s.Reserve(ctx, p)
		require.NoError(t, err)

		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = s.Confirm(ctx, o.ID) }()
		go func() { defer wg.Done(); _ = s.Cancel(ctx, o.ID, p.UserID) }()
		wg.Wait()

		switch orderStatus(t, o.ID) {
		case "confirmed":
			require.Equal(t, "booked", seatState(t, seats[0]).Status)
		case "cancelled":
			require.Equal(t, "available", seatState(t, seats[0]).Status)
		default:
			t.Fatalf("order left in %q", orderStatus(t, o.ID))
		}
	}
}
