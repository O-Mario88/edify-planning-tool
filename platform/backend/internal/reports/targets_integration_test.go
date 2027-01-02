//go:build integration

package reports

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// A country's target of 400 visits, shared out as 250 and 150 to its staff,
// is 400 and not 800. A type set only for staff is what the staff have.
func TestATargetSharedOutIsCountedOnce(t *testing.T) {
	url := os.Getenv("EDIFY_TEST_ADMIN_DATABASE_URL")
	if url == "" {
		t.Skip("EDIFY_TEST_ADMIN_DATABASE_URL is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	kinds := []string{}
	for _, a := range rules.Areas {
		if a.TargetType != "" {
			kinds = append(kinds, a.TargetType)
		}
	}
	if len(kinds) < 2 {
		t.Fatalf("the areas with a target are %v", kinds)
	}
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE target_setting (fy text, target_type text, target_value double precision, is_active boolean, scope_type text, scope_id text) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO target_setting VALUES
 ('2027', $1, 400, true, 'country', 'Uganda'), ('2027', $1, 250, true, 'staff', 'a'), ('2027', $1, 150, true, 'staff', 'b'),
 ('2027', $1, 999, true, 'country', 'Kenya'), ('2027', $1, 999, false, 'country', 'Uganda'), ('2026', $1, 999, true, 'country', 'Uganda'),
 ('2027', $2, 30, true, 'staff', 'a'), ('2027', $2, 20, true, 'staff', 'b')`, kinds[0], kinds[1]); err != nil {
		t.Fatal(err)
	}
	got, err := NewService(tx, time.Now).targets(ctx, schooldirectory.Scope{CountryScope: true, Country: "Uganda"}, "2027")
	if err != nil || got[kinds[0]] != 400 || got[kinds[1]] != 50 {
		t.Errorf("%v, %v", got, err)
	}
}
