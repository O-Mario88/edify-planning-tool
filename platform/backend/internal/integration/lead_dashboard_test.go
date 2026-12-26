//go:build integration

package integration

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

// stage writes one row for the length of the test: the columns given, and an
// empty value of its type for every other one the table requires.
func stage(t *testing.T, table string, values map[string]any) string {
	t.Helper()
	ctx := context.Background()
	id, _ := values["id"].(string)
	if id == "" {
		id = cuid.New()
	}
	given := maps.Clone(values)
	given["id"] = id
	required, err := admin.Query(ctx, `SELECT column_name, udt_name FROM information_schema.columns
WHERE table_schema = 'public' AND table_name = $1 AND is_nullable = 'NO' AND column_default IS NULL AND is_identity = 'NO'`, table)
	if err != nil {
		t.Fatal(err)
	}
	empty := map[string]any{"timestamptz": time.Now(), "date": time.Now(), "bool": false, "int4": 0, "int8": 0, "int2": 0, "float8": 0, "numeric": 0,
		"jsonb": "[]", "_varchar": []string{}, "_text": []string{}, "varchar": "", "text": ""}
	for required.Next() {
		var column, kind string
		if err := required.Scan(&column, &kind); err != nil {
			t.Fatal(err)
		}
		if _, ok := given[column]; !ok {
			given[column] = empty[kind]
		}
	}
	required.Close()
	if err := required.Err(); err != nil {
		t.Fatal(err)
	}
	columns := slices.Sorted(maps.Keys(given))
	places, args := make([]string, len(columns)), make([]any, len(columns))
	for i, c := range columns {
		places[i], args[i] = fmt.Sprintf("$%d", i+1), given[c]
	}
	if _, err := admin.Exec(ctx, `INSERT INTO `+table+` (`+strings.Join(columns, ", ")+`) VALUES (`+strings.Join(places, ", ")+`)`, args...); err != nil {
		t.Fatalf("staging a %s: %v", table, err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), `DELETE FROM `+table+` WHERE id = $1`, id) })
	return id
}

// stageTeamWork gives one officer a record of each kind the Programme Lead's
// dashboard reads, on a school of their own.
func stageTeamWork(t *testing.T, officer, lead string) (school string) {
	t.Helper()
	ctx := context.Background()
	var staff, user, leadUser string
	if err := admin.QueryRow(ctx, `SELECT sp.id, u.id, (SELECT id FROM "user" WHERE email = $2) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE u.email = $1`, officer, lead).Scan(&staff, &user, &leadUser); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	fy := operationalYear(now)
	var district, region string
	if err := admin.QueryRow(ctx, `SELECT id, region_id FROM district ORDER BY id LIMIT 1`).Scan(&district, &region); err != nil {
		t.Fatal(err)
	}
	code := "T" + strings.ToUpper(cuid.New()[18:])
	school = "School of " + officer
	id := stage(t, "school", map[string]any{"school_id": code, "name": school, "district_id": district, "region_id": region, "school_type": "client",
		"operational_status": "active", "account_owner_id": staff, "current_fy_ssa_status": "not_done"})
	stage(t, "staff_school_assignment", map[string]any{"staff_id": staff, "school_id": id})
	stage(t, "activity", map[string]any{"school_id": id, "activity_type": "school_visit", "fy": fy, "quarter": "Q1", "delivery_type": "staff",
		"status": "completed", "responsible_staff_id": staff, "planned_date": now})
	stage(t, "activity", map[string]any{"school_id": id, "activity_type": "school_visit", "fy": fy, "quarter": "Q1", "delivery_type": "staff",
		"status": "scheduled", "responsible_staff_id": staff, "planned_date": now, "scheduled_date": now})
	stage(t, "daily_debrief", map[string]any{"fy": fy, "date": now, "submitted_by_user_id": user, "submitted_by_role": "CCEO", "staff_id": staff,
		"status": "submitted", "title": "Debrief of " + officer})
	stage(t, "weekly_fund_request", map[string]any{"fy": fy, "week_start_date": now, "week_end_date": now.AddDate(0, 0, 6), "responsible_user": user,
		"total_amount": 150000, "status": "submitted_to_pl"})
	stage(t, "leave", map[string]any{"staff_id": staff, "type": "annual", "start_date": now.Format(time.DateOnly), "end_date": now.AddDate(0, 0, 2).Format(time.DateOnly),
		"days": 3, "status": "approved"})
	stage(t, "cce_cceo_coaching", map[string]any{"author_id": leadUser, "cceo_staff_id": staff, "cceo_user_id": user, "kind": "one_to_one", "held_on": now,
		"fy": fy, "subject": "Coaching of " + officer})
	stage(t, "hr_performance_review", map[string]any{"staff_id": staff, "period": "FY" + fy, "review_type": "annual", "status": "open", "stage": "supervisor", "due_date": now})
	var partner string
	if err := admin.QueryRow(ctx, `SELECT id FROM partner ORDER BY id LIMIT 1`).Scan(&partner); err != nil {
		t.Fatal(err)
	}
	stage(t, "partner_engagement", map[string]any{"author_id": leadUser, "author_role": "ProgramLead", "kind": "meeting", "held_on": now, "fy": fy,
		"subject": "Engagement of " + lead, "partner_id": partner, "follow_up_due": now.AddDate(0, 0, -1)})
	return school
}

