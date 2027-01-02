package readcache

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// The change feed: platform/deploy/db/change_feed_roles.sql puts a trigger on
// each table that names it here whenever something other than the gateway or
// the scheduler wrote to it. PostgreSQL hands the names on when the write is
// committed, in the order of the commits.
const (
	feed = "edify_changes"
	// mark begins a word a process sends itself, to know it has heard all
	// that was committed before.
	mark = "~mark:"
)

// outside follows the feed until ctx ends. What was written while nobody
// listened is not known, so everything kept before is let go.
func (c *Cache) outside(ctx context.Context) {
	first := true
	for wait := 100 * time.Millisecond; ctx.Err() == nil; wait = min(wait*2, 5*time.Second) {
		began := time.Now()
		err := c.hear(ctx, &first)
		c.feeding.Store(false)
		if ctx.Err() != nil {
			return
		}
		c.opts.Logger.Warn("cache: the change feed was lost; what was kept is let go", slog.String("error", err.Error()))
		if time.Since(began) > 10*time.Second {
			wait = 100 * time.Millisecond
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

func (c *Cache) hear(ctx context.Context, first *bool) error {
	// A connection of its own: one from the pool would be missed there.
	config := c.pool.Config().ConnConfig
	config.Tracer = nil
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+feed); err != nil {
		return err
	}
	// At the start another gateway may have been listening all along.
	if !*first || !c.versions.others(ctx) {
		if err := c.versions.renew(ctx); err != nil {
			return err
		}
	}
	*first = false
	c.feeding.Store(true)
	for {
		heard, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		c.told(ctx, heard.Payload)
	}
}

// told takes one name from the feed.
func (c *Cache) told(ctx context.Context, table string) {
	if word, ok := strings.CutPrefix(table, mark); ok {
		if waiting, ok := c.marks.LoadAndDelete(word); ok {
			close(waiting.(chan struct{})) //nolint:forcetypeassert // CaughtUp stores nothing else
		}
		return
	}
	tables := []string{table}
	if len(quiet[table]) > 0 {
		tables = append(tables, table+quietMark)
	}
	c.versions.changed(ctx, tables)
	c.counts.outside.Add(1)
}

// CaughtUp waits until everything committed before it was called has been
// heard, and says how long that took: the feed's delay.
func (c *Cache) CaughtUp(ctx context.Context) (time.Duration, error) {
	if c == nil {
		return 0, nil
	}
	began, word, heard := time.Now(), cuid.New(), make(chan struct{})
	c.marks.Store(word, heard)
	defer c.marks.Delete(word)
	if _, err := c.pool.Exec(ctx, "SELECT pg_notify($1, $2)", feed, mark+word); err != nil {
		return 0, err
	}
	select {
	case <-heard:
		return time.Since(began), nil
	case <-ctx.Done():
		return time.Since(began), ctx.Err()
	}
}

// others is whether another process of this country already follows the
// shared count.
func (v *versions) others(ctx context.Context) bool {
	if v.redis == nil {
		return false
	}
	n, err := v.redis.PubSubNumSub(ctx, v.channel).Result()
	return err == nil && n[v.channel] > 1
}

// renew starts the count under a new name, which lets go of everything kept.
func (v *versions) renew(ctx context.Context) error {
	if v.redis == nil {
		v.alone()
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, silence)
	defer cancel()
	era := cuid.New()
	if err := renewScript.Run(ctx, v.redis, []string{v.hash}, era, v.channel).Err(); err != nil {
		return err
	}
	// The announcement reaches this process too, and takes the new count up.
	return nil
}

var renewScript = redis.NewScript(`
redis.call('DEL', KEYS[1])
redis.call('HSET', KEYS[1], '~era', ARGV[1], '~count', 0)
return redis.call('PUBLISH', ARGV[2], cjson.encode({era = ARGV[1], count = 0}))`)
