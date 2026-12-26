//go:build integration

package integration

import (
	"context"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/readcache"
)

// pageCacheEnv runs the whole suite with kept pages: "memory", or the address
// of a Redis for tests alone. Every test then also asks whether a page is
// ever shown after something it was made from changed.
const pageCacheEnv = "EDIFY_TEST_PAGE_CACHE"

var kept *readcache.Cache

// keepPages starts the cache the variable asks for, or none.
func keepPages(ctx context.Context, pool *pgxpool.Pool, tracer *readcache.Tracer) error {
	setting := os.Getenv(pageCacheEnv)
	if setting == "" {
		return nil
	}
	cfg := config.Config{Env: config.Test, Release: "integration"}
	if setting != "memory" {
		cfg.RedisURL = setting
	}
	var err error
	if kept, err = readcache.Start(ctx, cfg, "memory,exact", pool, tracer, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		return err
	}
	go kept.Run(context.Background())
	for ctx.Err() == nil {
		if r := kept.Report(); r.Sure && r.Feeding {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ctx.Err()
}

// heard is the staging connection's tracer: what a test writes straight into
// the database has been told to the cache before the test goes on, as it
// would have been a moment later.
type heard struct{}

func (heard) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (heard) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, _ pgx.TraceQueryEndData) {
	if kept != nil && conn.PgConn().TxStatus() == 'I' {
		at, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = kept.CaughtUp(at)
	}
}
