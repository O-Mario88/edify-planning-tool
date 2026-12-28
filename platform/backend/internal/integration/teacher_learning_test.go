//go:build integration

package integration

import (
	"context"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/server"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teacherlearning"
	"google.golang.org/protobuf/encoding/protojson"
)

const learningRoot = "/teacher-learning"

// clearLearning takes away what the tests of teacher online learning made.
// Nothing else is in the test database's own tables of it.
const clearLearning = `DO $$ BEGIN
 DELETE FROM org_structure.meeting_message WHERE person_id IN (SELECT id FROM org_structure.meeting_person WHERE teacher_id IS NOT NULL); DELETE FROM org_structure.meeting_action WHERE person_id IN (SELECT id FROM org_structure.meeting_person WHERE teacher_id IS NOT NULL); DELETE FROM org_structure.meeting_person WHERE teacher_id IS NOT NULL;
 DELETE FROM teacher_learning.message; DELETE FROM teacher_learning.advice_done; DELETE FROM teacher_learning.told; DELETE FROM teacher_learning.report; DELETE FROM teacher_learning.feedback;
 DELETE FROM teacher_learning.observation; DELETE FROM teacher_learning.progress; DELETE FROM teacher_learning.upload_row; DELETE FROM teacher_learning.upload;
 DELETE FROM teacher_learning.resource; DELETE FROM teacher_learning.application_event; DELETE FROM teacher_learning.application; DELETE FROM teacher_learning.teacher_school;
 UPDATE teacher_learning.teacher SET merged_into = NULL; DELETE FROM teacher_learning.teacher; DELETE FROM teacher_learning.prospect_event; DELETE FROM teacher_learning.prospect;
 DELETE FROM teacher_learning.link; DELETE FROM teacher_learning.cohort_country; DELETE FROM teacher_learning.cohort; DELETE FROM teacher_learning.course_target; DELETE FROM teacher_learning.course;
 DELETE FROM notification WHERE context_type IN ('teacher_look', 'teacher_prospect', 'teacher_cohort', 'teacher_report', 'teacher_prospects', 'teacher_schools') OR source_event_type = 'meeting.action_late';
END $$`

type learningRun struct {
	*regionalRun
	uganda, course, cohort, at string
	school, district           string
	stamp                      string
}

// startLearning opens a course and a cohort of it whose registration is open.
func startLearning(t *testing.T, more ...string) *learningRun {
	t.Helper()
	r := &learningRun{regionalRun: startRegion(t)}
	r.exec(clearLearning)
	t.Cleanup(func() { r.exec(clearLearning) })
	for who, email := range map[string]string{"ia": "ia@edify.org", "pl": "pl1@edify.org", "pc": "pc@edify.org"} {
		if r.text(`SELECT count(*)::text FROM "user" WHERE email = $1`, email) == "0" {
			email = r.text(`SELECT email FROM "user" WHERE active_role = $1 AND is_active ORDER BY id LIMIT 1`, map[string]string{"ia": "ImpactAssessment", "pl": "Program Lead", "pc": "ProjectCoordinator"}[who])
		}
		r.ids[who] = r.text(`SELECT id FROM "user" WHERE email = $1`, email)
		r.tokens[who] = token(t, r.ids[who], r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids[who]), time.Hour)
	}
	r.uganda = r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)
	r.school = r.text(`SELECT s.id FROM school s JOIN staff_profile f ON f.id = s.account_owner_id WHERE f.user_id = $1 AND s.deleted_at IS NULL AND s.closed_at IS NULL ORDER BY s.school_id LIMIT 1`, r.ids["cceo"])
	// The seeded schools share their names, so the test's own gets one.
	was := r.text(`SELECT name FROM school WHERE id = $1`, r.school)
	r.exec(`UPDATE school SET name = 'Riverbank Test Primary School' WHERE id = $1`, r.school)
	t.Cleanup(func() { r.exec(`UPDATE school SET name = $2 WHERE id = $1`, r.school, was) })
	r.district = r.text(`SELECT district_id FROM school WHERE id = $1`, r.school)
	for _, who := range []string{"cceo", "cd", "rvp"} {
		r.refuses(who, learningRoot+"/courses/open", map[string]string{"from": "x"}, "")
	}
	r.saves("otc", learningRoot+"/courses/open", map[string]string{"from": "item:" + r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'EDTECH_FOUNDATIONS'`), "focus": "Teaching with technology", "pass": "50"})
	r.course = r.text(`SELECT id::text FROM teacher_learning.course`)
	today := time.Now().In(mustNairobi(t))
	v := map[string]string{"course": r.course, "name": "First intake", "countries": r.uganda, "opens": today.Format(time.DateOnly), "closes": today.AddDate(0, 0, 30).Format(time.DateOnly), "starts": today.Format(time.DateOnly), "ends": today.AddDate(0, 0, 90).Format(time.DateOnly), "capacity": "3", "waitlist": "true", "unlisted": "true"}
	for i := 0; i < len(more); i += 2 {
		v[more[i]] = more[i+1]
	}
	r.saves("otc", learningRoot+"/cohorts/new", v)
	r.cohort = r.text(`SELECT id::text FROM teacher_learning.cohort`)
	r.saves("otc", learningRoot+"/cohorts/"+r.cohort+"/publish", map[string]string{"closes": v["closes"]})
	r.at = baseURL + "/learn/register/" + r.text(`SELECT code FROM teacher_learning.link WHERE revoked_at IS NULL`)
	return r
}

// open fetches a public page.
func (r *learningRun) open(at string) (int, string) {
	r.t.Helper()
	answer, err := http.Get(at)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = answer.Body.Close() }()
	body, err := io.ReadAll(answer.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	return answer.StatusCode, html.UnescapeString(string(body))
}

func (r *learningRun) post(at string, form url.Values) (int, string) {
	answer, err := http.PostForm(at, form)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = answer.Body.Close() }()
	body, _ := io.ReadAll(answer.Body)
	return answer.StatusCode, html.UnescapeString(string(body))
}

var formSecrets = regexp.MustCompile(`name="(key|stamp)" value="([^"]+)"`)

