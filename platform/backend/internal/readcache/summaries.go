package readcache

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"log/slog"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/countryctx"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/memroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Ready-made summaries. A dashboard is slow because of a few questions that
// count over every school and activity of the country, and most of them are
// the same for everyone who opens it. Their answers are kept as PostgreSQL
// gave them: in memory, in Redis, and in the country's own database
// (platform/deploy/db/summary_roles.sql), so that a page made anew asks only
// what has changed since. A finished visit makes the visits' figures again
// and leaves the assessments' alone.
//
// The figures are the pages' own: the same questions, asked by the same
// code. There is no second set of rules to keep in step with the first.
//
// After a change the answers in use are worked out again behind the readers,
// so that the next one finds them ready.
const (
	// noticed is how long a question must take for its answer to be kept in
	// memory; shares, in Redis for the other gateways; stays, in the
	// database.
	noticed = time.Millisecond
	shares  = 15 * time.Millisecond
	stays   = 40 * time.Millisecond

	largestShared = 4 << 20
	largestStays  = 1 << 20

	// inUse is how lately an answer must have been asked for to be worked
	// out again behind the readers.
	inUse     = 10 * time.Minute
	looking   = 3 * time.Second
	mostInUse = 400
	// mostAsked is how much of the questions themselves is remembered: one
	// may name every school of a country.
	mostAsked = 64 << 20
)

// tooBig marks the questions whose answers are not kept for their size.
const tooBig = "too big:"

// exact is for answers that nothing but the database changes.
var exact = Policy{Keep: hold}

// Summaries answers pool's questions for one part of the app from what is
// kept, while a page is made that may itself be kept (policy.go). Any other
// question goes to pool: a save, an approval or verification queue, a money
// page. name is what the part's figures are called in the database. Without a
// cache it is pool itself.
func (c *Cache) Summaries(pool schooldirectory.Querier, name string) schooldirectory.Querier {
	if c == nil {
		return pool
	}
	return &summaries{c: c, pool: pool, name: name}
}

// pageKey marks what is asked for a page that may be kept.
type pageKey struct{}

// ForPage says that what is asked with ctx is for a page that may be kept.
func ForPage(ctx context.Context) context.Context { return context.WithValue(ctx, pageKey{}, true) }

type summaries struct {
	c    *Cache
	pool schooldirectory.Querier
	name string
}

// question is one question and what is known of it.
type question struct {
	name, sql string
	args      []any
	weight    int64
	country   context.Context //nolint:containedctx // only its values, for the country it is asked in
	asked     atomic.Int64
	took      atomic.Int64
	again     atomic.Int64
	answer    atomic.Pointer[kept]
}

type asking struct {
	mu     sync.Mutex
	in     map[string]*question
	weight int64
	// heavy says of each statement asked so far whether it was slow: only
	// for those that were is it worth asking Redis and the database first.
	// earlier are the keys the database had a summary for at the start.
	heavy, earlier sync.Map
}

func (s *summaries) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	key, ok := s.c.keepable(ctx, sql, args)
	if !ok {
		return s.pool.Query(ctx, sql, args...)
	}
	set, err := s.answer(ctx, key, sql, args)
	if errors.Is(err, errTooBig) {
		return s.pool.Query(ctx, sql, args...)
	}
	if err != nil {
		return nil, err
	}
	memroom.Rows(ctx, int64(set.rows()))
	return newReplay(set), nil
}

func (s *summaries) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	key, ok := s.c.keepable(ctx, sql, args)
	if !ok {
		return s.pool.QueryRow(ctx, sql, args...)
	}
	set, err := s.answer(ctx, key, sql, args)
	if errors.Is(err, errTooBig) {
		return s.pool.QueryRow(ctx, sql, args...)
	}
	if err != nil {
		return failedRow{err}
	}
	return oneRow{newReplay(set)}
}

