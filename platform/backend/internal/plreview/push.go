package plreview

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushqueue"
)

// PushReadiness is which push services this deployment holds keys for.
type PushReadiness = pushqueue.Readiness

// PushReadinessFrom reads the settings the existing application reads.
var PushReadinessFrom = pushqueue.From

// queuePush is push.enqueue for a notice raised or brought back: a delivery
// row and a durable event per device. It runs in a savepoint of its own, so a
// phone copy never undoes the notice.
func (s *ReviewService) queuePush(ctx context.Context, tx pgx.Tx, notificationID, recipient string, now time.Time) error {
	return s.push.QueueCopy(ctx, tx, notificationID, recipient, now)
}