// problemOf is what a public page says is wrong.
func problemOf(page string) string {
	if m := regexp.MustCompile(`(?s)<main.*?<strong>(.*?)</strong>`).FindStringSubmatch(page); m != nil {
		return m[1]
	}
	return shorten(page)
}

// form is the registration form as a teacher fills it in.
func (r *learningRun) form(name, email, phone, school string) url.Values {
	r.t.Helper()
	status, page := r.open(r.at)
	if status != http.StatusOK {
		r.t.Fatalf("the form answers %d: %s", status, page)
	}
	v := url.Values{"name": {name}, "email": {email}, "phone": {phone}, "school": {school}, "district": {r.district}, "post": {"teacher"}, "consent": {"on"}, "write": {"on"}, "subjects": {"English, Mathematics"}, "grades": {"lower"}, "smartphone": {"on"}}
	for _, m := range formSecrets.FindAllStringSubmatch(page, -1) {
		v.Set(m[1], m[2])
	}
	if r.stamp == "" {
		// A form sent sooner than anybody can fill it in is not taken.
		if status, page := r.post(r.at, v); status != http.StatusUnprocessableEntity || !strings.Contains(page, "check your answers") {
			r.t.Errorf("a form sent at once answers %d", status)
		}
		r.stamp = v.Get("stamp")
		time.Sleep(3100 * time.Millisecond)
	}
	v.Set("stamp", r.stamp)
	return v
}

func (r *learningRun) registers(want string, v url.Values) string {
	r.t.Helper()
	status, page := r.post(r.at, v)
	if status != http.StatusOK || !strings.Contains(page, want) {
		r.t.Fatalf("registering %s answers %d: %s", v.Get("name"), status, problemOf(page))
	}
	return regexp.MustCompile(`class="reference">([^<]+)<`).FindStringSubmatch(page)[1]
}

func (r *learningRun) application(reference string) string {
	r.t.Helper()
	return r.text(`SELECT id::text FROM teacher_learning.application WHERE reference = $1`, reference)
}

