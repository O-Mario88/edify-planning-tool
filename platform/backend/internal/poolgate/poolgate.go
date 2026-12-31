// Package poolgate keeps the database connections from running out in a way
// that never ends.
//
// A save holds one connection for its transaction, and many saves read
// something on a second one before they commit. When as many saves as there
// are connections arrive together, each holds its first and waits for a
// second that only another of them could give back: nobody finishes, and the
// whole gateway stops answering until it is restarted.
//
// The gate gives a request its first connection only while some are left
// over, so a request that already holds one can always get the next. It adds
// no connection and refuses nobody: a request waits here instead of in the
// pool's own queue.
package poolgate

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/deadlock"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
)

// held is how many connections one request has, and what the database cost
// it so far.
type held struct {
	n                        atomic.Int32
	queries, database, queue atomic.Int64
}

// Spent is what the database cost a request: how many statements, the time
// in them, and the time spent waiting for a connection. Statements made side
// by side each count in full.
type Spent struct {
	Queries          int
	Database, Queued time.Duration
}

// SpentIn is what the request of ctx has spent so far.
func SpentIn(ctx context.Context) Spent {
	by, _ := ctx.Value(heldKey{}).(*held)
	if by == nil {
		return Spent{}
	}
	return Spent{Queries: int(by.queries.Load()), Database: time.Duration(by.database.Load()), Queued: time.Duration(by.queue.Load())}
}

type queryKey struct{}

// TraceQueryStart notes when a request's statement began.
func (g *Gate) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	ctx = g.Tracer.TraceQueryStart(ctx, conn, data)
	if by, _ := ctx.Value(heldKey{}).(*held); by == nil {
		return ctx
	}
	return context.WithValue(ctx, queryKey{}, time.Now())
}

// TraceQueryEnd adds the statement to what its request has spent.
func (g *Gate) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	g.Tracer.TraceQueryEnd(ctx, conn, data)
	if data.CommandTag.Select() {
		memroom.Rows(ctx, data.CommandTag.RowsAffected())
	}
	began, timed := ctx.Value(queryKey{}).(time.Time)
	if by, _ := ctx.Value(heldKey{}).(*held); by != nil && timed {
		by.queries.Add(1)
		by.database.Add(int64(time.Since(began)))
	}
}

type heldKey struct{}

type claimKey struct{}

// claim is what an Acquire in progress asked for.
type claim struct {
	by    *held
	first bool
	asked time.Time
}

// Gate is the pool's tracer (pgx.ConnConfig.Tracer), and deadlock's with it.
type Gate struct {
	deadlock.Tracer
	first chan struct{}
	// out are the claims of the connections in use.
	out sync.Map
}

// New is a gate for a pool of size connections: an eighth of them, and at
// least one, is kept for requests that already hold one.
func New(size int32) *Gate {
	return &Gate{first: make(chan struct{}, max(1, size-max(1, size/8)))}
}

// Handler counts the connections of each request.
func Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(Counted(r.Context())))
	})
}

// Counted is a context whose connections are counted together: one request's.
func Counted(ctx context.Context) context.Context {
	return context.WithValue(ctx, heldKey{}, &held{})
}

// TraceAcquireStart waits for a request's first connection to be free to
// give. Work outside a request, and a request holding one already, pass.
func (g *Gate) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	by, _ := ctx.Value(heldKey{}).(*held)
	if by == nil {
		return ctx
	}
	c := &claim{by: by, asked: time.Now()}
	if by.n.Load() == 0 {
		select {
		case g.first <- struct{}{}:
			c.first = true
		case <-ctx.Done():
			// Acquire answers with the context's own error.
		}
	}
	return context.WithValue(ctx, claimKey{}, c)
}

// TraceAcquireEnd notes the connection given, or gives the place back.
func (g *Gate) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	c, _ := ctx.Value(claimKey{}).(*claim)
	if c == nil {
		return
	}
	if data.Err != nil || data.Conn == nil {
		g.leave(c)
		return
	}
	c.by.queue.Add(int64(time.Since(c.asked)))
	c.by.n.Add(1)
	g.out.Store(data.Conn, c)
}

// TraceRelease gives a connection's place back.
func (g *Gate) TraceRelease(_ *pgxpool.Pool, data pgxpool.TraceReleaseData) {
	if v, ok := g.out.LoadAndDelete(data.Conn); ok {
		if c, ok := v.(*claim); ok {
			c.by.n.Add(-1)
			g.leave(c)
		}
	}
}

func (g *Gate) leave(c *claim) {
	if c.first {
		<-g.first
	}
}

var (
	_ pgx.QueryTracer       = (*Gate)(nil)
	_ pgxpool.AcquireTracer = (*Gate)(nil)
	_ pgxpool.ReleaseTracer = (*Gate)(nil)
)
