//go:build integration

package integration

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// staffOf is an account's staff profile.
func (r recordPages) staffOf(who string) string {
	r.Helper()
	return r.one(`SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = '` + who + `@edify.org'`)
}

// told checks how many open notices of an event an account holds about a
// record.
func (r recordPages) told(who, event, record string, want int) {
	r.Helper()
	r.is(`SELECT count(*) FROM notification n JOIN "user" u ON u.id = n.recipient_id WHERE u.email = '`+who+`@edify.org'
 AND n.source_event_type = '`+event+`' AND n.context_id = '`+record+`' AND n.resolved_at IS NULL`, strconv.Itoa(want))
}

// Journey 12 of the acceptance list: an officer asks for leave over planned
// work, the person named as cover is asked and declines, the lead names
// another and approves, the balance is charged, the planned work is marked and
// the officer told to move it, and a request nobody has decided can be taken
// back.
func TestLeaveGoesFromTheRequestToThePlan(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	school := r.newSchool("cceo", "JRN-112", "Hillview Rest Primary School")
	day := nextWorkday(40)
	first, _ := time.Parse(time.DateOnly, day)
	last := first.AddDate(0, 0, 2).Format(time.DateOnly)
	staff := r.staffOf("cceo")
	const visit = "journeyleavevisit0001"
	if _, err := admin.Exec(ctx, `INSERT INTO activity SELECT (json_populate_record(a, json_build_object('id', $1::text, 'school_id', $2::text, 'planned_date', $3::text,
 'scheduled_date', $3::text || 'T08:00:00+03:00', 'end_date', NULL, 'status', 'scheduled', 'responsible_staff_id', $4::text, 'deleted_at', NULL))).*
 FROM activity a WHERE a.activity_type = 'school_visit' AND a.delivery_type = 'staff' AND a.deleted_at IS NULL ORDER BY a.id LIMIT 1`, visit, school, day, staff); err != nil {
		t.Fatalf("no visit to copy: %v", err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, `DELETE FROM activity WHERE id = $1`, visit) })

	const ask = "/personal-time-off/request"
	form := func(from, to, cover string) map[string]string {
		return map[string]string{"type": "personal_time_off", "start_date": from, "end_date": to, "covering_staff": cover,
			"coverage_notes": "Two visits and one meeting", "emergency_contact": "0700 000000"}
	}
	covers := []string{}
	for _, item := range r.drawer("cceo", ask).GetItems() {
		if f := item.GetField(); f.GetName() == "covering_staff" {
			for _, o := range f.GetOptions() {
				if o.GetValue() != "" {
					covers = append(covers, o.GetValue())
				}
			}
		}
	}
	if len(covers) < 2 {
		t.Fatalf("the request offers %d people as cover", len(covers))
	}
	account := func(profile string) string {
		return r.one(`SELECT split_part(u.email, '@', 1) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = '` + profile + `'`)
	}
	lead := "pl1"
	peers := []string{}
	for _, c := range covers {
		if account(c) != lead {
			peers = append(peers, c)
		}
	}
	peer := peers[0]
	r.refused(r.fills("cceo", ask, form(last, day, peer)), "End date cannot be before")
	r.refused(r.fills("cceo", ask, form(day, first.AddDate(0, 0, 90).Format(time.DateOnly), peer)), "Insufficient balance")
	r.kept(r.fills("cceo", ask, form(day, last, peer)), "submitted successfully")
	request := r.one(`SELECT id FROM leave WHERE staff_id = '` + staff + `' ORDER BY created_at DESC LIMIT 1`)
	days := r.one(`SELECT days_charged FROM leave WHERE id = '` + request + `'`)
	r.refused(r.fills("cceo", ask, form(day, last, peer)), "You already have pending leave")
	balance := `SELECT pending || '/' || approved || '/' || (entitlement - remaining) FROM leave_balance WHERE staff_id = '` + staff + `' AND leave_type = 'personal_time_off' AND year = ` + day[:4]
	r.is(balance, days+"/0/"+days)
	r.told(lead, "leave_requested", request, 1)
	r.told(account(peer), "leave_coverage_proposed", request, 1)
	r.shows("cceo", "/personal-time-off", day, "/personal-time-off/"+request+"/cancel")

	// Only the officer's own lead decides, and not while the cover says no.
	decide := "/leave/approvals/" + request
	r.refused(r.press("pl2", decide+"/approve", "", nil), "your own team")
	r.refused(r.press("cceo", decide+"/approve", "", nil), "do not have permission")
	r.refused(r.press("pl2", "/personal-time-off/"+request+"/cancel", "", nil), "Only the person who asked")
	r.refused(r.press("cceo", "/leave/coverage/"+request+"/accept", "", nil), "not the designated covering")
	r.kept(r.press(account(peer), "/leave/coverage/"+request+"/decline", "", nil), "declined")
	r.told(account(peer), "leave_coverage_proposed", request, 0)
	r.refused(r.press(lead, decide+"/approve", "", nil), "declined to cover")
	r.kept(r.fills(lead, decide+"/reassign", map[string]string{"covering_staff": covers[len(covers)-1]}), "Coverage reassigned")
	second := account(covers[len(covers)-1])
	r.kept(r.press(second, "/leave/coverage/"+request+"/accept", "", nil), "accepted")
	r.shows(lead, "/leave/approvals?id="+request, "Leave")
	r.kept(r.fills(lead, decide+"/approve", nil), "Leave approved")
	r.refused(r.press(lead, decide+"/approve", "", nil), "already approved")
	r.refused(r.press("cceo", "/personal-time-off/"+request+"/cancel", "", nil), "already approved")
	r.is(balance, "0/"+days+"/"+days)
	r.is(`SELECT count(*) FROM temporary_coverage_assignment WHERE leave_request_id = '`+request+`' AND status = 'active'`, "1")
	r.told(lead, "leave_requested", request, 0)

	// The planned visit is marked, and the officer told to move it.
	r.shows("cceo", "/calendar?year="+day[:4]+"&month="+strings.TrimPrefix(day[5:7], "0"), "Reschedule 1 activity in", " leave\"")
	r.is(`SELECT count(*) FROM notification n JOIN "user" u ON u.id = n.recipient_id WHERE u.email = 'cceo@edify.org' AND n.source_event_type = 'activity_on_day_off'
 AND n.resolved_at IS NULL AND n.body ILIKE '%on leave%'`, "1")

	// A request nobody has decided is taken back, and its days come back too.
	later := first.AddDate(0, 0, 7).Format(time.DateOnly)
	r.kept(r.fills("cceo", ask, form(later, later, peer)), "submitted successfully")
	extra := r.one(`SELECT id FROM leave WHERE staff_id = '` + staff + `' ORDER BY created_at DESC LIMIT 1`)
	r.kept(r.fills("cceo", "/personal-time-off/"+extra+"/cancel", nil), "cancelled")
	r.is(`SELECT status || '/' || coverage_status FROM leave WHERE id = '`+extra+`'`, "cancelled/Cancelled")
	r.is(balance, "0/"+days+"/"+days)
	r.told(lead, "leave_requested", extra, 0)
	r.refused(r.press(lead, "/leave/approvals/"+extra+"/approve", "", nil), "already cancelled")
	r.kept(r.fills("cceo", ask, form(later, later, peer)), "submitted successfully")

	// The lead returns it, passes it up, or says no with a reason.
	newest := func() string {
		return "/leave/approvals/" + r.newest("leave", `staff_id = '`+staff+`'`)
	}
	returned := newest()
	r.declined(r.press("pl2", returned+"/return", "", map[string]string{"reason": "Not yours"}))
	r.kept(r.fills(lead, returned+"/return", map[string]string{"reason": "Pick another week"}), "")
	r.told("cceo", "leave_returned", strings.TrimPrefix(returned, "/leave/approvals/"), 1)
	r.declined(r.press(lead, returned+"/approve", "", nil))
	r.kept(r.fills("cceo", ask, form(later, later, peer)), "submitted successfully")
	refused := newest()
	r.declined(r.press("cceo", refused+"/escalate", "", map[string]string{"reason": "Me"}))
	r.kept(r.fills(lead, refused+"/escalate", map[string]string{"reason": "Needs the Country Director"}), "")
	// Human Resources finds it without choosing a status.
	r.shows("hr", "/leave/approvals", strings.TrimPrefix(refused, "/leave/approvals/"), "Waiting for a decision")
	r.kept(r.fills("hr", refused+"/reject", map[string]string{"reason": "The week is full"}), "")
	r.is(balance, "0/"+days+"/"+days)

	// Human Resources ends an arranged cover.
	revoke := "/leave/coverage/" + r.one(`SELECT id FROM temporary_coverage_assignment WHERE leave_request_id = '`+request+`'`) + "/revoke"
	r.declined(r.press("cceo", revoke, "", nil))
	r.kept(r.fills("hr", revoke, map[string]string{"reason": "Back early"}), "")
	r.is(`SELECT count(*) FROM temporary_coverage_assignment WHERE leave_request_id = '`+request+`' AND status = 'active'`, "0")
}

