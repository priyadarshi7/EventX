// Package denylist records revoked access-token IDs (jti) in Redis.
package denylist

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type Denylist struct {
	rdb *redis.Client
}

func New(rdb *redis.Client) *Denylist { return &Denylist{rdb: rdb} }

func key(jti string) string { return "deny:" + jti }

// Deny blocks a token until it would have expired anyway, so the set never
// grows without bound. A non-positive ttl means it is already dead: no-op.
func (d *Denylist) Deny(ctx context.Context, jti string, ttl time.Duration) error {
	if ttl <= 0 {
		return nil
	}
	if err := d.rdb.Set(ctx, key(jti), 1, ttl).Err(); err != nil {
		return fmt.Errorf("deny jti: %w", err)
	}
	return nil
}

func (d *Denylist) IsDenied(ctx context.Context, jti string) (bool, error) {
	n, err := d.rdb.Exists(ctx, key(jti)).Result()
	if err != nil {
		return false, fmt.Errorf("check jti: %w", err)
	}
	return n > 0, nil
}
