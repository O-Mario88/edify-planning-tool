package readcache

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// versions says when each table last changed, by a counter that goes up by
// one with every save. A page kept at count n holds for as long as none of
// the tables it was made from has changed since n.
//
// With Redis the counter is shared by every gateway and scheduler of the
// country, in one hash that is changed in a single step and announced to all.
// A hash that is lost, cleared or evicted starts under a new name (its era),
// and nothing kept under the old one is used again. While the shared counter
// cannot be reached nothing is taken from the cache at all: pages are read
// from the database until it can.
type versions struct {
	redis   redis.UniversalClient
	hash    string
	channel string
	logger  *slog.Logger

	mu     sync.RWMutex
	era    string
	count  int64
	last   map[string]int64
	when   map[string]time.Time
	sure   bool
	unsaid map[string]bool
}

const (
	eraField   = "~era"
	countField = "~count"
	// telling is how long a save waits for the shared counter.
	telling = 500 * time.Millisecond
	// silence is how long the announcements may be quiet before the
	// connection is asked whether it is still there.
	silence = 2 * time.Second
)

// bumpScript raises the count and dates the tables with it in one step.
var bumpScript = redis.NewScript(`
if redis.call('HEXISTS', KEYS[1], '~era') == 0 then redis.call('HSET', KEYS[1], '~era', ARGV[1], '~count', 0) end
local era = redis.call('HGET', KEYS[1], '~era')
if #ARGV < 3 then return {era, redis.call('HGET', KEYS[1], '~count')} end
local n = redis.call('HINCRBY', KEYS[1], '~count', 1)
local tables = {}
for i = 3, #ARGV do redis.call('HSET', KEYS[1], ARGV[i], n); tables[#tables + 1] = ARGV[i] end
redis.call('PUBLISH', ARGV[2], cjson.encode({era = era, count = n, tables = tables}))
return {era, tostring(n)}`)

type announcement struct {
	Era    string   `json:"era"`
	Count  int64    `json:"count"`
	Tables []string `json:"tables"`
}

func newVersions(client redis.UniversalClient, prefix string, logger *slog.Logger) *versions {
	v := &versions{redis: client, hash: prefix + "versions", channel: prefix + "changes", logger: logger,
		last: map[string]int64{}, when: map[string]time.Time{}, unsaid: map[string]bool{}}
	v.alone()
	return v
}

// alone starts a count of this process's own.
func (v *versions) alone() {
	v.mu.Lock()
	v.era, v.count = "own-"+cuid.New(), 0
	clear(v.last)
	clear(v.when)
	v.sure = v.redis == nil
	v.mu.Unlock()
}

// now is the count a page about to be made is kept at. ok is false while the
// shared count is out of reach.
func (v *versions) now() (era string, count int64, ok bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.era, v.count, v.sure
}

// current is whether nothing tables name changed since era's count.
func (v *versions) current(era string, count int64, tables []string) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if era != v.era {
		return false
	}
	for _, table := range tables {
		if v.last[table] > count {
			return false
		}
	}
	return true
}

func (v *versions) apply(count int64, tables []string) {
	at := time.Now()
	for _, table := range tables {
		if v.last[table] < count {
			v.last[table], v.when[table] = count, at
		}
	}
	v.count = max(v.count, count)
}

// changed dates tables now.
func (v *versions) changed(ctx context.Context, tables []string) {
	if v.redis == nil {
		v.mu.Lock()
		v.apply(v.count+1, tables)
		v.mu.Unlock()
		return
	}
	v.mu.Lock()
	for table := range v.unsaid {
		tables = append(tables, table)
	}
	v.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telling)
	defer cancel()
	era, count, err := v.tell(ctx, tables)
	v.mu.Lock()
	defer v.mu.Unlock()
	if err != nil {
		// Nobody was told: nothing is used from the cache until they are.
		v.sure = false
		for _, table := range tables {
			v.unsaid[table] = true
		}
		v.logger.Warn("cache: a change could not be announced; pages are read from the database", slog.String("error", err.Error()))
		return
	}
	for _, table := range tables {
		delete(v.unsaid, table)
	}
	if era != v.era {
		v.era, v.count = era, 0
		clear(v.last)
		clear(v.when)
	}
	v.apply(count, tables)
}

