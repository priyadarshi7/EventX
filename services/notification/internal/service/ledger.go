package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/priyadarshi7/eventx/services/notification/internal/db"
)

type PGLedger struct{ q *db.Queries }

func NewPGLedger(d db.DBTX) *PGLedger { return &PGLedger{db.New(d)} }

func (l *PGLedger) Seen(ctx context.Context, id uuid.UUID) (bool, error) {
	n, err := l.q.GetNotification(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return n.Status != StatusFailed, nil // a failed event may be replayed from the dead-letter topic
}

func (l *PGLedger) Record(ctx context.Context, r Record) error {
	return l.q.RecordNotification(ctx, db.RecordNotificationParams{
		EventID: r.EventID, OrderID: r.OrderID, UserID: r.UserID, Kind: r.Kind, Status: r.Status, Detail: r.Detail,
	})
}
