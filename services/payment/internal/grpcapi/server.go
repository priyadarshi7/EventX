// Package grpcapi serves payment's service-to-service API: the commands the booking saga sends.
// It is on its own port and every call must carry the service token (libs/rpc).
package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	"github.com/priyadarshi7/eventx/libs/obs"
	paymentv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/payment/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/payment/internal/service"
)

// Refunder is the part of the payment service this API needs.
type Refunder interface {
	RequestRefund(ctx context.Context, orderID, paymentID uuid.UUID, reason string) (service.RefundState, error)
}

type Server struct {
	paymentv1.UnimplementedPaymentInternalServiceServer
	payments Refunder
}

func New(p Refunder) *Server { return &Server{payments: p} }

const maxReason = 100

func (s *Server) RequestRefund(ctx context.Context, req *paymentv1.RequestRefundRequest) (*paymentv1.RequestRefundResponse, error) {
	orderID, err := uuid.Parse(req.GetOrderId())
	if err != nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_ORDER_ID", "order_id must be a UUID")
	}
	paymentID := uuid.Nil
	if raw := req.GetPaymentId(); raw != "" {
		if paymentID, err = uuid.Parse(raw); err != nil {
			return nil, rpc.Error(codes.InvalidArgument, "INVALID_PAYMENT_ID", "payment_id must be a UUID or empty")
		}
	}
	reason := req.GetReason()
	if reason == "" || len(reason) > maxReason {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_REASON", "a short reason is required")
	}

	state, err := s.payments.RequestRefund(ctx, orderID, paymentID, reason)
	switch {
	case errors.Is(err, service.ErrNotFound):
		return nil, rpc.Error(codes.NotFound, "PAYMENT_NOT_FOUND", "no such payment for this order")
	case err != nil:
		slog.Error("grpc refund command failed", "request_id", obs.RequestID(ctx), "order", orderID, "error", err)
		return nil, rpc.Error(codes.Internal, "INTERNAL", "something went wrong")
	}
	return &paymentv1.RequestRefundResponse{Status: toProto(state)}, nil
}

func toProto(s service.RefundState) paymentv1.RefundStatus {
	switch s {
	case service.RefundPending:
		return paymentv1.RefundStatus_REFUND_STATUS_PENDING
	case service.Refunded:
		return paymentv1.RefundStatus_REFUND_STATUS_REFUNDED
	case service.NothingToRefund:
		return paymentv1.RefundStatus_REFUND_STATUS_NOTHING_TO_REFUND
	}
	return paymentv1.RefundStatus_REFUND_STATUS_UNSPECIFIED
}
