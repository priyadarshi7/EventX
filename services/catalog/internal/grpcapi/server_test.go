package grpcapi_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	catalogv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/catalog/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/catalog/internal/db"
	"github.com/priyadarshi7/eventx/services/catalog/internal/grpcapi"
)

const token = "svc-token"

type fakeStore struct {
	show    db.GetShowDetailRow
	prices  []db.ShowPrice
	layout  string
	showErr error
	dbErr   error
}

func (f fakeStore) GetShowDetail(_ context.Context, id uuid.UUID) (db.GetShowDetailRow, error) {
	if f.showErr != nil {
		return db.GetShowDetailRow{}, f.showErr
	}
	if id != f.show.ID {
		return db.GetShowDetailRow{}, pgx.ErrNoRows
	}
	return f.show, nil
}

func (f fakeStore) ListShowPrices(context.Context, uuid.UUID) ([]db.ShowPrice, error) {
	return f.prices, f.dbErr
}

func (f fakeStore) GetScreen(context.Context, uuid.UUID) (db.Screen, error) {
	return db.Screen{Layout: []byte(f.layout)}, f.dbErr
}

func client(t *testing.T, store grpcapi.Store, tok string) catalogv1.ShowServiceClient {
	t.Helper()
	srv, err := rpc.NewServer("catalog-test", token)
	require.NoError(t, err)
	catalogv1.RegisterShowServiceServer(srv, grpcapi.New(store))
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := rpc.Dial("passthrough:///bufnet", tok,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return catalogv1.NewShowServiceClient(conn)
}

func sample() fakeStore {
	id := uuid.New()
	return fakeStore{
		show: db.GetShowDetailRow{
			ID: id, EventID: uuid.New(), ScreenID: uuid.New(), StartsAt: time.Now().Add(time.Hour),
			ScreenName: "Audi 1", VenueName: "PVR Phoenix",
		},
		prices: []db.ShowPrice{{Tier: "gold", PricePaise: 45000}, {Tier: "silver", PricePaise: 30000}},
		layout: `[{"row":"A","seats":12,"tier":"gold"},{"row":"B","seats":8,"tier":"silver"}]`,
	}
}

func TestGetShow(t *testing.T) {
	st := sample()
	c := client(t, st, token)
	ctx := context.Background()

	resp, err := c.GetShow(ctx, &catalogv1.GetShowRequest{Id: st.show.ID.String()})
	require.NoError(t, err)
	sh := resp.GetShow()
	require.Equal(t, st.show.ID.String(), sh.GetId())
	require.Equal(t, st.show.EventID.String(), sh.GetEventId())
	require.Equal(t, "PVR Phoenix", sh.GetVenueName())
	require.Equal(t, "Audi 1", sh.GetScreenName())
	require.WithinDuration(t, st.show.StartsAt, sh.GetStartsAt().AsTime(), time.Millisecond)
	require.Len(t, sh.GetPrices(), 2)
	require.Equal(t, int32(45000), sh.GetPrices()[0].GetPricePaise())
	require.Equal(t, "gold", sh.GetLayout()[0].GetTier())
	require.Equal(t, int32(12), sh.GetLayout()[0].GetSeats())
	require.Equal(t, "B", sh.GetLayout()[1].GetRow())

	// An unknown show is an answer.
	_, err = c.GetShow(ctx, &catalogv1.GetShowRequest{Id: uuid.NewString()})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = c.GetShow(ctx, &catalogv1.GetShowRequest{Id: "nope"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestServiceTokenIsRequired(t *testing.T) {
	st := sample()
	for _, tok := range []string{"", "wrong"} {
		_, err := client(t, st, tok).GetShow(context.Background(), &catalogv1.GetShowRequest{Id: st.show.ID.String()})
		require.Equal(t, codes.Unauthenticated, status.Code(err), "token %q", tok)
	}
}

func TestAServerWithoutATokenRefusesToStart(t *testing.T) {
	_, err := rpc.NewServer("catalog-test", "")
	require.Error(t, err)
}

// Failures on our side are INTERNAL (booking treats them as "could not find out"), never NOT_FOUND
// (booking would remember a real show as missing) and never leak internal detail.
func TestFailuresAreInternalAndDoNotLeak(t *testing.T) {
	cases := map[string]fakeStore{}
	bad := sample()
	bad.layout = `not json`
	cases["corrupt layout"] = bad
	down := sample()
	down.dbErr = errors.New("secret database detail")
	cases["db error"] = down
	gone := sample()
	gone.showErr = errors.New("secret database detail")
	cases["show lookup error"] = gone

	for name, st := range cases {
		_, err := client(t, st, token).GetShow(context.Background(), &catalogv1.GetShowRequest{Id: st.show.ID.String()})
		require.Equal(t, codes.Internal, status.Code(err), name)
		require.NotContains(t, err.Error(), "secret database detail", name)
	}
}
