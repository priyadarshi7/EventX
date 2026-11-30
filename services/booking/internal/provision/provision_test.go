package provision_test

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	catalogv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/catalog/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/booking/internal/provision"
)

func TestBuildSeats(t *testing.T) {
	seats, err := provision.BuildSeats(
		[]provision.LayoutRow{{Row: "A", Seats: 2, Tier: "recliner"}, {Row: "B", Seats: 3, Tier: "prime"}},
		map[string]int32{"recliner": 90000, "prime": 45000})
	require.NoError(t, err)
	require.Len(t, seats, 5)
	require.Equal(t, provision.Seat{Label: "A1", Tier: "recliner", Price: 90000}, seats[0])
	require.Equal(t, provision.Seat{Label: "B3", Tier: "prime", Price: 45000}, seats[4])
}

func TestBuildSeats_Rejects(t *testing.T) {
	prices := map[string]int32{"t": 100}
	row := func(r string, n int, tier string) []provision.LayoutRow {
		return []provision.LayoutRow{{Row: r, Seats: n, Tier: tier}}
	}
	many := make([]provision.LayoutRow, 0, 60)
	for i := 0; i < 60; i++ {
		many = append(many, provision.LayoutRow{Row: string(rune('A'+i/26)) + string(rune('A'+i%26)), Seats: 80, Tier: "t"})
	}
	cases := map[string]struct {
		layout []provision.LayoutRow
		prices map[string]int32
	}{
		"empty":         {nil, prices},
		"bad label":     {row("a1", 5, "t"), prices},
		"duplicate row": {append(row("A", 1, "t"), row("A", 1, "t")...), prices},
		"zero seats":    {row("A", 0, "t"), prices},
		"too many":      {row("A", 81, "t"), prices},
		"unpriced tier": {row("A", 5, "gold"), prices},
		"zero price":    {row("A", 5, "t"), map[string]int32{"t": 0}},
		"absurd price":  {row("A", 5, "t"), map[string]int32{"t": 10_000_001}},
		"over capacity": {many, prices},
	}
	for name, c := range cases {
		_, err := provision.BuildSeats(c.layout, c.prices)
		require.ErrorIs(t, err, provision.ErrInvalidShow, name)
	}
}

// fakeShows is the catalog's gRPC API with a scripted answer.
type fakeShows struct {
	catalogv1.UnimplementedShowServiceServer
	mu   sync.Mutex
	resp *catalogv1.GetShowResponse
	err  error
}

func (f *fakeShows) set(resp *catalogv1.GetShowResponse, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resp, f.err = resp, err
}

func (f *fakeShows) GetShow(_ context.Context, _ *catalogv1.GetShowRequest) (*catalogv1.GetShowResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resp, f.err
}

func TestGRPCCatalog(t *testing.T) {
	id := uuid.New()
	fake := &fakeShows{}
	srv := grpc.NewServer()
	catalogv1.RegisterShowServiceServer(srv, fake)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	conn, err := rpc.Dial("passthrough:///bufnet", "t", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	defer conn.Close()
	c := provision.NewGRPCCatalog(conn)
	ctx := context.Background()

	show := func(showID uuid.UUID) *catalogv1.GetShowResponse {
		return &catalogv1.GetShowResponse{Show: &catalogv1.Show{
			Id: showID.String(), EventId: uuid.NewString(), StartsAt: timestamppb.New(time.Now().Add(time.Hour)),
			ScreenName: "Audi 1", VenueName: "PVR",
			Prices: []*catalogv1.TierPrice{{Tier: "prime", PricePaise: 45000}},
			Layout: []*catalogv1.LayoutRow{{Row: "A", Seats: 3, Tier: "prime"}},
		}}
	}

	fake.set(show(id), nil)
	d, err := c.FetchShow(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "PVR", d.VenueName)
	require.Equal(t, int32(45000), d.Prices["prime"])
	require.Equal(t, []provision.LayoutRow{{Row: "A", Seats: 3, Tier: "prime"}}, d.Layout)

	// An unknown show is an ANSWER (it must never count against the circuit breaker).
	fake.set(nil, status.Error(codes.NotFound, "no"))
	_, err = c.FetchShow(ctx, id)
	require.ErrorIs(t, err, provision.ErrShowNotFound)

	// Anything that means "could not find out" is unavailability.
	for _, code := range []codes.Code{codes.Internal, codes.Unavailable, codes.DeadlineExceeded, codes.Unauthenticated} {
		fake.set(nil, status.Error(code, "x"))
		_, err = c.FetchShow(ctx, id)
		require.ErrorIs(t, err, provision.ErrCatalogUnavailable, code.String())
	}

	// A response about a DIFFERENT show must never be stored under this id.
	fake.set(show(uuid.New()), nil)
	_, err = c.FetchShow(ctx, id)
	require.ErrorIs(t, err, provision.ErrInvalidShow)

	// An empty response is not a show.
	fake.set(&catalogv1.GetShowResponse{}, nil)
	_, err = c.FetchShow(ctx, id)
	require.ErrorIs(t, err, provision.ErrInvalidShow)

	// The peer going away is unavailability, not "no such show".
	srv.Stop()
	_, err = c.FetchShow(ctx, id)
	require.ErrorIs(t, err, provision.ErrCatalogUnavailable, "connection refused")
}
