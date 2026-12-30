//go:build integration

package integration

import (
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
)

// clearPartnerWork takes away what partners did for the programs: the
// activities, and whatever names one.
const clearPartnerWork = `DO $$ DECLARE made varchar[]; acts varchar[]; bills varchar[]; x record; BEGIN
 made := ARRAY(SELECT id FROM project WHERE code LIKE 'EDTECH-%');
 acts := ARRAY(SELECT scheduled_activity_id FROM partner_assignment WHERE project_id = ANY(made) AND scheduled_activity_id IS NOT NULL UNION SELECT id FROM activity WHERE project_id = ANY(made));
 bills := ARRAY(SELECT invoice_id FROM partner_invoice_item WHERE activity_id = ANY(acts));
 UPDATE partner_assignment SET scheduled_activity_id = NULL, replaces_assignment_id = NULL WHERE project_id = ANY(made);
 DELETE FROM partner_assignment_withdrawal WHERE assignment_id IN (SELECT id FROM partner_assignment WHERE project_id = ANY(made));
 DELETE FROM partner_assignment WHERE project_id = ANY(made);
 DELETE FROM partner_invoice_item WHERE activity_id = ANY(acts);
 FOR x IN SELECT k.conrelid::regclass AS t, a.attname AS c FROM pg_constraint k JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = k.conkey[1] WHERE k.contype = 'f' AND k.confrelid = 'activity'::regclass AND k.conrelid <> 'activity'::regclass LOOP
  EXECUTE format('DELETE FROM %s WHERE %I = ANY($1)', x.t, x.c) USING acts;
 END LOOP;
 DELETE FROM partner_invoice WHERE id = ANY(bills);
 DELETE FROM activity WHERE id = ANY(acts);
END $$`

type partnering struct {
	*enrolling
	// partner is the organisation of the login r.tokens["partner"], and
	// other another one, with its name.
	partner, partnerName, other, otherName string
}

func startPartnerWork(t *testing.T) *partnering {
	r := &partnering{enrolling: startPrograms(t)}
	t.Cleanup(func() { r.exec(clearPartnerWork) })
	borrowAccount(t, "partner@edify.org")
	r.ids["partner"] = r.text(`SELECT id FROM "user" WHERE email = 'partner@edify.org'`)
	r.tokens["partner"] = token(t, r.ids["partner"], r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids["partner"]), time.Hour)
	r.partner = r.text(`SELECT id FROM partner WHERE user_id = $1`, r.ids["partner"])
	r.partnerName = r.text(`SELECT name FROM partner WHERE id = $1`, r.partner)
	r.other = r.text(`SELECT id FROM partner WHERE name = 'World Reader'`)
	r.otherName = "World Reader"
	return r
}

// joined puts schools in a program and answers their enrolments.
func (r *partnering) joined(program string, schools ...string) []string {
	r.t.Helper()
	r.saves("pc", addPath+"?school_ids="+strings.Join(schools, ","), f("programs", r.project[program], "reason", "asked"))
	out := make([]string, len(schools))
	for i, s := range schools {
		out[i] = r.member(program, s)
	}
	return out
}

func (r *partnering) member(program, school string) string {
	r.t.Helper()
	return r.text(`SELECT id FROM project_school_assignment WHERE project_id = $1 AND school_id = $2`, r.project[program], school)
}

func assignTo(partner, work string, members []string, more ...string) (string, map[string]string) {
	list := strings.Join(members, ",")
	return "/edtech/programs/assign?assignments=" + list, f(append([]string{"schools", list, "partner", partner, "work", work, "how", "in_person", "quarter", fyNow() + "-" + quarterNow()}, more...)...)
}

func fyNow() string { return time.Now().UTC().Add(3*time.Hour).AddDate(0, 3, 0).Format("2006") }

func quarterNow() string {
	return string(rune('1' + (int(time.Now().UTC().Add(3*time.Hour).Month())+2)%12/3))
}

func (r *partnering) handOver(program, school string) string {
	r.t.Helper()
	return r.text(`SELECT id FROM partner_assignment WHERE project_id = $1 AND school_id = $2 ORDER BY created_at DESC LIMIT 1`, r.project[program], school)
}

func hasField(d *screensv1.PageDrawer, name string) bool {
	for _, i := range d.GetItems() {
		if i.GetField().GetName() == name {
			return true
		}
	}
	return false
}

