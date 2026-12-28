//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The Regional Vice President approves what is rated; an observation has a
// score only when enough points were rated, and what needs work goes to the
// Country Director as a follow-up.
func TestQualityIsRatedOnAnApprovedRubric(t *testing.T) {
	r, school := startProgram(t)
	const at = "/regional/program/quality"
	observe := at + "/observe?category=training&about=school:" + school
	r.refuses("rpl", observe, map[string]string{}, "no approved rubric")
	rubric := map[string]string{"category": "training", "title": "Training quality", "points": "Clear objective: said at the start\nPractice\nFeedback", "least": "3"}
	r.refuses("cd", at+"/rubrics/new", rubric, "not open to you")
	r.refuses("rpl", at+"/rubrics/new", map[string]string{"category": "training", "title": "x", "points": "One", "least": "2"}, "at most 1")
	r.saves("rpl", at+"/rubrics/new", rubric)
	id := r.text(`SELECT id::text FROM program_lead.rubric WHERE region_id = $1::uuid AND status = 'draft'`, r.region)
	r.saves("rpl", at+"/rubrics/"+id+"/submit", nil)
	r.refuses("rpl", at+"/rubrics/"+id+"/approve", nil, "not open to you")
	r.saves("rvp", at+"/rubrics/"+id+"/return", map[string]string{"note": "Name the evidence"})
	r.saves("rpl", at+"/rubrics/"+id+"/edit", rubric)
	id = r.text(`SELECT id::text FROM program_lead.rubric WHERE region_id = $1::uuid AND status = 'draft'`, r.region)
	r.saves("rpl", at+"/rubrics/"+id+"/submit", nil)
	r.saves("rvp", at+"/rubrics/"+id+"/approve", nil)
	r.shows("rvp", at+"?tab=rubrics", "Training quality")

	points := func(ratings ...string) map[string]string {
		v := map[string]string{"observed_on": r.day(0), "strengths": "Well prepared", "gaps": "Little practice", "seen": "Sat in the session"}
		for i, n := range ratings {
			v["point_"+orgstructure.ShortID(r.text(`SELECT id::text FROM program_lead.rubric_point WHERE rubric_id = $1::uuid AND place = $2`, id, i+1))] = n
		}
		return v
	}
	latest := `SELECT id::text FROM program_lead.observation WHERE region_id = $1::uuid ORDER BY created_at DESC LIMIT 1`
	r.saves("rpl", observe, points("4", "3", "0"))
	few := r.text(latest, r.region)
	r.shows("rpl", at+"/"+few, "Unassessed", "Little practice")
	full := points("4", "3", "5")
	full["action"] = "Add a practice part"
	r.refuses("rpl", observe, full, "needs the action, who answers")
	full["to"], full["due_date"] = r.ids["cd"], r.day(9)
	full["form_key"] = "sent-twice-" + r.region
	r.saves("rpl", observe, full)
	// A phone that lost the answer sends the same form again: one record.
	r.saves("rpl", observe, full)
	r.is("2", `SELECT count(*)::text FROM program_lead.observation WHERE region_id = $1::uuid`, r.region)
	seen := r.text(latest, r.region)
	r.shows("cd", at+"/"+seen, "4.0", "Well prepared", "Follow-ups")
	r.text(`SELECT task_id FROM program_lead.follow_up WHERE origin_kind = 'observation' AND origin_id = $1::uuid`, seen)
	r.shows("cd", at, "Training")
	r.shows("rpl", "/regional/program/records/activity-"+r.text(`SELECT id FROM activity WHERE deleted_at IS NULL ORDER BY id LIMIT 1`), "Observe: training quality")
	for _, who := range []string{"cceo", "owner", "lead"} {
		r.hides(who, at)
		r.hides(who, at+"/"+seen)
	}
}

