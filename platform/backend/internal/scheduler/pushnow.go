package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/outbox"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pushqueue"
)

const (
	// pushGathers lets the notices of one save commit before the first send.
	pushGathers = 300 * time.Millisecond
	// pushAgain is when a burst's newest notice, held for the rest of it, is due.
	pushAgain = 11 * time.Second
	// pushListenRetry is the wait before listening again after a lost connection.
	pushListenRetry = 15 * time.Second
)

// SendPushNow sends phone and computer notifications as soon as they are
// queued, until ctx ends. It listens on a connection of its own; the
// outbox's minute drain sends whatever this misses. Any number may run: a
// queued copy is claimed by one of them.
func SendPushNow(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	writer := notificationcenter.NewWriter(pool, time.Now)
	worker := outbox.New(pool, time.Now, "go-push", logger).
		HandleOutside("notification.push", pushHandler()).
		OnDeadLetter(func(ctx context.Context, id, kind, lastError string) {
			tellDeadLetter(ctx, pool, writer, id, kind, lastError)
		})
	for ctx.Err() == nil {
		if err := listenAndSend(ctx, pool, worker, logger); err != nil && ctx.Err() == nil {
			logger.Warn("push: stopped listening; trying again", slog.String("error", err.Error()))
			select {
			case <-ctx.Done():
			case <-time.After(pushListenRetry):
			}
		}
	}
}

func listenAndSend(ctx context.Context, pool *pgxpool.Pool, worker *outbox.Worker, logger *slog.Logger) error {
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+pushqueue.Channel); err != nil {
		return err
	}
	drain := func() {
		if _, err := worker.Drain(ctx, outboxBudget); err != nil && ctx.Err() == nil {
			logger.Warn("push: the queued copies were not all sent", slog.String("error", err.Error()))
		}
	}
	drain() // what was queued while nobody listened
	again := time.Time{}
	for {
		wait, cancel := ctx, context.CancelFunc(func() {})
		if !again.IsZero() {
			wait, cancel = context.WithDeadline(ctx, again)
		}
		_, err := conn.WaitForNotification(wait)
		due := wait.Err() != nil && ctx.Err() == nil
		cancel()
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case due && !conn.IsClosed():
			again = time.Time{}
		case err != nil && !due:
			return err
		case due:
			return err // the wait closed the connection: listen again, which drains
		default:
			time.Sleep(pushGathers)
			again = time.Now().Add(pushAgain)
		}
		drain()
	}
}