// A teacher registers without an account, is approved, onboarded, learns,
// completes and is seen in class, and every screen says so.
func TestATeacherFromRegistrationToClassroom(t *testing.T) {
	r := startLearning(t)
	name := r.text(`SELECT name FROM school WHERE id = $1`, r.school)
	officer := r.text(`SELECT name FROM "user" WHERE id = $1`, r.ids["cceo"])

	// The school is offered by name, and nothing else of it is said.
	_, offered := r.open(r.at + "/schools?district=" + r.district + "&q=" + url.QueryEscape(name))
	if !strings.Contains(offered, name) || strings.Contains(offered, r.school) || strings.Contains(offered, officer) {
		t.Errorf("schools offered: %s", offered)
	}
	if _, elsewhere := r.open(r.at + "/schools?district=nowhere&q=" + url.QueryEscape(name[:6])); strings.Contains(elsewhere, name) {
		t.Error("a school is offered outside its district")
	}
	ada := r.form("Ada Teacher", "Ada.Teacher@Example.test", "0700 111 333", name)
	reference := r.registers("You are registered", ada)
	// The same form sent again is the same registration.
	if again := r.registers("You are registered", ada); again != reference {
		t.Errorf("sent twice: %s and %s", reference, again)
	}
	ben := r.registers("You are registered", r.form("Ben Teacher", "", "0700111444", "Hilltop Grace School"))
	r.is("2", `SELECT count(*)::text FROM teacher_learning.application`)
	r.is(r.school, `SELECT w.school_id FROM teacher_learning.teacher_school w JOIN teacher_learning.teacher t ON t.id = w.teacher_id WHERE t.email = 'ada.teacher@example.test'`)
	r.is("Hilltop Grace School", `SELECT name FROM teacher_learning.prospect`)
	r.is("+256700111444", `SELECT phone FROM teacher_learning.teacher WHERE name = 'Ben Teacher'`)

	// A name several schools have is for somebody to look at.
	shared := r.text(`SELECT name FROM school WHERE district_id = $1 AND deleted_at IS NULL AND closed_at IS NULL GROUP BY name HAVING count(*) > 1 ORDER BY name LIMIT 1`, r.district)
	dan := r.application(r.registers("You are registered", r.form("Dan Teacher", "dan@example.test", "", shared)))
	r.is("review", `SELECT status FROM teacher_learning.prospect WHERE name = $1`, shared)
	r.saves("otc", learningRoot+"/registrations/decide", map[string]string{"ids": dan, "to": "declined", "note": "A test"})
	r.exec(`DELETE FROM teacher_learning.message; DELETE FROM teacher_learning.application_event WHERE application_id = '` + dan + `'; DELETE FROM teacher_learning.application WHERE id = '` + dan + `'; DELETE FROM teacher_learning.teacher_school WHERE teacher_id IN (SELECT id FROM teacher_learning.teacher WHERE name = 'Dan Teacher'); DELETE FROM teacher_learning.teacher WHERE name = 'Dan Teacher'; DELETE FROM teacher_learning.prospect_event WHERE prospect_id IN (SELECT id FROM teacher_learning.prospect WHERE status = 'review'); DELETE FROM teacher_learning.prospect WHERE status = 'review'`)

	// A teacher known already is one person, whatever the letters.
	twice := r.form("Ada Teacher", "ADA.teacher@example.test", "", name)
	if status, page := r.post(r.at, twice); status != http.StatusUnprocessableEntity || !strings.Contains(page, "registered for this cohort already") {
		t.Errorf("the same teacher twice answers %d", status)
	}
	// What a form must not do.
	for words, change := range map[string][2]string{"only register you if you agree": {"consent", ""}, "could not accept": {"website", "spam"}, "Choose your district": {"district", "zz"}, "open for too long": {"stamp", "1.x"}} {
		v := r.form("Cy Teacher", "cy@example.test", "", name)
		v.Set(change[0], change[1])
		if status, page := r.post(r.at, v); status != http.StatusUnprocessableEntity || !strings.Contains(page, words) {
			t.Errorf("%s=%q answers %d without %q", change[0], change[1], status, words)
		}
	}
	r.is("2", `SELECT count(*)::text FROM teacher_learning.teacher`)

	a, b := r.application(reference), r.application(ben)
	r.shows("otc", "/todos", "Decide on teacher registrations")
	r.shows("otc", learningRoot+"/registrations", "Ada Teacher", "Ben Teacher")
	r.shows("otc", learningRoot+"/registrations/"+a, "Ada Teacher", reference)
	r.hides("cceo", learningRoot+"/registrations")
	r.refuses("cceo", learningRoot+"/registrations/decide", map[string]string{"ids": a, "to": "approved"}, "")
	r.saves("otc", learningRoot+"/registrations/decide", map[string]string{"ids": a + "," + b, "to": "approved"})
	r.is("awaiting awaiting", `SELECT string_agg(onboarding, ' ') FROM teacher_learning.application`)

	// A list for TalentLMS onboards nobody.
	r.saves("otc", learningRoot+"/onboarding/export", map[string]string{"cohort": r.cohort, "columns": "login,first,last,email,course,reference"})
	r.is("exported exported", `SELECT string_agg(onboarding, ' ') FROM teacher_learning.application`)
	r.is("0", `SELECT count(*)::text FROM teacher_learning.application WHERE onboarded_on IS NOT NULL`)
	pages := recordPages{T: t, tokens: r.tokens}
	at := r.text(`SELECT to_char(max(exported_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') FROM teacher_learning.application`)
	for _, kind := range []string{"csv", "xlsx"} {
		status, rows, raw := pages.file("otc", learningRoot+"/onboarding/export."+kind+"?at="+url.QueryEscape(at)+"&columns=login,first,email,reference")
		if status != http.StatusOK || len(rows) != 3 || !strings.Contains(strings.Join(rows[1], " ")+strings.Join(rows[2], " "), reference) {
			t.Errorf("the %s list answers %d: %v %s", kind, status, rows, shorten(string(raw)))
		}
	}
	if status, _, _ := pages.file("cceo", learningRoot+"/onboarding/export.csv?at="+url.QueryEscape(at)+"&columns=login"); status == http.StatusOK {
		t.Error("a CCEO downloads the list for TalentLMS")
	}

	today := time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	r.saves("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": a, "step": "enrolled", "on": today, "ref": "ada.t"})
	r.refuses("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": b, "step": "enrolled", "on": today, "ref": "ada.t"}, "Another teacher has the TalentLMS reference")
	r.refuses("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": b, "step": "failed", "on": today}, "what went wrong")
	r.saves("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": b, "step": "failed", "on": today, "note": "The telephone number is wrong"})
	r.shows("otc", "/todos", "Put right failed TalentLMS onboarding")

	// A file of progress is matched by the person's address, never a name.
	file := "Email,Name,Progress,Score,Last active\nada.teacher@example.test,A. Teacher,60,," + today + "\n,Ben Teacher,90,80," + today + "\nstranger@example.test,No One,10,," + today + "\n"
	staged := stageFile(t, r.tokens["otc"], "progress.csv", "text/csv", []byte(file))
	r.saves("otc", learningRoot+"/uploads/new", map[string]string{"kind": "progress", "country": r.uganda, "cohort": r.cohort, "as_of": today, "file": staged})
	upload := r.text(`SELECT id::text FROM teacher_learning.upload`)
	r.shows("otc", learningRoot+"/uploads/"+upload, "ada.teacher@example.test", "stranger@example.test")
	r.is("matched unsure unmatched", `SELECT string_agg(state, ' ' ORDER BY line) FROM teacher_learning.upload_row`)
	r.saves("otc", learningRoot+"/uploads/"+upload+"/apply", map[string]string{"leave": "true"})
	r.is("60", `SELECT COALESCE(percent::text, 'none') FROM teacher_learning.application WHERE id::text = $1`, a)
	r.is("none", `SELECT COALESCE(percent::text, 'none') FROM teacher_learning.application WHERE id::text = $1`, b)

	// Completing asks the school's officer to look, and plans no visit.
	visits := r.text(`SELECT count(*)::text FROM activity`)
	r.saves("otc", learningRoot+"/progress/"+a, map[string]string{"as_of": today, "completed": today, "percent": "100", "score": "88", "certificate": "C-1", "certified": today})
	r.is(visits, `SELECT count(*)::text FROM activity`)
	look := r.text(`SELECT id::text FROM teacher_learning.observation WHERE application_id::text = $1`, a)
	r.shows("cceo", "/todos", "See Ada Teacher teach on your next visit")
	r.shows("cceo", learningRoot+"/monitoring?tab=classroom", "Ada Teacher")
	r.refuses("otc", learningRoot+"/looks/"+look, map[string]string{"on": today, "rating": "3"}, "")
	r.refuses("cceo", learningRoot+"/looks/"+look, map[string]string{"on": today, "rating": "2"}, "what support")
	r.saves("cceo", learningRoot+"/looks/"+look, map[string]string{"on": today, "rating": "4", "strengths": "Uses it daily"})
	r.is(visits, `SELECT count(*)::text FROM activity`)
	teacher := r.text(`SELECT teacher_id::text FROM teacher_learning.application WHERE id::text = $1`, a)
	r.shows("cceo", learningRoot+"/teachers/"+teacher+"?tab=certificates", "Ada Teacher", "C-1")
	r.hides("cceo", learningRoot+"/teachers/"+r.text(`SELECT teacher_id::text FROM teacher_learning.application WHERE id::text = $1`, b))
	// The same record speaks on the pages that were there before.
	cluster := r.text(`SELECT COALESCE(cluster_id, '') FROM school WHERE id = $1`, r.school)
	place := r.text(`SELECT sub_region_id FROM district WHERE id = $1`, r.district)
	if cluster != "" {
		r.shows("cceo", "/clusters/"+cluster, "Teacher online learning")
	}
	r.shows("cd", "/districts/"+r.district, "Teacher online learning")
	r.shows("cd", "/sub-regions/"+place, "Teacher online learning by district")
	r.shows("cd", "/country-profile", "Teacher online learning by sub-region")
	r.shows("cd", "/staff/"+r.ids["cceo"], "Teacher online learning")
	r.shows("cd", "/country-planning-oversight", "Teacher online learning by officer")
	r.shows("cd", "/country-planning-oversight?view=trainings", "Teacher online learning by officer")
	for _, who := range []string{"cd", "pl", "ia"} {
		if got := r.page(who, "/core-schools-oversight"); strings.HasPrefix(got, "refused") {
			t.Errorf("%s cannot open the Core schools: %s", who, shorten(got))
		}
	}
	r.shows("pl", "/team-planning-oversight?view=trainings", "Training")
	r.shows("rvp", "/dashboard", "Teacher online learning by country")
	r.shows("pc", "/dashboard", "Teacher online learning by course")
	r.shows("retl", "/edtech/workspace", "Teacher online learning by country")
	for who, named := range map[string]bool{"cceo": true, "cd": true, "otc": true} {
		profile, err := profileOf(r.tokens[who], r.school, "activities")
		if err != nil {
			t.Fatalf("%s opens the school's activities: %v", who, err)
		}
		text := protojson.Format(profile)
		if !strings.Contains(text, "Teachers who learn online") || strings.Contains(text, "Ada Teacher") != named {
			t.Errorf("%s reads the school's online teachers wrongly (names shown: %v)", who, !named)
		}
	}
	// A goal the Regional Vice President gives counts it from the records.
	end := r.text(`SELECT (CASE WHEN extract(month FROM now()) >= 10 THEN extract(year FROM now()) + 1 ELSE extract(year FROM now()) END)::int::text || '-09-30'`)
	for measure, reads := range map[string]string{"learners_registered": "2", "learners_completed": "1", "learners_classroom": "100%"} {
		r.saves("rvp", "/regional/priorities/new", map[string]string{"region_id": r.region, "title": "Goal " + measure, "measure": measure, "unit": "", "target": "50", "due_on": end})
		goal := r.text(`SELECT id::text FROM org_structure.goal WHERE measure = $1`, measure)
		r.saves("rvp", "/regional/priorities/"+goal+"/assign", map[string]string{"region_id": r.region, "person": r.ids["otc"], "target": "50", "weight": "1"})
		r.shows("otc", "/regional/priorities/"+goal, "Goal "+measure, `"`+reads)
	}
	r.shows("otc", learningRoot+"/dashboard", "Teachers registered", "Registration to certificate")

	// The prospective school turns out to be in Edify: its teacher keeps
	// everything and moves with it.
	prospect := r.text(`SELECT id::text FROM teacher_learning.prospect`)
	other := r.text(`SELECT school_id FROM school WHERE id <> $1 AND deleted_at IS NULL AND closed_at IS NULL ORDER BY school_id LIMIT 1`, r.school)
	r.refuses("otc", learningRoot+"/prospects/"+prospect+"/link", map[string]string{"code": other, "how": "linked"}, "Impact Assessment")
	r.saves("ia", learningRoot+"/prospects/"+prospect+"/link", map[string]string{"code": other, "how": "linked"})
	r.is("true", `SELECT (school_id IS NOT NULL AND prospect_id IS NOT NULL)::text FROM teacher_learning.teacher_school w JOIN teacher_learning.teacher t ON t.id = w.teacher_id WHERE t.name = 'Ben Teacher'`)

	r.crawl()
}

