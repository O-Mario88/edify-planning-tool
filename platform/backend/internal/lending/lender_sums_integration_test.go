//go:build integration

package lending

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// tables are empty tables of this test's own that stand in front of the
// application's and are gone at the end.
func tables(t *testing.T, names ...string) (context.Context, pgx.Tx) {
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
	for _, name := range names {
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

// A loan entered by mistake and deleted leaves the lender's own money too.
func TestADeletedLoanLeavesTheLendersSums(t *testing.T) {
	ctx, tx := tables(t, "bt_mfi_organization", "bt_mfi_loan", "bt_loan_disbursement", "bt_repayment_transaction")
	run(t, ctx, tx, `INSERT INTO bt_mfi_organization (id, name, active, contact_name, contact_email, contact_phone) VALUES ('m', 'Lender', true, '', '', '')`)
	run(t, ctx, tx, `INSERT INTO bt_mfi_loan (id, mfi_id, deleted_at) VALUES ('kept', 'm', NULL), ('gone', 'm', now())`)
	run(t, ctx, tx, `INSERT INTO bt_loan_disbursement (id, loan_id, amount) VALUES ('1', 'kept', 700), ('2', 'gone', 300)`)
	rows, err := tx.Query(ctx, lendersSQL, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[lending])
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Own != "700" && list[0].Own != "700.00" {
		t.Errorf("%+v", list)
	}
}
