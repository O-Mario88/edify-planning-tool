//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// newest is the id of the record a save made last.
func (r recordPages) newest(table, where string) string {
	r.Helper()
	return r.one(`SELECT id FROM ` + table + ` WHERE ` + where + ` ORDER BY created_at DESC LIMIT 1`)
}

// logged checks that a record has one line in the audit trail for each action,
// by the account named.
func (r recordPages) logged(who, record string, actions ...string) {
	r.Helper()
	for _, action := range actions {
		r.is(`SELECT count(*) FROM audit_log a JOIN "user" u ON u.id = a.actor_id WHERE u.email = '`+who+`@edify.org' AND a.subject_id = '`+record+`' AND a.action = '`+action+`'`, "1")
	}
}

// declined is a save turned down, in words the reader can use.
func (r recordPages) declined(said *screensv1.SaveDrawerResponse) {
	r.Helper()
	if said.GetSaved() || said.GetError() == "" && !strings.HasPrefix(said.GetMessage(), "permission_denied") {
		r.Errorf("expected a refusal, got %v", said)
	}
}

func clear(t *testing.T, statements ...string) {
	t.Cleanup(func() {
		for _, sql := range statements {
			_, _ = admin.Exec(context.Background(), sql)
		}
	})
}

// put writes what the platform's own pages have no way to.
func (r recordPages) put(statements ...string) {
	r.Helper()
	for _, sql := range statements {
		if _, err := admin.Exec(context.Background(), sql); err != nil {
			r.Fatalf("%s: %v", sql, err)
		}
	}
}