func (v *versions) tell(ctx context.Context, tables []string) (string, int64, error) {
	args := []any{cuid.New(), v.channel}
	for _, table := range tables {
		args = append(args, table)
	}
	found, err := bumpScript.Run(ctx, v.redis, []string{v.hash}, args...).StringSlice()
	if err != nil {
		return "", 0, err
	}
	if len(found) != 2 {
		return "", 0, errors.New("the count was not answered")
	}
	count, err := strconv.ParseInt(found[1], 10, 64)
	return found[0], count, err
}

// follow keeps the count in step with the shared one until ctx ends.
func (v *versions) follow(ctx context.Context) {
	if v.redis == nil {
		return
	}
	for wait := 100 * time.Millisecond; ctx.Err() == nil; wait = min(wait*2, 5*time.Second) {
		began := time.Now()
		err := v.listen(ctx)
		v.mu.Lock()
		was := v.sure
		v.sure = false
		v.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if was {
			v.logger.Warn("cache: Redis cannot be reached; pages are read from the database", slog.String("error", err.Error()))
		}
		if time.Since(began) > 10*time.Second {
			wait = 100 * time.Millisecond
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

func (v *versions) listen(ctx context.Context) error {
	sub := v.redis.Subscribe(ctx, v.channel)
	defer func() { _ = sub.Close() }()
	if _, err := sub.ReceiveTimeout(ctx, silence); err != nil {
		return err
	}
	// Changes are heard from here on, so what is read now misses none.
	if err := v.load(ctx); err != nil {
		return err
	}
	asked := false
	for {
		message, err := sub.ReceiveTimeout(ctx, silence)
		if err != nil {
			var timeout interface{ Timeout() bool }
			if !errors.As(err, &timeout) || !timeout.Timeout() || asked || ctx.Err() != nil {
				return err
			}
			asked = true
			if err := sub.Ping(ctx); err != nil {
				return err
			}
			continue
		}
		asked = false
		said, ok := message.(*redis.Message)
		if !ok {
			continue
		}
		var a announcement
		if err := json.Unmarshal([]byte(said.Payload), &a); err != nil {
			return err
		}
		v.mu.Lock()
		inStep := a.Era == v.era && a.Count <= v.count+1
		if inStep {
			v.apply(a.Count, a.Tables)
		}
		v.mu.Unlock()
		if !inStep {
			if err := v.load(ctx); err != nil {
				return err
			}
		}
	}
}

// load reads the shared count whole.
func (v *versions) load(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	v.mu.RLock()
	unsaid := sorted(v.unsaid)
	v.mu.RUnlock()
	if _, _, err := v.tell(ctx, unsaid); err != nil {
		return err
	}
	all, err := v.redis.HGetAll(ctx, v.hash).Result()
	if err != nil {
		return err
	}
	last := make(map[string]int64, len(all))
	for table, text := range all {
		if table == eraField {
			continue
		}
		if last[table], err = strconv.ParseInt(text, 10, 64); err != nil {
			return err
		}
	}
	count := last[countField]
	delete(last, countField)
	if all[eraField] == "" {
		return errors.New("the shared count has no era")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.era != all[eraField] {
		v.count = 0
		clear(v.last)
		clear(v.when)
	}
	v.era, v.count = all[eraField], max(count, v.count)
	for table, n := range last {
		if v.last[table] < n {
			v.last[table], v.when[table] = n, time.Now()
		}
	}
	for _, table := range unsaid {
		delete(v.unsaid, table)
	}
	v.sure = len(v.unsaid) == 0
	return nil
}