// A review is planned, held and completed with its figures kept; what was
// decided opens the next, and it closes when its actions are settled.
func TestACountryReviewKeepsItsFiguresAndOpensTheNext(t *testing.T) {
	r, _ := startProgram(t)
	const at = "/regional/program/reviews"
	plan := map[string]string{"country": r.uganda(), "rhythm": "monthly", "held_on": workday(r, 3)}
	for _, who := range []string{"cd", "cceo", "rvp"} {
		r.refuses(who, at+"/new", plan, "not open to you")
	}
	r.saves("rpl", at+"/new", plan)
	r.refuses("rpl", at+"/new", plan, "already has this review")
	first := r.text(`SELECT id::text FROM program_lead.review WHERE region_id = $1::uuid`, r.region)
	r.hides("cd", at+"/"+first)
	r.saves("rpl", at+"/"+first+"/confirm", nil)
	r.shows("cd", at+"/"+first, "Review area", "Cluster meetings", "Scheduled")
	r.saves("cd", at+"/"+first+"/comment", map[string]string{"area": "core", "comment": "Two schools were closed"})
	r.saves("rpl", at+"/"+first+"/start", nil)
	r.refuses("cd", at+"/"+first+"/complete", map[string]string{"summary": "x", "decisions": "x"}, "not open to you")
	about := "/regional/program/follow-ups/new?about=country:" + r.uganda() + "&issue=execution&from=" + at + "/" + first + "&origin=review&origin_id=" + first
	r.saves("rpl", about, map[string]string{"ask": "correct", "to": r.ids["cd"], "title": "Catch up the visits", "gap": "Behind", "action": "Plan them", "expected": "Planned", "urgency": "normal", "due_date": r.day(9)})
	r.saves("rpl", at+"/"+first+"/complete", map[string]string{"summary": "Behind on visits", "decisions": "Visit the north first"})
	r.shows("rpl", at+"/"+first, "Actions outstanding", "Two schools were closed", "Figures as they were on", "Catch up the visits")
	r.refuses("rpl", at+"/"+first+"/close", nil, "still open")

	r.saves("rpl", at+"/new", map[string]string{"country": r.uganda(), "rhythm": "weekly", "held_on": workday(r, 10)})
	second := r.text(`SELECT id::text FROM program_lead.review WHERE region_id = $1::uuid AND rhythm = 'weekly'`, r.region)
	r.shows("rpl", at+"/"+second, "From the last review", "Visit the north first", "Still open from earlier reviews", "Catch up the visits")
	task := r.text(`SELECT task_id FROM program_lead.follow_up WHERE origin_id = $1::uuid`, first)
	const follow = "/regional/program/follow-ups/"
	r.saves("cd", follow+task+"/respond", map[string]string{"outcome": "Planned"})
	r.saves("rpl", follow+task+"/close", nil)
	r.saves("rpl", at+"/"+first+"/close", nil)
	r.shows("rpl", at, "Closed", "Planned")
	r.hides("cceo", at)
	r.hides("lead", at+"/"+first)
}

// workday is a weekday from n days on that is no public holiday.
func workday(r *regionalRun, n int) string {
	return r.text(`SELECT to_char(d, 'YYYY-MM-DD') FROM generate_series($1::date, $1::date + 20, '1 day') d WHERE extract(isodow FROM d) < 6 AND NOT EXISTS (SELECT 1 FROM public_holiday h WHERE h.date = d::date) ORDER BY d LIMIT 1`, r.day(n))
}