// A post is asked for, approved by someone else, advertised and filled; the
// new employee is taken in, confirmed, and later leaves. Nobody decides their
// own request, no stage is skipped, and the account opens and closes with the
// job.
func TestAPostGoesFromTheRequestToTheLastDay(t *testing.T) {
	r := asPeople(t)
	const job, email = "Journey Field Officer", "journey.candidate@example.org"
	const joiner = `(SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = '`
	clear(t, `DELETE FROM hr_offboarding WHERE staff_id IN `+joiner+email+`')`, `DELETE FROM hr_onboarding_task WHERE plan_id IN (SELECT id FROM hr_onboarding_plan WHERE staff_id IN `+joiner+email+`'))`,
		`DELETE FROM hr_onboarding_plan WHERE staff_id IN `+joiner+email+`')`,
		`DELETE FROM hr_application WHERE candidate_id IN (SELECT id FROM hr_candidate WHERE email LIKE 'journey.%')`,
		`DELETE FROM hr_vacancy WHERE role = '`+job+`'`, `DELETE FROM hr_candidate WHERE email LIKE 'journey.%'`,
		// The account stays for its history, as one more that works in Uganda.
		`UPDATE "user" SET active_role = 'ClusterLeader', created_at = '2020-01-01' WHERE email = '`+email+`'`,
		`INSERT INTO country_registry.country_membership (id, user_id, country_id, is_default, effective_from, granted_by, grant_reason)
SELECT gen_random_uuid(), u.id, c.id, true, current_date, u.id, 'Test' FROM "user" u, country_registry.country c WHERE u.email = '`+email+`' AND c.code = 'UG'`)

	ask := map[string]string{"role": job, "department": "Programs", "country": "Uganda", "reason": "Two sub-counties have no officer", "replacement_or_new_role": "new_role"}
	r.refused(r.press("cceo", "/recruitment/new", "", ask), "do not have permission")
	r.refused(r.fills("hr", "/recruitment/new", map[string]string{"role": "", "country": "Uganda"}), "A role is required")
	r.kept(r.fills("hr", "/recruitment/new", ask), "submitted for approval")
	post := r.newest("hr_vacancy", `role = '`+job+`'`)
	r.shows("hr", "/recruitment", job)
	r.told("cd", "hr.vacancy_requested", post, 1)
	r.told("rvp", "hr.vacancy_requested", post, 0)
	r.refused(r.press("hr", "/recruitment/"+post, "", map[string]string{"decision": "approve"}), "Only country leadership")
	r.refused(r.fills("hr", "/candidate-pipeline/new", map[string]string{"vacancy_id": post, "name": "Journey Candidate", "email": email}), "not open")
	r.kept(r.fills("cd", "/recruitment/"+post, map[string]string{"decision": "approve", "reason": "Budgeted"}), "approved and open")
	r.told("hr", "hr.vacancy_decided", post, 1)
	r.refused(r.press("cd", "/recruitment/"+post, "", map[string]string{"decision": "approve"}), "not awaiting approval")
	r.logged("hr", post, "hr.vacancy_requested")
	r.logged("cd", post, "hr.vacancy_approved")

	apply := map[string]string{"vacancy_id": post, "name": "Journey Candidate", "email": email, "phone": "0700 000001", "consent": "on"}
	r.refused(r.fills("hr", "/candidate-pipeline/new", map[string]string{"vacancy_id": post, "name": "Journey Candidate"}), "name and email are required")
	r.kept(r.fills("hr", "/candidate-pipeline/new", apply), "recorded as applied")
	r.refused(r.fills("hr", "/candidate-pipeline/new", apply), "already applied")
	apply["name"], apply["email"] = "Journey Second", "journey.second@example.org"
	r.kept(r.fills("hr", "/candidate-pipeline/new", apply), "recorded as applied")
	other := "/candidate-pipeline/" + r.newest("hr_application", `vacancy_id = '`+post+`'`)
	r.refused(r.fills("hr", other, map[string]string{"to_stage": "rejected"}), "reason is required")
	r.kept(r.fills("hr", other, map[string]string{"to_stage": "rejected", "reason": "No field experience"}), "moved to rejected")
	r.refused(r.press("hr", other, "", map[string]string{"to_stage": "screening"}), "cannot move")

	record := r.one(`SELECT a.id FROM hr_application a JOIN hr_candidate n ON n.id = a.candidate_id WHERE n.email = '` + email + `'`)
	at := "/candidate-pipeline/" + record
	r.refused(r.press("hr", at, "", map[string]string{"to_stage": "offer", "reason": "Strong"}), "cannot move")
	r.refused(r.press("cd", at, "", map[string]string{"to_stage": "screening"}), "do not have permission")
	for _, stage := range []string{"screening", "interview", "reference_check"} {
		r.kept(r.fills("hr", at, map[string]string{"to_stage": stage, "interview_panel": "Two leads"}), "moved to")
	}
	r.refused(r.fills("hr", at, map[string]string{"to_stage": "offer"}), "reason is required")
	r.kept(r.fills("hr", at, map[string]string{"to_stage": "offer", "reason": "Best of the panel"}), "moved to offer")
	r.kept(r.fills("hr", at, map[string]string{"to_stage": "accepted"}), "offer accepted")
	r.shows("hr", "/candidate-pipeline", "Journey Candidate")
	r.refused(r.fills("hr", at, map[string]string{"role": "CCEO", "supervisor_staff_id": r.staffOf("pl1"), "start_date": time.Now().AddDate(2, 0, 0).Format(time.DateOnly)}), "first working day is within")
	r.kept(r.fills("hr", at, map[string]string{"role": "CCEO", "supervisor_staff_id": r.staffOf("pl1"), "start_date": time.Now().AddDate(0, 0, -45).Format(time.DateOnly)}), "onboarding has started")
	r.refused(r.press("hr", at, "", map[string]string{"role": "CCEO"}), "cannot move")
	user := r.one(`SELECT id FROM "user" WHERE email = '` + email + `'`)
	staff := r.one(`SELECT id FROM staff_profile WHERE user_id = '` + user + `'`)
	r.is(`SELECT u.active_role || '/' || u.status || '/' || sp.country || '/' || sp.onboarding_state FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id WHERE u.id = '`+user+`'`, "CCEO/pending_invited/Uganda/pending")
	r.is(`SELECT count(*) FROM staff_supervisor_assignment WHERE supervisee_id = '`+staff+`' AND supervisor_id = '`+r.staffOf("pl1")+`'`, "1")
	r.logged("hr", record, "hr.candidate_hired")
	r.kept(r.fills("hr", "/recruitment/"+post, map[string]string{"decision": "close", "reason": "Filled"}), "closed")

	plan := "/onboarding/" + r.one(`SELECT id FROM hr_onboarding_plan WHERE staff_id = '`+staff+`'`)
	r.shows("hr", "/onboarding", "Journey Candidate")
	r.refused(r.press("pl1", plan, "", map[string]string{"action": "close"}), "HR records that")
	r.refused(r.press("pl2", plan, "", map[string]string{"action": "confirm_readiness"}), "not found")
	r.refused(r.press("hr", plan, "", map[string]string{"action": "complete_tasks"}), "Tick the checklist")
	r.refused(r.press("hr", plan, "", map[string]string{"action": "close"}), "10 onboarding task(s) are still open")
	id := strings.TrimPrefix(plan, "/onboarding/")
	ticks := map[string]string{"action": "complete_tasks"}
	for _, item := range r.texts(`SELECT id FROM hr_onboarding_task WHERE plan_id = $1`, id) {
		ticks["task_"+item] = "on"
	}
	// The later check-ins are still to come, so nobody can say it was held.
	r.refused(r.press("hr", plan, "", ticks), "cannot be marked as held yet")
	r.put(`UPDATE hr_onboarding_task SET due_date = current_date - 1 WHERE plan_id = '` + id + `' AND due_date >= current_date`)
	r.kept(r.press("hr", plan, "", ticks), "10 checklist items marked done")
	// The direct supervisor, not Human Resources, says the person is ready.
	r.refused(r.press("hr", plan, "", map[string]string{"action": "confirm_readiness"}), "confirms this. Ask them first")
	r.refused(r.press("hr", plan, "", map[string]string{"action": "close"}), "has not confirmed")
	r.kept(r.press("hr", plan, "", map[string]string{"action": "ask_supervisor"}), "asked to confirm")
	r.told("pl1", "hr.onboarding.asked", id, 1)
	r.refused(r.press("pl1", plan, "", map[string]string{"action": "not_ready"}), "still missing")
	r.kept(r.press("pl1", plan, "", map[string]string{"action": "not_ready", "reason": "Has not led a visit"}), "is told")
	r.told("hr", "hr.onboarding.not_ready", id, 1)
	r.kept(r.press("hr", plan, "", map[string]string{"action": "ask_supervisor"}), "asked to confirm")
	r.kept(r.press("pl1", plan, "", map[string]string{"action": "confirm_readiness"}), "Readiness confirmed")
	r.logged("pl1", id, "hr.onboarding_not_ready", "hr.onboarding_readiness_confirmed")
	r.kept(r.press("hr", plan, "", map[string]string{"action": "close"}), "activated")
	r.is(`SELECT onboarding_state FROM staff_profile WHERE id = '`+staff+`'`, "active")
	r.refused(r.press("hr", plan, "", map[string]string{"action": "close"}), "already closed")
	r.refused(r.fills("hr", plan, map[string]string{"action": "probation", "decision": "extended"}), "reason is required")
	r.refused(r.fills("hr", plan, map[string]string{"action": "probation", "decision": "extended", "reason": "Late start", "extend_days": "900"}), "1 to 365")
	due := r.one(`SELECT due_date::text FROM hr_performance_review WHERE staff_id = '` + staff + `' AND review_type = 'probation'`)
	r.kept(r.fills("hr", plan, map[string]string{"action": "probation", "decision": "extended", "reason": "Late start", "extend_days": "20"}), "Probation decision recorded")
	r.is(`SELECT (due_date - '`+due+`'::date)::text FROM hr_performance_review WHERE staff_id = '`+staff+`' AND review_type = 'probation'`, "20")
	r.kept(r.fills("hr", plan, map[string]string{"action": "probation", "decision": "confirmed", "reason": "Met every aim"}), "Probation decision recorded")
	r.is(`SELECT status || '/' || stage FROM hr_performance_review WHERE staff_id = '`+staff+`' AND review_type = 'probation'`, "Confirmed/closed")

	// The person leaves: with work attached only when that is said, and the
	// account closes.
	today := time.Now().Format(time.DateOnly)
	leave := map[string]string{"staff_id": staff, "last_working_day": today, "exit_reason": "resignation", "handover_owner_id": staff}
	r.refused(r.fills("hr", "/offboarding/new", leave), "must be someone else")
	leave["handover_owner_id"] = r.staffOf("cceo")
	r.kept(r.fills("hr", "/offboarding/new", leave), "Offboarding started")
	exit := r.newest("hr_offboarding", `staff_id = '`+staff+`'`)
	school := r.newSchool("cceo", "JRN-201", "Leaving Officer Primary School")
	if _, err := admin.Exec(context.Background(), `UPDATE school SET account_owner_id = $1 WHERE id = $2`, staff, school); err != nil {
		t.Fatal(err)
	}
	r.refused(r.press("cd", "/offboarding/"+exit, "", nil), "do not have permission")
	r.refused(r.press("hr", "/offboarding/"+exit, "", nil), "Reassign this person's work before closing: 1 schools")
	r.kept(r.press("hr", "/offboarding/"+exit, "", map[string]string{"force": "on"}), "Offboarding closed")
	r.is(`SELECT u.status || '/' || sp.onboarding_state FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id WHERE u.id = '`+user+`'`, "disabled/exited")
	r.refused(r.press("hr", "/offboarding/"+exit, "", nil), "already closed")
	r.logged("hr", exit, "hr.offboarding_opened", "hr.offboarding_completed")
}

