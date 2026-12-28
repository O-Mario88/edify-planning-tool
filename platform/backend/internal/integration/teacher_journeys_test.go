//go:build integration

package integration

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// The Project Coordinator's new course reaches the manager, who opens it and
// gives it a cohort with a registration link of its own.
func TestACourseSetUpByTheCoordinatorReachesTeachers(t *testing.T) {
	r := startLearning(t)
	const name = "Reading Aloud Course Test"
	gone := func() {
		r.exec(`DO $$ BEGIN DELETE FROM teacher_learning.link WHERE cohort_id IN (SELECT h.id FROM teacher_learning.cohort h JOIN teacher_learning.course k ON k.id = h.course_id WHERE k.project_id IS NOT NULL);
 DELETE FROM teacher_learning.cohort_country WHERE cohort_id IN (SELECT h.id FROM teacher_learning.cohort h JOIN teacher_learning.course k ON k.id = h.course_id WHERE k.project_id IS NOT NULL);
 DELETE FROM teacher_learning.cohort WHERE course_id IN (SELECT id FROM teacher_learning.course WHERE project_id IS NOT NULL); DELETE FROM teacher_learning.course WHERE project_id IS NOT NULL; DELETE FROM activity_project_mapping WHERE project_id IN (SELECT id FROM project WHERE name = '` + name + `'); DELETE FROM project WHERE name = '` + name + `'; END $$`)
	}
	t.Cleanup(gone)
	r.saves("pc", "/projects/create", map[string]string{"name": name, "category": "pilot", "targetInterventions": "learning_environment", "catalogueItemIds": r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'EDTECH_FOUNDATIONS'`)})
	project := r.text(`SELECT id FROM project WHERE name = $1`, name)
	r.shows("otc", learningRoot+"/courses", name)
	r.saves("otc", learningRoot+"/courses/open", map[string]string{"from": "project:" + project, "focus": "Reading", "pass": "50"})
	r.refuses("otc", learningRoot+"/courses/open", map[string]string{"from": "project:" + project, "focus": "Reading", "pass": "50"}, "")
	course := r.text(`SELECT id::text FROM teacher_learning.course WHERE project_id = $1`, project)
	today := time.Now().In(mustNairobi(t))
	r.saves("otc", learningRoot+"/cohorts/new", map[string]string{"course": course, "name": "Readers", "countries": r.uganda, "opens": today.Format(time.DateOnly), "closes": today.AddDate(0, 0, 30).Format(time.DateOnly), "starts": today.Format(time.DateOnly), "ends": today.AddDate(0, 0, 60).Format(time.DateOnly), "capacity": "20", "unlisted": "true"})
	cohort := r.text(`SELECT id::text FROM teacher_learning.cohort WHERE course_id::text = $1`, course)
	r.saves("otc", learningRoot+"/cohorts/"+cohort+"/publish", map[string]string{"closes": today.AddDate(0, 0, 30).Format(time.DateOnly)})
	status, page := r.open(baseURL + "/learn/register/" + r.text(`SELECT code FROM teacher_learning.link WHERE cohort_id::text = $1 AND revoked_at IS NULL`, cohort))
	if status != http.StatusOK || !strings.Contains(page, name) {
		t.Errorf("the new course's form answers %d", status)
	}
}

// Several teachers name one school Edify does not know: it is kept once. All
// are confirmed together, and the page, its file and the profiles agree.
func TestManyTeachersAreConfirmedTogetherAndTheFilesAgree(t *testing.T) {
	r := startLearning(t, "capacity", "9")
	ids := []string{}
	for _, x := range [][2]string{{"Amy", "Hilltop Grace School"}, {"Bea", "hilltop  grace SCHOOL"}, {"Cat", "Hilltop Grace School"}, {"Dee", r.text(`SELECT name FROM school WHERE id = $1`, r.school)}} {
		ids = append(ids, r.application(r.registers("You are registered", r.form(x[0]+" Teacher", strings.ToLower(x[0])+"@example.test", "", x[1]))))
	}
	r.is("1", `SELECT count(*)::text FROM teacher_learning.prospect`)
	r.is("3", `SELECT count(*)::text FROM teacher_learning.teacher_school WHERE prospect_id IS NOT NULL`)
	r.shows("otc", learningRoot+"/schools?tab=prospects", "Hilltop Grace School", `"3"`)

	all, today := strings.Join(ids, ","), time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	r.saves("otc", learningRoot+"/registrations/decide", map[string]string{"ids": all, "to": "approved"})
	told := `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND context_type LIKE 'teacher%'`
	before := r.text(told, r.ids["cceo"])
	r.saves("otc", learningRoot+"/onboarding/confirm", map[string]string{"ids": all, "step": "enrolled", "on": today})
	r.is("4", `SELECT count(*)::text FROM teacher_learning.application WHERE onboarded_on IS NOT NULL AND onboarding = 'enrolled'`)
	r.is(before, told, r.ids["cceo"])
	for _, id := range ids {
		r.shows("otc", learningRoot+"/teachers/"+r.text(`SELECT teacher_id::text FROM teacher_learning.application WHERE id::text = $1`, id)+"?tab=courses", "First intake")
	}

	// A file of completions: its two known teachers complete, and only the
	// officer of the school that Edify has is asked to look.
	staged := stageFile(t, r.tokens["otc"], "done.csv", "text/csv", []byte("Email,Completed on,Score\namy@example.test,"+today+",70\ndee@example.test,"+today+",80\n"))
	r.saves("otc", learningRoot+"/uploads/new", map[string]string{"kind": "completion", "country": r.uganda, "cohort": r.cohort, "as_of": today, "file": staged})
	upload := r.text(`SELECT id::text FROM teacher_learning.upload`)
	r.is("matched matched", `SELECT string_agg(state, ' ' ORDER BY line) FROM teacher_learning.upload_row`)
	// Two people press Apply, or one presses twice when the line drops: it is
	// applied once.
	saved, _ := saves(t, r.tokens["otc"], map[string]string{}, times(learningRoot+"/uploads/"+upload+"/apply", 4)...)
	if saved != 1 {
		t.Errorf("the file was applied %d times", saved)
	}
	r.is("2", `SELECT count(*)::text FROM teacher_learning.application WHERE completed_on IS NOT NULL`)
	r.is("1", `SELECT count(*)::text FROM teacher_learning.observation WHERE school_id = $1`, r.school)
	r.shows("cceo", "/todos", "See Dee Teacher teach on your next visit")

	// Every page's file holds the page's own figures.
	pages := recordPages{T: t, tokens: r.tokens}
	find := func(who, at, row string) []string {
		t.Helper()
		m := regexp.MustCompile(`/teacher-learning/export/[^"]+`).FindString(r.page(who, at))
		if m == "" {
			t.Fatalf("%s has no download for %s", at, who)
		}
		status, rows, raw := pages.file(who, strings.ReplaceAll(m, `\u0026`, "&"))
		if status != http.StatusOK {
			t.Fatalf("%s answers %d: %s", m, status, shorten(string(raw)))
		}
		for _, x := range rows {
			if strings.Contains(strings.Join(x, "|"), row) {
				return x
			}
		}
		t.Fatalf("%s has no row for %q: %v", m, row, rows)
		return nil
	}
	want := r.text(`SELECT concat_ws('|', count(*), count(*) FILTER (WHERE status = 'approved'), count(*) FILTER (WHERE onboarded_on IS NOT NULL), count(*) FILTER (WHERE completed_on IS NOT NULL)) FROM teacher_learning.application WHERE cohort_id::text = $1`, r.cohort)
	for _, who := range []string{"otc", "rvp", "cd"} {
		if row := strings.Join(find(who, learningRoot+"/courses?tab=cohorts", "First intake"), "|"); !strings.Contains(row, want) {
			t.Errorf("%s: the cohorts file says %s, the records %s", who, row, want)
		}
	}
	find("otc", learningRoot+"/teachers", "Dee Teacher")
	if status, _, _ := pages.file("cceo", learningRoot+"/export/courses.xlsx?tab=cohorts"); status == http.StatusOK {
		t.Error("a CCEO downloads the cohorts")
	}
	if row := find("cceo", learningRoot+"/teachers", "Dee Teacher"); len(row) == 0 {
		t.Error("the officer's own teachers are not in the file")
	}
	if _, rows, _ := pages.file("cceo", learningRoot+"/export/teachers.xlsx"); strings.Contains(strings.Join(func() (all []string) {
		for _, x := range rows {
			all = append(all, x...)
		}
		return
	}(), "|"), "Amy Teacher") {
		t.Error("the officer downloads a teacher of a school that is not theirs")
	}
	// The Regional Vice President reads the same totals.
	r.shows("rvp", learningRoot+"/dashboard", `"4"`, `"2"`)
	r.shows("rvp", learningRoot+"/reports?tab=monthly", "Teachers registered", "Courses completed")
}

// Orientations for one district and for several, one moved, one whose
// messages will not go, and another for those who missed it.
func TestOrientationsByPlaceMovedMissedAndRetried(t *testing.T) {
	r := startLearning(t, "capacity", "9")
	r.dropsMeetingWork()
	first := r.district
	second := r.text(`SELECT id FROM district WHERE id <> $1 ORDER BY id LIMIT 1`, first)
	third := r.text(`SELECT id FROM district WHERE id NOT IN ($1, $2) ORDER BY id LIMIT 1`, first, second)
	for who, district := range map[string]string{"Amy": first, "Bea": first, "Cat": second, "Dee": third} {
		r.district = district
		r.registers("You are registered", r.form(who+" Teacher", strings.ToLower(who)+"@example.test", "", "School of "+who))
	}
	item := r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_ONLINE_ORIENTATION'`)
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	const invited = `SELECT string_agg(split_part(name, ' ', 1), ' ' ORDER BY name) FROM org_structure.meeting_person WHERE session_id::text = $1 AND kind = 'teacher' AND removed_at IS NULL`
	meet := func(title, at string, more ...string) string {
		t.Helper()
		r.saves("otc", meetingRoot+"/plan", r.plan(day, append([]string{"kind", "orientation", "item", item, "title", title, "time", at, "groups", "is_registered", "guests", ""}, more...)...))
		return r.text(`SELECT id::text FROM org_structure.online_session WHERE title = $1 AND region_id::text = $2`, title, r.region)
	}
	one := meet("One district", "08:00", "districts", first)
	r.is("Amy Bea", invited, one)
	id := meet("Two districts", "11:00", "districts", first+","+second)
	r.is("Amy Bea Cat", invited, id)
	// A meeting is one activity, however many districts it is for.
	r.is("2", `SELECT count(DISTINCT activity_id)::text FROM org_structure.online_session WHERE region_id::text = $1`, r.region)
	at := meetingRoot + "/" + id
	// Moving it into another meeting's hour is refused, and changes nothing.
	r.refuses("otc", at+"/move", map[string]string{"day": day.Format(time.DateOnly), "time": "08:30", "minutes": "45", "reason": "Earlier"}, "is already in")

	r.saves("otc", at+"/send", nil)
	now := time.Now()
	clock := func() time.Time { return now }
	d := &desk.Desk{Pool: gateway, Logger: quiet(), Now: clock, Zone: homecountry.Zone()}
	box, down := &sent{mail: map[string][]string{}}, true
	worker := &meetings.Worker{Pool: gateway, Service: &meetings.Service{BaseURL: baseURL, Key: []byte(signingSecret), Email: true}, Desk: d, Logger: d.Logger, Now: clock, Mail: func(ctx context.Context, to, subject, body string) (string, error) {
		if down {
			return "", errors.New("the mail server is away")
		}
		if to == "cat@example.test" {
			return "", errors.New("no such address")
		}
		return box.send(ctx, to, subject, body)
	}}
	round := func(after time.Duration) {
		t.Helper()
		now = now.Add(after)
		if err := worker.Once(r.ctx); err != nil {
			t.Fatal(err)
		}
	}
	const states = `SELECT string_agg(m.state || m.tries, ' ' ORDER BY p.name) FROM org_structure.meeting_message m JOIN org_structure.meeting_person p ON p.id = m.person_id WHERE p.session_id::text = $1 AND p.kind = 'teacher' AND m.channel = 'email'`
	round(0)
	r.is("waiting1 waiting1 waiting1", states, id)
	down = false
	round(5 * time.Minute)
	r.is("accepted2 accepted2 waiting2", states, id)
	for range 5 {
		round(time.Hour)
	}
	// One that never goes is given up and said, never called delivered.
	r.is("accepted2 accepted2 failed6", states, id)
	r.shows("otc", at+"?tab=people", "no such address")
	if n := len(box.mail["amy@example.test"]); n != 1 {
		t.Errorf("Amy has %d invitations", n)
	}
	link := baseURL + learnLink.FindString(box.mail["amy@example.test"][0])
	calendar := func() (start, sequence string) {
		t.Helper()
		_, file := r.open(link + "/calendar.ics")
		return regexp.MustCompile(`DTSTART:(\S+)`).FindStringSubmatch(file)[1], regexp.MustCompile(`SEQUENCE:(\d+)`).FindStringSubmatch(file)[1]
	}
	was, before := calendar()
	r.post(link, url.Values{"answer": {"yes"}})
	r.saves("otc", at+"/move", map[string]string{"day": day.Format(time.DateOnly), "time": "14:00", "minutes": "45", "reason": "A clash"})
	round(time.Minute)
	if is, after := calendar(); is == was || after == before || !strings.HasSuffix(is, "T110000Z") {
		t.Errorf("the calendar file says %s (%s) after %s (%s)", is, after, was, before)
	}
	if n := len(box.mail["amy@example.test"]); n != 2 || !strings.Contains(box.mail["amy@example.test"][n-1], "14:00") {
		t.Errorf("Amy was told %d times: %v", n, box.mail["amy@example.test"])
	}

	// Bea does not come, and is invited to the next one with nobody else.
	r.saves("otc", at+"/start", nil)
	r.saves("otc", at+"/attendance", map[string]string{"ids": r.text(`SELECT string_agg(id::text, ',') FROM org_structure.meeting_person WHERE session_id::text = $1 AND name <> 'Bea Teacher'`, id), "state": "present"})
	today := time.Now().In(mustNairobi(t)).Format(time.DateOnly)
	r.saves("otc", at+"/complete", map[string]string{"day": today, "from": "00:01", "to": "00:41", "topics": "How to begin", "achieved": "Signed in"})
	r.is("Bea", `SELECT string_agg(split_part(name, ' ', 1), ' ') FROM org_structure.meeting_person WHERE session_id::text = $1 AND attendance = 'absent'`, id)
	advised := learningRoot + "/monitoring?tab=recommendations&kind=orientation"
	// While she is invited to another one, nothing more is advised.
	if strings.Contains(r.page("otc", advised), "Bea Teacher") {
		t.Error("another orientation is recommended while Bea is invited to one")
	}
	r.saves("otc", meetingRoot+"/"+one+"/cancel", map[string]string{"reason": "Not needed"})
	r.shows("otc", advised, "Bea Teacher", "Missed Two districts")
	again := meet("For those who missed it", "16:00", "groups", "", "missed", id)
	r.is("Bea", invited, again)
	if strings.Contains(r.page("otc", advised), "Bea Teacher") {
		t.Error("another orientation is still recommended once Bea is invited to one")
	}
}