// A recommendation is the supervisor's to agree to, and a private note is
// read by the coach and the person coached alone.
func TestDevelopmentIsAgreedAndCoachingStaysPrivate(t *testing.T) {
	r, _ := startProgram(t)
	const at = "/regional/program/people"
	r.refuses("rpl", at+"/needs/new", map[string]string{}, "Set up the competencies first")
	r.saves("rpl", at+"/competencies/start", nil)
	competency := r.text(`SELECT id::text FROM program_lead.competency WHERE region_id = $1::uuid AND label = 'Planning'`, r.region)
	ask := map[string]string{"staff": r.ids["owner"], "competency": competency, "gap": "Plans miss the package", "proposed": "Joint planning day"}
	r.refuses("cd", at+"/needs/new", ask, "not open to you")
	r.saves("rpl", at+"/needs/new", ask)
	need := r.text(`SELECT id::text FROM program_lead.need WHERE region_id = $1::uuid`, r.region)
	if got := r.text(`SELECT supervisor_id FROM program_lead.need WHERE id = $1::uuid`, need); got != r.ids["lead"] {
		t.Errorf("the supervisor asked is %s, not the Program Lead %s", got, r.ids["lead"])
	}
	r.shows("lead", at+"?tab=needs", "Joint planning day", "Agree")
	r.shows("lead", "/todos", "Answer a Development Recommendation")
	// Human Resources reads what is proposed, not what was seen.
	r.shows("hrd", at+"?tab=needs", "Joint planning day")
	if strings.Contains(r.page("hrd", at+"?tab=needs"), "Plans miss the package") {
		t.Error("Human Resources reads what was seen of a person")
	}
	if n := r.text(`SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title LIKE 'Development recommended for%' AND created_at > now() - interval '1 minute'`, r.ids["hrd"]); n == "0" {
		t.Error("Human Resources was not told of the recommendation")
	}
	if strings.Contains(r.page("owner", at+"?tab=needs"), "Joint planning day") {
		t.Error("the person sees it before their supervisor agreed")
	}
	r.refuses("rpl", at+"/needs/"+need+"/agree", nil, "not open to you")
	r.saves("lead", at+"/needs/"+need+"/agree", nil)
	r.saves("lead", at+"/needs/"+need+"/schedule", map[string]string{"on": r.day(0)})
	r.saves("lead", at+"/needs/"+need+"/attended", map[string]string{"on": r.day(0)})
	r.saves("lead", at+"/needs/"+need+"/applied", map[string]string{"note": "Plans hold every package part"})
	r.refuses("lead", at+"/needs/"+need+"/improved", map[string]string{"note": "x"}, "not open to you")
	r.saves("rpl", at+"/needs/"+need+"/more", map[string]string{"note": "Dates still slip"})

	// The Regional Program Lead coaches Program Leads, and a Program Lead the
	// CCEOs they supervise.
	coach := map[string]string{"kind": "individual", "people": r.ids["owner"], "competency": competency, "objective": "Plan a term alone", "next_on": r.day(1)}
	r.refuses("rpl", at+"/coaching/new?need="+need, coach, "coached by their own Program Lead")
	r.refuses("rpl", at+"/coaching/new", coach, "")
	r.shows("lead", at+"?tab=needs", "Log coaching", "/team/coaching/new?cceo="+r.ids["owner"])
	if strings.Contains(r.page("rpl", at+"?tab=needs"), "coaching/new?") {
		t.Error("the Regional Program Lead is offered to coach a CCEO")
	}
	r.shows("rpl", at, "How Program Leads coach their CCEOs", "Coach this Program Lead")
	// The Regional Vice President coaches the country's leaders, and what
	// comes of it is not the Regional Program Lead's to read.
	r.shows("rvp", at, "Start coaching")
	for _, who := range []string{"cd", "acd"} {
		coach["people"] = r.ids[who]
		r.refuses("rpl", at+"/coaching/new", coach, "")
		r.refuses("rpl", at+"/coaching/new?staff="+r.ids[who], coach, "coached by the Regional Vice President")
		r.saves("rvp", at+"/coaching/new", map[string]string{"kind": "individual", "people": r.ids[who], "objective": "Lead a review", "next_on": r.day(1)})
		id := r.text(`SELECT id::text FROM program_lead.coaching WHERE region_id = $1::uuid`, r.region)
		r.saves("rvp", at+"/coaching/"+id+"/session", map[string]string{"held_on": r.day(0), "approach": "one_to_one", "actions": "Prepare the agenda"})
		r.shows(who, at, "Coaching", id)
		r.shows(who, at+"/"+id, "Prepare the agenda")
		r.hides("rpl", at+"/"+id)
		if strings.Contains(r.page("rpl", at), id) {
			t.Errorf("the Regional Program Lead sees that the %s is coached", who)
		}
		r.refuses("rpl", at+"/coaching/"+id+"/finish", map[string]string{"result": "stopped", "outcome": "x"}, "not open to you")
		r.exec(`DELETE FROM program_lead.coaching_session WHERE coaching_id = $1::uuid`, id)
		r.exec(`DELETE FROM program_lead.coaching_person WHERE coaching_id = $1::uuid`, id)
		r.exec(`DELETE FROM program_lead.coaching WHERE id = $1::uuid`, id)
	}
	coach["people"] = r.ids["lead"]
	r.refuses("rvp", at+"/coaching/new?staff="+r.ids["lead"], coach, "coached by the Regional Program Lead")
	r.refuses("lead", at+"/coaching/new", coach, "not open to you")
	r.saves("rpl", at+"/coaching/new?staff="+r.ids["lead"], coach)
	coaching := r.text(`SELECT id::text FROM program_lead.coaching WHERE region_id = $1::uuid`, r.region)
	r.saves("rpl", at+"/coaching/"+coaching+"/session", map[string]string{"held_on": r.day(0), "approach": "one_to_one", "actions": "Draft term two", "progress": "Good start", "private": "Worried about workload"})
	r.shows("lead", at+"/"+coaching, "Worried about workload", "Draft term two")
	for _, who := range []string{"cd", "rvp"} {
		r.shows(who, at+"/"+coaching, "Good start")
		if got := r.page(who, at+"/"+coaching); strings.Contains(got, "Worried about workload") || strings.Contains(got, "Draft term two") {
			t.Errorf("%s reads what was said in a coaching session", who)
		}
	}
	r.hides("owner", at+"/"+coaching)
	r.saves("rpl", at+"/coaching/"+coaching+"/finish", map[string]string{"result": "achieved", "outcome": "Plans alone"})
	r.shows("cd", at, "Objective reached")
}