// A full partner stops the save, and the coordinator lifts the limit in the
// same drawer with a reason that is kept.
func TestAFullPartnerStopsTheAssignmentUntilItsLimitIsRaised(t *testing.T) {
	r := startPartnerWork(t)
	in := r.joined("eft", r.mine[:5]...)
	r.saves("pc", "/edtech/programs/partners/limit", f("project", r.project["eft"], "partners", r.partner, "fy", fyNow(), "most", "2"))
	r.refuses("cceo", "/edtech/programs/partners/limit", nil, "not open to you")

	path, form := assignTo(r.partner, "training", in[:2], "follow_ups", "2", "evidence", "A photo of the class", "instructions", "Call the head teacher first")
	r.refuses("cceo", path, form, "not open to you")
	r.refuses("ia", path, form, "not open to you")
	r.refuses("partner", path, form, "")
	before := r.text(`SELECT now()::text`)
	r.saves("pc", path, form)
	r.counts("hand-overs", "2", `SELECT count(*)::text FROM partner_assignment WHERE project_id = $1 AND partner_id = $2 AND status = 'pending_scheduling' AND purpose_of_visit = 'in_school_training' AND training_course_id IS NOT NULL`, r.project["eft"], r.partner)
	r.counts("what they ask", "2", `SELECT count(*)::text FROM edtech.assignment WHERE project_id = $1 AND work = 'training' AND follow_ups = 2 AND NOT online`, r.project["eft"])
	r.told("partner", "Schools assigned to you")
	r.counts("one message for the batch", "1", `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = 'Schools assigned to you' AND created_at > $2::text::timestamptz`, r.ids["partner"], before)

	path, form = assignTo(r.partner, "training", in[2:4])
	full := r.send("pc", path, form)
	if full.GetSaved() || !strings.Contains(full.GetError(), "has 2 of 2 schools, and this adds 2") || !hasField(full.GetDrawer(), "raise") || !hasField(full.GetDrawer(), "why") {
		t.Fatalf("a full partner: %v %q %v", full.GetSaved(), full.GetError(), full.GetDrawer())
	}
	form["raise"], form["why"] = "3", "They hired two trainers"
	r.refuses("pc", path, form, "Raise the limit to 4 or more")
	form["raise"], form["why"] = "4", ""
	r.refuses("pc", path, form, "say why")
	form["why"] = "They hired two trainers"
	r.saves("pc", path, form)
	r.counts("the raise is kept", "2 4 They hired two trainers", `SELECT before || ' ' || after || ' ' || why FROM edtech.partner_raise WHERE project_id = $1 AND why <> ''`, r.project["eft"])

	// Every other way of handing a school over meets the same stop.
	r.refuses("pc", "/projects/planning/bulk-partner?assignments="+in[4], f("assignments", in[4], "partner_id", r.partner, "purpose_of_visit", "training_follow_up"), "is full in")
	// A school the partner has already needs no new place, but the same
	// training is not given to two partners.
	path, form = assignTo(r.other, "training", in[:1])
	r.refuses("pc", path, form, "with a partner already")
	path, form = assignTo(r.other, "observe", in[4:])
	r.refuses("pc", path, form, "nothing to follow up")
	path, form = assignTo(r.other, "check", in[4:], "how", "online")
	r.refuses("pc", path, form, "Only a training can be given online")
	path, form = assignTo(r.other, "check", in[4:])
	r.saves("pc", path, form)
	r.counts("an equipment visit", "equipment_visit school_visit", `SELECT purpose_of_visit || ' ' || expected_activity_type FROM partner_assignment WHERE id = $1`, r.handOver("eft", r.mine[4]))

	r.shows("pc", "/edtech/programs?tab=limits", "Partners in FY", r.partnerName, "Full", "Changes to partner limits", "They hired two trainers")
	r.lacks("cceo", "/edtech/programs?tab=limits", "Partners in FY")
	r.shows("pc", "/edtech/programs?tab=eft", r.partnerName+" sets the day", "Take it back")
}

func startAllPartnerWork(t *testing.T) *partnering {
	r := startPartnerWork(t)
	made := []string{}
	for _, code := range []string{"eic", "olp"} {
		r.saves("pc", "/edtech/programs/new", f("code", code))
		r.project[code] = r.text(`SELECT project_id FROM edtech.program WHERE code = $1 AND ended_at IS NULL`, code)
		made = append(made, r.project[code])
	}
	t.Cleanup(func() {
		r.exec(clearPartnerWork)
		r.exec(clearPrograms)
		r.exec(`DELETE FROM activity_project_mapping WHERE project_id = ANY($1)`, made)
		r.exec(`DELETE FROM project WHERE id = ANY($1)`, made)
	})
	r.ids["accountant"] = r.text(`SELECT id FROM "user" WHERE email = 'accountant@edify.org'`)
	borrowAccount(t, "accountant@edify.org")
	r.tokens["accountant"] = token(t, r.ids["accountant"], "Accountant", time.Hour)
	return r
}

// dated has the partner set today for a school, and gives the activity back.
func (r *partnering) dated(program, school string) string {
	r.t.Helper()
	id := r.handOver(program, school)
	name := r.text(`SELECT name FROM "user" WHERE id = $1`, r.ids["partner"])
	// Today when it is open; on a public holiday the next open day, then as if
	// that day had come.
	on := openDay(r.today).Format(time.DateOnly)
	r.saves("partner", "/partner/assignments/"+id+"/schedule-drawer", f("scheduled_date", on, "delivery_contact_name", name))
	if on != r.day(0) {
		r.exec(`UPDATE activity SET planned_date = $2::date, scheduled_date = $2::date WHERE id = (SELECT scheduled_activity_id FROM partner_assignment WHERE id = $1)`, id, r.day(0))
	}
	return r.text(`SELECT scheduled_activity_id FROM partner_assignment WHERE id = $1`, id)
}

