// Package readcache keeps pages and figures that were already worked out, so
// that opening one again costs a lookup and not a hundred queries.
//
// It is a cache-aside: a page is looked for in this process's memory, then
// in Redis, and only then made from the country's database, which stays the
// only record. Emptying every copy loses nothing.
//
// Nobody lists which pages a save affects. The pool's tracer notes which
// tables each page is made from and which tables each finished save changed,
// so a page is out of date exactly when a table it was read from changed
// after it was made. That holds for a page added tomorrow too.
//
// Three rules keep it honest:
//
//   - A page someone's own save changed is never shown to them old.
//   - Money, approvals and accounts are never kept (policy.go), and a page
//     whose making writes something is never kept.
//   - While the shared count of changes is out of reach, nothing is taken
//     from here.
//
// A kept page is found under the country, the financial year, the person,
// everything the authenticator read about them on this very request, and the
// whole question. One person's copy cannot be found by another, by the same
// person in another role, or by any other country's copy of the app.
package readcache

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
)

// Options is how a Cache is set up.
type Options struct {
	// Redis is the shared cache; nil keeps copies in this process alone,
	// which is right only when no other process writes to the database.
	Redis redis.UniversalClient
	// Place is the environment ("production"), part of every key.
	Place string
	// Release is the build: another build may draw a page differently.
	Release string
	// MemoryBytes is how much this process keeps itself.
	MemoryBytes int64
	// Exact shows nobody a page somebody else changed a moment ago, not even
	// while it is made anew.
	Exact  bool
	Logger *slog.Logger
	Now    func() time.Time
}

// Cache is one country's kept pages and figures.
type Cache struct {
	opts     Options
	prefix   string
	tables   atomic.Pointer[catalogue]
	pool     *pgxpool.Pool
	versions *versions
	memory   *memory
	flights  flights
	refresh  chan func(context.Context)
	pending  sync.Map
	shared   shared
	counts   counts
	// leaving are the copies on their way to Redis.
	leaving chan struct{}
	habits  habits
	openers map[string]Opener
	// feeding is whether writes made around the gateways are being heard.
	feeding atomic.Bool
	marks   sync.Map
	// questions are the slow ones in use, steadily which statements may be
	// kept at all, and unready is set by a database without summaries.
	questions asking
	setly     sync.Map
	steadily  sync.Map
	unready   atomic.Bool
}

// kept is one copy: what it holds and what it depends on.
type kept struct {
	era    string
	count  int64
	tables []string
	made   time.Time
	// seen is when it was last known to be current, in Unix nanoseconds.
	seen  atomic.Int64
	value any
}

const (
	refreshers     = 2
	refreshWaiting = 256
	refreshTime    = 60 * time.Second
	catalogueEvery = 10 * time.Minute
)

// New is a cache for the database behind pool.
func New(ctx context.Context, pool *pgxpool.Pool, opts Options) (*Cache, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MemoryBytes <= 0 {
		opts.MemoryBytes = 128 << 20
	}
	prefix := fmt.Sprintf("edify:%s:%s:", place(opts.Place), homecountry.Code)
	c := &Cache{opts: opts, prefix: prefix, pool: pool, versions: newVersions(opts.Redis, prefix, opts.Logger),
		memory: newMemory(opts.MemoryBytes), refresh: make(chan func(context.Context), refreshWaiting),
		shared: shared{redis: opts.Redis}, leaving: make(chan struct{}, 16), openers: map[string]Opener{}}
	tables, err := loadCatalogue(ctx, pool)
	if err != nil {
		return nil, err
	}
	c.tables.Store(tables)
	return c, nil
}

func place(env string) string {
	if env == "production" {
		return "prod"
	}
	return env
}

// Run keeps the count in step and renews pages behind their readers until
// ctx ends.
func (c *Cache) Run(ctx context.Context) {
	if c == nil {
		return
	}
	var work sync.WaitGroup
	work.Go(func() { c.versions.follow(ctx) })
	work.Go(func() { c.outside(ctx) })
	work.Go(func() { c.workOut(ctx) })
	for range refreshers {
		work.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-c.refresh:
					job(ctx)
				}
			}
		})
	}
	work.Go(func() {
		tick := time.NewTicker(catalogueEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if tables, err := loadCatalogue(ctx, c.pool); err == nil {
					c.tables.Store(tables)
					c.steadily.Clear()
				}
			}
		}
	})
	work.Wait()
}

// Changed says that tables changed: what was made from them is out of date.
func (c *Cache) Changed(ctx context.Context, tables []string) {
	if c == nil || len(tables) == 0 {
		return
	}
	if who := savedBy(ctx); who != "" {
		tables = append(tables, personMark+who)
	}
	c.versions.changed(ctx, tables)
	c.counts.changes.Add(1)
}

// ChangedFor says that something a person is told about just changed, so
// that what they open next is new.
func (c *Cache) ChangedFor(ctx context.Context, people ...string) {
	if c == nil || len(people) == 0 {
		return
	}
	marks := make([]string, len(people))
	for i, who := range people {
		marks[i] = personMark + who
	}
	c.versions.changed(ctx, marks)
}

// personMark begins the name a person's own changes are counted under.
const personMark = "person:"

// state is what a kept copy is good for at the moment.
type state int

const (
	gone   state = iota // make it again
	aged                // use it, and renew it behind the reader
	usable              // use it
)

