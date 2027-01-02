//go:build integration

package integration

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/poolgate"
)

// Forty saves press at once on a pool of four, each holding its transaction
// while it reads on a second connection. Without the gate they hold all four
// and wait for a fifth for ever.
func TestSavesThatNeedASecondConnectionAllFinish(t *testing.T) {
	cfg := admin.Config().Copy()
	cfg.MaxConns = 4
	cfg.ConnConfig.Tracer = poolgate.New(cfg.MaxConns)
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			ctx := poolgate.Counted(ctx)
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Errorf("begin: %v", err)
				return
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7311)`); err != nil {
				t.Errorf("lock: %v", err)
				return
			}
			var one int
			if err := pool.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
				t.Errorf("second connection: %v", err)
			}
		})
	}
	wg.Wait()
}
