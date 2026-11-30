// Package webrefresh tells the website that an event changed, so it drops the copy it saved
// instead of showing it until it grows old.
//
// It is a hint, not part of the change: the database is already updated. If the message is
// lost, the website still catches up on its own timetable. So it is sent in the background
// and a failure is only logged.
package webrefresh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	timeout = 5 * time.Second
	// Anyone who knows the secret can make the website throw away its saved pages.
	minSecret = 16
)

type Client struct {
	url, secret string
	http        *http.Client
	pending     sync.WaitGroup
}

// New takes the full address of the website's refresh hook and the secret they share.
func New(address, secret string) (*Client, error) {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("webrefresh: %q is not an http(s) address", address)
	}
	if len(secret) < minSecret {
		return nil, errors.New("webrefresh: the secret must be at least 16 characters")
	}
	return &Client{url: address, secret: secret, http: &http.Client{
		Timeout: timeout,
		// Never carry the secret to wherever a redirect points.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// EventChanged sends the message without making the caller wait.
func (c *Client) EventChanged(id uuid.UUID) {
	c.pending.Add(1)
	go func() {
		defer c.pending.Done()
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := c.send(ctx, id); err != nil {
			slog.Warn("website not told about a change; it will catch up by itself", "event_id", id, "error", err)
		}
	}()
}

// Wait returns once every message has been sent or given up on.
func (c *Client) Wait() { c.pending.Wait() }

func (c *Client) send(ctx context.Context, id uuid.UUID) error {
	body, err := json.Marshal(map[string]string{"event_id": id.String()})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.secret)
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096)) // lets the connection be reused
	if res.StatusCode >= 300 {
		return fmt.Errorf("the website answered %d", res.StatusCode)
	}
	return nil
}
