// Package directory asks the services that OWN a fact for it, instead of copying their
// data. Events carry ids; names and addresses are looked up when needed, so they are
// never stale and never stored here.
package directory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	authv1 "github.com/priyadarshi7/eventx/libs/pb/gen/eventx/auth/v1"
	"github.com/priyadarshi7/eventx/libs/rpc"
)

// ErrNotFound is a definitive answer ("no such thing"), as opposed to a failure to ask.
var ErrNotFound = errors.New("not found")

type User struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
	Name  string    `json:"name"`
}

type Users interface {
	User(ctx context.Context, id uuid.UUID) (User, error)
}

type Events interface {
	Title(ctx context.Context, eventID uuid.UUID) (string, error)
}

// httpGetter reads catalog's PUBLIC HTTP API (event titles are public data).
type httpGetter struct {
	base   string
	client *http.Client
}

func newGetter(base string) httpGetter {
	return httpGetter{base: strings.TrimRight(base, "/"), client: &http.Client{Timeout: 5 * time.Second}}
}

func (g httpGetter) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode != http.StatusOK:
		// 401/5xx are OUR problem or an outage, never "the user does not exist".
		return fmt.Errorf("GET %s: status %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// AuthClient asks auth for a user over gRPC.
type AuthClient struct{ rpc authv1.UserServiceClient }

// NewAuth wraps a connection made with rpc.Dial (token, request id, default deadline).
func NewAuth(conn grpc.ClientConnInterface) *AuthClient {
	return &AuthClient{rpc: authv1.NewUserServiceClient(conn)}
}

func (c *AuthClient) User(ctx context.Context, id uuid.UUID) (User, error) {
	resp, err := c.rpc.GetUser(ctx, &authv1.GetUserRequest{Id: id.String()})
	if err != nil {
		if rpc.Code(err) == codes.NotFound {
			return User{}, ErrNotFound // a definitive answer: the user was deleted
		}
		// UNAVAILABLE, DEADLINE_EXCEEDED, INTERNAL, UNAUTHENTICATED are OUR problem or an outage,
		// never "the user does not exist".
		return User{}, fmt.Errorf("auth GetUser: %w", err)
	}
	got, err := uuid.Parse(resp.GetUser().GetId())
	if err != nil {
		return User{}, fmt.Errorf("auth sent an unreadable user: %w", err)
	}
	return User{ID: got, Email: resp.GetUser().GetEmail(), Name: resp.GetUser().GetName()}, nil
}

type CatalogClient struct{ g httpGetter }

func NewCatalog(baseURL string) *CatalogClient { return &CatalogClient{newGetter(baseURL)} }

func (c *CatalogClient) Title(ctx context.Context, id uuid.UUID) (string, error) {
	var e struct {
		Title string `json:"title"`
	}
	if err := c.g.get(ctx, "/events/"+url.PathEscape(id.String()), &e); err != nil {
		return "", err
	}
	return e.Title, nil
}
