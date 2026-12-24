//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectprofile"
)

type projectProfileAnswer struct {
	Refused      string     `json:"refused"`
	Name         string     `json:"name"`
	Figures      []string   `json:"figures"`
	Facts        []string   `json:"facts"`
	Rows         [][]string `json:"rows"`
	Leaving      []string   `json:"leaving"`
	CanWithdraw  bool       `json:"can_withdraw"`
	CanAssign    bool       `json:"can_assign"`
	CanAdd       bool       `json:"can_add"`
	CanEdit      bool       `json:"can_edit"`
	CanExport    bool       `json:"can_export"`
	DeleteBlock  string     `json:"delete_block"`
	StaffOptions int        `json:"staff_options"`
	OwnSchools   []string   `json:"own_schools,omitempty"`
	Priorities   []string   `json:"priorities"`
	Activities   []int      `json:"activities"`
}

// A project's page says what the existing view says to each reader. Skipped
// unless EDIFY_PROJECT_PROFILE_GOLDEN names a file
// internal/projectprofile/testdata/golden.py wrote.
func TestProjectProfileMatchesTheExistingPage(t *testing.T) {
	path := os.Getenv("EDIFY_PROJECT_PROFILE_GOLDEN")
	if path == "" {
		t.Skip("EDIFY_PROJECT_PROFILE_GOLDEN is not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Project string                          `json:"project"`
		Scored  string                          `json:"scored"`
		Restore json.RawMessage                 `json:"restore"`
		Answers map[string]projectProfileAnswer `json:"answers"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() {
		for _, sql := range []string{`DELETE FROM activity_schedule_cost_line WHERE id LIKE 'gpp%'`, `DELETE FROM activity WHERE id LIKE 'gpp%'`,
			`DELETE FROM partner_assignment WHERE id LIKE 'gpp%'`, `DELETE FROM project_staff_assignment WHERE id LIKE 'gpp%'`} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("%s: %v", sql, err)
			}
		}
		if _, err := admin.Exec(ctx, `UPDATE project p SET (code, status, budget_ceiling_ugx, measurement_start_fy, measurement_end_fy, status_changed_at,
  status_changed_by, status_reason) = (SELECT r.code, r.status, r.budget_ceiling_ugx, r.measurement_start_fy, r.measurement_end_fy, r.status_changed_at,
  r.status_changed_by, r.status_reason FROM json_populate_record(NULL::project, $2::json) r) WHERE p.id = $1`, golden.Project, string(golden.Restore)); err != nil {
			t.Error(err)
		}
		if _, err := admin.Exec(ctx, `UPDATE project_school_assignment SET baseline_score = NULL, baseline_band = '' WHERE project_id = $1 AND school_id = $2`,
			golden.Project, golden.Scored); err != nil {
			t.Error(err)
		}
	})
	if len(golden.Answers) == 0 {
		t.Fatal("the golden asks nothing")
	}
	svc := projectprofile.NewService(gateway, time.Now)
	for email, want := range golden.Answers {
		t.Run(email, func(t *testing.T) {
			page, served, err := svc.Build(ctx, snoozer(t, email), "/projects/"+golden.Project, url.Values{})
			if want.Refused != "" {
				if !served || !errors.Is(err, pagegate.ErrForbidden) {
					t.Fatalf("served %v, %v; want %s", served, err, want.Refused)
				}
				return
			}
			if err != nil || !served {
				t.Fatalf("served %v: %v", served, err)
			}
			got := readProjectProfile(page)
			// Schools of one name come in any order, which decides which of
			// the last name offered are within the limit.
			if n := len(got.OwnSchools); n > 0 {
				last := strings.Split(got.OwnSchools[n-1], " · ")[1]
				cut := func(x string) bool { return n >= 200 && strings.Split(x, " · ")[1] == last }
				got.OwnSchools = slices.DeleteFunc(got.OwnSchools, cut)
				want.OwnSchools = slices.DeleteFunc(want.OwnSchools, cut)
			}
			slices.Sort(got.OwnSchools)
			if !want.CanAdd {
				want.OwnSchools = nil
			}
			if !want.CanAssign {
				want.StaffOptions = 0
			}
			if !want.CanEdit {
				want.DeleteBlock = ""
			}
			a, _ := json.MarshalIndent(got, "", " ")
			b, _ := json.MarshalIndent(want, "", " ")
			if string(a) != string(b) {
				left, right := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
				for i := range min(len(left), len(right)) {
					if left[i] != right[i] {
						t.Errorf("line %d: got %s, want %s", i, left[i], right[i])
						break
					}
				}
				if len(left) != len(right) {
					t.Errorf("%d lines, want %d", len(left), len(right))
				}
			}
		})
	}
}

func readProjectProfile(page *screensv1.GetPageResponse) projectProfileAnswer {
	got := projectProfileAnswer{Name: page.GetHeader().GetTitle(), Leaving: []string{}}
	for _, a := range page.GetHeader().GetActions() {
		switch a.GetKey() {
		case "export":
			got.CanExport = true
		case "edit":
			got.CanEdit = true
		case "add_schools":
			got.CanAdd = true
		case "delete":
			got.DeleteBlock = a.GetReason()
		}
	}
	for _, b := range page.GetBlocks() {
		switch {
		case b.GetStrip().GetTitle() == "Delivery overview":
			m := b.GetStrip().GetMetrics()
			got.Figures = append(got.Figures, m[0].GetValue(), m[0].GetHelper(), m[1].GetValue(), m[2].GetValue())
		case b.GetStrip().GetTitle() == "Project context":
			for _, m := range b.GetStrip().GetMetrics() {
				got.Figures = append(got.Figures, m.GetValue())
			}
		case strings.HasPrefix(b.GetPanel().GetTitle(), "Project details and"):
			for _, item := range b.GetPanel().GetItems() {
				for _, f := range item.GetFields().GetFacts() {
					got.Facts = append(got.Facts, f.GetValue())
				}
				if item.GetText() != "" {
					got.Facts = append(got.Facts, item.GetText())
				}
			}
		case b.GetForm().GetKey() == "staff":
			got.CanAssign, got.StaffOptions = true, len(b.GetForm().GetItems()[1].GetField().GetOptions())
		case b.GetForm().GetKey() == "school":
			for _, o := range b.GetForm().GetItems()[0].GetField().GetOptions()[1:] {
				got.OwnSchools = append(got.OwnSchools, o.GetLabel())
			}
		case b.GetTable().GetTitle() == "Participating Schools":
			for _, r := range b.GetTable().GetRows() {
				cells := r.GetCells()
				row, why := []string{}, ""
				for _, c := range cells[:len(cells)-1] {
					row = append(row, c.GetText())
				}
				for _, a := range cells[len(cells)-1].GetActions() {
					if a.GetLabel() == "Withdraw" {
						got.CanWithdraw, why = true, a.GetReason()
					}
				}
				got.Rows, got.Leaving = append(got.Rows, row), append(got.Leaving, why)
			}
		case b.GetList().GetTitle() == "Assigned Staff Priorities":
			for _, x := range b.GetList().GetItems() {
				got.Priorities = append(got.Priorities, x.GetTitle()+": "+x.GetLines()[0])
			}
		case b.GetSegments() != nil:
			for _, s := range b.GetSegments().GetSegments() {
				n, _ := strconv.Atoi(s.GetCount())
				got.Activities = append(got.Activities, n)
			}
		}
	}
	return got
}

// A project is given partners, staff and schools, changed, and deleted from
// its own page, by the people who may.
func TestAProjectIsRunFromItsPage(t *testing.T) {
	ctx := context.Background()
	const id = "pp-project"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	clear := func() {
		for _, table := range []string{"project_school_enrollment_history", "project_school_assignment", "project_staff_assignment", "project_partner_assignment",
			"project_staff_capacity"} {
			if _, err := admin.Exec(ctx, `DELETE FROM `+table+` WHERE project_id = $1`, id); err != nil {
				t.Errorf("%s: %v", table, err)
			}
		}
		if _, err := admin.Exec(ctx, `DELETE FROM project WHERE id = $1`, id); err != nil {
			t.Error(err)
		}
	}
	clear()
	t.Cleanup(clear)
	exec(`INSERT INTO project SELECT (json_populate_record(NULL::project, (row_to_json(p)::jsonb ||
  '{"id": "pp-project", "name": "Reading Rooms", "code": "PP-1", "school_focus": "all", "status": "active", "budget_ceiling_ugx": null}'::jsonb)::json)).*
FROM project p ORDER BY id LIMIT 1`)

	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	coordinator := token(t, userIDOf(t, "coordinator@edify.org"), "ProjectCoordinator", time.Hour)
	director := token(t, userIDOf(t, "cd@edify.org"), "CountryDirector", time.Hour)
	officer := token(t, userIDOf(t, "cceo@edify.org"), "CCEO", time.Hour)
	accountant := token(t, userIDOf(t, "accountant@edify.org"), "Accountant", time.Hour)
	at := "/projects/" + id
	save := func(bearer, path, form string, values map[string]string) string {
		t.Helper()
		a, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Form: form, Values: values}, bearer))
		if err != nil {
			t.Fatalf("saving %s %s: %v", path, form, err)
		}
		if a.Msg.GetSaved() {
			return a.Msg.GetMessage()
		}
		return "refused: " + a.Msg.GetError()
	}
	open := func(bearer, path string) *screensv1.GetDrawerResponse {
		t.Helper()
		a, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: path}, bearer))
		if err != nil {
			t.Fatalf("opening %s: %v", path, err)
		}
		return a.Msg
	}
	want := func(got, wanted string) {
		t.Helper()
		if !strings.HasPrefix(got, wanted) {
			t.Fatalf("got %q, want %q", got, wanted)
		}
	}
	values := func(d *screensv1.PageDrawer) map[string]string {
		out := map[string]string{}
		for _, i := range d.GetItems() {
			if f := i.GetField(); f != nil {
				out[f.GetName()] = f.GetValue()
			}
		}
		return out
	}

	// Who may do what.
	const configurers = "refused: Only a Special Project Coordinator, Impact Assessment, the Country Director, or Admin may"
	want(save(officer, at, "staff", map[string]string{"roleGroups": "CCEO"}), configurers)
	want(save(officer, at+"/edit", "", nil), configurers)
	want(save(accountant, at+"/delete", "", nil), "refused: You do not have permission")
	want(save(officer, at, "school", map[string]string{"schoolId": "1690"}), "refused: You do not manage this project.")
	if r := open(officer, at+"/edit").GetRefusal(); !strings.HasPrefix(r, "Only a Special Project") {
		t.Fatalf("an officer opened Edit Project: %q", r)
	}

	// Its details and its partners.
	form := values(open(coordinator, at+"/edit").GetDrawer())
	if form["name"] != "Reading Rooms" || form["code"] != "PP-1" || form["targetInterventions"] == "" {
		t.Fatalf("Edit Project opened with %v", form)
	}
	var partners, codes []string
	if err := admin.QueryRow(ctx, `SELECT ARRAY(SELECT id FROM partner WHERE deleted_at IS NULL AND active_status ORDER BY id LIMIT 2),
  ARRAY(SELECT code FROM project WHERE id <> $1 AND deleted_at IS NULL ORDER BY id LIMIT 1)`, id).Scan(&partners, &codes); err != nil {
		t.Fatal(err)
	}
	form["code"] = codes[0]
	want(save(coordinator, at+"/edit", "", form), "refused: Project code '"+codes[0]+"' is already in use.")
	form["code"], form["budgetCeilingUgx"] = "PP-2", "-4"
	want(save(coordinator, at+"/edit", "", form), "refused: Budget ceiling cannot be negative.")
	form["budgetCeilingUgx"], form["targetInterventions"] = "5000000", ""
	want(save(coordinator, at+"/edit", "", form), "refused: Choose at least one target intervention")
	form["targetInterventions"], form["partnerIds"], form["measurementStartFy"] = "general,leadership", strings.Join(partners, ","), "2027"
	want(save(coordinator, at+"/edit", "", form), "Project saved.")
	want(save(coordinator, at+"/edit", "", form), "Nothing was changed.")
	var linked, audited int
	var intervention, targets string
	if err := admin.QueryRow(ctx, `SELECT coalesce(intervention, ''), target_interventions::text, (SELECT count(*) FROM project_partner_assignment WHERE project_id = $1),
  (SELECT count(*) FROM audit_log WHERE subject_id = $1 AND action IN ('project_update', 'project.partners_changed'))
FROM project WHERE id = $1 AND code = 'PP-2' AND budget_ceiling_ugx = 5000000 AND measurement_start_fy = '2027'`, id).
		Scan(&intervention, &targets, &linked, &audited); err != nil {
		t.Fatal(err)
	}
	if intervention != "leadership" || targets != `["general", "leadership"]` || linked != len(partners) || audited < 2 {
		t.Fatalf("saved %q %s, %d partners, %d audit rows", intervention, targets, linked, audited)
	}
	form["partnerIds"] = partners[0]
	want(save(director, at+"/edit", "", form), "Project saved.")
	form["partnerIds"] = "nobody"
	want(save(director, at+"/edit", "", form), "refused: One of the chosen partners no longer exists.")

	// Its staff priorities.
	var officers int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM staff_profile s JOIN "user" u ON u.id = s.user_id
  WHERE u.is_active AND u.deleted_at IS NULL AND 'CCEO' = ANY(u.roles)`).Scan(&officers); err != nil || officers < 19 {
		t.Fatalf("%d officers: %v", officers, err)
	}
	assigned := fmt.Sprintf("Project assigned to %d staff", officers)
	want(save(coordinator, at, "staff", nil), "refused: Select at least one staff member or role group.")
	want(save(coordinator, at, "staff", map[string]string{"roleGroups": "CCEO", "responsibility": "watch"}), "refused: Responsibility must be")
	want(save(coordinator, at, "staff", map[string]string{"roleGroups": "CCEO", "responsibility": "supervise", "dueDate": "2027-03-04"}), assigned)
	want(save(coordinator, at, "staff", map[string]string{"roleGroups": "CCEO", "responsibility": "execute"}), assigned)
	var staffed int
	if err := admin.QueryRow(ctx, `SELECT count(*) FROM project_staff_assignment WHERE project_id = $1 AND responsibility = 'execute' AND fy = '2027'
  AND is_active AND due_date IS NULL`, id).Scan(&staffed); err != nil || staffed != officers {
		t.Fatalf("%d staff hold the priority: %v", staffed, err)
	}

	// Its schools, joined by an officer who now holds the priority.
	added := open(officer, at+"/schools/bulk-assign-drawer")
	offers := []*screensv1.DrawerOption{}
	for _, i := range added.GetDrawer().GetItems() {
		if i.GetField().GetName() == "school_ids" {
			offers = i.GetField().GetOptions()
		}
	}
	if len(offers) < 3 {
		t.Fatalf("Add Schools offers %v", added)
	}
	want(save(officer, at+"/schools/bulk-assign-drawer", "", map[string]string{"school_ids": ""}), "refused: ")
	if got := save(officer, at+"/schools/bulk-assign-drawer", "", map[string]string{"school_ids": offers[0].GetValue() + "," + offers[1].GetValue(),
		"reason": "Reading"}); strings.HasPrefix(got, "refused") {
		t.Fatal(got)
	}
	code, _, _ := strings.Cut(offers[2].GetDetail(), " ")
	if got := save(officer, at, "school", map[string]string{"schoolId": code}); strings.HasPrefix(got, "refused") {
		t.Fatal(got)
	}
	want(save(officer, at, "school", map[string]string{"schoolId": code}), "refused: ")
	page, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: at}, officer))
	if err != nil {
		t.Fatal(err)
	}
	got := readProjectProfile(page.Msg)
	if len(got.Rows) != 3 || !got.CanWithdraw || got.CanEdit || got.CanAssign || page.Msg.GetSelection().GetActions()[0].GetParam() != "school_ids" {
		t.Fatalf("the officer's page: %+v", got)
	}

	// Withdrawn in one go, and one from its own row on Project Schools.
	out := at + "/schools/bulk-withdraw?school_ids=" + offers[0].GetValue() + "," + offers[1].GetValue()
	if d := open(officer, out).GetDrawer(); d.GetSubmitLabel() != "Withdraw 2 schools" {
		t.Fatalf("the withdraw drawer: %v", d)
	}
	want(save(officer, out, "", nil), "refused: ")
	reason := ""
	for _, i := range open(officer, out).GetDrawer().GetItems() {
		if i.GetField().GetName() == "reason_code" {
			reason = i.GetField().GetOptions()[1].GetValue()
		}
	}
	if said := save(officer, out, "", map[string]string{"reason_code": reason}); strings.HasPrefix(said, "refused") {
		t.Fatal(said)
	}
	var enrolment string
	var left, history int
	if err := admin.QueryRow(ctx, `SELECT min(id), count(*), (SELECT count(*) FROM project_school_enrollment_history WHERE project_id = $1)
FROM project_school_assignment WHERE project_id = $1`, id).Scan(&enrolment, &left, &history); err != nil || left != 1 || history < 2 {
		t.Fatalf("%d schools left, %d history rows: %v", left, history, err)
	}
	if said := save(officer, "/projects/capacity/withdraw?enrolment="+enrolment, "", map[string]string{"reason_code": reason}); strings.HasPrefix(said, "refused") {
		t.Fatal(said)
	}

	// Deleted, once no activity is filed against it.
	if got := save(officer, at, "school", map[string]string{"schoolId": code}); strings.HasPrefix(got, "refused") {
		t.Fatal(got)
	}
	exec(`INSERT INTO activity SELECT (json_populate_record(NULL::activity, (row_to_json(a)::jsonb || '{"id": "pp-activity", "project_id": "pp-project",
  "salesforce_activity_id": "pp-activity", "paired_school_visit_id": null, "daily_visit_batch_id": null}'::jsonb)::json)).*
FROM activity a WHERE activity_type = 'school_visit' AND deleted_at IS NULL ORDER BY id LIMIT 1`)
	refused := save(coordinator, at+"/delete", "", nil)
	exec(`DELETE FROM activity WHERE id = 'pp-activity'`)
	want(refused, "refused: 'Reading Rooms' already has 1 activity filed against it")
	a, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: at + "/delete", Values: map[string]string{"reason": "Test"}}, coordinator))
	if err != nil || a.Msg.GetMessage() != "Deleted 'Reading Rooms'. 1 school released back to their portfolio." || a.Msg.GetRedirect() != "/projects" {
		t.Fatalf("deleting: %v %v", a, err)
	}
	if !slices.Contains([]string{"Project not found."}, open(coordinator, at+"/edit").GetRefusal()) {
		t.Fatal("a deleted project still opens")
	}
}
