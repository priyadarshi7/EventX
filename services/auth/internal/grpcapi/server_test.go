package grpcapi_test

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	authv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/auth/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
	"github.com/priyadarshi7/eventx/services/auth/internal/db"
	"github.com/priyadarshi7/eventx/services/auth/internal/grpcapi"
	"github.com/priyadarshi7/eventx/services/auth/internal/service"
)

const token = "svc-token"

type fakeUsers struct {
	u   db.User
	err error
}

func (f fakeUsers) UserByID(_ context.Context, id uuid.UUID) (db.User, error) {
	if f.err != nil {
		return db.User{}, f.err
	}
	if id != f.u.ID {
		return db.User{}, service.ErrUserNotFound
	}
	return f.u, nil
}

// client runs the real server (with its interceptors) in memory and dials it with the given token.
func client(t *testing.T, users grpcapi.UserLookup, tok string) authv1.UserServiceClient {
	t.Helper()
	srv, err := rpc.NewServer("auth-test", token)
	require.NoError(t, err)
	authv1.RegisterUserServiceServer(srv, grpcapi.New(users))
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := rpc.Dial("passthrough:///bufnet", tok,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return authv1.NewUserServiceClient(conn)
}

func TestGetUser(t *testing.T) {
	hash := "secret-hash"
	u := db.User{ID: uuid.New(), Email: "a@b.dev", Name: "Asha", Role: "admin", PasswordHash: &hash}
	c := client(t, fakeUsers{u: u}, token)
	ctx := context.Background()

	resp, err := c.GetUser(ctx, &authv1.GetUserRequest{Id: u.ID.String()})
	require.NoError(t, err)
	require.Equal(t, "a@b.dev", resp.GetUser().GetEmail())
	require.Equal(t, "Asha", resp.GetUser().GetName())
	// The contract has no field for credentials or the role: only what a notification needs.
	require.NotContains(t, resp.String(), "secret-hash")
	require.NotContains(t, resp.String(), "admin")

	_, err = c.GetUser(ctx, &authv1.GetUserRequest{Id: uuid.NewString()})
	require.Equal(t, codes.NotFound, status.Code(err), "a definitive answer: the account does not exist")
	_, err = c.GetUser(ctx, &authv1.GetUserRequest{Id: "not-a-uuid"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestServiceTokenIsRequired(t *testing.T) {
	u := db.User{ID: uuid.New(), Email: "a@b.dev", Name: "Asha"}
	for _, tok := range []string{"", "wrong"} {
		_, err := client(t, fakeUsers{u: u}, tok).GetUser(context.Background(), &authv1.GetUserRequest{Id: u.ID.String()})
		require.Equal(t, codes.Unauthenticated, status.Code(err), "token %q", tok)
	}
}

func TestAServerWithoutATokenRefusesToStart(t *testing.T) {
	_, err := rpc.NewServer("auth-test", "")
	require.Error(t, err, "an unset INTERNAL_TOKEN must not mean 'no authentication'")
}

// A database failure is INTERNAL and must never read as "the user does not exist": notification
// would skip the ticket instead of retrying it.
func TestAnOutageIsNotNotFound(t *testing.T) {
	c := client(t, fakeUsers{err: errors.New("secret database detail")}, token)
	_, err := c.GetUser(context.Background(), &authv1.GetUserRequest{Id: uuid.NewString()})
	require.Equal(t, codes.Internal, status.Code(err))
	require.NotContains(t, err.Error(), "secret database detail")
}
