//go:build integration

package integration

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

const followPath = "/edtech/programs?tab=followup"

// made puts an activity in the plan as another part of the tool would: a copy
// of a seeded one, with what the test says of it.
func (r *partnering) made(kind, status, school, project, staff, on string) string {
	r.t.Helper()
	id := r.text(`INSERT INTO activity SELECT w.* FROM jsonb_populate_record(NULL::activity, (SELECT to_jsonb(a) FROM activity a WHERE deleted_at IS NULL ORDER BY id LIMIT 1) || jsonb_build_object('id', 'zt' || substr(md5(random()::text), 1, 22), 'activity_type', $1::text, 'status', $2::text, 'school_id', $3::text, 'project_id', NULLIF($4::text, ''), 'responsible_staff_id', NULLIF($5::text, ''),
  'planned_date', $6::text, 'scheduled_date', $6::text, 'actual_delivery_date', CASE WHEN $2::text = 'ia_verified' THEN $6::text END, 'delivery_type', 'staff', 'assigned_partner_id', NULL, 'cluster_id', NULL, 'attended_school_ids', '[]'::jsonb, 'salesforce_activity_id', NULL,
  'follow_up_of_activity_id', NULL, 'paired_school_visit_id', NULL, 'daily_visit_batch_id', NULL, 'deleted_at', NULL, 'fy', to_char($6::date + interval '3 months', 'YYYY'))) w RETURNING id`, kind, status, school, project, staff, on)
	r.t.Cleanup(func() { r.exec(`DELETE FROM activity WHERE id = $1`, id) })
	return id
}

// counted is how many schools count towards a priority this year.
func (r *partnering) counted(priority string) int {
	r.t.Helper()
	list, err := regional.NewService(gateway, time.Now).Accepted(r.ctx, []string{r.uganda}, r.fy, r.today)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, x := range list {
		if x.Priority == priority {
			n++
		}
	}
	return n
}

// typed makes a school core or client for the test.
func (r *partnering) typed(school, kind string) {
	was := r.text(`SELECT COALESCE(school_type, '') FROM school WHERE id = $1`, school)
	r.exec(`UPDATE school SET school_type = $2 WHERE id = $1`, school, kind)
	r.t.Cleanup(func() { r.exec(`UPDATE school SET school_type = $2 WHERE id = $1`, school, was) })
}

func (r *partnering) trained(program, school string, daysAgo int) {
	r.t.Helper()
	r.joined(program, school)
	r.made("in_school_training", "ia_verified", school, r.project[program], "", r.day(-daysAgo))
}

// valueOf is a field's value in a drawer.
func (r *partnering) valueOf(who, path, field string) string {
	r.t.Helper()
	answer, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens[who]))
	if err != nil {
		r.t.Fatal(err)
	}
	for _, i := range answer.Msg.GetDrawer().GetItems() {
		if i.GetField().GetName() == field {
			return i.GetField().GetValue()
		}
	}
	r.t.Fatalf("%s %s has no field %q: %s", who, path, field, answer.Msg.GetRefusal())
	return ""
}

// waits checks what the person's To-Do list has from EdTech.
func (r *partnering) waits(who string, words ...string) {
	r.t.Helper()
	list, err := edtech.NewService(gateway, time.Now, regional.NewService(gateway, time.Now)).Waiting(r.ctx, auth.Principal{UserID: r.ids[who], ActiveRole: r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids[who]), StaffProfileID: r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids[who])})
	if err != nil {
		r.t.Fatal(err)
	}
	got := fmt.Sprint(list)
	for _, w := range words {
		if !strings.Contains(got, w) {
			r.t.Errorf("%s's list lacks %q: %s", who, w, got)
		}
	}
}