// A good practice is read elsewhere only once those named agreed, and the
// Country Director says whether it is tried.
func TestAGoodPracticeIsSharedWithConsent(t *testing.T) {
	r, school := startProgram(t)
	const at = "/regional/program/practices"
	g := map[string]string{"title": "Reading hour", "country": r.uganda(), "category": "school", "place": "A school", "team": "The CCEO"}
	for _, k := range []string{"background", "challenge", "intervention", "evidence", "outcome", "lessons", "applies_to"} {
		g[k] = "About " + k
	}
	r.refuses("cd", at+"/new", g, "not open to you")
	r.saves("rpl", at+"/new?about=school:"+school, g)
	id := r.text(`SELECT id::text FROM program_lead.practice WHERE region_id = $1::uuid AND school_id = $2`, r.region, school)
	r.hides("lead", at+"/"+id)
	r.hides("cd", at+"/"+id)
	r.refuses("rpl", at+"/"+id+"/recommend", nil, "Share it with every country first")
	r.refuses("rpl", at+"/"+id+"/share", map[string]string{"shared": "countries"}, "has agreed")
	r.saves("rpl", at+"/"+id+"/share", map[string]string{"shared": "countries", "consent": "on"})
	r.shows("lead", at+"/"+id, "About intervention")
	r.shows("cd", at, "Reading hour")
	r.refuses("rpl", at+"/"+id+"/recommend", nil, "already has it")
	r.saves("rpl", at+"/"+id+"/withdraw", nil)
	r.hides("cd", at+"/"+id)
}

func (r *regionalRun) uganda() string {
	r.t.Helper()
	return r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)
}

// A report fills its own figures, keeps them when it is sent, and goes back
// and forth until the Regional Vice President approves it.
func TestAReportKeepsWhatWasSubmitted(t *testing.T) {
	r, _ := startProgram(t)
	const at = "/regional/program/reports"
	r.refuses("cd", at+"/new", map[string]string{"kind": "monthly", "day": r.day(0)}, "not open to you")
	r.refuses("rpl", at+"/new", map[string]string{"kind": "country", "day": r.day(0)}, "Choose the country")
	r.saves("rpl", at+"/new", map[string]string{"kind": "monthly", "day": r.day(0)})
	id := r.text(`SELECT id::text FROM program_lead.report WHERE region_id = $1::uuid`, r.region)
	r.shows("rpl", at+"/"+id, "Uganda: this period", "Uganda: the year so far", "Draft with live figures")
	r.hides("rvp", at+"/"+id)
	r.refuses("rpl", at+"/"+id+"/submit", nil, "Write the summary first")
	r.saves("rpl", at+"/"+id+"/write", map[string]string{"summary": "On track & steady", "decisions": "Visit the north"})
	r.saves("rpl", at+"/"+id+"/submit", nil)
	r.shows("rvp", "/todos", "Read a Program Report")
	r.shows("rvp", at+"/"+id, "On track", "Figures as they were on", "Ask for clarification")
	r.hides("cd", at+"/"+id)
	for ext, starts := range map[string]string{"pdf": "%PDF", "xlsx": "PK", "docx": "PK"} {
		if code, body := r.download("rvp", at+"/"+id+"/report."+ext); code != 200 || !strings.HasPrefix(body, starts) {
			t.Errorf("%s: %d, %d bytes", ext, code, len(body))
		}
		if code, _ := r.download("cd", at+"/"+id+"/report."+ext); code == 200 {
			t.Errorf("the %s was given to a Country Director", ext)
		}
	}
	r.refuses("rpl", at+"/"+id+"/approve", nil, "not open to you")
	r.saves("rvp", at+"/"+id+"/clarify", map[string]string{"note": "Why the north?"})
	r.saves("rpl", at+"/"+id+"/answer", map[string]string{"note": "Fewest visits"})
	r.saves("rvp", at+"/"+id+"/return", map[string]string{"note": "Add the plan"})
	r.saves("rpl", at+"/"+id+"/revise", nil)
	second := r.text(`SELECT id::text FROM program_lead.report WHERE region_id = $1::uuid AND version = 2`, r.region)
	r.shows("rpl", at+"/"+second, "On track", "Version 1")
	r.saves("rpl", at+"/"+second+"/submit", nil)
	r.saves("rvp", at+"/"+second+"/approve", map[string]string{"share": r.uganda()})
	r.shows("cd", at+"/"+second, "Approved", "Visit the north")
	r.hides("cceo", at)

	r.saves("rpl", at+"/new", map[string]string{"kind": "country", "country": r.uganda(), "day": r.day(0)})
	country := r.text(`SELECT id::text FROM program_lead.report WHERE region_id = $1::uuid AND kind = 'country'`, r.region)
	r.saves("rpl", at+"/"+country+"/write", map[string]string{"summary": "Good month"})
	r.saves("rpl", at+"/"+country+"/submit", nil)
	r.refuses("rvp", at+"/"+country+"/approve", nil, "not open to you")
	r.saves("cd", at+"/"+country+"/approve", map[string]string{"note": "Seen"})
}