func (s *summaries) answer(ctx context.Context, key, sql string, args []any) (*rowset, error) {
	c := s.c
	outer, _ := ctx.Value(readingKey{}).(*reading)
	if copied := c.memory.get(key); c.judge(copied, exact, "") == usable {
		if outer != nil {
			outer.add(copied.tables)
		}
		c.counts.figureHits.Add(1)
		c.questions.used(key, c.opts.Now())
		return copied.value.(*rowset), nil //nolint:forcetypeassert // nothing else is kept under these keys
	}
	c.counts.figureMisses.Add(1)
	if c.memory.get(tooBig+key) != nil {
		return nil, errTooBig
	}
	var took time.Duration
	copied, value, joined, err := c.flights.do(ctx, key, func(ctx context.Context) (*kept, any, error) {
		copied, set, spent, err := s.make(ctx, key, sql, args)
		took = spent
		return copied, set, err
	})
	if err != nil {
		return nil, err
	}
	if joined && (copied == nil || !c.versions.current(copied.era, copied.count, copied.tables)) {
		// It was not to be shared, or changed since it was begun.
		if heavy, _ := c.questions.heavy.Load(sql); heavy == true {
			if set, tables := c.standing(ctx, key); set != nil {
				if outer != nil {
					outer.add(tables)
				}
				return set, nil
			}
		}
		rows, err := s.pool.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		return gather(rows, largestShared)
	}
	if outer != nil {
		if copied != nil {
			outer.add(copied.tables)
		} else {
			outer.add(c.tables.Load().of(sql).reads)
		}
	}
	if !joined && copied != nil && took >= shares {
		c.questions.note(ctx, c.opts.MemoryBytes, key, s.name, sql, args, copied, took, c.opts.Now())
	}
	return value.(*rowset), nil //nolint:forcetypeassert // make gives nothing else
}

// make finds the answer in Redis or the database, or works it out and leaves
// it there.
func (s *summaries) make(ctx context.Context, key, sql string, args []any) (*kept, *rowset, time.Duration, error) {
	c := s.c
	// What is read here is told to the page by answer, for all who wait.
	ctx = context.WithValue(ctx, readingKey{}, (*reading)(nil))
	heavy, isKnown := c.questions.heavy.Load(sql)
	_, isEarlier := c.questions.earlier.LoadAndDelete(key)
	snapshot := ""
	if heavy == true || isEarlier {
		if found := c.fetchFigures(ctx, key); found != nil {
			return found, found.value.(*rowset), shares, nil //nolint:forcetypeassert // as above
		}
		// The count is read first: a save after it makes the copy old.
		era, count, sure := c.versions.now()
		if set, tables := c.standing(ctx, key); set != nil {
			if !sure {
				// Redis is away. The database vouches for this answer now,
				// and nothing could later say that it has changed.
				return nil, set, stays, nil
			}
			found := &kept{era: era, count: count, tables: tables, made: c.opts.Now(), value: set}
			found.seen.Store(found.made.UnixNano())
			c.memory.put(key, found, set.bytes)
			c.leaveFigures(ctx, key, found)
			return found, set, stays, nil
		}
	}
	if heavy == true || !isKnown {
		// Taken before the figures are read: a save that ends in between is
		// outside it, and the summary then no longer stands.
		if err := s.pool.QueryRow(ctx, "SELECT pg_current_snapshot()::text").Scan(&snapshot); err != nil {
			snapshot = ""
		}
	}
	began := time.Now()
	copied, value, err := c.make(ctx, func(ctx context.Context) (any, bool, error) {
		rows, err := s.pool.Query(memroom.Uncounted(ctx), sql, args...)
		if err != nil {
			return nil, false, err
		}
		set, err := gather(rows, largestShared)
		return set, true, err
	})
	took := time.Since(began)
	if errors.Is(err, errTooBig) {
		// The next one who asks reads it from the database straight away.
		c.memory.put(tooBig+key, &kept{}, 0)
	}
	if err != nil {
		return nil, nil, took, err
	}
	set := value.(*rowset) //nolint:forcetypeassert // as above
	if took >= shares || !isKnown {
		c.questions.heavy.Store(sql, took >= shares)
	}
	if snapshot != "" && took >= stays && set.bytes <= largestStays {
		c.keepStanding(key, s.name, set, c.tables.Load().of(sql).reads, snapshot, took)
	}
	if copied == nil || took < noticed {
		return nil, set, took, nil
	}
	c.memory.put(key, copied, set.bytes)
	if took >= shares {
		c.leaveFigures(ctx, key, copied)
	}
	return copied, set, took, nil
}

// fetchFigures is the answer another gateway left in Redis.
func (c *Cache) fetchFigures(ctx context.Context, key string) *kept {
	if _, _, sure := c.versions.now(); c.shared.redis == nil || !sure {
		return nil
	}
	began := time.Now()
	found, err := c.shared.get(ctx, key, &wrapperspb.BytesValue{})
	c.counts.redis(time.Since(began), err)
	if err != nil || found == nil || !c.versions.current(found.era, found.count, found.tables) {
		return nil
	}
	set, err := unpack(found.value.(*wrapperspb.BytesValue).GetValue()) //nolint:forcetypeassert // asked for just above
	if err != nil {
		return nil
	}
	found.value = set
	c.memory.put(key, found, set.bytes)
	return found
}