var learningLink = regexp.MustCompile(`"(/(?:teacher-learning|regional/meetings)[^"]*)"`)

// crawl opens every page, form and file of teacher online learning that each
// person's own pages lead to.
func (r *learningRun) crawl() {
	pages := recordPages{T: r.t, tokens: r.tokens}
	for _, who := range []string{"otc", "rvp", "cd", "ia", "pc", "cceo", "pl"} {
		menu, err := navigationOf(r.tokens[who])
		if err != nil {
			r.t.Fatal(err)
		}
		queue, seen := []string{}, map[string]bool{}
		for _, section := range menu.GetSections() {
			for _, item := range section.GetItems() {
				if strings.HasPrefix(item.GetUrl(), learningRoot) {
					queue = append(queue, item.GetUrl())
				}
			}
		}
		if len(queue) == 0 {
			r.t.Errorf("%s has no teacher learning in the menu", who)
		}
		opened, forms, files := 0, 0, 0
		for len(queue) > 0 && len(seen) < 300 {
			at := queue[0]
			queue = queue[1:]
			if seen[at] {
				continue
			}
			seen[at] = true
			if strings.Contains(at, "/export.") || strings.Contains(at, "/export/") || strings.Contains(at, "/file/") || strings.Contains(at, "/uploads/template") {
				if status, _, raw := pages.file(who, at); status != http.StatusOK {
					r.t.Errorf("%s: the file %s answers %d: %s", who, at, status, shorten(string(raw)))
				}
				files++
				continue
			}
			got := r.page(who, at)
			if strings.HasPrefix(got, "refused") || strings.HasPrefix(got, "redirect") {
				form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: at}, r.tokens[who]))
				if err != nil && connect.CodeOf(err) != connect.CodePermissionDenied || err == nil && form.Msg.GetRefusal() != "" && !strings.Contains(form.Msg.GetRefusal(), "Tick at least") {
					r.t.Errorf("%s: %s opens neither as a page (%s) nor as a form (%v)", who, at, shorten(got), firstOf(form, err))
				} else if err != nil {
					r.t.Errorf("%s: %s is linked but refused: %v", who, at, err)
				}
				forms++
				continue
			}
			opened++
			for _, m := range learningLink.FindAllStringSubmatch(got, -1) {
				queue = append(queue, strings.ReplaceAll(m[1], `\u0026`, "&"))
			}
		}
		r.t.Logf("%s: %d pages, %d forms, %d files", who, opened, forms, files)
	}
}

