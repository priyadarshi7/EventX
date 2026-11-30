// Package grpcapi serves catalog's service-to-service API over gRPC. Booking uses it to learn
// about a show it does not own. The public HTTP GET /shows/{id} stays (the web app reads it);
// both are built from the same cached store, so they cannot disagree.
package grpcapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	catalogv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/catalog/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
)

// Store is the part of the (cached) catalog store this API needs.
type Store interface {
	GetShowDetail(ctx context.Context, id uuid.UUID) (db.GetShowDetailRow, error)
	ListShowPrices(ctx context.Context, showID uuid.UUID) ([]db.ShowPrice, error)
	GetScreen(ctx context.Context, id uuid.UUID) (db.Screen, error)
}

type Server struct {
	catalogv1.UnimplementedShowServiceServer
	store Store
}

func New(s Store) *Server { return &Server{store: s} }

type layoutRow struct {
	Row   string `json:"row"`
	Seats int32  `json:"seats"`
	Tier  string `json:"tier"`
}

func (s *Server) GetShow(ctx context.Context, req *catalogv1.GetShowRequest) (*catalogv1.GetShowResponse, error) {
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, rpc.Error(codes.InvalidArgument, "INVALID_ID", "id must be a UUID")
	}
	sh, err := s.store.GetShowDetail(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, rpc.Error(codes.NotFound, "SHOW_NOT_FOUND", "show not found")
	}
	if err != nil {
		return nil, internal("get show", err)
	}
	prices, err := s.store.ListShowPrices(ctx, id)
	if err != nil {
		return nil, internal("list prices", err)
	}
	screen, err := s.store.GetScreen(ctx, sh.ScreenID)
	if err != nil {
		return nil, internal("get screen", err)
	}
	var layout []layoutRow
	if err := json.Unmarshal(screen.Layout, &layout); err != nil {
		return nil, internal("decode layout", err)
	}

	out := &catalogv1.Show{
		Id: sh.ID.String(), EventId: sh.EventID.String(), StartsAt: timestamppb.New(sh.StartsAt),
		ScreenName: sh.ScreenName, VenueName: sh.VenueName,
	}
	for _, p := range prices {
		out.Prices = append(out.Prices, &catalogv1.TierPrice{Tier: p.Tier, PricePaise: p.PricePaise})
	}
	for _, r := range layout {
		out.Layout = append(out.Layout, &catalogv1.LayoutRow{Row: r.Row, Seats: r.Seats, Tier: r.Tier})
	}
	return &catalogv1.GetShowResponse{Show: out}, nil
}

func internal(what string, err error) error {
	slog.Error("grpc "+what, "error", err)
	return rpc.Error(codes.Internal, "INTERNAL", "internal error")
}
