//go:build integration

package integration

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/config"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/telemetry"
)

// System Health counts what is wrong in the records themselves, and only an
// Admin opens it.
func TestSystemHealthCountsTheExceptions(t *testing.T) {
	r := asPeople(t)
	const path = "/system-health"
	r.shows("admin", path, "System Health & Integrity", "Operational Exception Ledger", "Schools without cluster assignments", "Audit Chain Integrity",
		"Scheduling Rules", "Background Automation", "Staff Time Standard", "Route Performance", "Durable Outbox", "External Integrations", "Data Quality Queues",
		"Authentication Lockout", "Unmatched SSA Queue", "Professional Development")
	r.lacks("admin", path, "could not be read")
	r.refuses(path, "cd", "pl1", "cceo")

	ctx := context.Background()
	_, staff := staffOf(t, "cceo1@edify.org")
	unowned := func() (n int) {
		t.Helper()
		if err := admin.QueryRow(ctx, `SELECT count(*) FROM activity WHERE deleted_at IS NULL AND delivery_type = 'staff' AND status = 'scheduled'
  AND COALESCE(responsible_staff_id, '') = ''`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := unowned()
	stage(t, "activity", map[string]any{"activity_type": "school_visit", "fy": operationalYear(time.Now()), "quarter": "Q1", "delivery_type": "staff",
		"status": "scheduled", "planned_date": time.Now()})
	stage(t, "pd_request", map[string]any{"fy": operationalYear(time.Now()), "staff_id": staff, "staff_name": "Health Tester", "course_name": "Forgotten course",
		"status": "ended", "end_date": time.Now().AddDate(0, 0, -45), "start_date": time.Now().AddDate(0, 0, -60)})
	if after := unowned(); after != before+1 {
		t.Fatalf("staging moved the count from %d to %d", before, after)
	}
	r.shows("admin", path, "Health Tester — Forgotten course (45d)")
}

// The scheduler's check of the audit chain agrees with every row the gateway
// and the existing application sealed, and finds one that was changed.
func TestTheAuditChainsCheckFindsAChangedRow(t *testing.T) {
	ctx := context.Background()
	tx, err := admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	check := func() (broken *int64, checked int) {
		t.Helper()
		if _, err := tx.Exec(ctx, `UPDATE audit_chain_checkpoint SET verified_through_seq = NULL, verified_hash = NULL`); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(ctx, `SELECT broken_at, checked FROM gateway_scheduler.check_audit_chain(1000000, now())`).Scan(&broken, &checked); err != nil {
			t.Fatal(err)
		}
		return broken, checked
	}
	broken, checked := check()
	if broken != nil || checked == 0 {
		t.Fatalf("a whole chain of %d rows is broken at %v", checked, broken)
	}
	var row int64
	if err := tx.QueryRow(ctx, `UPDATE audit_log SET reason = COALESCE(reason, '') || ' changed' WHERE seq = (SELECT max(seq) FROM audit_log) RETURNING seq`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if broken, _ := check(); broken == nil || *broken != row {
		t.Fatalf("row %d was changed and the check answers %v", row, broken)
	}
}

// Each signed-in request leaves one row that says which page and how long,
// never which record.
func TestASignedInRequestIsNotedWithoutItsRecord(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	requests := telemetry.New(gateway, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now)
	done := make(chan struct{})
	go func() { defer close(done); requests.Run(ctx) }()
	srv := httptest.NewServer(server.New(config.Config{Env: config.Test, JWTSecret: signingSecret}, gateway, nil, requests, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	r := asPeople(t)
	at := time.Now()
	// No such page: the request is noted all the same.
	_, _ = screensv1connect.NewPageScreenServiceClient(http.DefaultClient, srv.URL).GetPage(context.Background(),
		authed(&screensv1.GetPageRequest{Path: "/schools/UG-SECRET-1/visits"}, r.tokens["admin"]))
	stop()
	<-done
	rows, err := admin.Query(context.Background(), `SELECT route, method, duration_ms >= 0 FROM interaction_event WHERE occurred_at >= $1`, at)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Route, Method string
		Timed         bool
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (row{"schools/:id/visits", http.MethodGet, true}) {
		t.Fatalf("noted %+v", got)
	}
}

// Priority Setting draws the year's cycle for whoever opens it, and leaves
// out what another country set for itself.
func TestPrioritySettingShowsTheYearsCycle(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	fy := operationalYear(time.Now())
	var cycle string
	if err := admin.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM hr_strategic_priority_cycle WHERE financial_year = $1 ORDER BY id LIMIT 1), '')`, fy).Scan(&cycle); err != nil {
		t.Fatal(err)
	}
	if cycle == "" {
		cycle = stage(t, "hr_strategic_priority_cycle", map[string]any{"financial_year": fy, "status": "draft", "title": "FY" + fy})
	}
	ours := stage(t, "hr_strategic_priority", map[string]any{"fy": fy, "cycle_id": cycle, "level": "regional", "title": "Teach every child to read", "status": "published"})
	theirs := stage(t, "hr_strategic_priority", map[string]any{"fy": fy, "cycle_id": cycle, "country_id": "Kenya", "level": "country", "title": "Only for Kenya", "status": "published"})
	for priority, title := range map[string]string{ours: "Reading camps held", theirs: "Kenyan camps held"} {
		stage(t, "hr_priority_milestone", map[string]any{"priority_id": priority, "title": title, "active": false, "weight": 5, "target_value": 1250})
	}
	for _, who := range []string{"cd", "pl1", "ia"} {
		r.shows(who, "/strategic-priorities?fy="+fy, "Priority Setting Dashboard", "Teach every child to read", "Reading camps held")
		r.lacks(who, "/strategic-priorities?fy="+fy, "Only for Kenya", "Kenyan camps held")
	}
	r.lacks("pl1", "/team-targets", "Only for Kenya")
	r.lacks("cceo", "/my-targets", "Only for Kenya")
}

// A Program Lead's Performance Reviews is their own team, not HR's register
// of everyone.
func TestAProgramLeadReviewsOnlyTheirOwnTeam(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	names := func(led bool) (out []string) {
		t.Helper()
		rows, err := admin.Query(ctx, `SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.active_role = 'CCEO' AND u.is_active AND u.deleted_at IS NULL
  AND sp.deleted_at IS NULL AND $1 = EXISTS (SELECT 1 FROM staff_supervisor_assignment l JOIN staff_profile b ON b.id = l.supervisor_id JOIN "user" bu ON bu.id = b.user_id
    WHERE l.supervisee_id = sp.id AND bu.email = 'pl1@edify.org') ORDER BY u.name LIMIT 3`, led)
		if err != nil {
			t.Fatal(err)
		}
		if out, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			t.Fatal(err)
		}
		return out
	}
	mine, others := names(true), names(false)
	if len(mine) == 0 || len(others) == 0 {
		t.Fatalf("the Program Lead leads %v and not %v", mine, others)
	}
	r.shows("pl1", "/performance-reviews", mine...)
	r.lacks("pl1", "/performance-reviews", others...)
}
