package provision

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	catalogv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/catalog/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
)

// lookupTimeout bounds one catalog lookup (the concurrency cap and breaker sit on top of it).
const lookupTimeout = 3 * time.Second

// GRPCCatalog reads shows from the catalog service's gRPC API.
type GRPCCatalog struct {
	rpc catalogv1.ShowServiceClient
}

// NewGRPCCatalog wraps a connection made with rpc.Dial (token, request id, default deadline).
func NewGRPCCatalog(conn grpc.ClientConnInterface) *GRPCCatalog {
	return &GRPCCatalog{rpc: catalogv1.NewShowServiceClient(conn)}
}

func (c *GRPCCatalog) FetchShow(ctx context.Context, id uuid.UUID) (Detail, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()

	resp, err := c.rpc.GetShow(ctx, &catalogv1.GetShowRequest{Id: id.String()})
	if err != nil {
		switch rpc.Code(err) {
		case codes.NotFound:
			// An ANSWER, not a failure: it must never count against the circuit breaker.
			return Detail{}, ErrShowNotFound
		case codes.InvalidArgument:
			return Detail{}, fmt.Errorf("%w: %v", ErrInvalidShow, err)
		}
		// UNAVAILABLE, DEADLINE_EXCEEDED, INTERNAL, UNAUTHENTICATED...: we could not find out.
		return Detail{}, fmt.Errorf("%w: %v", ErrCatalogUnavailable, err)
	}
	sh := resp.GetShow()
	got, err := uuid.Parse(sh.GetId())
	if err != nil || got != id { // never trust the response to be about the show we asked for
		return Detail{}, fmt.Errorf("%w: asked for %s, got %q", ErrInvalidShow, id, sh.GetId())
	}
	eventID, err := uuid.Parse(sh.GetEventId())
	if err != nil {
		return Detail{}, fmt.Errorf("%w: bad event id %q", ErrInvalidShow, sh.GetEventId())
	}

	prices := make(map[string]int32, len(sh.GetPrices()))
	for _, p := range sh.GetPrices() {
		prices[p.GetTier()] = p.GetPricePaise()
	}
	layout := make([]LayoutRow, 0, len(sh.GetLayout()))
	for _, r := range sh.GetLayout() {
		layout = append(layout, LayoutRow{Row: r.GetRow(), Seats: int(r.GetSeats()), Tier: r.GetTier()})
	}
	return Detail{
		ID: got, EventID: eventID, VenueName: sh.GetVenueName(), Screen: sh.GetScreenName(),
		StartsAt: sh.GetStartsAt().AsTime(), Layout: layout, Prices: prices,
	}, nil
}
