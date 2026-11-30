// Package bookingclient is payment's view of the booking service's internal API (gRPC).
//
// The errors are the contract that matters. "Booking said no, definitively" and
// "I could not reach booking" must never be confused: the first means refund the
// customer, the second means try again later. Treating a timeout as "no" would
// refund (or keep) money for seats that were in fact booked.
//
// With gRPC the split is explicit in the status code: NOT_FOUND and FAILED_PRECONDITION are
// verdicts about the order; UNAVAILABLE, DEADLINE_EXCEEDED, INTERNAL and UNAUTHENTICATED (we
// are misconfigured) are not.
package bookingclient

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	bookingv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/booking/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
)

var (
	ErrNotFound         = errors.New("order not found")
	ErrHoldExpired      = errors.New("hold expired; the seats are gone") // definitive
	ErrAlreadyConfirmed = errors.New("order already confirmed")
)

// Order is what booking tells us about an order: the amount is the only one we trust.
type Order struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	ShowID     uuid.UUID
	Status     string
	TotalPaise int64
	ExpiresAt  time.Time
}

type Client struct {
	rpc bookingv1.BookingInternalServiceClient
}

// New wraps a connection made with rpc.Dial (which adds the service token, the request id and a
// default deadline to every call).
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{rpc: bookingv1.NewBookingInternalServiceClient(conn)}
}

// BeginPayment verifies the order belongs to userID and stretches its hold.
func (c *Client) BeginPayment(ctx context.Context, orderID, userID uuid.UUID) (Order, error) {
	resp, err := c.rpc.BeginPayment(ctx, &bookingv1.BeginPaymentRequest{OrderId: orderID.String(), UserId: userID.String()})
	return fromProto(resp.GetOrder(), err)
}

// Decision is the saga coordinator's answer to "money arrived".
type Decision struct {
	Refund bool // false: the order is confirmed, keep the money
	Reason string
}

// ReportPayment tells booking that money arrived and returns what to do with it. Safe to repeat.
// Only an explicit decision counts: anything else is an error, and the caller asks again.
func (c *Client) ReportPayment(ctx context.Context, orderID, paymentID uuid.UUID, amountPaise int64) (Decision, error) {
	resp, err := c.rpc.ReportPayment(ctx, &bookingv1.ReportPaymentRequest{
		OrderId: orderID.String(), PaymentId: paymentID.String(), AmountPaise: amountPaise,
	})
	if err != nil {
		return Decision{}, classify(err)
	}
	switch resp.GetDecision() {
	case bookingv1.PaymentDecision_PAYMENT_DECISION_CONFIRMED:
		return Decision{}, nil
	case bookingv1.PaymentDecision_PAYMENT_DECISION_REFUND:
		if resp.GetReason() == "" {
			return Decision{}, fmt.Errorf("booking ordered a refund without a reason")
		}
		return Decision{Refund: true, Reason: resp.GetReason()}, nil
	}
	// UNSPECIFIED, or a decision added by a newer booking: never guess with money.
	return Decision{}, fmt.Errorf("booking sent no usable decision (%v)", resp.GetDecision())
}

func fromProto(o *bookingv1.Order, err error) (Order, error) {
	if err != nil {
		return Order{}, classify(err)
	}
	id, e1 := uuid.Parse(o.GetId())
	user, e2 := uuid.Parse(o.GetUserId())
	show, e3 := uuid.Parse(o.GetShowId())
	if e1 != nil || e2 != nil || e3 != nil {
		return Order{}, fmt.Errorf("booking sent an unreadable order")
	}
	return Order{
		ID: id, UserID: user, ShowID: show, Status: o.GetStatus(),
		TotalPaise: o.GetTotalPaise(), ExpiresAt: o.GetExpiresAt().AsTime(),
	}, nil
}

func classify(err error) error {
	switch rpc.Code(err) {
	case codes.NotFound:
		return ErrNotFound
	case codes.FailedPrecondition:
		switch rpc.Reason(err) {
		case "HOLD_EXPIRED":
			return ErrHoldExpired
		case "ALREADY_CONFIRMED":
			return ErrAlreadyConfirmed
		}
	}
	// UNAVAILABLE, DEADLINE_EXCEEDED, INTERNAL, UNAUTHENTICATED, anything unexpected:
	// not a verdict on the order. The caller keeps the money and tries again.
	return fmt.Errorf("booking call failed (%s): %w", rpc.Code(err), err)
}
