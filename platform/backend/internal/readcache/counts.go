package readcache

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// counts is what the cache did since this process started.
type counts struct {
	memoryHits, redisHits, renewing, misses  atomic.Int64
	figureHits, figureMisses                 atomic.Int64
	changes, left, ahead, redisErrors, asked atomic.Int64
	outside, standing, renewed               atomic.Int64

	mu    sync.Mutex
	times [1024]time.Duration
	n     int
}

func (n *counts) hit(from string, good state) {
	if from == "redis" {
		n.redisHits.Add(1)
	} else {
		n.memoryHits.Add(1)
	}
	if good == aged {
		n.renewing.Add(1)
	}
}

// redis notes how long one look in Redis took.
func (n *counts) redis(took time.Duration, err error) {
	if errors.Is(err, errAway) {
		return
	}
	n.asked.Add(1)
	if err != nil {
		n.redisErrors.Add(1)
		return
	}
	n.mu.Lock()
	n.times[n.n%len(n.times)] = took
	n.n++
	n.mu.Unlock()
}

// Report is how the cache is doing, for Platform Health and the monitor.
type Report struct {
	Shared, Sure, Feeding                bool
	MemoryHits, RedisHits, Renewing      int64
	Misses, FigureHits, FigureMisses     int64
	Changes, LeftOut, Ahead, RedisErrors int64
	Outside, Standing, Renewed           int64
	Copies                               int
	Bytes                                int64
	RedisHalf, RedisMost                 time.Duration
}

// HitRate is the share of pages answered from a copy, 0 before any was asked.
func (r Report) HitRate() float64 {
	all := r.MemoryHits + r.RedisHits + r.Misses
	if all == 0 {
		return 0
	}
	return float64(r.MemoryHits+r.RedisHits) / float64(all)
}

// Report says how the cache is doing.
func (c *Cache) Report() Report {
	if c == nil {
		return Report{}
	}
	n := &c.counts
	_, _, sure := c.versions.now()
	r := Report{Shared: c.shared.redis != nil, Sure: sure, Feeding: c.feeding.Load(), Outside: n.outside.Load(), Standing: n.standing.Load(), Renewed: n.renewed.Load(), MemoryHits: n.memoryHits.Load(), RedisHits: n.redisHits.Load(),
		Renewing: n.renewing.Load(), Misses: n.misses.Load(), FigureHits: n.figureHits.Load(), FigureMisses: n.figureMisses.Load(),
		Changes: n.changes.Load(), LeftOut: n.left.Load(), Ahead: n.ahead.Load(), RedisErrors: n.redisErrors.Load()}
	r.Copies, r.Bytes = c.memory.stat()
	n.mu.Lock()
	times := slices.Clone(n.times[:min(n.n, len(n.times))])
	n.mu.Unlock()
	if len(times) > 0 {
		slices.Sort(times)
		r.RedisHalf, r.RedisMost = times[len(times)/2], times[len(times)*95/100]
	}
	return r
}

// WriteMetrics writes the report in the text form Prometheus reads.
func (c *Cache) WriteMetrics(w io.Writer) error {
	r := c.Report()
	yes := func(b bool) int64 {
		if b {
			return 1
		}
		return 0
	}
	for _, m := range []struct {
		name, kind string
		value      float64
	}{
		{"edify_page_cache_usable", "gauge", float64(yes(r.Sure))},
		{"edify_page_cache_memory_hits_total", "counter", float64(r.MemoryHits)},
		{"edify_page_cache_redis_hits_total", "counter", float64(r.RedisHits)},
		{"edify_page_cache_misses_total", "counter", float64(r.Misses)},
		{"edify_page_cache_renewed_behind_total", "counter", float64(r.Renewing)},
		{"edify_page_cache_prepared_ahead_total", "counter", float64(r.Ahead)},
		{"edify_page_cache_left_out_total", "counter", float64(r.LeftOut)},
		{"edify_page_cache_changes_total", "counter", float64(r.Changes)},
		{"edify_change_feed_listening", "gauge", float64(yes(r.Feeding))},
		{"edify_change_feed_total", "counter", float64(r.Outside)},
		{"edify_page_cache_redis_errors_total", "counter", float64(r.RedisErrors)},
		{"edify_figure_cache_hits_total", "counter", float64(r.FigureHits)},
		{"edify_figure_cache_misses_total", "counter", float64(r.FigureMisses)},
		{"edify_summary_found_in_database_total", "counter", float64(r.Standing)},
		{"edify_summary_renewed_behind_total", "counter", float64(r.Renewed)},
		{"edify_page_cache_copies", "gauge", float64(r.Copies)},
		{"edify_page_cache_bytes", "gauge", float64(r.Bytes)},
		{"edify_redis_read_seconds_p50", "gauge", r.RedisHalf.Seconds()},
		{"edify_redis_read_seconds_p95", "gauge", r.RedisMost.Seconds()},
	} {
		if _, err := fmt.Fprintf(w, "# TYPE %s %s\n%s %g\n", m.name, m.kind, m.name, m.value); err != nil {
			return err
		}
	}
	return nil
}
