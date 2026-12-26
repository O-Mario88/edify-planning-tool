//go:build integration

package integration

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/deadlock"
)

// Two saves that each hold what the other waits for: PostgreSQL undoes one,
// and both are made.
func TestTwoSavesThatDeadlockAreBothMade(t *testing.T) {
	ctx := t.Context()
	cfg := gateway.Config().Copy()
	cfg.ConnConfig.Tracer = deadlock.Tracer{}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var both, done sync.WaitGroup
	both.Add(2)
	made := make([]int, 2)
	for i := range 2 {
		done.Go(func() {
			save := deadlock.Interceptor(slog.New(slog.DiscardHandler))(func(ctx context.Context, _ connect.AnyRequest) (connect.AnyResponse, error) {
				made[i]++
				return nil, pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
					if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, 770001+i); err != nil {
						return err
					}
					if made[i] == 1 {
						both.Done()
						both.Wait()
					}
					_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, 770002-i)
					return err
				})
			})
			if _, err := save(ctx, connect.NewRequest(&screensv1.SaveDrawerRequest{})); err != nil {
				t.Errorf("save %d: %v", i, err)
			}
		})
	}
	done.Wait()
	if made[0]+made[1] != 3 {
		t.Errorf("the saves were made %v times; want one of them twice", made)
	}
}
