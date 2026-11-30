package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/priyadarshi7/eventx/services/auth/internal/db"
)

// PgStore is the real Store. Embedding *db.Queries promotes all the sqlc
// methods, so only InTx is written by hand.
type PgStore struct {
	*db.Queries
	pool *pgxpool.Pool // nil inside a transaction
}

func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{Queries: db.New(pool), pool: pool}
}

func (s *PgStore) InTx(ctx context.Context, fn func(Store) error) error {
	if s.pool == nil { // already inside a transaction: join it
		return fn(s)
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	// After a successful Commit this returns ErrTxClosed, which we ignore.
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(&PgStore{Queries: s.Queries.WithTx(tx)}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
