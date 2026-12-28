//go:build integration

package integration

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// What the Regional Program Lead spends is asked for once, approved by the
// Regional Vice President alone, paid and received, and accounted for up the
// same line. A Country Director decides on none of it (RPL-22 to RPL-26).
func TestTheRegionalLeadsMoneyGoesToTheVicePresident(t *testing.T) {
	r, _ := startProgram(t)
	r.dropsMeetingWork()
	r.tokens["accountant"] = sessionOf(t, "accountant@edify.org", seededPassword).GetAccessToken()
	day := openDay(time.Now().UTC().Truncate(24 * time.Hour))
	r.saves("rpl", meetingRoot+"/plan", r.plan(day, "time", "23:00", "minutes", "30", "mode", "physical", "venue", "Kampala office", "expect", "12"))
	meeting := meetingRoot + "/" + r.newest()
	activity := r.text(`SELECT activity_id FROM org_structure.online_session WHERE id::text = $1`, r.newest())
	owner := r.ids["rpl"]
	t.Cleanup(func() {
		for _, table := range []string{"ia_verification_checklist", "ia_verification_decision"} {
			r.exec(`DELETE FROM `+table+` WHERE verification_id IN (SELECT id FROM ia_verification WHERE activity_id = $1)`, activity)
		}
		for _, table := range []string{"evidence_record", "ia_verification_history", "ia_verification", "activity_timeline_event", "finance_audit_log", "netsuite_expense_record"} {
			r.exec(`DELETE FROM `+table+` WHERE activity_id = $1`, activity)
		}
		for _, sql := range []string{`DELETE FROM weekly_fund_request_line WHERE weekly_fund_request_id IN (SELECT id FROM weekly_fund_request WHERE responsible_user = $1)`,
			`DELETE FROM accountability_record WHERE activity_id IN (SELECT activity_id FROM advance_request WHERE responsible_user_id = $1)`,
			`DELETE FROM advance_request WHERE responsible_user_id = $1`, `DELETE FROM weekly_fund_request WHERE responsible_user = $1`} {
			r.exec(sql, owner)
		}
	})

	// The activity's own page and the week's request name the same cost.
	cost := r.text(`SELECT sum(total_cost)::bigint::text FROM activity_schedule_cost_line WHERE activity_id = $1`, activity)
	n, err := strconv.Atoi(cost)
	if err != nil || n < 1000 {
		t.Fatalf("the meeting costs %q", cost)
	}
	r.shows("rpl", "/my-plan/"+activity, cost[:len(cost)-3]+","+cost[len(cost)-3:])
	// One NetSuite code clears one advance, so accounts for an activity with
	// several cost lines are refused for every role (the owner is to decide,
	// docs/migration/189): this meeting keeps one.
	kept := r.text(`SELECT min(id) FROM activity_schedule_cost_line WHERE activity_id = $1`, activity)
	for _, sql := range []string{`DELETE FROM weekly_fund_request_line WHERE activity_budget_line_id IN (SELECT id FROM activity_schedule_cost_line WHERE activity_id = $1 AND id <> $2)`,
		`DELETE FROM advance_request WHERE activity_id = $1 AND budget_line_id <> $2`, `DELETE FROM activity_schedule_cost_line WHERE activity_id = $1 AND id <> $2`} {
		r.exec(sql, activity, kept)
	}
	cost = r.text(`SELECT total_cost::bigint::text FROM activity_schedule_cost_line WHERE activity_id = $1`, activity)
	monday := day.AddDate(0, 0, -(int(day.Weekday())+6)%7).Format(time.DateOnly)
	r.page("rpl", "/fund-requests/weekly?week="+monday)
	week := r.text(`SELECT weekly_fund_request_id FROM weekly_fund_request_line l JOIN activity_schedule_cost_line c ON c.id = l.activity_budget_line_id WHERE c.activity_id = $1 LIMIT 1`, activity)
	r.exec(`UPDATE weekly_fund_request SET total_amount = $2::bigint WHERE id = $1`, week, cost)
	stands := func(want string) {
		t.Helper()
		r.is(want, `SELECT status FROM weekly_fund_request WHERE id = $1`, week)
	}
	const (
		budget   = "/regional/budget"
		waiting  = "waiting for you"
		requests = budget + "/requests/"
	)
	send := "/fund-requests/weekly/" + week
	r.saves("rpl", send+"/confirm", nil)
	stands("submitted_to_rvp")
	r.is("1", `SELECT count(DISTINCT recipient_id)::text FROM notification WHERE recipient_id <> $2 AND (context_id = $1 OR target_route LIKE '%' || $1 || '%')`, week, owner)

	r.shows("rvp", budget, waiting, "Fund request")
	r.shows("rvp", "/todos", "Approve a Fund Request")
	for _, who := range []string{"rpl", "cd", "accountant", "otc"} {
		r.refuses(who, send+"/approve", nil, "")
		r.refuses(who, requests+week+"/approve", nil, "")
		r.refuses(who, requests+week+"/return", map[string]string{"reason": "Not needed."}, "")
	}
	stands("submitted_to_rvp")

	// Sent back with a reason, corrected, and sent again.
	r.saves("rvp", requests+week+"/return", map[string]string{"reason": "Hold it online instead."})
	stands("returned_by_cd")
	r.shows("rpl", "/fund-requests/weekly?week="+monday, "Hold it online instead.")
	r.saves("rpl", send+"/confirm", nil)
	stands("submitted_to_rvp")
	r.saves("rvp", requests+week+"/approve", nil)
	stands("confirmed_for_advance")
	if strings.Contains(r.page("rvp", budget), waiting) {
		t.Error("a decided request still waits")
	}

	r.saves("accountant", "/finance/actions/drawer?action=disburse_advance&request_id="+week, map[string]string{"amount": cost, "method": "cash", "reference": "R-1"})
	stands("disbursed")
	r.saves("rpl", send+"/confirm-receipt", map[string]string{"bank_message_received": "yes"})
	r.saves("rpl", meeting+"/start", nil)
	r.saves("rpl", meeting+"/attendance", map[string]string{"ids": r.text(`SELECT id::text FROM org_structure.meeting_person WHERE session_id::text = $1 AND name = 'Ada Guest'`, r.newest()), "state": "present"})
	minutes := stageFile(t, r.tokens["rpl"], "minutes.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\n"))
	r.saves("rpl", meeting+"/complete", map[string]string{"day": time.Now().Format(time.DateOnly), "from": "06:00", "to": "07:00", "topics": "The term", "achieved": "Agreed", "files": minutes, "file": minutes})

	receipt := stageFile(t, r.tokens["rpl"], "receipt.pdf", "application/pdf", []byte("%PDF-1.4\n%%EOF\n"))
	r.saves("rpl", "/my-plan/"+activity+"/accountability", map[string]string{"amount_spent": cost, "amount_returned": "0", "netsuite_code": "EXP-" + week, "receipt_file": receipt})
	r.shows("rvp", budget, waiting, "Accounts")
	r.shows("rvp", "/todos", "Approve Fund Accountability")
	for _, id := range strings.Fields(r.text(`SELECT string_agg(id, ' ') FROM advance_request WHERE activity_id = $1 AND status = 'accountability_pl_pending'`, activity)) {
		for _, who := range []string{"rpl", "cd", "otc"} {
			r.refuses(who, "/fund-requests/advances/"+id+"/pl-approve", nil, "")
			r.refuses(who, budget+"/accounts/"+id+"/approve", nil, "")
		}
		r.saves("rvp", budget+"/accounts/"+id+"/approve", nil)
	}
	settle := "/finance/actions/drawer?action=confirm_accountability&request_id=" + week
	r.refuses("accountant", settle, nil, "IA has not verified")
	r.tokens["ia"] = sessionOf(t, "ia@edify.org", seededPassword).GetAccessToken()
	r.saves("ia", "/ia/verification/"+activity+"/verify", nil)
	r.saves("accountant", settle, nil)
	r.is("accounted "+cost, `SELECT status || ' ' || accounted_amount FROM advance_request WHERE activity_id = $1`, activity)
}