// The follow-up of two programs is added to a CCEO's own visit, seen there,
// recorded by the Project Coordinator and confirmed, and counts as one visit.
func TestAnEdTechFollowUpIsMadeAtAVisitPlannedForSomethingElse(t *testing.T) {
	r := startPartnerWork(t)
	school := r.mine[0]
	r.typed(school, "core")
	r.trained("eft", school, 70)
	r.trained("eit", school, 65)
	add, drop := "/edtech/programs/looks/"+school+"/add", "/edtech/programs/looks/"+school+"/drop"

	r.shows("pc", followPath, "Can teachers use the basics?", "Is technology used in a lesson?", "Due", "None planned", "Workload in FY")
	r.shows("pc", "/edtech/programs?tab=eft", "First look", "Due, by")
	r.refuses("pc", add, nil, "No visit that can take it is planned")
	visit := r.made("school_visit", "planned", school, "", r.staff, r.day(3))
	r.shows("pc", followPath, "Not on it yet", "Add to a planned visit")
	for _, who := range []string{"cceo", "ia", "pl", "retl", "partner"} {
		r.refuses(who, add, f("visit", visit, "looks", r.project["eft"]), "not open to you")
	}
	both := f("visit", visit, "looks", r.project["eft"]+","+r.project["eit"])
	r.saves("pc", add, both)
	r.told("cceo", "A follow-up was added to your visit")
	r.refuses("pc", add, both, "No follow-up is due")
	r.lacks("pc", followPath, "None planned", "Not on it yet")
	r.shows("cceo", followPath, "On your own visits")
	r.saves("pc", drop, f("which", r.text(`SELECT id::text FROM edtech.follow_up WHERE activity_id = $1 AND project_id = $2`, visit, r.project["eit"])))
	r.told("cceo", "A follow-up was taken off your visit")
	r.saves("pc", add, f("visit", visit, "looks", r.project["eit"]))
	r.counts("follow-ups on the visit", "2", `SELECT count(*)::text FROM edtech.follow_up WHERE activity_id = $1 AND dropped_at IS NULL`, visit)

	say := "/edtech/programs/visits/" + visit + "/say"
	saw := f("p_observed", "4", "p_applying", "5", "p_lesson", "Science, P5", "p_changed", "Lessons use pictures", "p_support", "A spare lamp")
	r.refuses("cceo", say, saw, "Say what you saw after it")
	r.exec(`UPDATE activity SET planned_date = $2::date WHERE id = $1`, visit, r.day(0))
	r.waits("cceo", "Say what you saw of EdTech")
	r.refuses("pc", say, saw, "not open to you")
	r.refuses("cceo", say, saw, "More teachers are using it than you saw teach")
	saw["p_applying"] = "3"
	r.saves("cceo", say, saw)
	r.told("pc", "A follow-up was made")
	r.shows("pc", followPath, "Seen, to be recorded")
	r.waits("pc", "Record what visitors saw")

	observe := "/edtech/schools/" + school + "/observe?visit=" + visit
	for field, want := range map[string]string{"observed": "4", "applying": "3", "lesson": "Science, P5", "visit": visit, "round": "1", "coaching": "Lessons use pictures. A spare lamp."} {
		if got := r.valueOf("pc", observe, field); got != want {
			t.Errorf("%s starts from %q, not %q", field, got, want)
		}
	}
	record := f("on", r.day(0), "round", "1", "observed", "4", "applying", "3", "lesson", "Science, P5", "visit", visit)
	r.refuses("cceo", observe, record, "not open to you")
	r.refuses("pc", observe, f("on", r.day(0), "round", "1", "observed", "4", "applying", "3", "lesson", "Science, P5", "visit", "nowhere"), "Choose from the list")
	r.saves("pc", observe, record)
	r.refuses("cceo", say, saw, "recorded this already")
	r.shows("pc", followPath, "Waiting for Impact Assessment")
	r.shows("pc", "/edtech/programs?tab=eft", "Impact Assessment confirms the first look")
	r.saves("ia", "/edtech/observations/"+r.text(`SELECT id::text FROM edtech.observation WHERE school_id = $1`, school)+"/confirm", nil)
	// One observation answers both programs; the core school has a second
	// look in each, which the first does not answer.
	r.shows("pc", "/edtech/programs?tab=eft", "Followed up", "Is the school ready for Integration training? Look by")
	r.shows("pc", "/edtech/programs?tab=eit", "Followed up", "Is it still used after 180 days? Look by")
	r.shows("pc", "/edtech/schools/"+school, "Second look", "Followed up")
	r.shows("pc", followPath+"&look=6", "Done")
	r.shows("pc", followPath, "Workload in FY", "Visits of their own")
	// A hundred days on, the second look is due. EFT's is a readiness
	// assessment, EIT's another observation.
	r.exec(`UPDATE activity SET planned_date = planned_date - 100, actual_delivery_date = actual_delivery_date - 100 WHERE project_id = ANY($1)`, []string{r.project["eft"], r.project["eit"]})
	r.exec(`UPDATE edtech.observation SET observed_on = observed_on - 100 WHERE school_id = $1`, school)
	r.shows("pc", followPath+"&look=open", "Is the school ready for Integration training?", "Is it still used after 180 days?", "Assess readiness", "Record a lesson observation")
	r.lacks("ia", followPath, "Record a lesson observation", "Add to a planned visit")
	r.hides("partner", followPath)
}

