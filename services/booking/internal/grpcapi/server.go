// Package grpcapi serves booking's service-to-service API over gRPC. It replaces the old
// /internal HTTP routes: same behaviour, but a typed contract (libs/pb), deadlines and status
// codes instead of hand-parsed JSON and HTTP statuses.
//
// Only the payment service calls this. It is served on its own port, and every call must carry
// the shared service token (enforced by libs/rpc), so a user's JWT cannot reach it.
package grpcapi

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	bookingv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/booking/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/booking/internal/reservation"
)

// PaymentWindow is how long a hold is stretched to once a payment starts: long enough for a slow
// bank OTP, so the seats are not sold to someone else mid-checkout.
const PaymentWindow = 15 * time.Minute

// Reason strings are part of the contract (callers branch on them).
const (
	ReasonHoldExpired      = "HOLD_EXPIRED"
	ReasonAlreadyConfirmed = "ALREADY_CONFIRMED"
	ReasonOrderNotFound    = "ORDER_NOT_FOUND"
)

// Orders is the part of the reservation store this API needs.
type Orders interface {
	BeginPayment(ctx context.Context, orderID, userID uuid.UUID, window time.Duration) (reservation.Order, error)
	PaymentReceived(ctx context.Context, orderID, paymentID uuid.UUID, amountPaise int64) (reservation.Decision, error)
}

type Server struct {
	bookingv1.UnimplementedBookingInternalServiceServer
	orders Orders
}

func New(o Orders) *Server { return &Server{orders: o} }

func (s *Server) BeginPayment(ctx context.Context, req *bookingv1.BeginPaymentRequest) (*bookingv1.BeginPaymentResponse, error) {
	orderID, err := uuid.Parse(req.GetOrderId())
	if err != nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_ORDER_ID", "order_id must be a UUID")
	}
	userID, err := uuid.Parse(req.GetUserId())
	if err != nil || userID == uuid.Nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_USER_ID", "user_id must be a UUID")
	}
	o, err := s.orders.BeginPayment(ctx, orderID, userID, PaymentWindow)
	if err != nil {
		return nil, mapError(err, "begin payment")
	}
	return &bookingv1.BeginPaymentResponse{Order: toProto(o)}, nil
}

func (s *Server) ReportPayment(ctx context.Context, req *bookingv1.ReportPaymentRequest) (*bookingv1.ReportPaymentResponse, error) {
	orderID, err := uuid.Parse(req.GetOrderId())
	if err != nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_ORDER_ID", "order_id must be a UUID")
	}
	paymentID, err := uuid.Parse(req.GetPaymentId())
	if err != nil || paymentID == uuid.Nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_PAYMENT_ID", "payment_id must be a UUID")
	}
	d, err := s.orders.PaymentReceived(ctx, orderID, paymentID, req.GetAmountPaise())
	if err != nil {
		return nil, mapError(err, "report payment")
	}
	decision := bookingv1.PaymentDecision_PAYMENT_DECISION_CONFIRMED
	if d.Refund {
		decision = bookingv1.PaymentDecision_PAYMENT_DECISION_REFUND
	}
	return &bookingv1.ReportPaymentResponse{Decision: decision, Reason: d.Reason, Order: toProto(d.Order)}, nil
}

// mapError turns domain errors into status codes. The split that matters to payment: these are
// DEFINITIVE answers about the order (NOT_FOUND, FAILED_PRECONDITION); everything else is "could
// not find out" and must be retried, never treated as a verdict.
func mapError(err error, what string) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, reservation.ErrOrderNotFound):
		return rpc.Error(codes.NotFound, ReasonOrderNotFound, "order not found")
	case errors.Is(err, reservation.ErrAlreadyConfirmed):
		return rpc.Error(codes.FailedPrecondition, ReasonAlreadyConfirmed, "order is already confirmed")
	case errors.Is(err, reservation.ErrHoldExpired):
		// Payment treats this as "the seats are gone": refund, do not retry.
		return rpc.Error(codes.FailedPrecondition, ReasonHoldExpired, "the hold lapsed and the seats were released")
	default:
		slog.Error("grpc order call failed", "what", what, "error", err)
		return rpc.Error(codes.Internal, "INTERNAL", "something went wrong")
	}
}

func toProto(o reservation.Order) *bookingv1.Order {
	seats := make([]string, len(o.SeatIDs))
	for i, id := range o.SeatIDs {
		seats[i] = id.String()
	}
	return &bookingv1.Order{
		Id: o.ID.String(), UserId: o.UserID.String(), ShowId: o.ShowID.String(), Status: o.Status,
		TotalPaise: o.TotalPaise, ExpiresAt: timestamppb.New(o.ExpiresAt), SeatIds: seats,
	}
}