var programAnswers = map[string]map[string]string{
	"eft": f("p_teachers", "20", "p_modules", "Files and folders", "p_skills", "Typing a lesson plan", "p_reached", "7"),
	"eit": f("p_teachers", "20", "p_subjects", "Science, P5", "p_technology", "Projector", "p_used", "6"),
	"eic": f("p_teachers", "20", "p_skills", "Scratch", "p_mentor", "Sarah K.", "p_project", "Rain gauge", "p_kind", "environment", "p_stage", "building"),
	"olp": f("p_teachers", "20", "p_started", "8", "p_technical", "Slow internet"),
}

func handIn(day string, more map[string]string) map[string]string {
	out := f("actual_delivery_date", day, "teachers_attended", "10", "leaders_attended", "1", "other_participants", "0", "actual_outcome", "Done", "actual_observations", "Power went off once", "follow_up_note", "Visit again in March")
	for k, v := range more {
		out[k] = v
	}
	return out
}

// One school goes from added to paid, for each program.
func TestASchoolGoesFromAddedToPaidInEachEdTechProgram(t *testing.T) {
	r := startAllPartnerWork(t)
	done := []string{}
	for i, code := range []string{"eft", "eit", "eic", "olp"} {
		school := r.mine[i]
		r.saves("cceo", addPath+"?school_ids="+school, f("programs", r.project[code], "reason", "asked"))
		r.saves("pc", "/edtech/programs/accept?ids="+r.waiting(code, school), nil)
		path, form := assignTo(r.partner, "training", []string{r.member(code, school)}, "evidence", "Photo of the class", "instructions", "Bring the kit")
		r.saves("pc", path, form)
		r.shows("partner", "/partner/assigned-schools", "EdTech program schools", kindTitles[code], "In-school Training", "Your EdTech programs in FY")

		a := r.dated(code, school)
		work := "/partner/activities/" + a
		r.refuses("partner", "/edtech/programs/visits/"+a+"/devices", nil, "after the activity has started")
		r.saves("partner", work+"/start", nil)
		r.shows("partner", work+"/evidence", "What the program asks", "Photo of the class", "Bring the kit", "Record the devices", "Not recorded yet")
		r.saves("partner", "/activities/"+a+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
		answers := handIn(r.day(0), programAnswers[code])
		r.refuses("partner", work+"/submit", handIn(r.day(0), nil), "Fill this in: teachers at the school")
		r.refuses("partner", work+"/submit", answers, "Record the devices you found")
		r.refuses("pc", "/edtech/programs/visits/"+a+"/devices", nil, "not open to you")
		r.saves("partner", "/edtech/programs/visits/"+a+"/devices", f("more", "laptop", "found_more", "12", "working_more", "10", "in_use_more", "8", "damaged_more", "2"))
		r.saves("partner", work+"/submit", answers)
		r.refuses("partner", "/edtech/programs/visits/"+a+"/devices", nil, "before it is submitted")

		review := r.drawer("ia", "/ia/partner-evidence/"+a+"/complete")
		for _, want := range []string{kindTitles[code], "Teachers at the school, in all", "Laptops", "12 found, 10 working, 8 in use"} {
			if !strings.Contains(review, want) {
				t.Errorf("%s: Impact Assessment does not see %q in %s", code, want, review)
			}
		}
		r.shows("ia", "/edtech/schools/"+school, "Devices partners found", "Waiting for Impact Assessment")
		r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", "TS-99"+string(rune('0'+i))+"0001"))
		r.counts("confirmed with the work", "confirmed confirmed ia_verified", `SELECT w.status || ' ' || d.status || ' ' || a.status FROM activity a JOIN edtech.answer w ON w.activity_id = a.id JOIN edtech.device_report d ON d.activity_id = a.id WHERE a.id = $1`, a)
		r.shows("pc", "/edtech/programs?tab="+code, "Verified")
		done = append(done, a)
	}
	// The partner's one invoice for them, confirmed and paid.
	r.saves("partner", "/partner/invoices/new?period_kind=month&instalment=clearance&anchor="+r.day(0), f("period_kind", "month", "instalment", "clearance", "anchor", r.day(0), "invoice_file", r.stage("partner", "invoice.pdf", "document")))
	invoice := r.text(`SELECT DISTINCT i.invoice_id FROM partner_invoice_item i WHERE i.activity_id = $1`, done[0])
	r.counts("activities on the invoice", "4", `SELECT count(*)::text FROM partner_invoice_item WHERE invoice_id = $1 AND activity_id = ANY($2)`, invoice, done)
	r.saves("pl", "/fund-approvals/invoices/"+invoice+"/confirm", nil)
	r.saves("accountant", "/accounts/partner-invoices/"+invoice+"/pay", f("payment_method", "Bank Transfer", "payment_reference", "TT-1"))
	r.counts("paid", "4", `SELECT count(DISTINCT activity_id)::text FROM partner_payment WHERE activity_id = ANY($1) AND payment_type = 'clearance' AND amount_paid > 0`, done)
}

var kindTitles = map[string]string{"eft": "EdTech Foundation Training", "eit": "EdTech Integration Training", "eic": "Innovation Competition and Skills", "olp": "Online Learning Platform"}

// drawer is a drawer's own words.
func (r *partnering) drawer(who, path string) string {
	r.t.Helper()
	answer, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: path}, r.tokens[who]))
	if err != nil {
		r.t.Fatalf("%s %s: %v", who, path, err)
	}
	if no := answer.Msg.GetRefusal(); no != "" {
		return "refused: " + no
	}
	return protojson.Format(answer.Msg)
}