// wordsOf is a message as text, without the spaces protojson varies.
func wordsOf(m proto.Message) string {
	return strings.ReplaceAll(protojson.MarshalOptions{}.Format(m), ":  ", ": ")
}

func operationalYear(now time.Time) string {
	if now.Month() >= time.October {
		return fmt.Sprint(now.Year() + 1)
	}
	return fmt.Sprint(now.Year())
}

var leadViews = []string{"priorities", "team", "coaching", "programmes", "collaboration"}

var leadDrills = []string{"approvals", "cceos", "overload", "leave_conflicts", "sf_backlog", "week"}

// The Programme Lead's dashboard is their own team's: another team's records
// change nothing on any of its tabs and drawers, and their own team's show.
func TestALeadsDashboardIsTheirOwnTeams(t *testing.T) {
	ctx := context.Background()
	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	token := sessionOf(t, "pl1@edify.org", seededPassword).GetAccessToken()
	page := func(view string) string {
		t.Helper()
		req := connect.NewRequest(&screensv1.GetPageRequest{Path: "/dashboard", Query: map[string]string{"view": view}})
		req.Header().Set("Authorization", "Bearer "+token)
		got, err := pages.GetPage(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", view, err)
		}
		return wordsOf(got.Msg)
	}
	drawer := func(token, path string) *screensv1.GetDrawerResponse {
		t.Helper()
		req := connect.NewRequest(&screensv1.GetDrawerRequest{Path: path})
		req.Header().Set("Authorization", "Bearer "+token)
		got, err := drawers.GetDrawer(ctx, req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		return got.Msg
	}
	all := func() map[string]string {
		out := map[string]string{}
		for _, v := range leadViews {
			out[v] = strings.ReplaceAll(page(v), " ", "")
		}
		for _, d := range leadDrills {
			out[d] = strings.ReplaceAll(wordsOf(drawer(token, "/dashboard/pl-drilldown?drill="+d)), " ", "")
		}
		return out
	}
	before := all()
	stageTeamWork(t, "cceo1@edify.org", "pl2@edify.org")
	theirs := all()
	for _, where := range append(slices.Clone(leadViews), leadDrills...) {
		if theirs[where] != before[where] {
			t.Errorf("another team's records changed the lead's %s", where)
		}
	}
	school := stageTeamWork(t, "cceo4@edify.org", "pl1@edify.org")
	ours := all()
	for _, where := range append(slices.Clone(leadViews[1:]), "approvals", "cceos", "leave_conflicts", "sf_backlog", "week") {
		if ours[where] == before[where] {
			t.Errorf("the lead's own team's records do not show on %s", where)
		}
	}
	for _, d := range []string{"sf_backlog", "week"} {
		if !strings.Contains(ours[d], strings.ReplaceAll(school, " ", "")) {
			t.Errorf("%s does not name the school the work is at", d)
		}
	}
	// Reading a tab twice reads the same page: nothing builds up on it.
	if n := strings.Count(page("programmes"), "Schools Needing Urgent Attention"); n != 1 {
		t.Errorf("the Programmes tab draws its urgent schools %d times", n)
	}

	staffID := func(email string) (id string) {
		if err := admin.QueryRow(ctx, `SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = $1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	const officer = "/analytics/program-lead/drilldown?drill=cceo&id="
	got := drawer(token, officer+staffID("cceo4@edify.org"))
	if words := wordsOf(got); got.GetDrawer() == nil || !strings.Contains(words, school) || !strings.Contains(words, "No SSA + ") {
		t.Errorf("the officer's drawer does not list the school at risk: %s", words)
	}
	if got := drawer(token, officer+staffID("cceo1@edify.org")); got.GetDrawer() != nil || got.GetRefusal() == "" {
		t.Errorf("a lead opened another team's officer: %v", got)
	}
	cceo := sessionOf(t, "cceo4@edify.org", seededPassword).GetAccessToken()
	if got := drawer(cceo, "/dashboard/pl-drilldown?drill=week"); got.GetDrawer() != nil || got.GetRefusal() == "" {
		t.Errorf("an officer opened the lead's drawer: %v", got)
	}

	// The officer's own Urgent schools: planned this month, no SSA yet.
	req := connect.NewRequest(&screensv1.GetPageRequest{Path: "/dashboard", Query: map[string]string{"view": "operations"}})
	req.Header().Set("Authorization", "Bearer "+cceo)
	urgent, err := pages.GetPage(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	words := wordsOf(urgent.Msg)
	if !strings.Contains(words, school) || !strings.Contains(words, "Schedule SSA") || strings.Contains(words, "School of cceo1@") {
		t.Errorf("the officer's urgent schools: %s", words)
	}
}
