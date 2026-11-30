package directory_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/priyadarshi7/eventx/libs/obs"
	authv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/auth/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/notification/internal/directory"
)

type fakeAuth struct {
	authv1.UnimplementedUserServiceServer
	resp   *authv1.GetUserResponse
	err    error
	gotMD  metadata.MD
	gotReq *authv1.GetUserRequest
}

func (f *fakeAuth) GetUser(ctx context.Context, r *authv1.GetUserRequest) (*authv1.GetUserResponse, error) {
	f.gotMD, _ = metadata.FromIncomingContext(ctx)
	f.gotReq = r
	return f.resp, f.err
}

func authClient(t *testing.T, f *fakeAuth) (*directory.AuthClient, *grpc.Server) {
	t.Helper()
	srv := grpc.NewServer()
	authv1.RegisterUserServiceServer(srv, f)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := rpc.Dial("passthrough:///bufnet", "svc-token",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return directory.NewAuth(conn), srv
}

func TestUserLookup(t *testing.T) {
	id := uuid.New()
	f := &fakeAuth{resp: &authv1.GetUserResponse{User: &authv1.User{Id: id.String(), Email: "a@b.dev", Name: "Asha"}}}
	c, _ := authClient(t, f)

	u, err := c.User(obs.WithRequestID(context.Background(), "req-9"), id)
	require.NoError(t, err)
	require.Equal(t, directory.User{ID: id, Email: "a@b.dev", Name: "Asha"}, u)
	require.Equal(t, id.String(), f.gotReq.GetId())
	require.Equal(t, []string{"svc-token"}, f.gotMD.Get(rpc.TokenKey))
	require.Equal(t, []string{"req-9"}, f.gotMD.Get(rpc.RequestIDKey), "the ticket's logs line up with the confirmation that caused it")
}

// The distinction notification depends on: NOT_FOUND means "the user was deleted: skip the ticket";
// everything else means "could not find out: retry the event".
func TestOnlyNotFoundMeansTheUserIsGone(t *testing.T) {
	id := uuid.New()

	gone := &fakeAuth{err: status.Error(codes.NotFound, "no")}
	c, _ := authClient(t, gone)
	_, err := c.User(context.Background(), id)
	require.ErrorIs(t, err, directory.ErrNotFound)

	for _, code := range []codes.Code{codes.Internal, codes.Unavailable, codes.DeadlineExceeded, codes.Unauthenticated, codes.InvalidArgument} {
		c, _ := authClient(t, &fakeAuth{err: status.Error(code, "x")})
		_, err := c.User(context.Background(), id)
		require.Error(t, err, code.String())
		require.NotErrorIs(t, err, directory.ErrNotFound, "%s is an outage or a bug of ours, never 'the user does not exist'", code)
	}

	// Auth being down is not "not found" either.
	c, srv := authClient(t, &fakeAuth{})
	srv.Stop()
	_, err = c.User(context.Background(), id)
	require.Error(t, err)
	require.NotErrorIs(t, err, directory.ErrNotFound)

	// A reply with garbage is an error to retry, not a user.
	c, _ = authClient(t, &fakeAuth{resp: &authv1.GetUserResponse{User: &authv1.User{Id: "x"}}})
	_, err = c.User(context.Background(), id)
	require.Error(t, err)
}

func TestCatalogTitle(t *testing.T) {
	id := uuid.New()
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/events/"+id.String(), r.URL.Path)
		require.Empty(t, r.Header.Get("X-Internal-Token"), "the public catalog API needs no service token")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"title":"Midnight in Mumbai"}`))
	}))
	defer srv.Close()
	c := directory.NewCatalog(srv.URL + "/")

	title, err := c.Title(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, "Midnight in Mumbai", title)

	status = http.StatusNotFound
	_, err = c.Title(context.Background(), id)
	require.ErrorIs(t, err, directory.ErrNotFound)

	status = http.StatusInternalServerError
	_, err = c.Title(context.Background(), id)
	require.Error(t, err)
	require.NotErrorIs(t, err, directory.ErrNotFound)
}