// started has a school assigned, dated and started, its form uploaded.
func (r *partnering) started(program, school string) string {
	r.t.Helper()
	path, form := assignTo(r.partner, "training", []string{r.member(program, school)})
	r.saves("pc", path, form)
	a := r.dated(program, school)
	r.saves("partner", "/partner/activities/"+a+"/start", nil)
	r.saves("partner", "/activities/"+a+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
	return a
}

// The loan's own devices come first, a different count is said to Impact
// Assessment, and a return opens the answers and the count again.
func TestImpactAssessmentSeesTheDevicesThatDifferAndWhatLooksWrong(t *testing.T) {
	r := startPartnerWork(t)
	school := r.mine[0]
	r.joined("eft", school)
	r.shows("ia", "/edtech/schools/"+school, "Not reported. No partner has counted the devices here yet.")
	for _, x := range [][3]string{{"tablet", "20", "loan"}, {"projector", "1", "school"}} {
		r.saves("pc", "/edtech/schools/"+school+"/equip", f("asset", x[0], "quantity", x[1], "on", r.day(-9), "funding", x[2], "reference", "DN-"+x[1]))
		r.saves("ia", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment WHERE asset_type = $1`, x[0])+"/confirm", nil)
	}
	a := r.started("eft", school)
	devices := "/edtech/programs/visits/" + a + "/devices"
	form := r.drawer("partner", devices)
	loan, own := strings.Index(form, "on the loan (the records say 20)"), strings.Index(form, "Projectors (the records say 1)")
	if loan < 0 || own < loan {
		t.Fatalf("the loan's devices do not come first: %s", form)
	}
	count := f("found_tablet_loan", "15", "working_tablet_loan", "14", "in_use_tablet_loan", "10", "damaged_tablet_loan", "1", "found_projector", "1", "working_projector", "1", "in_use_projector", "1", "damaged_projector", "0")
	with := func(name, value string) map[string]string {
		out := f(name, value)
		for k, v := range count {
			if k != name {
				out[k] = v
			}
		}
		return out
	}
	r.refuses("partner", devices, with("working_tablet_loan", "16"), "16 work, but only 15 are there")
	r.refuses("partner", devices, with("in_use_tablet_loan", "15"), "15 are in use, but only 14 work")
	r.refuses("partner", devices, with("damaged_tablet_loan", "0"), "the records say 20 and you found 15")
	count["damaged_tablet_loan"] = "6"
	r.refuses("partner", devices, with("none", "on"), "said there are none")
	r.saves("partner", devices, count)
	more := with("more", "laptop")
	more["found_more"], more["working_more"], more["in_use_more"], more["damaged_more"] = "3", "3", "3", "0"
	r.saves("partner", devices, more)
	r.counts("lines", "3", `SELECT count(*)::text FROM edtech.device_report WHERE activity_id = $1 AND status = 'draft'`, a)

	answers := handIn(r.day(0), programAnswers["eft"])
	answers["p_reached"] = "11"
	r.refuses("partner", "/partner/activities/"+a+"/submit", answers, "11 teachers reached the level expected, but 10 attended")
	answers["p_reached"], answers["p_teachers"] = "7", "8"
	r.saves("partner", "/partner/activities/"+a+"/submit", answers)

	for _, want := range []string{"Look at this first", "10 teachers attended, but the school has 8.", "the records say 20, the partner found 15"} {
		if got := r.drawer("ia", "/ia/partner-evidence/"+a+"/complete"); !strings.Contains(got, want) {
			t.Errorf("Impact Assessment does not see %q: %s", want, got)
		}
	}
	r.shows("ia", "/ia/partner-evidence", "Look at first", "10 teachers attended, but the school has 8.")
	r.shows("pc", "/edtech/programs?tab=eft", "Partners' work to look at", "10 teachers attended")
	r.saves("ia", "/ia/partner-evidence/"+a+"/return", f("reason", "Counts", "correction_fields", "teachers", "instruction", "Count the teachers again"))
	r.counts("returned with the work", "returned 3", `SELECT w.status || ' ' || count(d.*) FROM edtech.answer w JOIN edtech.device_report d ON d.activity_id = w.activity_id AND d.status = 'returned' WHERE w.activity_id = $1 GROUP BY w.status`, a)
	if got := r.drawer("partner", "/partner/activities/"+a+"/submit"); !strings.Contains(got, "Files and folders") {
		t.Errorf("the answers are asked for again: %s", got)
	}
	answers["p_teachers"] = "20"
	r.saves("partner", "/partner/activities/"+a+"/submit", answers)
	r.lacks("ia", "/ia/partner-evidence", "Look at first")
	r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", "TS-9950001"))
	r.counts("the records are left as they were", "20", `SELECT quantity::text FROM impact_edtech_deployment WHERE asset_type = 'tablet'`)
	r.shows("pc", "/edtech/schools/"+school, "Confirmed", "Tablets, on the loan")

	// The same training a second time, and by somebody not on the team.
	b := r.started("eft", school)
	r.exec(`UPDATE activity SET delivery_contact_name = 'A Stranger' WHERE id = $1`, b)
	// What the first visit found beside the records is asked for too.
	r.refuses("partner", "/edtech/programs/visits/"+b+"/devices", count, "Fill this in")
	for name, n := range map[string]string{"found_laptop": "3", "working_laptop": "3", "in_use_laptop": "0", "damaged_laptop": "0"} {
		count[name] = n
	}
	r.saves("partner", "/edtech/programs/visits/"+b+"/devices", count)
	r.saves("partner", "/partner/activities/"+b+"/submit", answers)
	r.shows("ia", "/ia/partner-evidence", "The same training was given at this school already", "A Stranger did this and is not on the partner's team.")
}

// Online training needs no device count and costs nothing.
func TestTrainingAPartnerGivesOnlineIsFree(t *testing.T) {
	r := startPartnerWork(t)
	in := r.joined("eft", r.mine[0])
	path, form := assignTo(r.partner, "training", in, "how", "online")
	r.saves("pc", path, form)
	if got := r.drawer("partner", "/partner/assignments/"+r.handOver("eft", r.mine[0])+"/schedule-drawer"); !strings.Contains(got, "nothing is paid for it") {
		t.Errorf("the partner is not told it is free: %s", got)
	}
	a := r.dated("eft", r.mine[0])
	r.counts("mode and cost", "online 0", `SELECT programme_delivery_mode || ' ' || COALESCE(est_cost_cents, 0) FROM activity WHERE id = $1`, a)
	r.saves("partner", "/partner/activities/"+a+"/start", nil)
	r.saves("partner", "/activities/"+a+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
	r.refuses("partner", "/edtech/programs/visits/"+a+"/devices", nil, "This training is online")
	r.saves("partner", "/partner/activities/"+a+"/submit", handIn(r.day(0), programAnswers["eft"]))
	r.exec(`DELETE FROM notification WHERE title IN ('Partner balance ready to clear', 'Work verified — awaiting payment')`)
	r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", "TS-9960001"))
	r.counts("money messages", "0", `SELECT count(*)::text FROM notification WHERE title IN ('Partner balance ready to clear', 'Work verified — awaiting payment')`)
}

// A school comes back from a partner: returned by it, or taken back by the
// coordinator when a member of staff asks.
func TestASchoolComesBackFromAPartner(t *testing.T) {
	r := startPartnerWork(t)
	r.saves("pc", "/edtech/programs/partners/limit", f("project", r.project["eft"], "partners", r.partner, "fy", fyNow(), "most", "3"))
	r.add("cceo", "eft", strings.Join(r.mine[:4], ","))
	in, asks := make([]string, 4), make([]string, 4)
	for i := range in {
		asks[i] = r.waiting("eft", r.mine[i])
	}
	r.saves("pc", "/edtech/programs/accept?ids="+strings.Join(asks, ","), nil)
	for i := range in {
		in[i] = r.member("eft", r.mine[i])
	}
	path, form := assignTo(r.partner, "training", in[:3])
	r.saves("pc", path, form)

	first := r.handOver("eft", r.mine[0])
	r.saves("partner", "/partner/assignments/"+first+"/return-drawer", f("reason_category", r.text(`SELECT 'capacity'`), "reason", "Our trainers are all away this month"))
	r.told("pc", "A partner returned an assignment")
	r.told("cceo", "A partner returned a school")
	r.shows("cceo", "/edtech/programs?tab=eft", "Our trainers are all away this month")
	path, form = assignTo(r.partner, "training", in[3:])
	r.saves("pc", path, form) // the returned school gave its place back

	ask := "/edtech/programs/members/" + in[1] + "/ask-back"
	r.refuses("ia", ask, f("why", "x"), "not open to you")
	r.saves("cceo", ask, f("why", "The school changed its mind"))
	r.told("pc", "A school is asked back from a partner")
	r.refuses("cceo", ask, f("why", "Again"), "asked")
	r.refuses("cceo", "/edtech/programs/members/"+in[1]+"/take-back", f("then", "keep", "why", "x"), "not open to you")
	r.shows("pc", "/edtech/programs?tab=limits", "Schools asked back from a partner", "The school changed its mind")
	r.saves("pc", "/edtech/programs/members/"+in[1]+"/take-back", f("then", "keep", "why", "As asked"))
	r.told("cceo", "A school was taken back from a partner")
	r.counts("closed", "done", `SELECT status FROM edtech.take_back WHERE school_id = $1`, r.mine[1])

	r.saves("cceo", "/edtech/programs/members/"+in[2]+"/ask-back", f("why", "Too early"))
	r.saves("pc", "/edtech/programs/back/"+r.text(`SELECT id::text FROM edtech.take_back WHERE status = 'open'`)+"/decline", f("note", "The partner goes there on Monday"))
	r.told("cceo", "A school stays with its partner")
	r.dated("eft", r.mine[2])
	r.refuses("pc", "/edtech/programs/members/"+in[2]+"/take-back", f("then", "keep", "why", "Too late"), "")
}

// A school left without a day is asked for after two weeks, and said to the
// coordinator a week later; each once.
func TestAPartnerThatSetsNoDayIsRemindedThenTheCoordinatorTold(t *testing.T) {
	r := startPartnerWork(t)
	in := r.joined("eft", r.mine[:2]...)
	path, form := assignTo(r.partner, "training", in)
	r.saves("pc", path, form)
	pooled := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: mustNairobi(t)}
	said := func(when, partner, pc string) {
		t.Helper()
		for range 2 {
			if err := edtech.Sweep(r.ctx, pooled); err != nil {
				t.Fatal(err)
			}
		}
		r.counts(when+", the partner", partner, `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = 'Set a day, or return the school'`, r.ids["partner"])
		r.counts(when+", the coordinator", pc, `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = 'Partners have set no day'`, r.ids["pc"])
	}
	t.Cleanup(func() {
		r.exec(`DELETE FROM notification WHERE title IN ('Set a day, or return the school', 'Partners have set no day')`)
	})
	r.exec(`DELETE FROM notification WHERE title IN ('Set a day, or return the school', 'Partners have set no day')`)
	said("at first", "0", "0")
	r.exec(`UPDATE partner_assignment SET created_at = now() - interval '16 days' WHERE project_id = $1`, r.project["eft"])
	// One was handed over on another page and has no line of its own.
	r.exec(`DELETE FROM edtech.assignment WHERE assignment_id = $1`, r.handOver("eft", r.mine[0]))
	said("after two weeks", "1", "0")
	r.exec(`UPDATE edtech.assignment SET partner_told_at = now() - interval '9 days'`)
	said("a week later", "1", "1")
}

// Two saves for a partner's last place: one of them is stopped.
func TestTwoSavesDoNotTakeAPartnersLastPlace(t *testing.T) {
	r := startPartnerWork(t)
	in := r.joined("eft", r.mine[:8]...)
	r.saves("pc", "/edtech/programs/partners/limit", f("project", r.project["eft"], "partners", r.partner, "fy", fyNow(), "most", "1"))
	var wait sync.WaitGroup
	for i := range in {
		wait.Go(func() {
			path, form := assignTo(r.partner, "training", in[i:i+1])
			if i%2 == 1 {
				path, form = "/projects/planning/bulk-partner?assignments="+in[i], f("assignments", in[i], "partner_id", r.partner, "purpose_of_visit", "in_school_training", "training_course_id", r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'EDTECH_FOUNDATIONS'`))
			}
			r.send("pc", path, form)
		})
	}
	wait.Wait()
	r.counts("schools held", "1", `SELECT count(*)::text FROM partner_assignment WHERE project_id = $1`, r.project["eft"])
}

