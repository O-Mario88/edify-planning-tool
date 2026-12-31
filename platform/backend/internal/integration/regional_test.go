//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// regionalPeople are the seeded accounts of the eight positions.
var regionalPeople = []struct{ position, key, email string }{
	{"rvp", "rvp", "rvp@edify.org"}, {"hrd", "hr_director", "hr@edify.org"}, {"acd", "associate_country_director", "associate-cd@edify.org"}, {"rpl", "regional_program_lead", "regional-lead@edify.org"},
	{"bto", "business_transformation_officer", "business-transformation@edify.org"}, {"cd", "country_director", "cd@edify.org"}, {"retl", "regional_edtech_lead", "edtech-lead@edify.org"}, {"otc", "online_training_coordinator", "online-training@edify.org"},
}

type regionalRun struct {
	t       *testing.T
	ctx     context.Context
	drawers screensv1connect.PageDrawerServiceClient
	tokens  map[string]string
	ids     map[string]string
	region  string
}

func (r *regionalRun) text(sql string, args ...any) string {
	r.t.Helper()
	var out string
	if err := admin.QueryRow(r.ctx, sql, args...).Scan(&out); err != nil {
		r.t.Fatalf("%s: %v", sql, err)
	}
	return out
}

func (r *regionalRun) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := admin.Exec(r.ctx, sql, args...); err != nil {
		r.t.Fatalf("%s: %v", sql, err)
	}
}

func (r *regionalRun) send(who, path string, values map[string]string) *screensv1.SaveDrawerResponse {
	answer, err := r.drawers.SaveDrawer(r.ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Values: values}, r.tokens[who]))
	if err != nil {
		return &screensv1.SaveDrawerResponse{Error: "refused: " + err.Error()}
	}
	return answer.Msg
}

// drawer is a form as text, its choices included.
func (r *regionalRun) drawer(who, path string) string {
	r.t.Helper()
	out, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens[who]))
	if err != nil || out.Msg.GetRefusal() != "" {
		r.t.Fatalf("%s cannot open %s: %s", who, path, firstOf(out, err))
	}
	return out.Msg.String()
}

func (r *regionalRun) saves(who, path string, values map[string]string) {
	r.t.Helper()
	if a := r.send(who, path, values); !a.GetSaved() {
		r.t.Fatalf("%s %s: not saved: %q", who, path, a.GetError())
	}
}

func (r *regionalRun) refuses(who, path string, values map[string]string, words string) {
	r.t.Helper()
	if a := r.send(who, path, values); a.GetSaved() || !strings.Contains(a.GetError(), words) {
		r.t.Fatalf("%s %s: saved %v, %q; want a refusal with %q", who, path, a.GetSaved(), a.GetError(), words)
	}
}

func (r *regionalRun) page(who, path string) string {
	r.t.Helper()
	at, query, _ := strings.Cut(path, "?")
	values := map[string]string{}
	for _, part := range strings.Split(query, "&") {
		if k, v, ok := strings.Cut(part, "="); ok {
			values[k] = v
		}
	}
	page, err := pageOf(r.tokens[who], at, values)
	if err != nil {
		return "refused: " + err.Error()
	}
	if to := page.GetRedirect(); to != "" {
		return "redirect: " + to
	}
	// protojson varies its spacing from build to build on purpose.
	var even bytes.Buffer
	if err := json.Indent(&even, []byte(protojson.MarshalOptions{}.Format(page)), "", "  "); err != nil {
		r.t.Fatal(err)
	}
	return even.String()
}

func (r *regionalRun) shows(who, path string, words ...string) {
	r.t.Helper()
	got := r.page(who, path)
	for _, w := range words {
		if !strings.Contains(got, w) {
			r.t.Errorf("%s %s does not show %q: %s", who, path, w, shorten(got))
		}
	}
}

func (r *regionalRun) hides(who, path string) {
	r.t.Helper()
	if got := r.page(who, path); !strings.HasPrefix(got, "refused") && !strings.HasPrefix(got, "redirect") {
		r.t.Errorf("%s opened %s: %s", who, path, shorten(got))
	}
}