// asBytes is a copy in the form Redis holds.
func asBytes(copied *kept) *kept {
	set := copied.value.(*rowset) //nolint:forcetypeassert // nothing else is kept under these keys
	return &kept{era: copied.era, count: copied.count, tables: copied.tables, made: copied.made, value: wrapperspb.Bytes(set.pack())}
}

func (c *Cache) leaveFigures(ctx context.Context, key string, copied *kept) {
	if c.shared.redis != nil {
		c.leave(ctx, key, asBytes(copied), exact)
	}
}

// standing is the summary in the database, if nothing it was made from has
// changed: the database itself says so.
func (c *Cache) standing(ctx context.Context, key string) (*rowset, []string) {
	if c.unready.Load() {
		return nil, nil
	}
	var body []byte
	var tables []string
	var made time.Time
	err := c.pool.QueryRow(ctx, "SELECT body, tables, made_at FROM gateway_summaries.find($1)", key).Scan(&body, &tables, &made)
	if err != nil {
		c.notReady(err)
		return nil, nil
	}
	set, err := unpack(body)
	if err != nil {
		return nil, nil
	}
	c.counts.standing.Add(1)
	return set, tables
}

// notReady stops asking a database that has no place for summaries (its role
// files are older than this build).
func (c *Cache) notReady(err error) {
	if err == nil || errors.Is(err, pgx.ErrNoRows) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}
	var refused interface{ SQLState() string }
	if errors.As(err, &refused) && slices.Contains([]string{"42501", "42883", "3F000", "42P01"}, refused.SQLState()) && !c.unready.Swap(true) {
		c.opts.Logger.Warn("cache: the database keeps no summaries; they are kept in memory and Redis alone", slog.String("error", err.Error()))
	}
}

func (c *Cache) keepStanding(key, name string, set *rowset, tables []string, snapshot string, took time.Duration) {
	if c.unready.Load() {
		return
	}
	select {
	case c.leaving <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-c.leaving }()
		// Nobody's own save, so nobody's pages are made anew for it.
		ctx, cancel := context.WithTimeout(context.Background(), leaving)
		defer cancel()
		err := pgx.BeginTxFunc(ctx, c.pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT gateway_summaries.keep($1, $2, $3, $4, $5, $6)", key, name, set.pack(), tables, snapshot, int(took.Milliseconds()))
			return err
		})
		c.notReady(err)
	}()
}

// mark is a copy without what it holds: enough to tell whether it is still
// current. The questions in use keep only this, so that the memory's limit is
// the limit.
func (k *kept) mark() *kept {
	return &kept{era: k.era, count: k.count, tables: k.tables, made: k.made}
}

func (a *asking) used(key string, now time.Time) {
	a.mu.Lock()
	if q := a.in[key]; q != nil {
		q.asked.Store(now.UnixNano())
	}
	a.mu.Unlock()
}

// note remembers a slow question, to work it out again when it changes.
func (a *asking) note(ctx context.Context, limit int64, key, name, sql string, args []any, copied *kept, took time.Duration, now time.Time) {
	weight := int64(256)
	for _, arg := range args {
		if v := reflect.ValueOf(arg); v.IsValid() && v.Kind() == reflect.Slice {
			weight += int64(v.Len()) * 48
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.in == nil {
		a.in = map[string]*question{}
	}
	q := a.in[key]
	if q == nil {
		if len(a.in) >= mostInUse || a.weight+weight > min(mostAsked, limit/2) {
			return
		}
		q = &question{name: name, sql: sql, args: ownArgs(args), weight: weight, country: context.WithoutCancel(ctx)}
		a.in[key] = q
		a.weight += weight
	}
	q.asked.Store(now.UnixNano())
	q.took.Store(int64(took))
	q.answer.Store(copied.mark())
}

// ownArgs copies the lists in args: their owner may use them again.
func ownArgs(args []any) []any {
	out := slices.Clone(args)
	for i, arg := range out {
		v := reflect.ValueOf(arg)
		if v.IsValid() && v.Kind() == reflect.Slice && !v.IsNil() {
			own := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			reflect.Copy(own, v)
			out[i] = own.Interface()
		}
	}
	return out
}

// due are the questions in use whose answers something has changed.
func (a *asking) due(c *Cache, now time.Time) map[string]*question {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]*question{}
	for key, q := range a.in {
		if now.Sub(time.Unix(0, q.asked.Load())) > inUse {
			a.weight -= q.weight
			delete(a.in, key)
			continue
		}
		copied := q.answer.Load()
		if c.versions.current(copied.era, copied.count, copied.tables) || now.UnixNano() < q.again.Load() {
			continue
		}
		// A question is asked again behind the readers for at most a
		// twentieth of the time, whatever is saved meanwhile.
		q.again.Store(now.Add(max(looking, 20*time.Duration(q.took.Load()))).UnixNano())
		out[key] = q
	}
	return out
}

// workOut keeps the summaries in use up to date until ctx ends.
func (c *Cache) workOut(ctx context.Context) {
	tick := time.NewTicker(looking)
	defer tick.Stop()
	tidied := c.opts.Now()
	c.readEarlier(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if _, _, sure := c.versions.now(); !sure {
			continue
		}
		for key, q := range c.questions.due(c, c.opts.Now()) {
			c.later(q.country, "again:"+key, func(ctx context.Context) {
				c.waitForRoom(ctx)
				own := &summaries{c: c, pool: c.pool, name: q.name}
				if mine, release := c.shared.claim(ctx, key); mine {
					defer release()
					if _, err := own.renew(ctx, key, q); err == nil {
						c.counts.renewed.Add(1)
					}
				}
			})
		}
		if now := c.opts.Now(); now.Sub(tidied) > time.Hour && !c.unready.Load() {
			tidied = now
			_ = pgx.BeginTxFunc(ctx, c.pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "SELECT gateway_summaries.tidy()")
				return err
			})
		}
	}
}

