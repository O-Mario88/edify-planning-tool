package readcache

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
)

// Tracer is the pool's tracer: the gate's, and the one that sees which
// tables each request reads and which each finished save changed.
type Tracer struct {
	*poolgate.Gate
	cache atomic.Pointer[Cache]
}

// NewTracer is a tracer in front of gate. It watches nothing until Watch.
func NewTracer(gate *poolgate.Gate) *Tracer { return &Tracer{Gate: gate} }

// Watch tells cache what the pool does from now on.
func (t *Tracer) Watch(cache *Cache) { t.cache.Store(cache) }

// reading is what one page's making has read so far.
type reading struct {
	mu     sync.Mutex
	tables map[string]bool
	wrote  bool
	// outside is whether it holds what another copy of Edify sent.
	outside bool
}

type readingKey struct{}

func (r *reading) add(tables []string) {
	r.mu.Lock()
	for _, table := range tables {
		r.tables[table] = true
	}
	r.mu.Unlock()
}

func (r *reading) did() ([]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return sorted(r.tables), r.wrote || r.outside
}

// Unkept says that the page or figure being made holds something from outside
// this database, whose changes nobody hears of here: no copy of it is used
// again.
func Unkept(ctx context.Context) {
	if r, _ := ctx.Value(readingKey{}).(*reading); r != nil {
		r.mu.Lock()
		r.outside = true
		r.mu.Unlock()
	}
}

// txn is a connection's open transaction that may write.
type txn struct{ writes map[string]bool }

const txnKey = "edify.readcache.txn"

type commitKey struct{}

// TraceQueryStart notes the tables of a statement.
func (t *Tracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	ctx = t.Gate.TraceQueryStart(ctx, conn, data)
	c := t.cache.Load()
	if c == nil {
		return ctx
	}
	held := conn.PgConn().CustomData()
	if len(data.SQL) < 64 {
		switch sql := strings.ToLower(strings.TrimSpace(data.SQL)); {
		case strings.HasPrefix(sql, "begin"), strings.HasPrefix(sql, "set transaction"):
			if strings.Contains(sql, "read write") {
				held[txnKey] = &txn{writes: map[string]bool{}}
			} else if strings.HasPrefix(sql, "begin") {
				delete(held, txnKey)
			}
			return ctx
		case sql == "commit":
			return context.WithValue(ctx, commitKey{}, true)
		case sql == "rollback":
			delete(held, txnKey)
			return ctx
		}
	}
	open, _ := held[txnKey].(*txn)
	c.saw(ctx, open, data.SQL)
	return ctx
}

// saw adds a statement's tables to the page being made and to the save in
// progress.
func (c *Cache) saw(ctx context.Context, open *txn, sql string) {
	making, _ := ctx.Value(readingKey{}).(*reading)
	if making == nil && open == nil {
		return
	}
	used := c.tables.Load().of(sql)
	if making != nil {
		making.add(used.reads)
	}
	if open == nil || len(used.writes) == 0 {
		return
	}
	for _, table := range used.writes {
		open.writes[table] = true
	}
	if making != nil {
		making.mu.Lock()
		making.wrote = true
		making.mu.Unlock()
	}
}

// TraceQueryEnd tells the cache what a finished save changed, before the
// save is answered: whoever saved sees their change on the next page.
func (t *Tracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	t.Gate.TraceQueryEnd(ctx, conn, data)
	if committing, _ := ctx.Value(commitKey{}).(bool); !committing {
		return
	}
	held := conn.PgConn().CustomData()
	open, _ := held[txnKey].(*txn)
	delete(held, txnKey)
	c := t.cache.Load()
	if c == nil || open == nil || len(open.writes) == 0 || data.CommandTag.String() == "ROLLBACK" {
		return
	}
	// A commit whose answer was lost may still have been kept: its tables
	// count as changed all the same.
	c.Changed(ctx, sorted(open.writes))
}

// TraceBatchQuery notes one statement of a batch.
func (t *Tracer) TraceBatchQuery(ctx context.Context, conn *pgx.Conn, data pgx.TraceBatchQueryData) {
	t.Gate.TraceBatchQuery(ctx, conn, data)
	if c := t.cache.Load(); c != nil {
		open, _ := conn.PgConn().CustomData()[txnKey].(*txn)
		c.saw(ctx, open, data.SQL)
	}
}

// TraceCopyFromStart notes a table filled by a copy.
func (t *Tracer) TraceCopyFromStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceCopyFromStartData) context.Context {
	if c := t.cache.Load(); c != nil && len(data.TableName) > 0 {
		open, _ := conn.PgConn().CustomData()[txnKey].(*txn)
		c.saw(ctx, open, "into "+data.TableName.Sanitize())
	}
	return ctx
}

// TraceCopyFromEnd is part of pgx.CopyFromTracer.
func (t *Tracer) TraceCopyFromEnd(context.Context, *pgx.Conn, pgx.TraceCopyFromEndData) {}

var (
	_ pgx.QueryTracer    = (*Tracer)(nil)
	_ pgx.BatchTracer    = (*Tracer)(nil)
	_ pgx.CopyFromTracer = (*Tracer)(nil)
)