// The weights of the performance areas count once Human Resources and the
// Regional Vice President both approved them, and the result everywhere is
// then read by area (RPL-43).
func TestThePerformanceAreasNeedBothApprovals(t *testing.T) {
	r, _ := startProgram(t)
	const at = "/regional/program/performance"
	weights := map[string]string{"strategy": "10", "countries": "20", "planning": "15", "quality": "15", "ssa": "15", "capacity": "10", "follow_up": "5", "learning": "5", "reporting": "5"}
	for _, who := range []string{"rpl", "cd", "cceo"} {
		r.refuses(who, at+"/weights/new", weights, "not open to you")
	}
	r.hides("cd", at)
	r.shows("rpl", at, "No weights are approved yet", "Whose work")
	wrong := map[string]string{}
	for k, v := range weights {
		wrong[k] = v
	}
	wrong["quality"] = "20"
	r.refuses("rvp", at+"/weights/new", wrong, "add up to 105")
	r.saves("rvp", at+"/weights/new", weights)
	id := r.text(`SELECT id::text FROM program_lead.weighting WHERE region_id = $1::uuid`, r.region)
	r.refuses("rvp", at+"/weights/"+id+"/approve", nil, "not open to you")
	r.shows("hrd", "/todos", "Approve Performance Weights")
	r.shows("rpl", at, "wait for the HR Director", "No weights are approved yet")
	r.saves("hrd", at+"/weights/"+id+"/approve", nil)
	r.shows("rpl", at, "Weights approved by", "20%")
	if n := r.text(`SELECT count(*)::text FROM program_lead.weighting WHERE region_id = $1::uuid AND status = 'approved' AND hr_at IS NOT NULL AND rvp_at IS NOT NULL`, r.region); n != "1" {
		t.Error("the weights are not in force")
	}

	// A target on the person's own records is counted from them.
	r.exec(`INSERT INTO org_structure.goal (region_id, fy, title, measure, unit, target, due_on, created_by, created_at, updated_at) VALUES ($1::uuid, $2, 'Reviews', 'reviews_held', 'reviews', 4, current_date + 30, $3, now(), now()), ($1::uuid, $2, 'SSA', 'ssa_improved', '%', 50, current_date + 30, $3, now(), now())`, r.region, schooldirectory.OperationalFY(time.Now()), r.ids["rvp"])
	r.exec(`INSERT INTO org_structure.goal_share (goal_id, user_id, position_key, target, q1, q2, q3, q4, assigned_by, assigned_at, updated_at) SELECT id, $2, 'regional_program_lead', target, target, 0, 0, 0, $3, now(), now() FROM org_structure.goal WHERE region_id = $1::uuid AND measure IN ('reviews_held', 'ssa_improved')`, r.region, r.ids["rpl"], r.ids["rvp"])
	r.shows("rpl", at, "1 priority")
	r.shows("rvp", "/regional/direct-reports/"+r.ids["rpl"], "Performance areas", "Country reviews completed")
}