const clearRegional = `DO $$ DECLARE mine uuid[] := ARRAY(SELECT id FROM org_structure.region WHERE code LIKE 'ZT%'); tasks varchar[]; BEGIN
 tasks := ARRAY(SELECT task_id FROM org_structure.task WHERE region_id = ANY(mine));
 DELETE FROM org_structure.briefing_reader WHERE briefing_id IN (SELECT id FROM org_structure.briefing WHERE region_id = ANY(mine));
 DELETE FROM org_structure.briefing WHERE region_id = ANY(mine);
 DELETE FROM org_structure.rating_band WHERE region_id = ANY(mine);
 DELETE FROM org_structure.gap WHERE task_id = ANY(tasks);
 DELETE FROM program_lead.follow_up WHERE region_id = ANY(mine);
 DELETE FROM program_lead.report_event WHERE report_id IN (SELECT id FROM program_lead.report WHERE region_id = ANY(mine));
 DELETE FROM program_lead.report WHERE region_id = ANY(mine);
 DELETE FROM program_lead.recommendation WHERE region_id = ANY(mine);
 DELETE FROM program_lead.weighting WHERE region_id = ANY(mine);
 DELETE FROM program_lead.kept_file WHERE of_id IN (SELECT id FROM program_lead.observation WHERE region_id = ANY(mine) UNION SELECT id FROM program_lead.review WHERE region_id = ANY(mine) UNION SELECT id FROM program_lead.practice WHERE region_id = ANY(mine) UNION SELECT id FROM program_lead.coaching WHERE region_id = ANY(mine));
 DELETE FROM program_lead.observation_rating WHERE observation_id IN (SELECT id FROM program_lead.observation WHERE region_id = ANY(mine));
 DELETE FROM program_lead.observation WHERE region_id = ANY(mine);
 DELETE FROM program_lead.rubric_point WHERE rubric_id IN (SELECT id FROM program_lead.rubric WHERE region_id = ANY(mine));
 DELETE FROM program_lead.rubric WHERE region_id = ANY(mine);
 DELETE FROM program_lead.review_line WHERE review_id IN (SELECT id FROM program_lead.review WHERE region_id = ANY(mine));
 UPDATE program_lead.review SET previous_id = NULL WHERE region_id = ANY(mine);
 DELETE FROM program_lead.review WHERE region_id = ANY(mine);
 DELETE FROM program_lead.coaching_session WHERE coaching_id IN (SELECT id FROM program_lead.coaching WHERE region_id = ANY(mine));
 DELETE FROM program_lead.coaching_person WHERE coaching_id IN (SELECT id FROM program_lead.coaching WHERE region_id = ANY(mine));
 DELETE FROM program_lead.coaching WHERE region_id = ANY(mine);
 DELETE FROM program_lead.need WHERE region_id = ANY(mine);
 DELETE FROM program_lead.competency WHERE region_id = ANY(mine);
 DELETE FROM program_lead.practice_use WHERE practice_id IN (SELECT id FROM program_lead.practice WHERE region_id = ANY(mine));
 DELETE FROM program_lead.practice WHERE region_id = ANY(mine);
 DELETE FROM program_lead.follow_up_draft WHERE region_id = ANY(mine);
 DELETE FROM org_structure.task_file WHERE task_id = ANY(tasks);
 DELETE FROM org_structure.task_event WHERE task_id = ANY(tasks);
 DELETE FROM org_structure.task_country WHERE task_id = ANY(tasks);
 DELETE FROM org_structure.task WHERE task_id = ANY(tasks);
 DELETE FROM hr_extra_assignment WHERE id = ANY(tasks);
 DELETE FROM org_structure.recommendation WHERE region_id = ANY(mine);
 DELETE FROM org_structure.goal_progress WHERE share_id IN (SELECT x.id FROM org_structure.goal_share x JOIN org_structure.goal g ON g.id = x.goal_id WHERE g.region_id = ANY(mine));
 DELETE FROM org_structure.goal_milestone WHERE goal_id IN (SELECT id FROM org_structure.goal WHERE region_id = ANY(mine));
 DELETE FROM org_structure.goal_share WHERE goal_id IN (SELECT id FROM org_structure.goal WHERE region_id = ANY(mine));
 DELETE FROM org_structure.goal WHERE region_id = ANY(mine);
 DELETE FROM org_structure.meeting_message WHERE person_id IN (SELECT p.id FROM org_structure.meeting_person p JOIN org_structure.online_session s ON s.id = p.session_id WHERE s.region_id = ANY(mine));
 DELETE FROM org_structure.meeting_action WHERE session_id IN (SELECT id FROM org_structure.online_session WHERE region_id = ANY(mine));
 DELETE FROM org_structure.meeting_person WHERE session_id IN (SELECT id FROM org_structure.online_session WHERE region_id = ANY(mine));
 DELETE FROM org_structure.online_session_school WHERE session_id IN (SELECT id FROM org_structure.online_session WHERE region_id = ANY(mine));
 DELETE FROM org_structure.online_session_country WHERE session_id IN (SELECT id FROM org_structure.online_session WHERE region_id = ANY(mine));
 DELETE FROM org_structure.online_session WHERE region_id = ANY(mine);
 DELETE FROM org_structure.delegation WHERE region_id = ANY(mine);
 DELETE FROM org_structure.appointment_permission WHERE appointment_id IN (SELECT id FROM org_structure.appointment WHERE region_id = ANY(mine));
 DELETE FROM org_structure.other_region WHERE region_id = ANY(mine) OR appointment_id IN (SELECT id FROM org_structure.appointment WHERE region_id = ANY(mine));
 DELETE FROM org_structure.appointment_country WHERE appointment_id IN (SELECT id FROM org_structure.appointment WHERE region_id = ANY(mine));
 DELETE FROM org_structure.appointment WHERE region_id = ANY(mine);
 DELETE FROM org_structure.region_country WHERE region_id = ANY(mine);
 DELETE FROM org_structure.region WHERE id = ANY(mine);
END $$`

