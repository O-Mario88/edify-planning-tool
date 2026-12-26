// Package deadlock makes a request again when PostgreSQL undid it to end a
// deadlock.
//
// Two saves that touch the same officer's week (one cancels a visit, another
// sends the week's request) can each hold what the other waits for.
// PostgreSQL ends it by undoing one of them whole, and the person whose save
// was undone was told that it could not be saved. Made again a moment later,
// it is an ordinary save.
//
// A request is made again only when it ended in an error, PostgreSQL named a
// deadlock during it, and nothing it did was committed: a save that had
// committed one step is never repeated.
package deadlock

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"
)

// tries is how often a request is made before its error stands.
const tries = 3

// The SQLSTATEs of work PostgreSQL undid so that other work could finish.
const (
	deadlockDetected     = "40P01"
	serializationFailure = "40001"
)

// watch is what the database did during one try of a request.
type watch struct {
	undone, kept atomic.Bool
	// writing are the connections in a transaction that may write.
	writing sync.Map
}

type watchKey struct{}

func watched(ctx context.Context) *watch {
	w, _ := ctx.Value(watchKey{}).(*watch)
	return w
}

// Aside is ctx for a write that is no part of the request's own work, such as
// the stamp of when its reader was last here. It commits before the save it
// comes with, and must not be taken for a step of that save: the request
// would never be made again.
func Aside(ctx context.Context) context.Context {
	if watched(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, watchKey{}, (*watch)(nil))
}

func (w *watch) saw(err error) {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == deadlockDetected || pg.Code == serializationFailure) {
		w.undone.Store(true)
	}
}

// Tracer tells a watched request what the database did. It is the pool's
// (pgx.ConnConfig.Tracer); a request nobody watches costs it a map lookup.
type Tracer struct{}

type stepKey struct{}

// step is what a statement does to its connection's transaction.
type step int

const (
	other step = iota
	opensWriting
	commits
)

// TraceQueryStart notes a transaction that may write and its commit. A
// statement outside one keeps nothing: every session of the gateway starts
// read-only.
func (Tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if watched(ctx) == nil {
		return ctx
	}
	does, sql := other, strings.ToLower(strings.TrimSpace(data.SQL))
	switch {
	case sql == "commit":
		does = commits
	case strings.HasPrefix(sql, "begin") && !strings.Contains(sql, "read only"):
		does = opensWriting
	}
	return context.WithValue(ctx, stepKey{}, does)
}

// TraceQueryEnd records the statement's end.
func (Tracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	w := watched(ctx)
	if w == nil {
		return
	}
	does, _ := ctx.Value(stepKey{}).(step)
	if data.Err != nil {
		w.saw(data.Err)
		return
	}
	switch does {
	case opensWriting:
		w.writing.Store(conn, true)
	case commits:
		// A commit of a transaction that had failed answers ROLLBACK.
		if _, wrote := w.writing.LoadAndDelete(conn); wrote && data.CommandTag.String() != "ROLLBACK" {
			w.kept.Store(true)
		}
	}
}

// TraceBatchStart is part of pgx.BatchTracer.
func (Tracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}

// TraceBatchQuery records one statement of a batch.
func (Tracer) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	if w := watched(ctx); w != nil && data.Err != nil {
		w.saw(data.Err)
	}
}

// TraceBatchEnd records a batch's end.
func (Tracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchEndData) {
	if w := watched(ctx); w != nil && data.Err != nil {
		w.saw(data.Err)
	}
}

// Interceptor makes a request again as the package says.
func Interceptor(logger *slog.Logger) connect.UnaryInterceptorFunc {
	return func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, request connect.AnyRequest) (connect.AnyResponse, error) {
			// A handler may change the message it was given.
			message, _ := request.Any().(proto.Message)
			var asked proto.Message
			if message != nil {
				asked = proto.Clone(message)
			}
			for try := 1; ; try++ {
				w := &watch{}
				response, err := next(context.WithValue(ctx, watchKey{}, w), request)
				if err == nil || !w.undone.Load() || w.kept.Load() || try == tries || message == nil || ctx.Err() != nil {
					return response, err
				}
				logger.WarnContext(ctx, "the database undid the request to end a deadlock; it is made again",
					slog.String("procedure", request.Spec().Procedure), slog.Int("try", try))
				select {
				case <-ctx.Done():
					return response, err
				case <-time.After(time.Duration(try)*20*time.Millisecond + rand.N(60*time.Millisecond)):
				}
				proto.Reset(message)
				proto.Merge(message, asked)
			}
		}
	}
}