// readEarlier learns which summaries the database already has.
func (c *Cache) readEarlier(ctx context.Context) {
	rows, err := c.pool.Query(ctx, "SELECT gateway_summaries.keys()")
	if err == nil {
		var key string
		_, err = pgx.ForEachRow(rows, []any{&key}, func() error {
			c.questions.earlier.Store(key, true)
			return nil
		})
	}
	c.notReady(err)
}

// renew works a question out again without counting as somebody's asking.
func (s *summaries) renew(ctx context.Context, key string, q *question) (*rowset, error) {
	if copied := s.c.memory.get(key); s.c.judge(copied, exact, "") == usable {
		q.answer.Store(copied.mark())
		return copied.value.(*rowset), nil //nolint:forcetypeassert // as in answer
	}
	copied, value, _, err := s.c.flights.do(ctx, key, func(ctx context.Context) (*kept, any, error) {
		copied, set, _, err := s.make(ctx, key, q.sql, q.args)
		return copied, set, err
	})
	if err != nil {
		return nil, err // too big now, for one: it leaves when nobody asks
	}
	if copied != nil {
		q.answer.Store(copied.mark())
	}
	return value.(*rowset), nil //nolint:forcetypeassert // as in answer
}

// moving are words whose meaning changes with the clock, the session or the
// asking itself: a statement with one is always asked.
var moving = map[string]bool{
	"now": true, "current_date": true, "current_timestamp": true, "current_time": true, "localtime": true, "localtimestamp": true,
	"clock_timestamp": true, "statement_timestamp": true, "transaction_timestamp": true, "timeofday": true, "random": true,
	"gen_random_uuid": true, "current_setting": true, "set_config": true, "nextval": true, "currval": true, "current_user": true,
	"session_user": true, "for": true, "tablesample": true, "pg_notify": true, "pg_sleep": true, "age": true,
}

// steady is whether a statement's answer depends on nothing but the tables it
// names and what it is given.
func (c *Cache) steady(sql string) bool {
	if known, ok := c.steadily.Load(sql); ok {
		return known.(bool) //nolint:forcetypeassert // only booleans are stored
	}
	tables := c.tables.Load()
	used := tables.of(sql)
	w := words(sql)
	is := len(used.reads) > 0 && len(used.writes) == 0 && len(w) > 0 && (w[0] == "select" || w[0] == "with")
	for i, word := range w {
		_, means := tables.meant(w, i, false)
		if i > 0 && w[i-1] == "." && (!means || i < 2 || !tables.schemas[w[i-2]]) {
			continue // a column's name
		}
		if moving[word] || means {
			is = false
			break
		}
	}
	c.steadily.Store(sql, is)
	return is
}