// A formal plan is recommended by the person's own lead, authorised by Human
// Resources, followed up with dated check-ins and ends in one outcome; an
// escalation opens the conduct case that follows its own steps.
func TestAnImprovementPlanGoesToItsOutcome(t *testing.T) {
	r := asPeople(t)
	staff := r.staffOf("cceo")
	clear(t, `DELETE FROM hr_recovery_check_in WHERE plan_id IN (SELECT id FROM hr_pip_plan WHERE staff_id = '`+staff+`' AND cause_evidence LIKE 'Journey%')`,
		`DELETE FROM hr_recovery_milestone WHERE plan_id IN (SELECT id FROM hr_pip_plan WHERE staff_id = '`+staff+`' AND cause_evidence LIKE 'Journey%')`,
		`DELETE FROM hr_pip_plan WHERE staff_id = '`+staff+`' AND cause_evidence LIKE 'Journey%'`,
		`DELETE FROM hr_relations_case WHERE description LIKE '%Journey%'`)
	start := time.Now().AddDate(0, 0, -20).Format(time.DateOnly)
	ask := map[string]string{"staff_id": staff, "cause": "workload", "start_date": start, "reason": "Journey: four weeks without a visit"}
	r.refused(r.press("pl2", "/recovery-plans/new", "", ask), "Choose someone you review")
	r.refused(r.fills("pl1", "/recovery-plans/new", map[string]string{"staff_id": staff}), "needs its reason")
	r.kept(r.fills("pl1", "/recovery-plans/new", ask), "waits for HR authorisation")
	id := r.newest("hr_pip_plan", `staff_id = '`+staff+`'`)
	at := "/recovery-plans/" + id
	r.opensDrawer("pl1", at, "HR authorises this plan")
	r.told("hr", "hr.plan_waiting", id, 1)
	r.told("cceo", "hr.own_plan", id, 0)
	r.refused(r.press("pl1", at, "", map[string]string{"note": "x", "held_on": start}), "while a plan is active")
	r.refused(r.press("pl2", at, "", nil), "not found")
	r.refused(r.press("cceo", at, "", nil), "do not have permission")
	r.refused(r.fills("hr", at, nil), "Record the agreed action plan")
	r.kept(r.fills("hr", at, map[string]string{"action_plan": "Two visits each week, agreed with the lead"}), "authorised")
	r.told("cceo", "hr.own_plan", id, 1)
	r.told("pl1", "hr.team_plan", staff, 1)
	r.shows("cceo", "/performance-conversation", "Your improvement plan", "Two visits each week")
	r.is(`SELECT count(*) FROM hr_recovery_milestone WHERE plan_id = '`+id+`'`, "3")
	today, later := time.Now().Format(time.DateOnly), time.Now().AddDate(0, 0, 2).Format(time.DateOnly)
	step := r.one(`SELECT id FROM hr_recovery_milestone WHERE plan_id = '` + id + `' ORDER BY due_date LIMIT 1`)
	r.refused(r.fills("pl1", at, map[string]string{"held_on": later, "note": "Going well"}), "in the future")
	r.refused(r.fills("pl1", at, map[string]string{"held_on": today}), "what the check-in found")
	r.kept(r.fills("pl1", at, map[string]string{"held_on": today, "note": "Three visits made", "milestone_id": step}), "Check-in recorded")
	r.refused(r.fills("pl1", at, map[string]string{"held_on": today, "note": "Again", "milestone_id": step}), "already complete")
	r.opensDrawer("hr", at, "Three visits made")
	r.refused(r.fills("hr", at, map[string]string{"outcome": "completed"}), "decision note")
	r.kept(r.fills("hr", at, map[string]string{"outcome": "extended", "note": "Another month"}), "Outcome recorded")
	r.kept(r.fills("hr", at, map[string]string{"outcome": "escalated", "note": "Journey: visits claimed but not made"}), "Outcome recorded")
	r.refused(r.press("hr", at, "", map[string]string{"outcome": "completed", "note": "x"}), "nothing to record")
	r.logged("pl1", id, "hr.pip_recommended", "hr.recovery_check_in_recorded")
	r.logged("hr", id, "hr.pip_activated", "hr.recovery_escalated_to_conduct")

	matter := r.one(`SELECT escalated_case_id FROM hr_pip_plan WHERE id = '` + id + `'`)
	r.is(`SELECT case_type || '/' || status || '/' || is_confidential FROM hr_relations_case WHERE id = '`+matter+`'`, "conduct/submitted/true")
	r.walksCase(matter, false)
}

