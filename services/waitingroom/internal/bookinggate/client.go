// Package bookinggate tells booking which events need an admission pass.
//
// It forwards the token of the admin who asked. So the waiting room, which faces the crowd,
// holds no service secret: it can change booking's gates only while an admin is asking it to,
// and booking checks that admin itself.
package bookinggate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const timeout = 3 * time.Second

type Client struct {
	base string
	http *http.Client
}

func New(bookingURL string) (*Client, error) {
	u, err := url.Parse(bookingURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("BOOKING_URL must be a URL like http://booking:8082, not %q", bookingURL)
	}
	return &Client{base: strings.TrimRight(bookingURL, "/"), http: &http.Client{
		Timeout: timeout,
		// A redirect would send the admin's token somewhere we did not choose.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Require closes every show of the event to buyers without a pass. Safe to repeat.
func (c *Client) Require(ctx context.Context, adminToken string, event uuid.UUID, maxTickets int, until time.Time) error {
	body, err := json.Marshal(map[string]any{"max_tickets": maxTickets, "expires_at": until.UTC()})
	if err != nil {
		return err
	}
	return c.send(ctx, http.MethodPut, adminToken, event, body)
}

// Lift opens the event again. Safe to repeat.
func (c *Client) Lift(ctx context.Context, adminToken string, event uuid.UUID) error {
	return c.send(ctx, http.MethodDelete, adminToken, event, nil)
}

// Gate is one event booking keeps closed.
type Gate struct {
	EventID    uuid.UUID `json:"event_id"`
	MaxTickets int       `json:"max_tickets"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// List returns the events booking is keeping closed right now.
func (c *Client) List(ctx context.Context, adminToken string) ([]Gate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/internal/gates", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+adminToken)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("booking: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("booking answered %d", res.StatusCode)
	}
	var out struct {
		Items []Gate `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("booking: %w", err)
	}
	return out.Items, nil
}

func (c *Client) send(ctx context.Context, method, token string, event uuid.UUID, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/internal/gates/"+event.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("booking: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		detail, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("booking answered %d: %s", res.StatusCode, strings.TrimSpace(string(detail)))
	}
	return nil
}
