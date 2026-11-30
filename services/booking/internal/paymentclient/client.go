// Package paymentclient is how the saga coordinator commands the payment service.
package paymentclient

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	paymentv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/payment/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
)

// ErrUnknownPayment: payment has no such payment for the order. Repeating the command cannot fix
// that, so a person has to look.
var ErrUnknownPayment = errors.New("the payment service does not know this payment")

type Client struct {
	rpc paymentv1.PaymentInternalServiceClient
}

// New wraps a connection made with rpc.Dial (token, request id, default deadline).
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{rpc: paymentv1.NewPaymentInternalServiceClient(conn)}
}

// RequestRefund sends the refund command. settled is true only when there is nothing left to do:
// the money is back, or none was ever taken. Anything unclear is false, and the caller repeats.
func (c *Client) RequestRefund(ctx context.Context, orderID, paymentID uuid.UUID, reason string) (settled bool, err error) {
	id := ""
	if paymentID != uuid.Nil {
		id = paymentID.String()
	}
	resp, err := c.rpc.RequestRefund(ctx, &paymentv1.RequestRefundRequest{OrderId: orderID.String(), PaymentId: id, Reason: reason})
	if err != nil {
		if rpc.Code(err) == codes.NotFound {
			return false, ErrUnknownPayment
		}
		return false, fmt.Errorf("refund command (%s): %w", rpc.Code(err), err)
	}
	switch resp.GetStatus() {
	case paymentv1.RefundStatus_REFUND_STATUS_REFUNDED, paymentv1.RefundStatus_REFUND_STATUS_NOTHING_TO_REFUND:
		return true, nil
	case paymentv1.RefundStatus_REFUND_STATUS_PENDING:
		return false, nil
	}
	// UNSPECIFIED, or a value added by a newer payment service: never assume the money went back.
	return false, fmt.Errorf("refund command: unknown status %v", resp.GetStatus())
}