// walksCase takes an open case to its end as Human Resources.
func (r recordPages) walksCase(id string, disciplinary bool) {
	r.Helper()
	at := "/employee-relations/" + id
	r.refused(r.press("cd", at, "", map[string]string{"to_status": "triage"}), "do not have permission")
	r.refused(r.press("hr", at, "", map[string]string{"to_status": "action", "note": "x"}), "cannot move")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "triage"}), "restricted triage")
	r.refused(r.fills("hr", at, map[string]string{"to_status": "investigation"}), "investigator must be named")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "investigation", "investigator_id": r.one(`SELECT id FROM "user" WHERE email = 'hr@edify.org'`)}), "investigation")
	r.refused(r.fills("hr", at, nil), "Findings are required")
	r.kept(r.fills("hr", at, map[string]string{"note": "The visits were not made"}), "findings recorded")
	action := map[string]string{"note": "A written warning"}
	if disciplinary {
		r.refused(r.fills("hr", at, action), "sanction")
		action["sanction"] = "written_warning"
	}
	r.kept(r.fills("hr", at, action), "action decided")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "appeal", "note": "The officer appeals"}), "under appeal")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "resolved"}), "resolved")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "closed"}), "closed")
	r.is(`SELECT findings || '/' || action_taken || '/' || (closed_at IS NOT NULL) FROM hr_relations_case WHERE id = '`+id+`'`, "The visits were not made/A written warning/true")
	r.logged("hr", id, "hr.er_case_opened", "hr.er_case_triage", "hr.er_case_investigation", "hr.er_case_findings", "hr.er_case_action", "hr.er_case_closed")
}

