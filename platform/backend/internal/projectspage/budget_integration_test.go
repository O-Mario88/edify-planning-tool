//go:build integration

package projectspage

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// records are empty tables of this test's own that stand in front of the
// application's and are gone at the end.
func records(t *testing.T, tables ...string) (context.Context, pgx.Tx) {
	t.Helper()
	url := os.Getenv("EDIFY_TEST_ADMIN_DATABASE_URL")
	if url == "" {
		t.Skip("EDIFY_TEST_ADMIN_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx); _ = conn.Close(ctx) })
	for _, name := range tables {
		if _, err := tx.Exec(ctx, "CREATE TEMP TABLE "+name+" ON COMMIT DROP AS SELECT * FROM public."+name+" WHERE false"); err != nil {
			t.Fatal(err)
		}
	}
	return ctx, tx
}

func run(t *testing.T, ctx context.Context, tx pgx.Tx, sql string) {
	t.Helper()
	if _, err := tx.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
}

// A project's budget is the cost of work that stands: not of work deleted or
// called off, and not of another year.
func TestAProjectsBudgetLeavesOutWorkThatWillNotHappen(t *testing.T) {
	ctx, tx := records(t, "activity", "activity_schedule_cost_line")
	run(t, ctx, tx, `INSERT INTO activity (id, project_id, fy, status, deleted_at) VALUES
 ('planned', 'p', '2027', 'scheduled', NULL), ('done', 'p', '2027', 'closed', NULL), ('off', 'p', '2027', 'cancelled', NULL),
 ('later', 'p', '2027', 'deferred', NULL), ('gone', 'p', '2027', 'scheduled', now()), ('old', 'p', '2026', 'closed', NULL)`)
	run(t, ctx, tx, `INSERT INTO activity_schedule_cost_line (id, activity_id, amount) SELECT id, id, 100 FROM activity`)
	d := &dashboard{fy: "2027"}
	if err := d.readLines(ctx, tx, []string{"p"}); err != nil {
		t.Fatal(err)
	}
	if got := d.budget(); got != 200 {
		t.Errorf("budget %d, want 200", got)
	}
}