// The Regional Vice President has no manager in the platform: Human Resources
// decides their leave, and nobody else (owner, 2026-12-30).
func TestHumanResourcesDecidesTheVicePresidentsLeave(t *testing.T) {
	r := asPeople(t)
	day := nextWorkday(50)
	cover := ""
	for _, item := range r.drawer("rvp", "/personal-time-off/request").GetItems() {
		if f := item.GetField(); f.GetName() == "covering_staff" {
			for _, o := range f.GetOptions() {
				if cover == "" {
					cover = o.GetValue()
				}
			}
		}
	}
	r.kept(r.fills("rvp", "/personal-time-off/request", map[string]string{"type": "personal_time_off", "start_date": day, "end_date": day, "covering_staff": cover,
		"coverage_notes": "One meeting", "emergency_contact": "0700 000000"}), "submitted successfully")
	at := "/leave/approvals/" + r.newest("leave", `staff_id = '`+r.staffOf("rvp")+`'`)
	r.declined(r.press("rvp", at+"/approve", "", nil))
	r.declined(r.press("cd", at+"/approve", "", nil))
	r.shows("hr", "/leave/approvals", strings.TrimPrefix(at, "/leave/approvals/"))
	r.kept(r.fills("hr", at+"/approve", nil), "Leave approved")
}

