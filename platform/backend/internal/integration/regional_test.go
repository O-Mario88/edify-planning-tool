//go:build integration

package integration

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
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
	return protojson.Format(page)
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
 DELETE FROM org_structure.online_session_school WHERE session_id IN (SELECT id FROM org_structure.online_session WHERE region_id = ANY(mine));
 DELETE FROM org_structure.online_session_country WHERE session_id IN (SELECT id FROM org_structure.online_session WHERE region_id = ANY(mine));
 DELETE FROM org_structure.online_session WHERE region_id = ANY(mine);
 DELETE FROM org_structure.delegation WHERE region_id = ANY(mine);
 DELETE FROM org_structure.appointment_permission WHERE appointment_id IN (SELECT id FROM org_structure.appointment WHERE region_id = ANY(mine));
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
	sign := func(who, email string) {
		borrowAccount(t, email)
		r.tokens[who] = sessionOf(t, email, seededPassword).GetAccessToken()
		r.ids[who] = r.text(`SELECT id FROM "user" WHERE email = $1`, email)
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

var regionalLink = regexp.MustCompile(`"(/regional/[^"]*)"`)

// Every regional page a person's position opens answers, and so does every
// regional page, form and file those pages link to.
func TestEveryRegionalPageOpensForThePeopleItIsFor(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	for _, p := range regionalPeople {
		menu, err := navigationOf(r.tokens[p.position])
		if err != nil {
			t.Fatal(err)
		}
		queue, seen := []string{"/regional/workspace"}, map[string]bool{}
		if p.position == "rvp" {
			queue = []string{"/dashboard"}
		}
		for _, section := range menu.GetSections() {
			if section.GetLabel() == "REGION" {
				for _, item := range section.GetItems() {
					queue = append(queue, item.GetUrl())
				}
			}
		}
		if len(queue) < 4 {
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
			got := r.page(p.position, at)
			if strings.HasPrefix(got, "refused") || strings.HasPrefix(got, "redirect") {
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
	r.saves("rvp", "/regional/priorities/"+goal+"/milestone", with("title", "Schools chosen", "due_on", end))
	for _, p := range []string{"hrd", "acd", "rpl", "bto", "cd", "retl", "otc"} {
		r.saves("rvp", "/regional/tasks/assign", with("person", r.ids[p], "title", "Prepare "+p, "description", "What is asked", "deliverable", "A note", "due_date", end, "urgency", "high", "evidence", ""))
	}
	r.saves("acd", "/regional/recommendations/new", with("kind", "risk", "title", "Rains", "body", "Roads close in April"))
	course := r.text(`SELECT id FROM activity_catalogue_item WHERE status = 'active' AND (is_training_course OR delivery_method = 'online') ORDER BY id LIMIT 1`)
	r.saves("otc", "/regional/online-training/schedule", with("course", course, "title", "Reading online", "countries", r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`),
		"day", time.Now().AddDate(0, 0, 3).Format(time.DateOnly), "time", "14:30", "minutes", "60"))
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
	r.shows("rvp", "/regional/direct-reports", "HR Director", "Country Director", "Online Training Coordinator")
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
		"rpl":  {"programs"},
		"retl": {"edtech"},
		"otc":  {"online-training"},
	}
	never := map[string][]string{
		"hrd": {"direct-reports", "budget", "business-transformation"}, "bto": {"direct-reports", "hr"}, "rpl": {"direct-reports", "hr", "business-transformation"},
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
	r.hides("rvp", "/regional/countries/"+uganda)
	if slices.Contains(open["rvp"], "countries") && strings.Contains(r.page("rvp", "/regional/countries"), "Uganda") {
		t.Error("Uganda is still listed after leaving the region")
	}
}

func firstOf(form *connect.Response[screensv1.GetDrawerResponse], err error) string {
	if err != nil {
		return err.Error()
	}
	return form.Msg.GetRefusal()
}