// startRegion makes a region with Uganda and appoints the eight people
// through the administrator's own forms.
func startRegion(t *testing.T) *regionalRun {
	r := &regionalRun{t: t, ctx: context.Background(), drawers: screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL), tokens: map[string]string{}, ids: map[string]string{}}
	r.exec(clearRegional)
	type line struct{ id, supervisee, supervisor string }
	emails := []string{}
	for _, p := range regionalPeople {
		emails = append(emails, p.email)
	}
	lines := []line{}
	rows, err := admin.Query(r.ctx, `SELECT l.id, l.supervisee_id, l.supervisor_id FROM staff_supervisor_assignment l JOIN staff_profile s ON s.id = l.supervisee_id JOIN "user" u ON u.id = s.user_id WHERE u.email = ANY($1)`, emails)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.id, &l.supervisee, &l.supervisor); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, l)
	}
	t.Cleanup(func() {
		r.exec(clearRegional)
		r.exec(`DELETE FROM staff_supervisor_assignment WHERE supervisee_id IN (SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = ANY($1))`, emails)
		for _, l := range lines {
			r.exec(`INSERT INTO staff_supervisor_assignment (id, supervisee_id, supervisor_id, created_at, updated_at) VALUES ($1, $2, $3, now(), now())`, l.id, l.supervisee, l.supervisor)
		}
	})
	// Checking a password is slow by design, so only the test of the pages
	// signs the people in with theirs.
	sign := func(who, email string) {
		borrowAccount(t, email)
		r.ids[who] = r.text(`SELECT id FROM "user" WHERE email = $1`, email)
		r.tokens[who] = token(t, r.ids[who], r.text(`SELECT active_role FROM "user" WHERE email = $1`, email), time.Hour)
	}
	sign("admin", "admin@edify.org")
	sign("cceo", "cceo@edify.org")
	for _, p := range regionalPeople {
		sign(p.position, p.email)
	}
	// Before any appointment, a role alone opens nothing.
	for _, p := range regionalPeople {
		r.hides(p.position, "/regional/direct-reports")
		r.hides(p.position, "/regional/workspace")
	}
	const structure = "/regional/structure"
	r.saves("admin", structure+"/region", map[string]string{"name": "Test Region", "code": "zt-1"})
	r.region = r.text(`SELECT id::text FROM org_structure.region WHERE code = 'ZT-1'`)
	uganda := r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)
	r.saves("admin", structure+"/countries", map[string]string{"region_id": r.region, "countries": uganda})
	for _, p := range regionalPeople {
		values := map[string]string{"region_id": r.region, "position": p.key, "person": r.ids[p.position], "kind": "substantive", "starts_on": time.Now().In(mustNairobi(t)).Format(time.DateOnly)}
		if p.position == "acd" || p.position == "cd" {
			values["countries"] = uganda
		}
		r.saves("admin", structure+"/appoint", values)
	}
	return r
}

// entries are a menu's pages, the tabs of its entries among them.
func entries(menu *screensv1.GetNavigationResponse) (out []*screensv1.NavItem) {
	for _, section := range menu.GetSections() {
		for _, item := range section.GetItems() {
			out = append(append(out, item), item.GetPages()...)
		}
	}
	return out
}

var linkedActivity = regexp.MustCompile(`activity(?:-|:|%3A)([a-z0-9]+)`)

var regionalLink = regexp.MustCompile(`"(/regional/[^"]*)"`)

// Every regional page a person's position opens answers, and so does every
// regional page, form and file those pages link to.
func TestEveryRegionalPageOpensForThePeopleItIsFor(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	for _, p := range regionalPeople {
		r.tokens[p.position] = sessionOf(t, p.email, seededPassword).GetAccessToken()
		menu, err := navigationOf(r.tokens[p.position])
		if err != nil {
			t.Fatal(err)
		}
		queue, seen := []string{"/regional/workspace"}, map[string]bool{}
		if p.position == "rvp" || p.position == "otc" {
			queue = []string{"/dashboard"}
		}
		for _, section := range menu.GetSections() {
			if p.position == "rvp" || p.position == "rpl" || p.position == "bto" || p.position == "retl" {
				// This menu is in groups of its own.
				for _, item := range section.GetItems() {
					for _, x := range append([]*screensv1.NavItem{item}, item.GetPages()...) {
						if strings.HasPrefix(x.GetUrl(), "/regional/") {
							queue = append(queue, x.GetUrl())
						}
					}
				}
				continue
			}
			if section.GetLabel() == "REGION" || p.position == "otc" && slices.Contains([]string{"ONLINE LEARNING", "PARTICIPANTS", "LEARNING RESULTS"}, section.GetLabel()) {
				for _, item := range section.GetItems() {
					queue = append(queue, item.GetUrl())
				}
			}
		}
		// The Regional EdTech Lead's are meetings and downloads: the rest is
		// EdTech's own.
		if len(queue) < 4 && p.position != "retl" || len(queue) < 3 {
			t.Errorf("%s has %d regional pages in the menu", p.position, len(queue)-1)
		}
		pages, forms := 0, 0
		for len(queue) > 0 && len(seen) < 400 {
			at := queue[0]
			queue = queue[1:]
			if seen[at] || strings.Contains(at, "/regional/reports/export") || strings.Contains(at, "/files/") {
				continue
			}
			seen[at] = true
			if strings.Contains(at, "/export") {
				if status, body := r.download(p.position, at); status != http.StatusOK || body == "" {
					t.Errorf("%s: the file %s answers %d", p.position, at, status)
				}
				continue
			}
			got := r.page(p.position, at)
			if strings.HasPrefix(got, "refused") || strings.HasPrefix(got, "redirect") {
				// The program's readings are kept for a minute, and the test
				// before this one took its own work away in that minute.
				if m := linkedActivity.FindStringSubmatch(at); m != nil {
					there := true
					if err := admin.QueryRow(r.ctx, `SELECT EXISTS (SELECT 1 FROM activity WHERE id = $1)`, m[1]).Scan(&there); err != nil {
						t.Fatal(err)
					}
					if !there {
						continue
					}
				}
				if form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: at}, r.tokens[p.position])); err != nil || form.Msg.GetRefusal() != "" {
					t.Errorf("%s: %s is linked but opens neither as a page (%s) nor as a form (%v)", p.position, at, shorten(got), firstOf(form, err))
				} else {
					forms++
				}
				continue
			}
			pages++
			for _, m := range regionalLink.FindAllStringSubmatch(got, -1) {
				queue = append(queue, strings.ReplaceAll(m[1], `\u0026`, "&"))
			}
		}
		t.Logf("%s: %d pages, %d forms", p.position, pages, forms)
	}
}