// Places run out once, however many ask at the same moment.
func TestPlacesAreNeverGivenTwice(t *testing.T) {
	r := startLearning(t)
	name := r.text(`SELECT name FROM school WHERE id = $1`, r.school)
	forms := []url.Values{}
	for _, n := range []string{"One", "Two", "Three", "Four", "Five", "Six"} {
		forms = append(forms, r.form(n+" Teacher", strings.ToLower(n)+"@example.test", "", name))
	}
	var all sync.WaitGroup
	for _, f := range append(forms, forms...) {
		all.Add(1)
		go func() {
			defer all.Done()
			if status, page := r.post(r.at, f); status != http.StatusOK {
				t.Errorf("%s: %d %s", f.Get("name"), status, problemOf(page))
			}
		}()
	}
	all.Wait()
	r.is("6", `SELECT count(*)::text FROM teacher_learning.application`)
	ids := []string{}
	if err := admin.QueryRow(r.ctx, `SELECT array_agg(id::text) FROM teacher_learning.application`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		all.Add(1)
		go func() {
			defer all.Done()
			r.send("otc", learningRoot+"/registrations/decide", map[string]string{"ids": id, "to": "approved"})
		}()
	}
	all.Wait()
	r.is("3", `SELECT count(*)::text FROM teacher_learning.application WHERE status = 'approved'`)
	r.is("3", `SELECT count(*)::text FROM teacher_learning.application WHERE status = 'waitlisted'`)
	// A place given back lets the next one in.
	first := r.text(`SELECT id::text FROM teacher_learning.application WHERE status = 'approved' ORDER BY created_at LIMIT 1`)
	r.saves("otc", learningRoot+"/registrations/decide", map[string]string{"ids": first, "to": "withdrawn", "note": "Left the school"})
	r.shows("otc", learningRoot+"/cohorts/"+r.cohort, "waiting")

	r.saves("otc", learningRoot+"/cohorts/"+r.cohort+"/link/new", nil)
	if status, _ := r.open(r.at); status != http.StatusNotFound {
		t.Errorf("the old link answers %d", status)
	}
	r.at = baseURL + "/learn/register/" + r.text(`SELECT code FROM teacher_learning.link WHERE revoked_at IS NULL`)
	if status, body := r.open(r.at + "/qr.png"); status != http.StatusOK || !strings.HasPrefix(body, "\x89PNG") {
		t.Errorf("the QR code answers %d", status)
	}
	r.saves("otc", learningRoot+"/cohorts/"+r.cohort+"/close", nil)
	if status, page := r.open(r.at); status != http.StatusGone || !strings.Contains(page, "Registration is closed") {
		t.Errorf("a closed cohort answers %d", status)
	}
}

