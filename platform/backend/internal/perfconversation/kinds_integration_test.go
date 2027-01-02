//go:build integration

package perfconversation

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// A person is credited with one visit for every approved visit of any type,
// and the same for trainings and meetings: no approved work earns nothing, and
// a meeting is never a training.
func TestEveryApprovedKindOfWorkIsCredited(t *testing.T) {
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
	// It stands in front of the application's table and goes with the test.
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE activity (fy text, deleted_at timestamptz, status text, activity_type text) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}
	r := workcount.Rules
	for _, kinds := range [][]string{r.Visits, r.Trainings, r.Meetings} {
		if _, err := tx.Exec(ctx, `INSERT INTO activity SELECT '2027', NULL, status, kind FROM unnest($1::text[]) kind, unnest(ARRAY['ia_verified', 'completed', 'scheduled']) status`, kinds); err != nil {
			t.Fatal(err)
		}
	}
	g := &Gauge{db: tx, who: Subject{FY: "2027"}, delivery: "TRUE", country: true}
	for key, want := range map[string]int{"direct_visits": len(r.Visits), "trainings": len(r.Trainings), "cluster_meetings": len(r.Meetings)} {
		if p, err := g.Live(ctx, Measure{Key: key}); err != nil || p.Actual == nil || *p.Actual != want {
			t.Errorf("%s: %+v, %v, want %d", key, p, err, want)
		}
	}
}
