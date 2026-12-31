//go:build integration

package workcount

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// The lists' SQL is run on a database of this test's own making: temporary
// tables that stand in front of the application's and are gone at the end.
func records(t *testing.T) (context.Context, pgx.Tx) {
	t.Helper()
	ctx := context.Background()
	url := os.Getenv("EDIFY_TEST_ADMIN_DATABASE_URL")
	if url == "" {
		t.Skip("EDIFY_TEST_ADMIN_DATABASE_URL is not set")
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx); _ = conn.Close(ctx) })
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE activity (id text, school_id text, activity_type text, status text, planned_date date, scheduled_date timestamptz) ON COMMIT DROP;
CREATE TEMP TABLE cluster_activity_attendance (activity_id text, school_id text, attended boolean) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}
	return ctx, tx
}

func ask(t *testing.T, ctx context.Context, tx pgx.Tx, sql string) (n int) {
	t.Helper()
	if err := tx.QueryRow(ctx, sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func run(t *testing.T, ctx context.Context, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// 500 visits handed to a Partner and not dated are 0 planned; dating 200 of
// them makes 200 planned.
func TestWorkHandedToAPartnerIsPlannedOnlyWhenDated(t *testing.T) {
	ctx, tx := records(t)
	run(t, ctx, tx, `INSERT INTO activity SELECT 'a' || n, 's' || n, 'school_visit', 'assigned_to_partner' FROM generate_series(1, 500) n`)
	count := `SELECT count(*) FROM activity a WHERE ` + Planned("a")
	if n := ask(t, ctx, tx, count); n != 0 {
		t.Errorf("%d planned before the Partner dated anything", n)
	}
	run(t, ctx, tx, `UPDATE activity SET status = 'partner_scheduled', scheduled_date = '2027-01-20' WHERE substr(id, 2)::int <= 200`)
	if n := ask(t, ctx, tx, count); n != 200 {
		t.Errorf("%d planned after 200 were dated", n)
	}
}

// One school with two visits and three trainings, one of them for its cluster,
// is one school trained and one visited, and a meeting trains nobody.
func TestASchoolCountsOnceHoweverMuchWorkItHad(t *testing.T) {
	ctx, tx := records(t)
	run(t, ctx, tx, `INSERT INTO activity (id, school_id, activity_type, status, planned_date) VALUES
 ('v1', 's', 'school_visit', 'ia_verified', '2026-10-01'), ('v2', 's', 'school_visit', 'closed', '2026-11-01'),
 ('t1', 's', 'in_school_training', 'ia_verified', '2026-10-02'), ('t2', 's', 'in_school_training', 'ia_verified', '2026-10-03'),
 ('g', NULL, 'cluster_training', 'ia_verified', '2026-10-04'), ('m', NULL, 'cluster_meeting', 'ia_verified', '2026-10-05')`)
	run(t, ctx, tx, `INSERT INTO cluster_activity_attendance VALUES ('g', 's', true), ('g', 'away', false), ('m', 'met', true)`)
	from := "activity a WHERE true"
	for what, c := range map[string]struct {
		sql  string
		want int
	}{
		"visits":          {`SELECT count(*) FROM activity a WHERE ` + Visit("a") + ` AND ` + Approved("a"), 2},
		"trainings":       {`SELECT count(*) FROM activity a WHERE ` + Training("a") + ` AND ` + Approved("a"), 3},
		"meetings":        {`SELECT count(*) FROM activity a WHERE ` + Meeting("a") + ` AND ` + Approved("a"), 1},
		"schools visited": {`SELECT count(DISTINCT school_id) FROM activity a WHERE ` + Visit("a") + ` AND ` + Approved("a"), 1},
		"schools trained": {`SELECT count(*) FROM (` + Trained(from, Approved("a")) + `) x`, 1},
	} {
		if n := ask(t, ctx, tx, c.sql); n != c.want {
			t.Errorf("%s: %d, want %d", what, n, c.want)
		}
	}
}

// Whatever mix of records there is: approved work is completed, completed is
// handed in, nothing is both handed in and unfinished, no kind is two kinds,
// and SQL counts what the plain rules count.
func TestTheCountsHoldForAnyRecords(t *testing.T) {
	ctx, tx := records(t)
	states := slices.Concat(Rules.Planned, Rules.CalledOff, []string{"assigned_to_partner", "returned", "awaiting_owner_approval"})
	kinds := slices.Concat(Rules.Visits, Rules.Trainings, Rules.Meetings, []string{"other"})
	for seed := range uint64(20) {
		r := rand.New(rand.NewPCG(seed, 1))
		run(t, ctx, tx, `TRUNCATE activity`)
		want, rows := 0, [][]any{}
		for n := range 300 {
			state, dated := states[r.IntN(len(states))], r.IntN(3) > 0
			if IsPlanned(state, dated) {
				want++
			}
			var day any
			if dated {
				day = "2026-11-05"
			}
			rows = append(rows, []any{fmt.Sprint(n), kinds[r.IntN(len(kinds))], state, day})
		}
		for _, row := range rows {
			run(t, ctx, tx, `INSERT INTO activity (id, activity_type, status, planned_date) VALUES ($1, $2, $3, $4::text::date)`, row...)
		}
		if n := ask(t, ctx, tx, `SELECT count(*) FROM activity a WHERE `+Planned("a")); n != want {
			t.Fatalf("records %d: SQL counts %d planned, the rule %d", seed, n, want)
		}
		for what, broken := range map[string]string{
			"approved but not completed":    Approved("a") + ` AND NOT ` + Completed("a"),
			"completed but not handed in":   Completed("a") + ` AND NOT ` + HandedIn("a"),
			"handed in and unfinished":      HandedIn("a") + ` AND ` + Unfinished("a"),
			"planned though called off":     Planned("a") + ` AND a.status IN ('cancelled', 'rejected', 'deferred')`,
			"a visit and also a training":   Visit("a") + ` AND ` + Training("a"),
			"a meeting and also a training": Meeting("a") + ` AND ` + Training("a"),
		} {
			if n := ask(t, ctx, tx, `SELECT count(*) FROM activity a WHERE `+broken); n != 0 {
				t.Fatalf("records %d: %d are %s", seed, n, what)
			}
		}
	}
}
