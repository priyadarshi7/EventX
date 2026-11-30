// Package grpcapi serves auth's service-to-service API over gRPC (replacing GET /internal/users/{id}).
// Only what a notification needs is returned: no password hash, no role.
package grpcapi

import (
	"context"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	authv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/auth/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

// UserLookup is what other SERVICES may ask auth about a user.
type UserLookup interface {
	UserByID(ctx context.Context, id uuid.UUID) (db.User, error)
}

type Server struct {
	authv1.UnimplementedUserServiceServer
	users UserLookup
}

func New(u UserLookup) *Server { return &Server{users: u} }

func (s *Server) GetUser(ctx context.Context, req *authv1.GetUserRequest) (*authv1.GetUserResponse, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_ID", "id must be a UUID")
	}
	u, err := s.users.UserByID(ctx, id)
	switch {
	case errors.Is(err, service.ErrUserNotFound):
		// A definitive answer: the account does not exist (callers skip, they do not retry).
		return nil, rpc.Error(codes.NotFound, "USER_NOT_FOUND", "user not found")
	case err != nil:
		slog.Error("grpc user lookup", "error", err)
		return nil, rpc.Error(codes.Internal, "INTERNAL", "internal error")
	}
	return &authv1.GetUserResponse{User: &authv1.User{Id: u.ID.String(), Email: u.Email, Name: u.Name}}, nil
}
