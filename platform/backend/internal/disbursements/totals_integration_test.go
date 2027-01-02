//go:build integration

package disbursements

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

// The page adds these lists up, so 250 payments and 30 claims are all read.
func TestEveryPaymentWaitingIsInTheTotal(t *testing.T) {
	ctx, tx := records(t, "activity", "advance_request", "activity_schedule_cost_line")
	run(t, ctx, tx, `INSERT INTO activity (id, delivery_type, status, payment_status, activity_type, created_at)
 SELECT 'a' || n, 'partner', 'ia_verified', '`+rules.PartnerPayableStatuses[0]+`', 'school_visit', now() FROM generate_series(1, 250) n`)
	run(t, ctx, tx, `INSERT INTO activity_schedule_cost_line (id, activity_id, amount) SELECT 'l' || n, 'a' || n, 1000 FROM generate_series(1, 250) n`)
	run(t, ctx, tx, `INSERT INTO advance_request (id, activity_id, status, amount, created_at) SELECT 'r' || n, 'a' || n, 'reimbursement_submitted', 500, now() FROM generate_series(1, 30) n`)
	q := &queue{db: tx, names: map[string]string{}}
	for what, c := range map[string]struct {
		read  func(context.Context) ([]item, error)
		count int
		total int64
	}{"partner payments": {q.partner, 250, 250_000}, "claims": {q.reimbursements, 30, 15_000}} {
		items, err := c.read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		total := int64(0)
		for _, it := range items {
			total += it.amount
		}
		if len(items) != c.count || total != c.total {
			t.Errorf("%s: %d worth %d, want %d worth %d", what, len(items), total, c.count, c.total)
		}
	}
}