// furnish gives the region something in every register.
func (r *regionalRun) furnish() {
	at := map[string]string{"region_id": r.region}
	with := func(more ...string) map[string]string {
		out := map[string]string{}
		for k, v := range at {
			out[k] = v
		}
		for i := 0; i < len(more); i += 2 {
			out[more[i]] = more[i+1]
		}
		return out
	}
	end := r.text(`SELECT (CASE WHEN extract(month FROM now()) >= 10 THEN extract(year FROM now()) + 1 ELSE extract(year FROM now()) END)::int::text || '-09-30'`)
	r.saves("rvp", "/regional/priorities/new", with("title", "Strengthen teaching", "measure", "manual", "unit", "schools", "target", "100", "due_on", end))
	goal := r.text(`SELECT id::text FROM org_structure.goal WHERE region_id = $1::uuid`, r.region)
	r.saves("rvp", "/regional/priorities/"+goal+"/assign", with("person", r.ids["rpl"], "target", "60", "weight", "1"))
	r.refuses("rvp", "/regional/priorities/"+goal+"/assign", with("person", r.ids["otc"], "target", "50", "weight", "1"), "40")
	r.saves("rvp", "/regional/priorities/"+goal+"/assign", with("person", r.ids["otc"], "target", "40", "weight", "1"))
	// A country's targets are set in the country, not by the Regional Vice President.
	for _, p := range []string{"cd", "acd"} {
		r.refuses("rvp", "/regional/priorities/"+goal+"/assign", with("person", r.ids[p], "target", "1", "weight", "1"), "set in the country")
	}
	r.saves("rvp", "/regional/priorities/"+goal+"/milestone", with("title", "Schools chosen", "due_on", end))
	for _, p := range []string{"hrd", "acd", "rpl", "bto", "cd", "retl", "otc"} {
		r.saves("rvp", "/regional/tasks/assign", with("person", r.ids[p], "title", "Prepare "+p, "description", "What is asked", "deliverable", "A note", "due_date", end, "urgency", "high", "evidence", ""))
	}
	r.saves("acd", "/regional/recommendations/new", with("kind", "risk", "title", "Rains", "body", "Roads close in April"))
	course := r.text(`SELECT id FROM activity_catalogue_item WHERE status = 'active' AND (is_training_course OR delivery_method = 'online') ORDER BY id LIMIT 1`)
	r.saves("otc", "/regional/online-training/schedule", with("course", course, "title", "Reading online", "countries", r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`),
		"day", openDay(time.Now().AddDate(0, 0, 3)).Format(time.DateOnly), "time", "14:30", "minutes", "60"))
}

// A country's targets are set by its Country Director, Impact Assessment,
// Program Leads and Project Coordinators; the Regional Vice President reads
// and approves them (Edwin, 2026-12-30).
func TestTheVicePresidentSetsNoCountryTarget(t *testing.T) {
	r := startRegion(t)
	milestone := r.text(`SELECT m.id FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id WHERE m.active ORDER BY p.fy DESC, m.id LIMIT 1`)
	at := "/strategic-priorities/milestones/" + milestone
	values := map[string]string{"title": "Changed", "targetValue": "7", "targetUnit": "schools", "reason": "A test"}
	for _, step := range []string{"/edit", "/remove", "/allocate", "/define"} {
		r.refuses("rvp", at+step, values, "access denied")
	}
	fy := r.text(`SELECT p.fy FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id WHERE m.id = $1`, milestone)
	page := r.page("rvp", "/strategic-priorities?fy="+fy)
	if !strings.Contains(page, "Priority Setting Dashboard") || strings.Contains(page, "Edit targets") || strings.Contains(page, "Remove milestone") {
		t.Errorf("the Regional Vice President's Priority Setting is wrong: %s", shorten(page))
	}
	if page := r.page("cd", "/strategic-priorities?fy="+fy); !strings.Contains(page, "Edit targets") {
		t.Errorf("the Country Director cannot edit targets: %s", shorten(page))
	}
	r.saves("cd", at+"/edit", values)
}

// The region's numbers of a month, a quarter and a year are the records' own,
// and a quarter's and a year's visits are their months' together.
func TestTheRegionsNumbersReadByMonthQuarterAndYear(t *testing.T) {
	r := startRegion(t)
	const at = "/regional/numbers"
	visits := `SELECT count(*)::text || ' ' || count(*) FILTER (WHERE a.status IN ('completed', 'ia_verified', 'closed', 'accountant_confirmed'))::text || ' (' || regexp_replace(round(100.0 * count(*) FILTER (WHERE a.status IN ('completed', 'ia_verified', 'closed', 'accountant_confirmed')) / GREATEST(count(*), 1), 1)::text, '\.0$', '') || '%)' FROM activity a JOIN school s ON s.id = a.school_id AND s.deleted_at IS NULL
 WHERE a.fy = '2027' AND a.deleted_at IS NULL AND a.activity_type = ANY($1::text[]) AND ` + workcount.Planned("a") + ` AND EXTRACT(month FROM a.planned_date) = ANY($2::int[])`
	for query, months := range map[string][]int{"?fy=2027&month=11": {11}, "?fy=2027&period=quarter&quarter=1": {10, 11, 12}, "?fy=2027&period=year": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}} {
		planned, done, _ := strings.Cut(r.text(visits, regional.VisitTypes(), months), " ")
		if planned == "0" {
			done = "0"
		}
		r.shows("rvp", at+query, "School visits", "Trainings", "Schools with a confirmed SSA", "Planned", "Achieved", "Loan amount disbursed", `"`+planned+`"`, `"`+done+`"`)
	}
	// The amount is what lenders paid out to schools, as the loans' own pages count it.
	lent := r.text(`SELECT to_char(COALESCE(sum(d.amount), 0), 'FM999,999,999,999,990') FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id AND l.deleted_at IS NULL
 WHERE d.value_date BETWEEN '2026-10-01' AND '2026-12-31' AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal v WHERE v.disbursement_id = d.id)`)
	r.shows("rvp", at+"?fy=2027&period=quarter&quarter=1", "UGX "+lent)
	r.shows("rvp", at+"?fy=2027", "Activities month by month", "Schools, people and SSA by country", "September")
	r.shows("rvp", at+"?fy=2027&period=quarter", "Activities quarter by quarter", "Q1 Oct–Dec")
	r.shows("rvp", at+"?fy=2027&period=year", "FY2026")
	r.shows("rpl", at, "School visits")
	r.hides("hrd", at)
	r.hides("cceo", at)

	// A training plans its people for each school invited, or as one total.
	for _, x := range [][2]string{{"ia_verified", "NULL, '2026-10-06', 5, 2, 3, NULL, 12, 3"}, {"scheduled", "NULL, '2026-10-07', NULL, NULL, NULL, 5, NULL, NULL"}} {
		const columns = `deleted_at, planned_date, teachers_per_school, leaders_per_school, schools_invited, expected_participants, teachers_attended, leaders_attended`
		id := r.text(`SELECT id FROM activity WHERE fy = '2027' AND activity_type = 'in_school_training' AND status = $1 ORDER BY id LIMIT 1`, x[0])
		was := r.text(`SELECT concat_ws(', ', quote_nullable(deleted_at), quote_nullable(planned_date), quote_nullable(teachers_per_school), quote_nullable(leaders_per_school), quote_nullable(schools_invited), quote_nullable(expected_participants), quote_nullable(teachers_attended), quote_nullable(leaders_attended)) FROM activity WHERE id = $1`, id)
		r.text(`UPDATE activity SET (`+columns+`) = (`+x[1]+`) WHERE id = $1 RETURNING id`, id)
		t.Cleanup(func() { r.text(`UPDATE activity SET (`+columns+`) = (`+was+`) WHERE id = $1 RETURNING id`, id) })
	}
	// The figures are kept for a minute.
	for range 65 {
		if strings.Contains(r.page("rvp", at+"?fy=2027&month=10"), `"12 (60%)"`) {
			break
		}
		time.Sleep(time.Second)
	}
	r.shows("rvp", at+"?fy=2027&month=10", `"20"`, `"12 (60%)"`, `"6"`, `"3 (50%)"`)
}

// A task goes from the Regional Vice President to a direct report and back,
// and only those two move it.
func TestARegionalTaskIsAssignedDoneAndAccepted(t *testing.T) {
	r := startRegion(t)
	end := time.Now().AddDate(0, 0, 20).Format(time.DateOnly)
	values := map[string]string{"region_id": r.region, "person": r.ids["bto"], "title": "Loan review", "description": "Review the lenders", "deliverable": "A report", "due_date": end, "urgency": "urgent", "evidence": "true"}
	r.refuses("bto", "/regional/tasks/assign", values, "")
	r.refuses("cd", "/regional/tasks/assign", values, "")
	r.refuses("admin", "/regional/tasks/assign", values, "")
	r.saves("rvp", "/regional/tasks/assign", values)
	id := r.text(`SELECT task_id FROM org_structure.task WHERE region_id = $1::uuid`, r.region)
	at := "/regional/tasks/" + id
	if n := r.text(`SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND source_event_type = 'regional_task.assigned' AND context_id = $2`, r.ids["bto"], id); n != "1" {
		t.Errorf("%s notices of the task, want 1", n)
	}
	r.shows("bto", "/todos", "Loan review", at)
	r.shows("bto", at, "Loan review", "Acknowledge")
	r.hides("hrd", at)
	r.hides("cceo", at)
	r.refuses("hrd", at+"/acknowledge", nil, "")
	r.saves("bto", at+"/acknowledge", nil)
	r.saves("bto", at+"/start", nil)
	r.saves("bto", at+"/progress", map[string]string{"note": "Half done"})
	r.refuses("bto", at+"/submit", map[string]string{"outcome": "Done"}, "vidence")
	r.saves("bto", at+"/submit", map[string]string{"outcome": "Done", "evidence_uri": "https://example.org/report"})
	r.refuses("bto", at+"/accept", nil, "")
	r.saves("rvp", at+"/return", map[string]string{"reason": "Add the arrears"})
	r.saves("bto", at+"/submit", map[string]string{"outcome": "Added", "evidence_uri": "https://example.org/report"})
	r.saves("rvp", at+"/accept", nil)
	if s := r.text(`SELECT status FROM hr_extra_assignment WHERE id = $1`, id); s != "verified" {
		t.Errorf("the task is %s", s)
	}
	r.shows("rvp", at, "Half done", "Add the arrears")
	if n := r.text(`SELECT count(DISTINCT kind)::text FROM org_structure.task_event WHERE task_id = $1`, id); n < "5" {
		t.Errorf("%s kinds of history", n)
	}
}

// The structure refuses what would break it, and an appointment sets the
// supervisor every other workflow reads.
func TestTheRegionalStructureHolds(t *testing.T) {
	r := startRegion(t)
	const structure = "/regional/structure"
	today := time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	appoint := func(more ...string) map[string]string {
		out := map[string]string{"region_id": r.region, "kind": "substantive", "starts_on": today}
		for i := 0; i < len(more); i += 2 {
			out[more[i]] = more[i+1]
		}
		return out
	}
	boss := r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["rvp"])
	for _, p := range regionalPeople[1:] {
		if got := r.text(`SELECT COALESCE((SELECT string_agg(l.supervisor_id, ',') FROM staff_supervisor_assignment l JOIN staff_profile s ON s.id = l.supervisee_id WHERE s.user_id = $1), 'none')`, r.ids[p.position]); got != boss {
			t.Errorf("%s reports to %s in the staff record, want the Regional Vice President", p.position, got)
		}
	}
	r.refuses("rvp", structure+"/region", map[string]string{"name": "Mine", "code": "ZT-9"}, "")
	r.refuses("admin", structure+"/appoint", appoint("position", "hr_director", "person", r.ids["hrd"]), "already holds")
	r.refuses("admin", structure+"/appoint", appoint("position", "online_training_coordinator", "person", r.ids["hrd"]), "does not hold")
	r.refuses("admin", structure+"/appoint", appoint("position", "regional_program_lead", "person", r.ids["rpl"], "kind", "acting"), "last day")
	r.shows("rvp", "/regional/direct-reports", "HR Director", "Country Director", "Teacher Online Learning Manager")
	r.shows("rvp", structure, "Test Region")
	r.refuses("cceo", structure+"/appoint", appoint("position", "hr_director", "person", r.ids["hrd"]), "")

	// Authority ends with the appointment, at once.
	r.shows("retl", "/regional/edtech", "")
	mine := r.text(`SELECT id::text FROM org_structure.appointment WHERE user_id = $1 AND region_id = $2::uuid`, r.ids["retl"], r.region)
	r.saves("admin", structure+"/"+mine+"/end", map[string]string{"reason": "Moved on", "ends_on": today})
	r.hides("retl", "/regional/edtech")
	r.shows("admin", structure+"?region="+r.region, "Vacan")
}

// What each position may not open, whatever the address says.
func TestRegionalPagesRefuseEveryoneElse(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	open := map[string][]string{
		"rvp":  {"direct-reports", "countries", "priorities", "work-plan", "performance", "programs", "hr", "business-transformation", "edtech", "online-training", "budget", "reports", "structure"},
		"hrd":  {"hr", "structure"},
		"bto":  {"business-transformation"},
		"rpl":  {"programs", "business-transformation", "edtech", "budget"},
		"retl": {"edtech"},
		"otc":  {"online-training", "reports", "tasks"},
	}
	never := map[string][]string{
		"hrd": {"direct-reports", "budget", "business-transformation"}, "bto": {"direct-reports", "hr"}, "rpl": {"direct-reports", "hr", "structure", "online-training"},
		"retl": {"direct-reports", "hr", "budget"}, "otc": {"direct-reports", "hr", "budget", "business-transformation"}, "acd": {"direct-reports", "hr"}, "cd": {"direct-reports", "hr"},
		"cceo": {"workspace", "direct-reports", "countries", "work-plan", "performance", "programs", "hr", "business-transformation", "edtech", "online-training", "budget", "reports", "structure", "priorities", "tasks"},
	}
	for who, pages := range open {
		for _, p := range pages {
			if got := r.page(who, "/regional/"+p); strings.HasPrefix(got, "refused") || strings.HasPrefix(got, "redirect") {
				t.Errorf("%s may not open %s: %s", who, p, shorten(got))
			}
		}
	}
	for who, pages := range never {
		for _, p := range pages {
			r.hides(who, "/regional/"+p)
		}
	}
	// Another direct report's own page is the Regional Vice President's.
	r.hides("bto", "/regional/direct-reports/"+r.ids["hrd"])
	r.shows("rvp", "/regional/direct-reports/"+r.ids["hrd"], "HR Director")
	// A country taken out of the region leaves every scope the same day.
	r.saves("admin", "/regional/structure/countries", map[string]string{"region_id": r.region, "countries": ""})
	uganda := r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)
	r.hides("rvp", "/regional/countries/ug")
	if slices.Contains(open["rvp"], "countries") && strings.Contains(r.page("rvp", "/regional/countries"), "Uganda") {
		t.Error("Uganda is still listed after leaving the region")
	}
	// In another region a regional role is kept out of the whole country, on
	// every page and not only the regional ones, until an administrator grants
	// the region to that person by name (owner, 30 December 2026).
	r.saves("admin", "/regional/structure/region", map[string]string{"name": "Other Region", "code": "zt-2"})
	other := r.text(`SELECT id::text FROM org_structure.region WHERE code = 'ZT-2'`)
	r.saves("admin", "/regional/structure/countries", map[string]string{"region_id": other, "countries": uganda})
	field := map[string]string{"rvp": "countries", "hrd": "hr", "rpl": "programs", "bto": "business-transformation", "retl": "edtech", "otc": "online-training"}
	for who, p := range field {
		for _, page := range []string{"/regional/" + p + "?region=" + other, "/todos", "/dashboard"} {
			if got := r.page(who, page); !strings.Contains(got, "in another region") {
				t.Errorf("%s opens %s of another region: %s", who, page, shorten(got))
			}
		}
		seat := r.text(`SELECT id::text FROM org_structure.appointment WHERE user_id = $1 AND region_id = $2::uuid AND ended_at IS NULL`, r.ids[who], r.region)
		form := "/regional/structure/" + seat + "/permissions"
		r.refuses("cd", form, map[string]string{"elsewhere": other}, "")
		has := []string{}
		for _, x := range orgstructure.Permissions {
			position := r.text(`SELECT position_key FROM org_structure.appointment WHERE id = $1::uuid`, seat)
			if at, _ := orgstructure.PositionOf(position); slices.Contains(at.Grants, x.Key) {
				has = append(has, x.Key)
			}
		}
		r.saves("admin", form, map[string]string{"permissions": strings.Join(has, ","), "elsewhere": other})
	}
	for who, p := range field {
		r.shows(who, "/regional/"+p+"?region="+other, "Other Region", "Uganda")
	}
	if got := r.page("acd", "/regional/countries?region="+other); strings.Contains(got, "Other Region") || strings.Contains(got, "Uganda") {
		t.Errorf("the Associate Country Director reads a country they are not assigned: %s", shorten(got))
	}
	r.hides("acd", "/regional/countries/ug?region="+other)
	r.shows("rvp", "/regional/countries/ug?region="+other, "Uganda")
	// The Country Director's own country is theirs in whichever region.
	r.shows("cd", "/regional/countries?region="+other, "Uganda")
	if got := r.page("rvp", "/regional/direct-reports?region="+other); strings.Contains(got, "Other Region") {
		t.Errorf("the Regional Vice President reads another region's people: %s", shorten(got))
	}
	r.refuses("rvp", "/regional/tasks/assign?region="+other, map[string]string{"region_id": other}, "")
}

func firstOf(form *connect.Response[screensv1.GetDrawerResponse], err error) string {
	if err != nil {
		return err.Error()
	}
	return form.Msg.GetRefusal()
}

// A priority's targets never add up to more than the priority, and only
// accepted progress counts.
func TestARegionalPriorityCountsOnlyAcceptedProgress(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	goal := r.text(`SELECT id::text FROM org_structure.goal WHERE region_id = $1::uuid`, r.region)
	at := "/regional/priorities/"
	share := r.text(`SELECT id::text FROM org_structure.goal_share WHERE goal_id = $1::uuid AND user_id = $2`, goal, r.ids["rpl"])
	other := r.text(`SELECT id::text FROM org_structure.goal_share WHERE goal_id = $1::uuid AND user_id = $2`, goal, r.ids["otc"])
	today := time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	r.shows("rpl", "/my-performance", "Strengthen teaching")
	r.refuses("bto", at+goal+"/assign", map[string]string{"person": r.ids["bto"], "target": "1", "weight": "1"}, "")
	r.refuses("otc", at+share+"/report", map[string]string{"amount": "5", "achieved_on": today, "evidence": "x"}, "not yours")
	r.refuses("rvp", at+share+"/share", map[string]string{"target": "61", "weight": "1", "reason": "More"}, "60")
	r.saves("rvp", at+other+"/share", map[string]string{"target": "30", "weight": "2", "reason": "Fewer sessions"})
	r.saves("rvp", at+share+"/share", map[string]string{"target": "70", "weight": "1", "reason": "Takes the rest"})
	r.saves("rpl", at+share+"/report", map[string]string{"amount": "35", "achieved_on": today, "evidence": "The list of schools"})
	report := r.text(`SELECT id::text FROM org_structure.goal_progress WHERE share_id = $1::uuid`, share)
	r.shows("rvp", "/todos", "Accept Reported Progress")
	if got := r.page("rpl", at+goal); strings.Contains(got, "50%") {
		t.Error("progress counts before it is accepted")
	}
	r.refuses("rpl", at+report+"/review", map[string]string{"answer": "accepted"}, "not waiting for you")
	r.saves("rvp", at+report+"/review", map[string]string{"answer": "accepted"})
	r.refuses("rvp", at+report+"/review", map[string]string{"answer": "accepted"}, "not waiting for you")
	r.shows("rpl", at+goal, "50%")
	r.shows("rvp", "/regional/direct-reports", "50%")
	r.saves("rvp", at+share+"/unassign", map[string]string{"reason": "Changed plan"})
	if got := r.page("rpl", "/my-performance"); strings.Contains(got, "Strengthen teaching") {
		t.Error("a withdrawn target still shows on the person's performance")
	}
}

// An online session's attendance is recorded once held, for schools of its
// own countries only.
func TestAnOnlineSessionIsHeldAndFollowedUp(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	session := r.text(`SELECT id::text FROM org_structure.online_session WHERE region_id = $1::uuid`, r.region)
	at := "/regional/online-training/sessions/" + session
	code := r.text(`SELECT school_id FROM school WHERE school_type = 'core' AND deleted_at IS NULL ORDER BY id LIMIT 1`)
	school := r.text(`SELECT id FROM school WHERE school_id = $1`, code)
	r.refuses("retl", at+"/invite", map[string]string{"codes": code}, "")
	r.saves("otc", at+"/invite", map[string]string{"codes": code})
	r.refuses("otc", at+"/invite", map[string]string{"codes": code}, "No school to invite")
	attend := "/regional/online-training/attendance/" + session + "/" + school
	r.refuses("otc", attend, map[string]string{"teachers": "4", "leaders": "1", "completed": "5"}, "not started")
	r.exec(`UPDATE org_structure.online_session SET starts_at = now() - interval '2 hours' WHERE id = $1::uuid`, session)
	r.refuses("otc", attend, map[string]string{"teachers": "4", "leaders": "1", "completed": "6"}, "More people completed")
	r.saves("otc", attend, map[string]string{"teachers": "4", "leaders": "1", "completed": "5", "evaluation": "4.5", "follow_up": "Send the guide", "follow_up_due": time.Now().AddDate(0, 0, 2).Format(time.DateOnly)})
	r.shows("otc", "/todos", "Follow Up Online Training")
	for _, who := range []string{"cd", "otc"} {
		profile, err := profileOf(r.tokens[who], school, "activities")
		if err != nil || !strings.Contains(protojson.Format(profile), "Reading online") {
			t.Errorf("%s: the school's activities leave its online training out: %v", who, err)
		}
	}
	r.saves("otc", "/regional/online-training/followed-up/"+session+"/"+school, nil)
	r.saves("otc", at+"/complete", map[string]string{"outcome": "Held"})
	r.shows("rvp", "/regional/online-training", "Reading online")
}

// Authority lent, a permission taken away and one given reach the pages at
// once, and confidential records are never lent.
func TestLentAndChangedAuthority(t *testing.T) {
	r := startRegion(t)
	const structure = "/regional/structure"
	today, week := time.Now().In(mustNairobi(t)).Format(time.DateOnly), time.Now().AddDate(0, 0, 7).Format(time.DateOnly)
	lend := func(what string) map[string]string {
		return map[string]string{"region_id": r.region, "from": r.ids["rvp"], "to": r.ids["cceo"], "permissions": what, "starts_on": today, "ends_on": week, "reason": "Leave"}
	}
	r.hides("cceo", "/regional/budget")
	r.refuses("admin", structure+"/delegate", lend("regional.hr_sensitive"), "")
	r.saves("admin", structure+"/delegate", lend("regional.budget"))
	r.shows("cceo", "/regional/budget", "Test Region")
	r.hides("cceo", "/regional/hr")
	if n := r.text(`SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND source_event_type = 'regional.authority_lent' AND created_at > now() - interval '5 minutes'`, r.ids["cceo"]); n == "0" {
		t.Error("the person was not told")
	}
	r.saves("admin", structure+"/"+r.text(`SELECT id::text FROM org_structure.delegation WHERE region_id = $1::uuid`, r.region)+"/revoke", map[string]string{"reason": "Back"})
	r.hides("cceo", "/regional/budget")

	mine := r.text(`SELECT id::text FROM org_structure.appointment WHERE user_id = $1 AND region_id = $2::uuid`, r.ids["bto"], r.region)
	r.saves("admin", structure+"/"+mine+"/permissions", map[string]string{"permissions": "regional.reports"})
	r.hides("bto", "/regional/business-transformation")
	// The holder of the region never approves or pays: no such permission
	// exists to be given.
	r.refuses("admin", structure+"/"+mine+"/permissions", map[string]string{"permissions": "payments.approve"}, "from the list")
}

// The Regional Vice President reviews all seven in the existing performance
// conversation, and recommendations come back answered.
func TestTheRegionalVicePresidentReviewsAndAnswers(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	for _, p := range regionalPeople[1:] {
		staff := r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids[p.position])
		name := r.text(`SELECT name FROM "user" WHERE id = $1`, r.ids[p.position])
		r.shows("rvp", "/performance-conversation?staff="+staff, name)
		if p.position != "hrd" {
			r.hides("cceo", "/performance-conversation?staff="+staff)
		}
	}
	advice := r.text(`SELECT id::text FROM org_structure.recommendation WHERE region_id = $1::uuid`, r.region)
	r.shows("rvp", "/todos", "Answer a Direct Report", "Rains")
	r.refuses("bto", "/regional/recommendations/"+advice+"/answer", map[string]string{"answer": "accepted"}, "")
	r.refuses("rvp", "/regional/recommendations/"+advice+"/answer", map[string]string{"answer": "declined"}, "Say why")
	r.saves("rvp", "/regional/recommendations/"+advice+"/answer", map[string]string{"answer": "accepted"})
	r.shows("acd", "/regional/workspace", "Rains", "ccepted")
}

// Each report downloads as a workbook for those whose position opens it.
func TestRegionalReportsDownload(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	get := func(who, report string) (int, []byte) {
		q := url.Values{"target": {"/regional/reports/export"}, "report": {report}}
		req, _ := http.NewRequestWithContext(r.ctx, http.MethodGet, baseURL+"/api/v1/quick-export?"+q.Encode(), nil)
		req.Header.Set("Authorization", "Bearer "+r.tokens[who])
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body
	}
	keys := map[string]bool{}
	for _, m := range regexp.MustCompile(`/regional/reports/export\?[^"]*report=([a-z-]+)`).FindAllStringSubmatch(strings.ReplaceAll(r.page("rvp", "/regional/reports"), `\u0026`, "&"), -1) {
		keys[m[1]] = true
	}
	if len(keys) < 6 {
		t.Fatalf("the reports page offers %d downloads", len(keys))
	}
	for key := range keys {
		if code, body := get("rvp", key); code != http.StatusOK || !strings.HasPrefix(string(body), "PK") {
			t.Errorf("%s: %d %.120s", key, code, body)
		}
		if code, _ := get("cceo", key); code == http.StatusOK {
			t.Errorf("an officer downloaded %s", key)
		}
	}
	if code, _ := get("bto", "hr"); code == http.StatusOK {
		t.Error("Business Transformation downloaded the HR report")
	}
}
