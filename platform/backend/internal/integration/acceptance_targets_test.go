//go:build integration

package integration

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// heads is the header of a country priorities file.
const heads = "group_code,group_title,priority_code,priority_title,milestone_code,milestone_title,target_value,target_unit,core_target,client_target," +
	"measurement_type,metric_key,allocation_method,responsible_role,needs_confirmation,confirmation_note,quality_gate,counting_basis,activity_codes\n"

// Journey 2 of the acceptance list: Impact Assessment brings in the year's
// priorities, the Country Director confirms and publishes them, the target
// goes to the Program Leads and on to their officers with nothing left over,
// an officer's verified work counts towards it at every level, and an
// approved figure changes only when a second person agrees.
func TestACountryPriorityBecomesAnOfficersResult(t *testing.T) {
	r := asPeople(t)
	const fy, title = "2027", "Verified training visits for the journey"
	brings := func(row string) string {
		return stageFile(t, r.tokens["ia"], "priorities.csv", "text/csv", []byte(heads+row))
	}
	row := func(measure string) string {
		return "J1,Journey growth,J1,Strengthen journey schools,J1-M1," + title + ",10,visits,,," + measure +
			",verified_activity_catalogue_progress,field_cascade,CCEO,yes,,IA verified,distinct_activity," + visitCode + "\n"
	}
	importing := "/target-distribution/import?fy=" + fy
	r.refused(r.press("pl1", importing, "", map[string]string{"priority_file": "x"}), "do not have permission")
	r.kept(r.fills("ia", importing, map[string]string{"priority_file": brings(row("guesswork"))}), "1 blocked row")
	r.refused(r.fills("ia", "/target-distribution/import/"+r.one(`SELECT id FROM hr_priority_import_batch ORDER BY created_at DESC LIMIT 1`)+"/commit", nil), "Correct every blocked row")
	r.kept(r.fills("ia", importing, map[string]string{"priority_file": brings(row("count"))}), "Validated 1 priority row")
	batch := r.one(`SELECT id FROM hr_priority_import_batch ORDER BY created_at DESC LIMIT 1`)
	r.kept(r.fills("ia", r.link("ia", "/target-distribution?fy="+fy+"&import="+batch, batch, "commit"), nil), "committed as a draft")

	milestone := r.one(`SELECT id FROM hr_priority_milestone WHERE title = '` + title + `'`)
	at := "/target-distribution/milestones/" + milestone
	publish := "/target-distribution/publish/" + fy
	r.refused(r.press("ia", publish, "", nil), "published by the Country Director")
	r.refused(r.fills("cd", publish, nil), "Confirm these source figures")
	r.refused(r.press("ia", at+"/distribute", "", nil), "confirmed and published")
	r.kept(r.fills("cd", at+"/confirm", map[string]string{"targetValue": "10", "confirmationNote": "Checked with the region"}), "confirmed")

	// The Vice President agrees the figures as they stand before anything is
	// published; a figure changed afterwards is asked about again.
	answer := "/strategic-priorities/agree/" + fy
	r.refused(r.fills("cd", publish, nil), "has not agreed these priorities yet")
	r.lacks("cd", "/target-distribution?fy="+fy, publish)
	r.refused(r.press("cd", answer, "", map[string]string{"answer": "agree"}), "Regional Vice President agrees")
	r.shows("rvp", "/todos", "Agree Uganda's Priorities FY "+fy)
	r.shows("rvp", "/strategic-priorities?fy="+fy, "Waiting for the Regional Vice President's answer")
	r.refused(r.fills("rvp", answer, map[string]string{"answer": "return"}), "Say what should change")
	r.kept(r.fills("rvp", answer, map[string]string{"answer": "return", "note": "Ten visits are too few"}), "sent to the Country Director")
	r.refused(r.fills("cd", publish, nil), "asked for changes")
	r.kept(r.fills("cd", at+"/confirm", map[string]string{"targetValue": "12", "confirmationNote": "Raised"}), "confirmed")
	r.kept(r.fills("rvp", answer, map[string]string{"answer": "agree"}), "are agreed")
	r.kept(r.fills("cd", at+"/confirm", map[string]string{"targetValue": "10", "confirmationNote": "Checked with the region"}), "confirmed")
	r.refused(r.fills("cd", publish, nil), "has not agreed these priorities yet")
	r.kept(r.fills("rvp", answer, map[string]string{"answer": "agree"}), "are agreed")
	r.shows("cd", "/target-distribution?fy="+fy, "Agreed by")
	r.kept(r.fills("cd", publish, nil), "published and locked")
	r.refused(r.press("cd", at+"/confirm", "", map[string]string{"targetValue": "90"}), "published and locked")

	// To the leads: neither more nor less than the country's figure.
	staff := func(who string) string {
		return r.one(`SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = '` + who + `@edify.org'`)
	}
	lead1, lead2, officer := staff("pl1"), staff("pl2"), staff("cceo")
	shares := func(figures map[string]string) map[string]string {
		all := map[string]string{"next": "approve", "reason": "Schools held"}
		for _, item := range r.drawer("ia", at+"/distribute").GetItems() {
			if f := item.GetField(); strings.HasPrefix(f.GetName(), "target__") {
				all[f.GetName()] = ""
			}
		}
		for who, figure := range figures {
			all["target__"+who] = figure
		}
		return all
	}
	r.refused(r.press("cd", at+"/distribute", "", nil), "Impact Assessment distributes")
	r.refused(r.press("ia", at+"/distribute", "", shares(map[string]string{lead1: "7", lead2: "4"})), "Over-allocated by 1")
	r.refused(r.press("ia", at+"/distribute", "", shares(map[string]string{lead1: "6", lead2: "3"})), "not yet allocated")
	r.kept(r.press("ia", at+"/distribute", "", shares(map[string]string{lead1: "6", lead2: "4"})), "locked at a zero balance")
	held := func(scope, who string) string {
		return r.one(`SELECT id FROM hr_milestone_allocation WHERE milestone_id = '` + milestone + `' AND ` + scope + ` = '` + who + `' AND parent_id IS ` +
			map[string]string{"team_id": "NULL", "employee_id": "NOT NULL"}[scope])
	}
	team1 := held("team_id", lead1)

	// To the officers: only the team's own lead, only what was received.
	within := "/target-distribution/team/" + team1 + "/distribute"
	members := func(mine, theirs string) map[string]string {
		return map[string]string{"next": "approve", "reason": "By schools", "target__" + lead1: mine, "target__" + officer: theirs}
	}
	r.refused(r.press("pl2", within, "", members("2", "4")), "only their own team target")
	r.refused(r.press("cceo", within, "", members("2", "4")), "do not have permission")
	r.refused(r.press("pl1", within, "", members("2", "5")), "Over-allocated by 1")
	r.kept(r.press("pl1", within, "", members("2", "4")), "locked at a zero balance")
	mine, theirs := held("employee_id", lead1), held("employee_id", officer)
	r.kept(r.press("pl1", within, "", members("1", "5")), "were not changed")
	r.refused(r.press("admin", at+"/distribute", "", nil), "Impact Assessment distributes")
	r.lacks("admin", "/target-distribution?fy="+fy, at+"/distribute")
	r.is(`SELECT string_agg(allocated_target::int::text, ',' ORDER BY allocated_target) FROM hr_milestone_allocation WHERE milestone_id = '`+milestone+`'`, "2,4,4,6")
	r.shows("cceo", "/my-targets?fy="+fy, title)

	// The quarters: the lead's by Impact Assessment, the officer's by the lead.
	r.refused(r.press("pl1", "/target-distribution/team/"+team1+"/quarters", "", nil), "approved by Impact Assessment")
	r.opensDrawer("ia", at+"/distribute", "/target-distribution/allocations/"+team1+"/quarters", "Approve spread")
	r.kept(r.fills("ia", "/target-distribution/allocations/"+team1+"/quarters", nil), "spread approved")
	spread := "/target-distribution/team/" + theirs + "/quarters"
	r.refused(r.fills("pl1", spread, map[string]string{"q1": "4", "q2": "1", "q3": "0", "q4": "0"}), "must equal the annual target")
	r.kept(r.fills("pl1", spread, map[string]string{"q1": "2", "q2": "1", "q3": "1", "q4": "0"}), "spread approved")

	// A verified visit counts for the officer, the team and the country, once.
	const code = "JRN-030"
	school := r.newSchool("cceo", code, "Journey Target School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	training, visit := r.plansTraining("cceo", code, "financial_health")
	r.comesDue(training, visit)
	r.kept(r.fills("cceo", "/my-plan/"+visit+"/complete-drawer", map[string]string{"ssa_collected": "no", "salesforce_id": "TS-700030",
		"visit_salesforce_id": "SV-700030", "teachers_attended": "6", "leaders_attended": "2", "actual_outcome": "A budget was drafted"}), "")
	credits := `SELECT count(*)::text FROM hr_milestone_progress_credit x JOIN hr_milestone_activity_rule u ON u.id = x.rule_id WHERE x.reversed_at IS NULL AND u.milestone_id = '` + milestone + `'`
	r.is(credits, "0")
	r.kept(r.fills("pl1", "/pl/review-queue/"+visit+"/drawer", nil), "verified")
	r.is(credits, "1")
	actual := `SELECT COALESCE(sum(actual_value), 0)::int::text FROM hr_milestone_period_target WHERE period_type = 'month' AND allocation_id = `
	for _, holder := range []string{theirs, team1} {
		r.is(actual+`'`+holder+`'`, "1")
	}
	r.is(actual+`'`+mine+`'`, "0")

	// The officer's own priority opens what counted and what did not yet.
	r.aimsForVisits("cceo", fy)
	tile := r.link("cceo", "/my-targets?fy="+fy+"&month="+monthOfFY(), "/my-targets/area-drawer", "area=school_visits")
	r.opensDrawer("cceo", tile, "Validated", "Journey Target School", "Credited")
	r.refused(&screensv1.SaveDrawerResponse{Message: r.drawerText("cceo", strings.Replace(tile, "school_visits", "nothing", 1))}, "not one of your agreed priorities")

	// An approved figure changes when someone else agrees, and the work counts on.
	change := "/target-distribution/team/allocations/" + theirs + "/amend"
	asks := map[string]string{"kind": "amendment", "newTarget": "3", "reason": "Two schools closed"}
	r.refused(r.press("cceo", change, "", asks), "do not have permission")
	r.refused(r.press("pl2", change, "", asks), "supervising Program Lead")
	// A lead has a say in the target their own team received; Impact
	// Assessment decides it.
	ofTeam := "/target-distribution/team/allocations/" + team1 + "/amend"
	r.refused(r.press("pl2", ofTeam, "", asks), "their own team's target only")
	r.link("pl1", "/target-distribution/team?fy="+fy, ofTeam)
	r.kept(r.fills("pl1", ofTeam, asks), "sent for approval")
	fromLead := r.one(`SELECT id FROM hr_milestone_allocation_amendment WHERE allocation_id = '` + team1 + `'`)
	r.refused(r.press("pl1", "/target-distribution/team/changes/"+fromLead, "", map[string]string{"decision": "approve"}), "approved by Impact Assessment")
	r.kept(r.fills("ia", r.link("ia", "/target-distribution?fy="+fy, "/target-distribution/changes/", fromLead), map[string]string{"decision": "decline"}), "approved figure stands")
	r.refused(r.fills("pl1", change, map[string]string{"newTarget": "3"}), "requires a reason")
	r.kept(r.fills("pl1", change, asks), "sent for approval")
	r.refused(r.press("pl1", change, "", asks), "already waiting")
	asked := r.one(`SELECT id FROM hr_milestone_allocation_amendment WHERE allocation_id = '` + theirs + `'`)
	r.refused(r.press("pl1", "/target-distribution/team/changes/"+asked, "", map[string]string{"decision": "approve"}), "Someone else")
	r.shows("pl1", "/target-distribution/team?fy="+fy, "waiting for a decision", "Two schools closed")
	r.is(`SELECT count(*)::text FROM notification WHERE context_id = '`+asked+`' AND target_route LIKE '/target-distribution%'`, "1")
	decide := r.link("ia", "/target-distribution?fy="+fy, "/target-distribution/changes/", asked)
	if said := r.fills("ia", decide, map[string]string{"decision": "approve"}); !said.GetSaved() || !strings.Contains(said.GetMessage(), "no longer adds up") {
		t.Errorf("the approved change: %s", said)
	}
	r.refused(r.press("ia", decide, "", map[string]string{"decision": "approve"}), "already decided")
	r.is(`SELECT allocated_target::int::text || ' ' || version::text || ' ' || quarter_status FROM hr_milestone_allocation WHERE id = '`+theirs+`'`, "3 2 draft")
	r.is(actual+`'`+theirs+`'`, "1")
	r.is(`SELECT previous_target::int::text || ' ' || new_target::int::text || ' ' || status FROM hr_milestone_allocation_amendment WHERE id = '`+asked+`'`, "4 3 approved")
	r.shows("cceo", "/my-targets?fy="+fy, title)

	// The lead takes the visit left over; the balance is whole again.
	r.kept(r.fills("pl1", "/target-distribution/team/allocations/"+mine+"/amend", map[string]string{"kind": "amendment", "newTarget": "3", "reason": "I take the visit left over"}), "sent for approval")
	next := r.link("ia", "/target-distribution?fy="+fy, "/target-distribution/changes/")
	if said := r.fills("ia", next, map[string]string{"decision": "approve"}); !said.GetSaved() || strings.Contains(said.GetMessage(), "adds up") {
		t.Errorf("the balancing change: %s", said)
	}
	// The team's own figure: the Director asks, Impact Assessment agrees or not.
	r.opensDrawer("cd", at+"/holders", "/target-distribution/allocations/"+team1+"/amend")
	r.kept(r.fills("cd", "/target-distribution/allocations/"+team1+"/amend", map[string]string{"kind": "amendment", "newTarget": "9", "reason": "Growth"}), "sent for approval")
	r.kept(r.fills("ia", r.link("ia", "/target-distribution?fy="+fy, "/target-distribution/changes/"), map[string]string{"decision": "decline"}), "approved figure stands")
	r.is(`SELECT string_agg(allocated_target::int::text, ',' ORDER BY allocated_target) FROM hr_milestone_allocation WHERE milestone_id = '`+milestone+`'`, "3,3,4,6")
}

// visitCode is the catalogue code of the visit an in-school training makes.
const visitCode = "STANDARD_SCHOOL_VISIT"

// monthOfFY is this month counted from October.
func monthOfFY() string { return strconv.Itoa((int(time.Now().Month())+2)%12 + 1) }

// aimsForVisits gives a person four school visits to make this month.
func (r recordPages) aimsForVisits(who, fy string) {
	r.Helper()
	if _, err := admin.Exec(context.Background(), `INSERT INTO monthly_personal_target (created_at, updated_at, id, user_id, fy, month_of_fy, target, area_id)
SELECT now(), now(), 'jrn-visits', u.id, $1, $2::int, 4, a.id FROM "user" u, target_area a WHERE u.email = $3 AND a.key = 'school_visits'
ON CONFLICT (user_id, area_id, fy, month_of_fy) DO UPDATE SET target = 4`, fy, monthOfFY(), who+"@edify.org"); err != nil {
		r.Fatal(err)
	}
}