// Journey 13 of the acceptance list: Human Resources drafts the year's
// agreements and opens each conversation, nobody writes outside one, the
// officer reflects before the lead reviews, sign-off locks it until Human
// Resources reopens it, and the year ends with a calibrated, acknowledged and
// archived rating.
func TestAPerformanceReviewGoesFromTheDraftToTheArchive(t *testing.T) {
	r := asPeople(t)
	year := time.Now().Year()
	if time.Now().Month() >= time.October {
		year++
	}
	fy := strconv.Itoa(year)
	const cycle, conversation = "/hr/performance-cycle", "/performance-conversation"
	opens := func(window string) {
		t.Helper()
		r.kept(r.fills("hr", cycle+"/activate?fy="+fy, map[string]string{"window": window}), "snapshots frozen")
	}
	r.refused(r.press("cceo", cycle+"/open?fy="+fy, "", nil), "do not have permission")
	r.kept(r.fills("hr", cycle+"/open?fy="+fy, nil), "draft agreements ready")
	review := r.one(`SELECT id FROM hr_performance_review WHERE staff_id = '` + r.staffOf("cceo") + `' AND fy = '` + fy + `' AND review_type = 'annual_priorities'`)
	if r.one(`SELECT count(*) FROM hr_performance_priority WHERE review_id = '`+review+`'`) == "0" {
		if _, err := admin.Exec(context.Background(), `INSERT INTO hr_performance_priority (id, created_at, updated_at, review_id, sequence, priority_layer, strategic_alignment, outcome_statement,
 metric_key, weight, target_number, target, is_mandatory, status) VALUES ('journeypriority0001', now(), now(), $1, 1, 'org', 'Journey', 'Visit every school', 'direct_visits', 100, 40, '40 visits', true, 'not_assessed')`, review); err != nil {
			t.Fatal(err)
		}
	}
	priority := r.one(`SELECT id FROM hr_performance_priority WHERE review_id = '` + review + `' ORDER BY sequence LIMIT 1`)
	at, says := cycle+"/"+review, conversation+"/priority/"+priority
	agree := conversation + "/" + review + "/agree-priorities"
	r.declined(r.press("cceo", agree, "", nil))
	r.declined(r.press("pl2", agree, "", nil))
	// The seed's agreement may be agreed already: this year starts again.
	r.put(`UPDATE hr_performance_review SET stage = 'priorities_draft' WHERE id = '` + review + `'`)
	send := conversation + "/" + review + "/send-priorities"
	r.refused(r.press("pl1", send, "", nil), "Only the employee")
	r.kept(r.fills("cceo", send, map[string]string{"note": "Two schools are far"}), "Your priorities are with")
	r.told("pl1", "hr.priorities_sent", r.staffOf("cceo"), 1)
	r.refused(r.press("cceo", send, "", nil), "with your manager already")
	r.kept(r.fills("hr", at+"/return", map[string]string{"reason": "Add the training days"}), "")
	r.told("cceo", "hr.priorities_returned", review, 1)
	r.kept(r.fills("cceo", send, nil), "Your priorities are with")
	r.kept(r.fills("pl1", agree, nil), "priorities are agreed")
	r.told("cceo", "hr.priorities_agreed", review, 1)
	r.kept(r.fills("hr", at+"/return", map[string]string{"reason": "One figure is wrong"}), "")
	r.kept(r.fills("hr", at+"/approve", nil), "Agreement approved")
	r.refused(r.press("hr", at+"/approve", "", nil), "approved and locked already")

	mine := map[string]string{"employee_reflection": "Reached most schools", "employee_rating": "met"}
	theirs := map[string]string{"manager_assessment": "Good year", "manager_rating": mine["employee_rating"], "agreed_action": "Plan earlier"}
	if r.one(`SELECT active_window FROM hr_performance_cycle WHERE fy = '`+fy+`'`) != "none" {
		r.kept(r.fills("hr", cycle+"/close?fy="+fy, nil), "locked again")
	}
	r.refused(r.press("cceo", says+"/employee", "", mine), "locked outside an HR-activated window")
	opens("q1")
	r.refused(r.press("pl1", says+"/employee", "", mine), "Only the employee")
	r.refused(r.press("cceo", says+"/manager", "", theirs), "may write the manager columns")
	r.refused(r.press("pl2", says+"/manager", "", theirs), "may write the manager columns")
	r.refused(r.press("hr", says+"/manager", "", theirs), "HR oversees the cycle")
	sign := conversation + "/" + review + "/sign-off"
	r.refused(r.press("pl1", sign, "", nil), "has not saved their reflection")
	r.kept(r.fills("cceo", says+"/employee", mine), "")
	r.shows("pl1", conversation+"?staff="+r.staffOf("cceo"), "Reached most schools")
	r.kept(r.fills("pl1", says+"/manager", theirs), "")
	// A value is reflected on in the same way as a priority.
	value := conversation + "/value/" + r.one(`SELECT id FROM hr_value_commitment WHERE review_id = '`+review+`' ORDER BY id LIMIT 1`)
	r.declined(r.press("pl2", value+"/manager", "", map[string]string{"manager_evidence": "Not mine"}))
	r.kept(r.fills("cceo", value+"/employee", map[string]string{"employee_reflection": "Prayed with each school"}), "")
	r.kept(r.fills("pl1", value+"/manager", map[string]string{"manager_evidence": "Seen every week"}), "")
	r.is(`SELECT employee_reflection || '/' || manager_evidence FROM hr_value_commitment WHERE id = '`+strings.TrimPrefix(value, conversation+"/value/")+`'`, "Prayed with each school/Seen every week")
	r.kept(r.fills("pl1", sign, nil), "signed off and locked")
	r.refused(r.press("cceo", says+"/employee", "", mine), "signed off")
	r.refused(r.press("pl1", at+"/reopen", "", map[string]string{"reason": "x"}), "do not have permission")
	r.shows("hr", cycle+"?fy="+fy, at+"/reopen")
	r.refused(r.press("hr", at+"/reopen", "", map[string]string{"reason": " "}), "requires a reason")
	r.kept(r.fills("hr", at+"/reopen", map[string]string{"reason": "A name was wrong"}), "reopened")
	mine["employee_reflection"] = "Reached every school"
	r.kept(r.fills("cceo", says+"/employee", mine), "")
	r.kept(r.fills("pl1", sign, nil), "signed off and locked")

	// The year's end: each step only after the one before it.
	opens("year_end")
	r.kept(r.fills("cceo", says+"/employee", mine), "")
	r.kept(r.fills("pl1", sign, nil), "signed off and locked")
	final := conversation + "/" + review + "/acknowledge"
	r.refused(r.press("hr", at+"/calibrate", "", nil), "quality review")
	r.refused(r.press("hr", at+"/confirm_rating", "", map[string]string{"rating": mine["employee_rating"]}), "before SLT calibration")
	r.refused(r.press("cceo", final, "", nil), "no confirmed final rating")
	r.kept(r.fills("hr", r.link("hr", cycle+"?fy="+fy, review, "submit_calibration"), nil), "Ready for SLT")
	r.kept(r.fills("hr", at+"/calibrate", map[string]string{"note": "Agreed"}), "Calibration recorded")
	r.refused(r.press("hr", at+"/submit_calibration", "", nil), "has not been calibrated")
	r.kept(r.fills("hr", at+"/confirm_rating", map[string]string{"rating": mine["employee_rating"]}), "Final rating confirmed")
	r.refused(r.press("hr", at+"/archive", "", nil), "only after the employee acknowledges")
	r.refused(r.press("pl1", final, "", nil), "Only the employee")
	r.kept(r.fills("cceo", final, nil), "acknowledged")
	r.kept(r.fills("hr", at+"/archive", nil), "signed and archived")
	r.refused(r.press("hr", at+"/approve", "", nil), "approved and locked already")
	r.is(fmt.Sprintf(`SELECT stage || '/' || rating FROM hr_performance_review WHERE id = '%s'`, review), "signed_and_archived/"+mine["employee_rating"])
	r.kept(r.fills("hr", cycle+"/close?fy="+fy, nil), "locked again")
}
