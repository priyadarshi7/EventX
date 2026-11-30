// Hand-written, unlike its neighbours: sqlc generates single statements, and this needs
// several in one transaction.

package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrStorageFull: the partner's pictures already take all of their allowance.
var ErrStorageFull = errors.New("db: storage allowance used up")

type ReserveWithinQuotaParams struct {
	Image ReserveEventImageParams
	Owner uuid.UUID
	// LimitBytes is the allowance; ReservedBytes is the most one picture may take.
	LimitBytes    int64
	ReservedBytes int64
}

// ReserveWithinQuota is ReserveEventImage for a partner: it takes a place only if the largest
// possible picture still fits in their allowance.
//
// Counting and then inserting is not safe on its own: two requests would both count, both see
// room, and both insert. A lock on the partner, held until the transaction ends, makes them
// take turns. The count is a separate statement after the lock, so it sees what the previous
// holder committed.
func (q *Queries) ReserveWithinQuota(ctx context.Context, arg ReserveWithinQuotaParams) (EventImage, error) {
	pool, ok := q.db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return EventImage{}, errors.New("db: this connection cannot start a transaction")
	}
	var img EventImage
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		qtx := q.WithTx(tx)
		if err := qtx.LockPartnerStorage(ctx, arg.Owner.String()); err != nil {
			return fmt.Errorf("lock partner storage: %w", err)
		}
		used, err := qtx.PartnerStorageBytes(ctx, PartnerStorageBytesParams{Owner: arg.Owner, ReservedBytes: arg.ReservedBytes})
		if err != nil {
			return fmt.Errorf("count partner storage: %w", err)
		}
		if used+arg.ReservedBytes > arg.LimitBytes {
			return ErrStorageFull
		}
		img, err = qtx.ReserveEventImage(ctx, arg.Image)
		return err
	})
	return img, err
}
