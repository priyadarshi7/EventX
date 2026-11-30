// Package oauthstate keeps OAuth "state" -> PKCE verifier pairs in Redis.
package oauthstate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type Store struct {
	rdb *redis.Client
}

func New(rdb *redis.Client) *Store { return &Store{rdb: rdb} }

func key(state string) string { return "oauth:state:" + state }

func (s *Store) Put(ctx context.Context, state, verifier string, ttl time.Duration) error {
	if err := s.rdb.Set(ctx, key(state), verifier, ttl).Err(); err != nil {
		return fmt.Errorf("put oauth state: %w", err)
	}
	return nil
}

// Take reads and deletes in ONE atomic command (GETDEL), so a state can be
// redeemed at most once even if two callbacks race.
func (s *Store) Take(ctx context.Context, state string) (string, bool, error) {
	v, err := s.rdb.GetDel(ctx, key(state)).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("take oauth state: %w", err)
	}
	return v, true, nil
}