// Human Resources' own registers: a case, an incident, pay, the papers the law
// asks for, a survey and an award each go through their steps and leave one
// line of audit a step.
func TestTheHRRegistersKeepEveryStep(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM hr_compensation`)
	staff, today := r.staffOf("cceo"), time.Now().Format(time.DateOnly)
	clear(t, `DELETE FROM hr_relations_case WHERE description LIKE '%Journey%'`, `DELETE FROM hr_safety_incident WHERE description LIKE 'Journey%'`,
		`DELETE FROM hr_employee_compliance_record WHERE requirement_id IN (SELECT id FROM hr_compliance_requirement WHERE name LIKE 'Journey%')`,
		`DELETE FROM hr_compliance_requirement WHERE name LIKE 'Journey%'`, `DELETE FROM hr_pulse_survey WHERE title LIKE 'Journey%'`,
		`DELETE FROM hr_staff_recognition WHERE citation LIKE 'Journey%'`)

	r.refused(r.fills("hr", "/employee-relations/new", map[string]string{"case_type": "dispute", "description": "Journey: a dispute", "subject_staff_id": staff}), "names both parties")
	r.kept(r.fills("hr", "/employee-relations/new", map[string]string{"case_type": "disciplinary", "description": "Journey: a disciplinary matter", "subject_staff_id": staff, "is_confidential": "on"}), "opened")
	r.walksCase(r.newest("hr_relations_case", `description LIKE 'Journey: a disc%'`), true)

	incident := map[string]string{"category": "road_traffic", "affected_staff_id": staff, "incident_date": time.Now().AddDate(0, 0, 3).Format(time.DateOnly), "description": "Journey: slipped off the road", "days_lost": "2"}
	r.refused(r.fills("hr", "/health-safety/new", incident), "in the future")
	incident["incident_date"] = today
	r.kept(r.fills("hr", "/health-safety/new", incident), "reported")
	id := r.newest("hr_safety_incident", `description LIKE 'Journey%'`)
	at := "/health-safety/" + id
	r.refused(r.press("cd", at, "", map[string]string{"to_status": "investigating"}), "do not have permission")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "investigating"}), "investigating")
	r.refused(r.fills("hr", at, map[string]string{"to_status": "closed"}), "corrective action before")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "action", "corrective_action": "New tyres"}), "corrective action in progress")
	r.kept(r.fills("hr", at, map[string]string{"to_status": "closed"}), "closed")
	r.logged("hr", id, "hr.safety_incident_reported", "hr.safety_incident_investigating", "hr.safety_incident_action", "hr.safety_incident_closed")

	pay := "/compensation-benefits/" + staff
	r.refused(r.fills("hr", pay, map[string]string{"base_salary": "-5"}), "cannot be negative")
	r.refused(r.press("cceo", pay, "", map[string]string{"base_salary": "9000000"}), "do not have permission")
	r.refused(r.fills("hr", "/compensation-benefits/"+r.staffOf("hr"), map[string]string{"base_salary": "9000000"}), "your own compensation")
	r.kept(r.fills("hr", pay, map[string]string{"base_salary": "2500000", "allowances": "300000", "salary_band": "B2", "effective_date": today, "status": "Approved"}), "Compensation saved")
	r.is(`SELECT base_salary::int || '/' || allowances::int || '/' || status FROM hr_compensation WHERE staff_id = '`+staff+`'`, "2500000/300000/Approved")
	r.opensDrawer("hr", pay, "2500000", "B2")

	r.kept(r.fills("hr", "/compliance-register/requirement", map[string]string{"name": "Journey driving permit", "country": "Uganda", "is_mandatory": "on"}), "")
	r.refused(r.fills("hr", "/compliance-register/requirement", map[string]string{"name": "Journey driving permit", "country": "Uganda"}), "already exists")
	need := r.newest("hr_compliance_requirement", `name = 'Journey driving permit'`)
	r.kept(r.fills("hr", "/compliance-register/new", map[string]string{"staff_id": staff, "requirement_id": need, "document_url": "https://example.org/permit"}), "is compliant")
	paper := r.newest("hr_employee_compliance_record", `requirement_id = '`+need+`'`)
	r.kept(r.fills("hr", "/compliance-register/"+paper, map[string]string{"expiry_date": time.Now().AddDate(0, 0, -1).Format(time.DateOnly), "document_url": "https://example.org/permit"}), "is expired")
	r.shows("hr", "/compliance-register", "Journey driving permit")

	survey := map[string]string{"title": "Journey pulse", "closes_on": time.Now().AddDate(0, 0, -2).Format(time.DateOnly)}
	for _, item := range r.drawer("hr", "/pulse-surveys/new").GetItems() {
		if f := item.GetField(); strings.HasPrefix(f.GetName(), "country") {
			survey[f.GetName()] = "on"
			break
		}
	}
	r.refused(r.press("hr", "/pulse-surveys/new", "", survey), "cannot close before it opens")
	survey["closes_on"] = time.Now().AddDate(0, 0, 14).Format(time.DateOnly)
	r.kept(r.press("hr", "/pulse-surveys/new", "", survey), "")
	pulse := r.newest("hr_pulse_survey", `title = 'Journey pulse'`)
	r.opensDrawer("hr", "/pulse-surveys/"+pulse, "Shown once 5 people have answered")
	r.kept(r.press("hr", "/pulse-surveys/"+pulse, "", nil), "closed")
	r.refused(r.press("hr", "/pulse-surveys/"+pulse, "", nil), "This survey is closed")

	r.refused(r.fills("hr", "/recognition/new", map[string]string{"staff_id": r.staffOf("hr"), "category": "teamwork", "citation": "Journey", "awarded_on": today}), "recognise yourself")
	r.kept(r.fills("hr", "/recognition/new", map[string]string{"staff_id": staff, "category": "teamwork", "citation": "Journey: led the week", "awarded_on": today}), "")
	r.told("cceo", "hr.staff_recognised", r.newest("hr_staff_recognition", `citation LIKE 'Journey%'`), 1)
	r.shows("hr", "/recognition", "Journey: led the week")
}

// What leadership or Human Resources turns down says why, and only to the
// people who asked.
func TestWhatIsTurnedDownSaysWhy(t *testing.T) {
	r := asPeople(t)
	const job = "Journey Declined Post"
	staff := r.staffOf("cceo")
	clear(t, `DELETE FROM hr_vacancy WHERE role = '`+job+`'`, `DELETE FROM hr_pip_plan WHERE staff_id = '`+staff+`' AND cause_evidence LIKE 'Journey%'`)

	r.kept(r.fills("hr", "/recruitment/new", map[string]string{"role": job, "department": "Programs", "country": "Uganda", "reason": "Growth", "replacement_or_new_role": "new_role"}), "submitted for approval")
	post := r.newest("hr_vacancy", `role = '`+job+`'`)
	r.refused(r.fills("cd", "/recruitment/"+post, map[string]string{"decision": "decline"}), "Say why")
	r.kept(r.fills("cd", "/recruitment/"+post, map[string]string{"decision": "decline", "reason": "No budget this year"}), "declined")
	r.told("hr", "hr.vacancy_decided", post, 1)
	r.opensDrawer("hr", "/recruitment/"+post, "No budget this year")
	r.refused(r.press("cd", "/recruitment/"+post, "", map[string]string{"decision": "approve"}), "not awaiting approval")
	r.logged("cd", post, "hr.vacancy_declined")

	r.kept(r.fills("pl1", "/recovery-plans/new", map[string]string{"staff_id": staff, "cause": "workload", "start_date": time.Now().Format(time.DateOnly), "reason": "Journey: late reports"}), "waits for HR authorisation")
	id := r.newest("hr_pip_plan", `staff_id = '`+staff+`' AND cause_evidence LIKE 'Journey%'`)
	at := "/recovery-plans/" + id
	r.refused(r.fills("hr", at, map[string]string{"decision": "refuse"}), "Say why")
	r.kept(r.fills("hr", at, map[string]string{"decision": "refuse", "note": "Coach first"}), "does not start")
	r.told("cceo", "hr.own_plan", id, 0)
	r.logged("hr", id, "hr.pip_not_started")
}

// Human Resources' records stay with Human Resources, administrators and the
// person's managers: Impact Assessment is refused every one of them, and
// keeps its own leave and conversation (owner, 2026-12-30).
func TestImpactAssessmentOpensNoHumanResourcesRecord(t *testing.T) {
	r := asPeople(t)
	for _, page := range []string{"/hr-today", "/hr-analytics", "/onboarding", "/offboarding", "/recovery-plans", "/employee-relations", "/compensation-benefits",
		"/compliance-register", "/recognition", "/recruitment", "/candidate-pipeline", "/leave/approvals", "/hr/performance-cycle"} {
		r.refuses(page, "ia")
	}
	r.shows("ia", "/performance-conversation")
}