// sent is what teachers were written, by the address it went to.
type sent struct {
	mu   sync.Mutex
	mail map[string][]string
}

func (s *sent) send(_ context.Context, to, subject, body string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mail[to] = append(s.mail[to], subject+"\n"+body)
	return "ref-" + to, nil
}

var learnLink = regexp.MustCompile(`/learn/[A-Za-z0-9/_.-]+`)

// Teachers are invited to an orientation, answer and join from their own
// link, are marked present, and say what they thought.
func TestTeachersAnswerInvitationsWithoutAnAccount(t *testing.T) {
	r := startLearning(t)
	r.dropsMeetingWork()
	name := r.text(`SELECT name FROM school WHERE id = $1`, r.school)
	ada := r.application(r.registers("You are registered", r.form("Ada Teacher", "ada@example.test", "", name)))
	r.registers("You are registered", r.form("Eve Teacher", "eve@example.test", "", "Hilltop Grace School"))
	silent := r.form("Gil Teacher", "gil@example.test", "", name)
	silent.Del("write")
	silent.Del("grades")
	silent.Del("subjects")
	r.registers("You are registered", silent)

	box := &sent{mail: map[string][]string{}}
	d := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: homecountry.Zone()}
	sender := &teacherlearning.Sender{Desk: d, Mail: box.send, Logger: d.Logger, Now: time.Now}
	if err := sender.Once(r.ctx); err != nil {
		t.Fatal(err)
	}
	if len(box.mail["ada@example.test"]) != 1 || !strings.Contains(box.mail["ada@example.test"][0], "Your reference is") {
		t.Errorf("Ada was written %q", box.mail["ada@example.test"])
	}
	if len(box.mail["gil@example.test"]) != 0 {
		t.Error("a teacher who did not agree was written to")
	}
	r.is("accepted", `SELECT string_agg(DISTINCT state, ' ') FROM teacher_learning.message`)

	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	r.saves("otc", meetingRoot+"/plan", r.plan(day, "kind", "orientation", "item", r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_ONLINE_ORIENTATION'`), "title", "Term planning for teachers", "groups", "is_registered", "guests", "", "course", r.text(`SELECT code FROM teacher_learning.course`), "cohort", r.text(`SELECT code FROM teacher_learning.cohort`)))
	id := r.newest()
	at := meetingRoot + "/" + id
	r.is("3", `SELECT count(*)::text FROM org_structure.meeting_person WHERE session_id::text = $1 AND kind = 'teacher'`, id)
	r.shows("otc", at, "Ada Teacher", "Eve Teacher")
	r.saves("otc", at+"/send", nil)
	posted := &sent{mail: map[string][]string{}}
	worker := &meetings.Worker{Pool: gateway, Service: &meetings.Service{BaseURL: baseURL, Key: []byte(signingSecret), Email: true}, Desk: d, Mail: posted.send, Logger: d.Logger, Now: time.Now}
	if err := worker.Once(r.ctx); err != nil {
		t.Fatal(err)
	}
	if len(posted.mail["ada@example.test"]) != 1 {
		t.Fatalf("invitations: %v", posted.mail)
	}
	link := baseURL + learnLink.FindString(posted.mail["ada@example.test"][0])
	status, page := r.open(link)
	if status != http.StatusOK || !strings.Contains(page, "Term planning for teachers") || !strings.Contains(page, "Join the meeting") || strings.Contains(page, "Eve") {
		t.Errorf("the invitation answers %d: %s", status, page)
	}
	if status, _ := r.open(link + "x"); status != http.StatusNotFound {
		t.Errorf("a link that was tampered with answers %d", status)
	}
	if status, body := r.open(link + "/calendar.ics"); status != http.StatusOK || !strings.HasPrefix(body, "BEGIN:VCALENDAR") {
		t.Errorf("the calendar file answers %d", status)
	}
	if status, page := r.post(link, url.Values{"answer": {"help"}, "note": {"I have no computer"}}); status != http.StatusOK || !strings.Contains(page, "Somebody will help") {
		t.Errorf("asking for help answers %d", status)
	}
	r.is("help true", `SELECT answer || ' ' || needs_support FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Ada Teacher'`, id)
	if status, _ := r.post(link, url.Values{"rating": {"5"}}); status != http.StatusUnprocessableEntity {
		t.Errorf("rating a meeting to come answers %d", status)
	}

	// Somebody nobody knew came too: they are registered and marked present.
	r.saves("otc", at+"/start", nil)
	r.saves("otc", learningRoot+"/teachers/add", map[string]string{"country": r.uganda, "name": "Flo Walkin", "phone": "0700555666", "district": r.district, "school": r.text(`SELECT school_id FROM school WHERE id = $1`, r.school), "post": "teacher", "consent": "true", "cohort": r.cohort, "meeting": id})
	r.is("present", `SELECT attendance FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Flo Walkin'`, id)
	person := r.text(`SELECT id::text FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Ada Teacher'`, id)
	r.saves("otc", at+"/attendance", map[string]string{"ids": person, "state": "present"})
	today := time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	r.saves("otc", at+"/complete", map[string]string{"day": today, "from": "08:00", "to": "08:45", "topics": "How to begin", "achieved": "All signed in"})
	// Coming to an orientation enrols nobody.
	r.is("received", `SELECT status || onboarding FROM teacher_learning.application WHERE id::text = $1`, ada)
	if status, page := r.post(link, url.Values{"rating": {"5"}, "comment": {"Clear"}}); status != http.StatusOK || !strings.Contains(page, "Thank you") {
		t.Errorf("rating answers %d: %s", status, problemOf(page))
	}
	r.shows("otc", learningRoot+"/teachers/"+r.text(`SELECT teacher_id::text FROM teacher_learning.application WHERE id::text = $1`, ada)+"?tab=attendance", "Term planning for teachers")

	// Somebody is asked to help Ada, is told when it is late, and does it.
	r.shows("otc", "/todos", "Arrange support for teachers")
	r.shows("otc", at, "Arrange support")
	r.saves("otc", at+"/support/"+person, map[string]string{"what": "Lend her a tablet", "to_whom": r.ids["cceo"], "due": today})
	action := r.text(`SELECT id::text FROM org_structure.meeting_action WHERE person_id::text = $1`, person)
	r.shows("cceo", "/todos", "Lend her a tablet")
	morning := time.Now().In(mustNairobi(t))
	morning = time.Date(morning.Year(), morning.Month(), morning.Day()+1, 9, 0, 0, 0, morning.Location())
	late := *d
	late.Now = func() time.Time { return morning }
	for range 2 {
		if err := (&meetings.Worker{Pool: gateway, Service: worker.Service, Desk: &late, Logger: d.Logger, Now: late.Now}).Once(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	r.is("1", `SELECT count(*)::text FROM notification WHERE source_event_type = 'meeting.action_late' AND recipient_id = $1`, r.ids["cceo"])
	r.saves("cceo", meetingRoot+"/actions/"+action+"/done", map[string]string{"note": "She has one from the school"})
	r.is("false", `SELECT needs_support::text FROM org_structure.meeting_person WHERE id::text = $1`, person)

	// A course's own opinion page opens once it is completed.
	r.saves("otc", learningRoot+"/registrations/decide", map[string]string{"ids": ada, "to": "approved"})
	r.saves("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": ada, "step": "activated", "on": today})
	r.saves("otc", learningRoot+"/progress/complete", map[string]string{"ids": ada, "on": today})
	if err := sender.Once(r.ctx); err != nil {
		t.Fatal(err)
	}
	last := box.mail["ada@example.test"]
	link = baseURL + learnLink.FindString(last[len(last)-1])
	if status, page := r.open(link); status != http.StatusOK || !strings.Contains(page, "How useful was the course") {
		t.Fatalf("the opinion page %s answers %d", link, status)
	}
	if status, _ := r.post(link, url.Values{"useful": {"9"}, "confident": {"4"}}); status != http.StatusUnprocessableEntity {
		t.Errorf("9 of 5 answers %d", status)
	}
	for range 2 {
		if status, page := r.post(link, url.Values{"useful": {"5"}, "confident": {"4"}, "comment": {"My class talks more"}}); status != http.StatusOK || !strings.Contains(page, "Thank you") {
			t.Errorf("the opinion answers %d", status)
		}
	}
	r.is("5 4", `SELECT useful || ' ' || confident FROM teacher_learning.feedback`)
	r.shows("otc", learningRoot+"/monitoring?tab=feedback", "My class talks more")
	r.crawl()
}

// What nobody did in time is told in the morning: once, in one summary each,
// to whoever it was asked of and the person they report to.
func TestLateWorkIsToldInOneSummary(t *testing.T) {
	r := startLearning(t, "capacity", "9")
	name := r.text(`SELECT name FROM school WHERE id = $1`, r.school)
	today := time.Now().In(mustNairobi(t))
	for _, who := range []string{"One", "Two"} {
		a := r.application(r.registers("You are registered", r.form(who+" Teacher", strings.ToLower(who)+"@example.test", "", name)))
		r.saves("otc", learningRoot+"/registrations/decide", map[string]string{"ids": a, "to": "approved"})
		r.saves("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": a, "step": "enrolled", "on": today.Format(time.DateOnly), "ref": who})
		r.saves("otc", learningRoot+"/progress/"+a, map[string]string{"as_of": today.Format(time.DateOnly), "completed": today.Format(time.DateOnly), "percent": "100"})
	}
	r.registers("You are registered", r.form("Three Teacher", "three@example.test", "", "Hilltop Grace School"))
	r.registers("You are registered", r.form("Four Teacher", "four@example.test", "", "Lakeside Grace School"))
	r.exec(`UPDATE teacher_learning.observation SET due_on = current_date - 3; UPDATE teacher_learning.cohort SET opens_on = current_date - 20`)
	r.shows("ia", "/todos", "Check the schools teachers named", "2 schools are not in Edify")

	at := func(hour int) func() time.Time {
		return func() time.Time {
			return time.Date(today.Year(), today.Month(), today.Day()+1, hour, 0, 0, 0, homecountry.Zone())
		}
	}
	round := func(now func() time.Time) {
		t.Helper()
		d := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), Now: now, Zone: homecountry.Zone()}
		if err := (&teacherlearning.Sender{Desk: d, Logger: d.Logger, Now: now}).Once(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	const told = `SELECT count(*)::text FROM notification WHERE source_event_type = $1`
	round(at(6))
	r.is("0", told, "teacher_learning.look_late")
	round(at(9))
	round(at(10))
	lead := r.text(`SELECT COALESCE((SELECT l.user_id FROM staff_profile f JOIN staff_supervisor_assignment v ON v.supervisee_id = f.id JOIN staff_profile l ON l.id = v.supervisor_id WHERE f.user_id = $1 ORDER BY v.id LIMIT 1), '')`, r.ids["cceo"])
	want := "1"
	if lead != "" {
		want = "2"
	}
	r.is(want, told, "teacher_learning.look_late")
	r.is("1", told+` AND recipient_id = $2 AND body LIKE '2 classrooms%'`, "teacher_learning.look_late", r.ids["cceo"])
	r.is("1", told+` AND recipient_id = $2 AND body LIKE '%2 schools%'`, "teacher_learning.schools_unmatched", r.ids["ia"])
	r.is("1", told+` AND recipient_id = $2`, "teacher_learning.few_schools", r.ids["cd"])
	r.is("1", told+` AND recipient_id = $2`, "teacher_learning.few_schools", r.ids["otc"])
	round(func() time.Time { return at(9)().AddDate(0, 0, 1) })
	r.is(want, told, "teacher_learning.look_late")
	r.is("1", told+` AND recipient_id = $2`, "teacher_learning.schools_unmatched", r.ids["ia"])
}

// The background work on meetings and online learning starts only once the
// gateway's own sign-in can read how far their tables are.
func TestTheGatewayReadsHowFarMeetingsAndLearningAre(t *testing.T) {
	for name, ready := range map[string]func(context.Context) error{"org_structure": server.RegionSchemaReady(gateway), "teacher_learning": server.TeacherSchemaReady(gateway)} {
		if err := ready(t.Context()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