// judge says what copied is good for under policy, for who.
func (c *Cache) judge(copied *kept, policy Policy, who string) state {
	if copied == nil {
		return gone
	}
	now := c.opts.Now()
	age := now.Sub(copied.made)
	if age > policy.Keep+policy.Unchanged {
		return gone
	}
	era, _, sure := c.versions.now()
	if !sure || era != copied.era {
		return gone
	}
	if c.versions.current(copied.era, copied.count, copied.tables) {
		copied.seen.Store(now.UnixNano())
		if age > policy.Keep {
			return aged
		}
		return usable
	}
	// Someone else changed it. A page of figures may be shown as it was a
	// moment ago while it is made anew; never to whoever made the change.
	if policy.Behind == 0 || c.opts.Exact || who == "" || !c.versions.current(copied.era, copied.count, []string{personMark + who}) ||
		now.Sub(time.Unix(0, copied.seen.Load())) > policy.Behind {
		return gone
	}
	return aged
}

// make builds a value and notes what it was made from. The copy is nil when
// it may not be kept.
func (c *Cache) make(ctx context.Context, fn func(context.Context) (any, bool, error)) (*kept, any, error) {
	era, count, sure := c.versions.now()
	r := &reading{tables: map[string]bool{}}
	value, keep, err := fn(context.WithValue(ctx, readingKey{}, r))
	if err != nil {
		return nil, value, err
	}
	tables, wrote := r.did()
	if outer, _ := ctx.Value(readingKey{}).(*reading); outer != nil {
		outer.add(tables)
		if wrote {
			outer.mu.Lock()
			outer.wrote = true
			outer.mu.Unlock()
		}
	}
	if !keep || wrote || !sure {
		return nil, value, nil
	}
	copied := &kept{era: era, count: count, tables: tables, made: c.opts.Now(), value: value}
	copied.seen.Store(copied.made.UnixNano())
	return copied, value, nil
}

// guarded runs fn and turns a panic into an error, for work no server
// goroutine is there to catch.
func guarded(ctx context.Context, fn func(context.Context) (*kept, any, error)) (copied *kept, answer any, err error) {
	defer func() {
		if r := recover(); r != nil {
			copied, answer, err = nil, nil, fmt.Errorf("readcache: making a page stopped: %v\n%s", r, debug.Stack())
		}
	}()
	return fn(ctx)
}

// later runs job behind the readers, once for each key at a time. When too
// many wait it is left out: the next reader makes the page instead.
func (c *Cache) later(ctx context.Context, key string, job func(context.Context)) {
	if _, waiting := c.pending.LoadOrStore(key, true); waiting {
		return
	}
	values := context.WithoutCancel(ctx)
	run := func(life context.Context) {
		defer c.pending.Delete(key)
		at, cancel := context.WithTimeout(poolgate.Counted(values), refreshTime)
		defer cancel()
		stop := context.AfterFunc(life, cancel)
		defer stop()
		_, _, err := guarded(at, func(ctx context.Context) (*kept, any, error) { job(ctx); return nil, nil, nil })
		if err != nil {
			c.opts.Logger.Error("cache: renewing a page", slog.String("error", err.Error()))
		}
	}
	select {
	case c.refresh <- run:
	default:
		c.pending.Delete(key)
		c.counts.left.Add(1)
	}
}

// jittered spreads the moment copies made together run out, so that they are
// not all made again together.
func jittered(d time.Duration) time.Duration {
	return d - rand.N(d/8+1)
}

type cacheKey struct{}

// With makes c what Do uses under ctx.
func With(ctx context.Context, c *Cache) context.Context {
	if c == nil {
		return ctx
	}
	return context.WithValue(ctx, cacheKey{}, c)
}

// HTTP lets the addresses beside the screens use what Do keeps.
func (c *Cache) HTTP(next http.Handler) http.Handler {
	if c == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r.WithContext(With(r.Context(), c))) })
}

// On is whether Do keeps anything under ctx.
func On(ctx context.Context) bool {
	c, _ := ctx.Value(cacheKey{}).(*Cache)
	return c != nil
}

// Do is fn's answer for key, worked out once for everyone it is the same
// for. key must name everything the answer depends on besides the database:
// whose scope, which year, which day. The value is shared: its users must
// not change it. Without a cache in ctx it is fn itself.
func Do[T any](ctx context.Context, key string, fn func(context.Context) (T, error)) (T, error) {
	var none T
	c, _ := ctx.Value(cacheKey{}).(*Cache)
	if c == nil {
		return fn(ctx)
	}
	outer, _ := ctx.Value(readingKey{}).(*reading)
	full := "figures:" + key
	if copied := c.memory.get(full); c.judge(copied, figures, "") == usable {
		if value, ok := copied.value.(T); ok {
			if outer != nil {
				outer.add(copied.tables)
			}
			c.counts.figureHits.Add(1)
			return value, nil
		}
	}
	c.counts.figureMisses.Add(1)
	copied, value, joined, err := c.flights.do(ctx, full, func(ctx context.Context) (*kept, any, error) {
		// What it reads is noted here and handed to every reader below.
		return c.make(context.WithValue(ctx, readingKey{}, (*reading)(nil)), func(ctx context.Context) (any, bool, error) {
			value, err := fn(ctx)
			return value, true, err
		})
	})
	if err != nil {
		return none, err
	}
	if copied == nil && !joined {
		// It may not be kept, and nor may the page it is for.
		if outer != nil {
			outer.mu.Lock()
			outer.wrote = true
			outer.mu.Unlock()
		}
		return valueAs[T](value)
	}
	if copied == nil || joined && !c.versions.current(copied.era, copied.count, copied.tables) {
		// Not to be shared, or changed since the making this one joined
		// began: work it out for this reader alone.
		return fn(ctx)
	}
	if outer != nil {
		outer.add(copied.tables)
	}
	if !joined {
		c.memory.put(full, copied, weigh(value))
	}
	return valueAs[T](value)
}

func valueAs[T any](value any) (T, error) {
	got, ok := value.(T)
	if !ok {
		return got, errors.New("readcache: one key was used for two kinds of figures")
	}
	return got, nil
}