// A partner's visit for one program carries another's follow-up, on the form
// the partner hands in.
func TestAPartnersVisitCarriesAnotherProgramsFollowUp(t *testing.T) {
	r := startPartnerWork(t)
	school := r.mine[0]
	r.typed(school, "core")
	r.trained("eft", school, 100)
	r.joined("eit", school)
	path, form := assignTo(r.partner, "training", []string{r.member("eit", school)})
	r.saves("pc", path, form)
	a := r.dated("eit", school)
	r.shows("pc", followPath, "Late")
	r.saves("pc", "/edtech/programs/looks/"+school+"/add", f("visit", a, "looks", r.project["eft"]))
	r.told("partner", "A follow-up was added to your visit")
	r.saves("partner", "/partner/activities/"+a+"/start", nil)
	r.saves("partner", "/activities/"+a+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
	r.saves("partner", "/edtech/programs/visits/"+a+"/devices", f("none", "on"))
	answers := handIn(r.day(0), programAnswers["eit"])
	r.refuses("partner", "/partner/activities/"+a+"/submit", answers, "Fill this in: trained teachers you saw teach")
	answers["p_observed"], answers["p_applying"], answers["p_lesson"] = "5", "2", "English, P6"
	r.saves("partner", "/partner/activities/"+a+"/submit", answers)
	if seen := r.drawer("ia", "/ia/partner-evidence/"+a+"/complete"); !strings.Contains(seen, "English, P6") {
		t.Errorf("Impact Assessment does not see the follow-up: %s", seen)
	}
	r.lacks("pc", followPath, "Seen "+r.today.Format("2 Jan 2006"))
	r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", "TS-9980001"))
	r.shows("pc", followPath, "Seen, to be recorded", r.partnerName)
	if n := r.counted("EDTECH_INTEGRATION"); n != 1 {
		t.Errorf("the partner's verified training counts %d schools", n)
	}
	if got := r.valueOf("pc", "/edtech/schools/"+school+"/observe?visit="+a, "observed"); got != "5" {
		t.Errorf("the observation starts from %q", got)
	}
}

// A client school outside the sample is not followed up; a student project
// answers for the Innovation program.
func TestStudentProjectsAndTheSampleOfClientSchools(t *testing.T) {
	r := startAllPartnerWork(t)
	school, client := r.mine[0], r.mine[1]
	r.typed(school, "core")
	r.typed(client, "client")
	project := "/edtech/schools/" + school + "/project"
	p := f("on", r.day(0), "title", "Rain gauge", "kind", "environment", "stage", "building")
	r.joined("eic", school)
	r.refuses("pc", project, p, "no verified training")
	r.made("in_school_training", "ia_verified", school, r.project["eic"], "", r.day(-80))
	r.shows("pc", followPath, "Is there a student project under way?")
	r.refuses("cceo", project, p, "not open to you")
	r.saves("pc", project, p)
	id := r.text(`SELECT id::text FROM edtech.project_look WHERE school_id = $1`, school)
	r.refuses("pc", "/edtech/projects/"+id+"/confirm", nil, "not open to you")
	r.saves("ia", "/edtech/projects/"+id+"/return", f("note", "The stage is wrong"))
	r.shows("pc", followPath, "Is there a student project under way?")
	p["stage"] = "exhibited"
	r.saves("pc", "/edtech/projects/"+id+"/correct", p)
	r.saves("ia", "/edtech/projects/"+id+"/confirm", nil)
	r.shows("pc", "/edtech/programs?tab=eic", "Followed up")

	r.trained("eft", client, 100)
	r.exec(`INSERT INTO edtech.rule (code, is_on, amount, set_by, set_at) VALUES ('sample', true, 0, $1, now()) ON CONFLICT (code) DO UPDATE SET amount = 0`, r.ids["pc"])
	r.shows("pc", "/edtech/programs?tab=eft", "Not needed", "not among the client schools")
	r.lacks("pc", followPath, "Can teachers use the basics?")
	r.exec(`UPDATE edtech.rule SET amount = 100 WHERE code = 'sample'`)
	r.shows("pc", "/edtech/programs?tab=eft", "Late, by")
}

// The coordinator says once a month where online learning was in use. No
// learner has an account: a school's learners are its enrollment.
func TestAMonthOfOnlineLearningIsSaidAndConfirmed(t *testing.T) {
	r := startAllPartnerWork(t)
	in := r.joined("olp", r.mine[:3]...)
	for i, s := range r.mine[:3] {
		r.made("in_school_training", "ia_verified", s, r.project["olp"], "", r.day(-80))
		r.exec(`UPDATE school SET enrollment = $2 WHERE id = $1`, s, 4100+i)
	}
	first := time.Date(r.today.Year(), r.today.Month(), 1, 0, 0, 0, 0, time.UTC)
	last, before := first.AddDate(0, -1, 0), first.AddDate(0, -2, 0)
	at := func(m time.Time) string { return "/edtech/programs/online/month?month=" + m.Format("2006-01") }
	const page = "/edtech/programs?tab=olp"
	r.shows("pc", page, "Not entered", "Use of online learning", last.Format("January 2006"), "Learners reached", "12,303")
	r.waits("pc", "Say which schools used online learning")
	form := map[string]string{"used_" + in[0]: "yes", "used_" + in[1]: "no"}
	for _, who := range []string{"cceo", "ia", "pl", "retl", "partner"} {
		r.refuses(who, at(last), form, "not open to you")
	}
	r.refuses("pc", at(last), map[string]string{}, "Fill in at least one school")
	r.refuses("pc", at(last), f("used_"+in[0], "often"), "Choose from the list")
	d := r.drawer("pc", at(last))
	for _, w := range []string{"Registered", "Activated", "Active learners", "accounts"} {
		if strings.Contains(d, w) {
			t.Errorf("the form asks for %q", w)
		}
	}
	if !strings.Contains(d, "Enrollment 4,100") {
		t.Error("the form does not show the enrollment")
	}
	r.saves("pc", at(last), form) // nothing need be attached
	r.counts("standing", "entered,pending", `SELECT string_agg(status, ',' ORDER BY status) FROM edtech.online_use`)
	r.counts("learners", "4100", `SELECT learners::text FROM edtech.online_use WHERE used`)
	r.told("ia", "Online learning to confirm")
	r.shows("pc", page, "Partly entered", "In use", "Not in use", "Not entered", "4,100")
	r.refuses("pc", at(last), f("used_"+in[0], "", "used_"+in[1], "no"), "but not emptied")

	// A month past keeps the enrollment it was entered with.
	r.exec(`UPDATE school SET enrollment = 9000 WHERE id = $1`, r.mine[0])
	form["report"] = r.attach("pc", "november.pdf")
	r.saves("pc", at(last), form)
	r.counts("learners then", "4100", `SELECT learners::text FROM edtech.online_use WHERE used`)
	report := "/edtech/files/online/" + r.project["olp"] + "_" + last.Format("2006-01")
	if code, _ := r.download("ia", report); code != http.StatusOK {
		t.Errorf("Impact Assessment opens what was attached: %d", code)
	}
	if code, _ := r.download("cceo", report); code == http.StatusOK {
		t.Error("a CCEO opens what was attached")
	}

	confirm := "/edtech/programs/online/confirm?month=" + last.Format("2006-01")
	id := r.text(`SELECT id::text FROM edtech.online_use WHERE status = 'pending'`)
	r.refuses("pc", confirm, f("which", id), "not open to you")
	r.saves("ia", "/edtech/online/"+id+"/return", f("note", "The head teacher says it stopped"))
	r.waits("pc", "Correct a returned record")
	form["report"] = ""
	r.saves("pc", at(last), form) // said again, so it goes back
	r.shows("ia", page, "Confirm schools")
	r.saves("ia", confirm, f("which", id))
	r.counts("confirmed", "confirmed", `SELECT status FROM edtech.online_use WHERE id = $1::uuid`, id)
	r.shows("pc", page, "Followed up", "Impact Assessment confirms a school once a year")

	// A second month of the year needs nobody, and makes the use regular.
	r.saves("pc", at(before), map[string]string{"used_" + in[0]: "yes", "used_" + in[1]: "no"})
	r.shows("pc", page, "In regular use")
	if d := r.drawer("pc", at(last)); !strings.Contains(d, before.Format("January")+": in use") {
		t.Error("the month before does not stand beside the school")
	}
	// The school not used for sixty days is on the coordinator's list; the one
	// never entered is not, since nobody knows.
	r.waits("pc", "Ask why online learning stopped", "1 school without use")

	// Changing a confirmed month takes the confirmation away.
	form["used_"+in[0]] = "no"
	r.saves("pc", at(last), form)
	r.counts("nothing confirmed now", "0", `SELECT count(*)::text FROM edtech.online_use WHERE status = 'confirmed'`)
}

// The learning platform's number counts schools that use it, not trainings.
func TestTheLearningPlatformCountsUseAndNotTraining(t *testing.T) {
	r := startAllPartnerWork(t)
	r.taughtAt(r.mine[0], "LEARNER_CENTERED_APPROACHES", r.day(-5), "ia_verified")
	in := r.joined("olp", r.mine[1])
	form := map[string]string{"used_" + in[0]: "yes"}
	count := func() int { return r.counted("LEARNING_PLATFORM") }
	if n := count(); n != 0 {
		t.Errorf("a training counts: %d", n)
	}
	r.saves("pc", "/edtech/programs/online/month", form)
	if n := count(); n != 0 {
		t.Errorf("an unconfirmed month counts: %d", n)
	}
	r.saves("ia", "/edtech/online/"+r.text(`SELECT id::text FROM edtech.online_use`)+"/confirm", nil)
	if n := count(); n != 1 {
		t.Errorf("a confirmed month: %d", n)
	}
}

// The week's follow-ups are said once a week.
func TestTheWeeksFollowUpsAreSaidOnce(t *testing.T) {
	r := startPartnerWork(t)
	r.typed(r.mine[0], "core")
	r.trained("eft", r.mine[0], 95)
	pooled := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: mustNairobi(t)}
	const title = "Follow-ups this week"
	r.exec(`DELETE FROM notification WHERE title = $1`, title)
	t.Cleanup(func() { r.exec(`DELETE FROM notification WHERE title = $1`, title) })
	said := func(want string) {
		t.Helper()
		for range 2 {
			if err := edtech.Sweep(r.ctx, pooled); err != nil {
				t.Fatal(err)
			}
		}
		r.counts("told", want, `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = $2`, r.ids["pc"], title)
	}
	said("1")
	r.exec(`UPDATE edtech.weekly_list SET week = week - 7`)
	said("2")
	r.counts("what it says", "true", `SELECT bool_and(body LIKE '1 trained school needs a follow-up%and 1 of them is late%')::text FROM notification WHERE title = $1`, title)
}