// Follow-ups and equipment visits ask their own questions, and another
// partner never reaches the work.
func TestFollowUpsAndEquipmentVisitsAskTheirOwnQuestions(t *testing.T) {
	r := startPartnerWork(t)
	school := r.mine[0]
	r.joined("eit", school)
	other := r.text(`SELECT u.id FROM "user" u JOIN partner p ON p.user_id = u.id WHERE p.id <> $1 LIMIT 1`, r.partner)
	r.ids["another"], r.tokens["another"] = other, token(t, other, "PartnerAdmin", time.Hour)
	none := f("none", "on")
	a := r.started("eit", school)
	r.refuses("another", "/edtech/programs/visits/"+a+"/devices", none, "not open to you")
	r.saves("partner", "/edtech/programs/visits/"+a+"/devices", none)
	r.saves("partner", "/partner/activities/"+a+"/submit", handIn(r.day(0), programAnswers["eit"]))
	r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", "TS-9970001"))
	for i, x := range []struct {
		work, id string
		answers  map[string]string
		shows    []string
	}{
		{"observe", "SV-9970002", f("p_observed", "4", "p_applying", "3", "p_lesson", "Science, P5", "p_changed", "Lessons use pictures", "p_skills", "Slides", "p_devices", "Projector", "p_hours", "4.5", "p_support", "A spare lamp"), []string{"Hours a week the devices are used", "4.5"}},
		{"install", "SV-9970003", f("p_done", "Put up two solar panels"), []string{"What was done", "Put up two solar panels"}},
	} {
		path, form := assignTo(r.partner, x.work, []string{r.member("eit", school)})
		r.saves("pc", path, form)
		b := r.dated("eit", school)
		r.saves("partner", "/partner/activities/"+b+"/start", nil)
		r.saves("partner", "/activities/"+b+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
		r.saves("partner", "/edtech/programs/visits/"+b+"/devices", none)
		if i == 0 {
			r.refuses("partner", "/partner/activities/"+b+"/submit", handIn(r.day(0), nil), "Fill this in: trained teachers you saw teach")
		}
		r.saves("partner", "/partner/activities/"+b+"/submit", handIn(r.day(0), x.answers))
		seen := r.drawer("ia", "/ia/partner-evidence/"+b+"/complete")
		for _, want := range append(x.shows, "The school has none.") {
			if !strings.Contains(seen, want) {
				t.Errorf("%s: no %q in %s", x.work, want, seen)
			}
		}
		if strings.Contains(seen, "Look at this first") {
			t.Errorf("%s is flagged: %s", x.work, seen)
		}
		r.saves("ia", "/ia/partner-evidence/"+b+"/complete", f("salesforce_id", x.id))
	}
	r.counts("one school, one place", "1", `SELECT count(DISTINCT school_id)::text FROM partner_assignment WHERE project_id = $1`, r.project["eit"])
}

// A returned school cannot be handed to a full partner on the page that
// sorts out returns either.
func TestAReturnedSchoolIsNotReassignedToAFullPartner(t *testing.T) {
	r := startPartnerWork(t)
	in := r.joined("eft", r.mine[:2]...)
	path, form := assignTo(r.partner, "training", in[:1], "instructions", "Bring the kit")
	r.saves("pc", path, form)
	back := r.handOver("eft", r.mine[0])
	r.saves("partner", "/partner/assignments/"+back+"/return-drawer", f("reason_category", "distance", "reason", "Too far for our team now"))
	r.saves("pc", "/edtech/programs/partners/limit", f("project", r.project["eft"], "partners", r.other, "fy", fyNow(), "most", "0"))
	resolve := "/projects/monitoring/resolve?handover=" + back
	again := f("assignment", back, "resolution", "reassigned", "partner_id", r.other, "note", "Closer to the school")
	r.refuses("pc", resolve, again, "is full in")
	r.saves("pc", "/edtech/programs/partners/limit", f("project", r.project["eft"], "partners", r.other, "fy", fyNow(), "most", "1", "why", "They have a team near"))
	r.saves("pc", resolve, again)
	r.counts("what was asked goes with it", "Bring the kit training", `SELECT x.instructions || ' ' || x.work FROM edtech.assignment x JOIN partner_assignment h ON h.id = x.assignment_id WHERE h.partner_id = $1 AND h.training_course_id IS NOT NULL`, r.other)
}

// Everyone who follows a country's EdTech work reads what its partners plan
// and have done; the coordinator is told of what is late, and only they take
// a school back.
func TestPartnersPlansAreFollowedToTheirEnd(t *testing.T) {
	r := startPartnerWork(t)
	in := r.joined("eft", r.mine[:4]...)
	path, form := assignTo(r.partner, "training", in)
	r.saves("pc", path, form)
	const plans = "/edtech/partners?tab=plans"
	name := func(i int) string { return r.text(`SELECT name FROM school WHERE id = $1`, r.mine[i]) }
	late, ahead, done := r.dated("eft", r.mine[1]), r.dated("eft", r.mine[2]), r.dated("eft", r.mine[3])
	r.lacks("pc", "/todos", "Ask partners about late work")
	r.exec(`UPDATE activity SET planned_date = $2::date WHERE id = $1`, late, r.day(-3))
	r.exec(`UPDATE activity SET planned_date = $2::date WHERE id = $1`, ahead, r.day(5))
	r.exec(`UPDATE activity SET status = 'awaiting_ia_verification', actual_delivery_date = $2::date WHERE id = $1`, done, r.day(0))

	for _, who := range []string{"pc", leadsPeople, "cd", "ia"} {
		r.shows(who, plans, "Partner Plans", r.partnerName, "In-school Training", "Late", "No day set", "Planned", "Done, to be confirmed")
		for state, i := range map[string]int{"undated": 0, "late": 1, "planned": 2, "done": 3} {
			at := plans + "&standing=" + state
			r.shows(who, at, "/edtech/schools/"+r.mine[i])
			r.lacks(who, at, "/edtech/schools/"+r.mine[(i+1)%4])
		}
	}
	r.exec(`UPDATE activity SET status = 'ia_verified' WHERE id = $1`, done)
	r.shows(leadsPeople, plans+"&standing=confirmed", name(3), "1 of 4")
	r.lacks(leadsPeople, plans+"&partner="+r.other, r.otherName) // A partner with no work is no choice.
	r.shows("pc", plans, "/take-back", "Assign schools")
	r.lacks(leadsPeople, plans, "/take-back", "Assign schools")
	r.lacks("bto", "/edtech/partners", "Partner Plans", r.partnerName)
	r.hides("cceo", plans)
	r.shows("pc", "/todos", "Ask partners about late work")
	if code, body := r.download(leadsPeople, "/edtech/partners/export?tab=plans&standing=late"); code != 200 || !strings.HasPrefix(body, "PK") {
		t.Errorf("the download: %d %.80s", code, body)
	}

	// The lead asks the coordinator about schools ticked there.
	ask := "/edtech/followups/new?about=partner&ids=" + r.mine[1]
	if d := r.drawer(leadsPeople, ask); !strings.Contains(d, "Partner work not done") {
		t.Errorf("the follow-up says nothing of the partner: %s", shorten(d))
	}
}

// The work moves through the app's own partner steps, and the planning tools
// follow each one: received, a day set, started, the training attendance or
// the visit form uploaded, handed in, confirmed.
func TestPartnerWorkIsTrackedStepByStepAndNeedsItsDocument(t *testing.T) {
	r := startPartnerWork(t)
	school := r.mine[0]
	r.joined("eft", school)
	const plans = "/edtech/partners?tab=plans"
	monitoring := "/projects/monitoring?project=" + r.project["eft"]
	step := func(standing, document string) {
		t.Helper()
		r.shows("pc", plans+"&standing="+standing, "/edtech/schools/"+school, document)
		r.shows(leadsPeople, plans+"&standing="+standing, "/edtech/schools/"+school, document)
	}
	// The Country Director's planning tool, before and after each step.
	country := func(what string) int {
		t.Helper()
		found := regexp.MustCompile(`([0-9,]+) ` + what).FindStringSubmatch(r.page("cd", "/country-planning-oversight/?fy="+fyNow()))
		if found == nil {
			t.Fatalf("the country's plan does not say %q", what)
		}
		n, err := strconv.Atoi(strings.ReplaceAll(found[1], ",", ""))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	const held, trainings = "schools assigned to Partners", "schools with training planned"
	heldBefore, trainingsBefore := country(held), country(trainings)
	path, form := assignTo(r.partner, "training", []string{r.member("eft", school)})
	r.saves("pc", path, form)
	if n := country(held); n != heldBefore+1 {
		t.Errorf("schools with a partner in the country's plan: %d, then %d", heldBefore, n)
	}
	r.shows("partner", "/partner/assigned-schools", r.text(`SELECT name FROM school WHERE id = $1`, school))
	step("undated", "0 of 1")
	r.shows("pc", monitoring+"&stage=partner_awaiting", "Awaiting "+r.partnerName)

	a := r.dated("eft", school)
	step("planned", "Training attendance, not yet")
	r.shows("pc", monitoring+"&stage=partner_scheduled", "Partner scheduled", r.partnerName, "Not yet delivered")
	if n := country(trainings); n != trainingsBefore+1 {
		t.Errorf("schools with a training planned in the country's plan: %d, then %d", trainingsBefore, n)
	}
	r.saves("partner", "/partner/activities/"+a+"/start", nil)
	step("started", "Training attendance, not yet")

	// Without the document the work cannot be completed.
	r.saves("partner", "/edtech/programs/visits/"+a+"/devices", f("none", "on"))
	r.refuses("partner", "/partner/activities/"+a+"/submit", handIn(r.day(0), programAnswers["eft"]), "Upload evidence before submitting completion.")
	step("started", "Training attendance, not yet")
	r.saves("partner", "/activities/"+a+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
	step("started", "Training attendance, uploaded")
	r.saves("partner", "/partner/activities/"+a+"/submit", handIn(r.day(0), programAnswers["eft"]))
	step("done", "Training attendance, uploaded")
	r.shows("pc", plans, "1 of 1")
	r.shows("pc", monitoring, "Awaiting Verification", "1/1 done")
	r.saves("ia", "/ia/partner-evidence/"+a+"/complete", f("salesforce_id", "TS-9970041"))
	step("confirmed", "Training attendance, uploaded")

	// A visit is handed in with a visit form.
	path, form = assignTo(r.partner, "observe", []string{r.member("eft", school)})
	r.saves("pc", path, form)
	b := r.dated("eft", school)
	step("planned", "Visit form, not yet")
	r.saves("partner", "/partner/activities/"+b+"/start", nil)
	r.saves("partner", "/activities/"+b+"/evidence", f("pages", r.stage("partner", "form.pdf", "pages")))
	step("started", "Visit form, uploaded")
}
