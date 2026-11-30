package reservation

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/priyadarshi7/eventx/libs/obs"
	"github.com/priyadarshi7/eventx/services/booking/internal/db"
)

// Event types booking announces on the "order.events" topic. Past tense on purpose: an
// event states a fact that already happened, it does not ask anyone to do anything.
const (
	EventOrderCreated   = "order.created"
	EventOrderConfirmed = "order.confirmed"
	EventOrderCancelled = "order.cancelled"
	EventOrderExpired   = "order.expired"
)

// emit writes the event into the outbox on the CALLER'S transaction. It must be called
// after the order's status was changed, and never outside a transaction.
func emit(ctx context.Context, q *db.Queries, orderID uuid.UUID, typ string) error {
	if err := q.EmitOrderEvent(ctx, db.EmitOrderEventParams{Type: typ, OrderID: orderID, RequestID: obs.RequestID(ctx)}); err != nil {
		return fmt.Errorf("emit %s: %w", typ, err)
	}
	return nil
}