// keepable is the key of a question whose answer may be kept.
func (c *Cache) keepable(ctx context.Context, sql string, args []any) (string, bool) {
	if ctx.Value(pageKey{}) == nil || !c.steady(sql) {
		return "", false
	}
	sum := sha256.New()
	put(sum, countryctx.Wanted(ctx))
	put(sum, sql)
	sets := c.sets(sql)
	for i, arg := range args {
		if list, ok := arg.([]string); ok && slices.Contains(sets, i+1) {
			foldSet(sum, list)
		} else if !fold(sum, arg) {
			return "", false
		}
	}
	return c.prefix + "summary:" + hex.EncodeToString(sum.Sum(nil)[:20]), true
}

func put(sum hash.Hash, s string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(s)))
	_, _ = sum.Write(size[:])
	_, _ = sum.Write([]byte(s))
}

// fold adds an argument to the key, or says that its kind is not one whose
// value can be told for certain.
// sets are the numbers of the arguments that sql only ever asks whether
// something is one of: "= ANY($2)". The order of such a list says nothing,
// and the lists of schools the pages ask with come in no fixed order.
func (c *Cache) sets(sql string) []int {
	if known, ok := c.setly.Load(sql); ok {
		return known.([]int) //nolint:forcetypeassert // only these are stored
	}
	all, within := map[int]int{}, map[int]int{}
	for _, m := range argument.FindAllStringSubmatch(sql, -1) {
		n, _ := strconv.Atoi(m[1])
		all[n]++
	}
	for _, m := range oneOf.FindAllStringSubmatch(sql, -1) {
		n, _ := strconv.Atoi(m[1])
		within[n]++
	}
	var out []int
	for n, times := range within {
		if all[n] == times {
			out = append(out, n)
		}
	}
	c.setly.Store(sql, out)
	return out
}

var (
	argument = regexp.MustCompile(`\$(\d+)`)
	oneOf    = regexp.MustCompile(`(?i)=\s*ANY\s*\(\s*\$(\d+)(?:::[a-z ]+\[\])?\s*\)`)
)

// foldSet is the same for the same members in any order.
func foldSet(sum hash.Hash, list []string) {
	var total [4]uint64
	for _, one := range list {
		each := sha256.Sum256([]byte(one))
		for i := range total {
			total[i] += binary.BigEndian.Uint64(each[8*i:])
		}
	}
	raw := binary.AppendUvarint([]byte("set"), uint64(len(list)))
	if list == nil {
		raw = append(raw, "nil"...)
	}
	for _, part := range total {
		raw = binary.BigEndian.AppendUint64(raw, part)
	}
	put(sum, string(raw))
}

func fold(sum hash.Hash, arg any) bool {
	switch v := arg.(type) {
	case nil:
		put(sum, "nil")
		return true
	case string:
		put(sum, "s")
		put(sum, v)
		return true
	case []string:
		put(sum, "l"+string(binary.AppendUvarint(nil, uint64(len(v)))))
		if v == nil {
			put(sum, "nil")
		}
		for _, one := range v {
			put(sum, one)
		}
		return true
	case time.Time:
		// This very moment is never asked about twice.
		if v.Second() != 0 || v.Nanosecond() != 0 {
			return false
		}
		put(sum, "t"+v.Format(time.RFC3339))
		return true
	case pgx.QueryExecMode, pgx.QueryResultFormats, pgx.QueryResultFormatsByOID, pgx.NamedArgs:
		return false
	}
	return foldValue(sum, reflect.ValueOf(arg), 0)
}

func foldValue(sum hash.Hash, v reflect.Value, depth int) bool {
	if depth > 2 {
		return false
	}
	var raw [9]byte
	number := func(kind byte, n uint64) bool {
		raw[0] = kind
		binary.BigEndian.PutUint64(raw[1:], n)
		_, _ = sum.Write(raw[:])
		return true
	}
	switch v.Kind() {
	case reflect.String:
		put(sum, "s")
		put(sum, v.String())
		return true
	case reflect.Bool:
		if v.Bool() {
			return number('b', 1)
		}
		return number('b', 0)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return number('i', uint64(v.Int())) //nolint:gosec // its bits are what counts
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return number('u', v.Uint())
	case reflect.Float32, reflect.Float64:
		return number('f', math.Float64bits(v.Float()))
	case reflect.Pointer:
		if v.IsNil() {
			put(sum, "nil")
			return true
		}
		if at, ok := v.Interface().(*time.Time); ok {
			return fold(sum, *at)
		}
		put(sum, "p")
		return foldValue(sum, v.Elem(), depth+1)
	case reflect.Slice:
		if v.IsNil() {
			put(sum, "nil")
			return true
		}
		number('l', uint64(v.Len())) //nolint:gosec // a length
		for i := range v.Len() {
			if !foldValue(sum, v.Index(i), depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
