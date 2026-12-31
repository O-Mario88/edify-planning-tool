//go:build integration

package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"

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

// ledgerLine reads one line of the admin's Operational Exception Ledger.
func ledgerLine(t *testing.T, r recordPages, title string) (n int) {
	t.Helper()
	text, err := r.get("admin", "/system-health")
	if err != nil {
		t.Fatal(err)
	}
	var page screensv1.GetPageResponse
	if err := protojson.Unmarshal([]byte(text), &page); err != nil {
		t.Fatal(err)
	}
	for _, block := range page.GetBlocks() {
		for _, row := range block.GetTable().GetRows() {
			if cells := row.GetCells(); len(cells) == 3 && strings.HasSuffix(cells[0].GetText(), ". "+title) {
				if text := cells[2].GetText(); text != "Clean" {
					if _, err := fmt.Sscan(text, &n); err != nil {
						t.Fatalf("%s: %q", title, text)
					}
				}
				return n
			}
		}
	}
	t.Fatalf("the ledger has no line %q", title)
	return 0
}

// Records that are as they should be are not reported: a training on a visit
// day, a day of trainings alone, a Partner whose team member signs in.
func TestSystemHealthLeavesGoodRecordsAlone(t *testing.T) {
	r := asPeople(t)
	r.lacks("admin", "/system-health", "Partner-assigned schools still in Staff Planning")
	const short, route, unseen = "Under-target Daily Visit Batch missing a reason", "Cost batch and route batch school counts differ", "Partner work invisible to any partner"
	before := map[string]int{short: ledgerLine(t, r, short), route: ledgerLine(t, r, route), unseen: ledgerLine(t, r, unseen)}
	expect := func(what string, more map[string]int) {
		t.Helper()
		for title, was := range before {
			if n := ledgerLine(t, r, title); n != was+more[title] {
				t.Errorf("%s: %s is %d after %d, want %d more", what, title, n, was, more[title])
			}
		}
	}
	ctx := context.Background()
	user, _ := staffOf(t, "cceo1@edify.org")
	var school string
	if err := admin.QueryRow(ctx, `SELECT id FROM school WHERE deleted_at IS NULL ORDER BY id LIMIT 1`).Scan(&school); err != nil {
		t.Fatal(err)
	}
	on := func(day, kind string, atSchool any) {
		stage(t, "activity", map[string]any{"activity_type": kind, "fy": "2031", "quarter": "Q1", "delivery_type": "staff", "status": "scheduled",
			"planned_date": "2030-10-07", "school_id": atSchool, "daily_visit_batch_id": day, "responsible_staff_id": user})
	}
	trainings := stage(t, "daily_visit_batch", map[string]any{"responsible_user": user, "visit_date": "2030-10-07", "district_type": "primary", "school_count": 1, "required_target_snapshot": 5})
	on(trainings, "cluster_training", nil)
	expect("a day of one training", nil)

	mixed := stage(t, "daily_visit_batch", map[string]any{"responsible_user": user, "visit_date": "2030-10-08", "district_type": "primary", "school_count": 2, "required_target_snapshot": 5})
	on(mixed, "cluster_training", nil)
	on(mixed, "school_visit", school)
	drawn := stage(t, "daily_visit_route_batch", map[string]any{"responsible_user": user, "visit_date": "2030-10-08", "cost_batch_id": mixed, "school_count": 1})
	expect("a visit and a training, and one stop on the route", map[string]int{short: 1})
	if _, err := admin.Exec(ctx, `UPDATE daily_visit_route_batch SET school_count = 4 WHERE id = $1`, drawn); err != nil {
		t.Fatal(err)
	}
	expect("a route through four schools", map[string]int{short: 1, route: 1})

	partner := stage(t, "partner", map[string]any{"name": "Health Partner"})
	stage(t, "partner_assignment", map[string]any{"partner_id": partner, "school_id": school, "status": "pending_scheduling"})
	expect("a Partner nobody signs in for", map[string]int{short: 1, route: 1, unseen: 1})
	stage(t, "partner_member", map[string]any{"partner_id": partner, "name": "Health Member", "active": true, "user_id": user})
	expect("a Partner whose team member signs in", map[string]int{short: 1, route: 1})
}

// Records that make a figure wrong wherever it shows are counted: work with
// no date, work and assessments filed under a year or month they are not in.
func TestSystemHealthCountsTheRecordsThatMakeFiguresWrong(t *testing.T) {
	r := asPeople(t)
	const path = "/system-health"
	result := func(title string) string {
		t.Helper()
		text, err := r.get("admin", path)
		if err != nil {
			t.Fatal(err)
		}
		var page screensv1.GetPageResponse
		if err := protojson.Unmarshal([]byte(text), &page); err != nil {
			t.Fatal(err)
		}
		for _, block := range page.GetBlocks() {
			for _, row := range block.GetTable().GetRows() {
				if cells := row.GetCells(); len(cells) == 3 && strings.HasSuffix(cells[0].GetText(), ". "+title) {
					return cells[2].GetText()
				}
			}
		}
		t.Fatalf("the ledger has no line %q", title)
		return ""
	}
	number := func(title string) (n int) {
		t.Helper()
		if text := result(title); text != "Clean" {
			if _, err := fmt.Sscan(text, &n); err != nil {
				t.Fatalf("%s: %q", title, text)
			}
		}
		return n
	}
	lines := []string{"Finished work without a date", "Work filed under another fiscal year than its date", "Work filed under another month than its date", "SSA filed under another fiscal year than its date"}
	before := map[string]int{}
	for _, l := range lines {
		before[l] = number(l)
	}
	visit := func(more map[string]any) {
		row := map[string]any{"activity_type": "school_visit", "fy": "2027", "quarter": "Q1", "delivery_type": "staff", "status": "ia_verified", "month": 10, "planned_date": "2026-10-01"}
		for k, v := range more {
			row[k] = v
		}
		stage(t, "activity", row)
	}
	visit(nil)                                                                                     // The first day of the year, filed as it should be.
	visit(map[string]any{"planned_date": "2026-09-30", "fy": "2026", "quarter": "Q4", "month": 9}) // The last day of the year before.
	visit(map[string]any{"planned_date": nil})
	visit(map[string]any{"planned_date": "2026-09-30", "month": 9})
	visit(map[string]any{"month": 11})
	for l, added := range map[string]int{lines[0]: 1, lines[1]: 1, lines[2]: 1, lines[3]: 0} {
		if n := number(l); n != before[l]+added {
			t.Errorf("%s: %d after %d, want %d more", l, n, before[l], added)
		}
	}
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
