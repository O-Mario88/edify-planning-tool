//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// Professional development, from the year's allowance to the signed off record:
// the officer asks, the lead, Human Resources and the Country Director agree,
// the accountant pays, the officer studies, proves it and accounts for the
// money. Each step is one person's, and none is made twice.
func TestAStudyRequestGoesFromTheAllowanceToTheSignedRecord(t *testing.T) {
	r := asPeople(t)
	staff := r.staffOf("cceo")
	clear(t, `DELETE FROM pd_certificate`, `DELETE FROM pd_evidence`, `DELETE FROM pd_disbursement`, `DELETE FROM pd_fund_request`, `DELETE FROM pd_reminder_log`,
		`DELETE FROM pd_request`, `DELETE FROM pd_allocation`, `DELETE FROM pd_role_allocation`)
	fy, day := fyNow(), time.Now()
	const page = "/my-professional-development"
	allow := "/cpd-learning/adjust-allocation?role=CCEO&fy=" + fy + "&country=Uganda"
	r.declined(r.press("cceo", allow, "", map[string]string{"annual_allocation": "900", "currency": "USD"}))
	r.kept(r.fills("hr", allow, map[string]string{"annual_allocation": "900", "currency": "USD", "apply_to_existing": "1"}), "")

	pdf := []byte("%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF")
	paper := func(name string) string {
		return stageFile(t, token(t, userIDOf(t, "cceo@edify.org"), "CCEO", time.Hour), name, "application/pdf", pdf)
	}
	ask := map[string]string{"purpose": "Better coaching", "start_date": day.AddDate(0, 0, 14).Format(time.DateOnly), "end_date": day.AddDate(0, 0, 16).Format(time.DateOnly),
		"duration": "3 days", "course_name": "Journey course", "relevance_to_role": "I coach teachers", "approximate_cost": "400", "requested_currency": "USD",
		"requested_amount": "400", "fy": fy, "intent": "submit", "programme_file": paper("programme.pdf"), "abstract_file": paper("abstract.pdf")}
	r.kept(r.fills("cceo", page+"/request", ask), "")
	id := r.newest("pd_request", `staff_id = '`+staff+`'`)
	at := page + "/request/" + id
	do := func(who, action string, with map[string]string) *screensv1.SaveDrawerResponse {
		t.Helper()
		form := map[string]string{"action": action}
		for k, v := range with {
			form[k] = v
		}
		return r.press(who, at+"/action", "", form)
	}
	status := func(want string) {
		t.Helper()
		r.is(`SELECT status FROM pd_request WHERE id = '`+id+`'`, want)
	}

	// The lead, then Human Resources, then the Country Director.
	r.declined(do("cceo", "supervisor_approve", nil))
	r.declined(do("pl2", "supervisor_approve", nil))
	r.refused(do("pl1", "supervisor_return", nil), "reason")
	r.declined(do("hr", "hr_approve", nil))
	r.kept(do("pl1", "supervisor_return", map[string]string{"reason": "Add the letter"}), "")
	r.kept(r.press("cceo", at+"/evidence", "", map[string]string{"kind": "admission_letter", "file": paper("place.pdf")}), "Evidence uploaded")
	delete(ask, "programme_file")
	delete(ask, "abstract_file")
	r.kept(r.fills("cceo", page+"/request?id="+id, ask), "")
	r.is(`SELECT count(*) FROM pd_request WHERE staff_id = '`+staff+`'`, "1")
	r.kept(do("pl1", "supervisor_approve", map[string]string{"note": "Useful"}), "")
	r.declined(do("pl1", "supervisor_approve", nil))
	status("submitted_to_hr")
	r.declined(do("cceo", "hr_approve", nil))
	r.kept(do("hr", "hr_approve", nil), "")
	status("submitted_to_cd")
	r.declined(do("hr", "cd_approve", nil))
	r.kept(do("cd", "cd_approve", nil), "")
	status("approved_pending_funding")
	r.declined(do("cceo", "confirm_enrollment", nil))

	// The accountant pays once.
	r.declined(do("cd", "disburse", nil))
	r.kept(do("accountant", "disburse", map[string]string{"method": "bank_transfer", "reference": "BT-1"}), "disbursed")
	r.declined(do("accountant", "disburse", map[string]string{"method": "bank_transfer"}))
	r.is(`SELECT count(*) || '/' || sum(amount_cents) FROM pd_disbursement`, "1/40000")

	// The officer studies, proves it and accounts for the money.
	r.kept(do("cceo", "confirm_enrollment", nil), "")
	r.declined(r.press("cceo", at+"/evidence", "", map[string]string{"kind": "enrollment", "file": paper("place.pdf")}))
	r.refused(do("cceo", "mark_complete", map[string]string{"course_outcome": "Learned"}), "must reach its end date")
	if _, err := admin.Exec(context.Background(), `UPDATE pd_request SET start_date = $2, end_date = $3 WHERE id = $1`, id, day.AddDate(0, 0, -5), day.AddDate(0, 0, -2)); err != nil {
		t.Fatal(err)
	}
	r.refused(do("cceo", "mark_complete", nil), "outcome summary is required")
	r.kept(do("cceo", "mark_complete", map[string]string{"course_outcome": "Learned to coach", "skills_gained": "Coaching"}), "")
	r.declined(do("cceo", "confirm_bamboohr", nil))
	r.declined(r.press("pl1", at+"/certificate", "", map[string]string{"document_type": "certificate", "file": paper("proof.pdf")}))
	r.kept(r.press("cceo", at+"/certificate", "", map[string]string{"document_type": "certificate", "file": paper("proof.pdf")}), "Proof of completion uploaded")
	r.kept(do("cceo", "confirm_bamboohr", nil), "")
	r.refused(do("cceo", "submit_accountability", map[string]string{"netsuite_expense_id": "EXP-1", "actual_spent": "300", "returned_amount": "50"}), "variance explanation")
	account := map[string]string{"netsuite_expense_id": "EXP-1", "actual_spent": "350", "returned_amount": "50"}
	r.kept(do("cceo", "submit_accountability", account), "")
	r.declined(do("hr", "sign_off", nil))
	money := func(who, action, reason string) *screensv1.SaveDrawerResponse {
		return r.press(who, page+"/fund/"+id+"/action", "", map[string]string{"request_id": id, "action": action, "reason": reason})
	}
	r.declined(money("hr", "clear_accountability", ""))
	r.refused(money("accountant", "return_accountability", ""), "reason")
	r.kept(money("accountant", "return_accountability", "The receipt is missing"), "returned")
	r.kept(do("cceo", "submit_accountability", account), "")
	r.kept(money("accountant", "clear_accountability", ""), "cleared")
	r.declined(money("accountant", "clear_accountability", ""))
	r.declined(do("cceo", "sign_off", nil))
	r.kept(do("hr", "sign_off", nil), "")
	status("completed_closed")
	r.shows("cceo", page, "Journey course")

	// Its papers open for the people in it, and for nobody else.
	for _, paper := range []string{at + "/form.pdf", page + "/certificate/" + r.newest("pd_certificate", `request_id = '`+id+`'`), page + "/evidence/" + r.newest("pd_evidence", `request_id = '`+id+`'`)} {
		for who, want := range map[string]int{"cceo": http.StatusOK, "pl1": http.StatusOK, "hr": http.StatusOK, "accountant": http.StatusForbidden, "pl2": http.StatusForbidden} {
			if got := r.fetch(who, paper); got != want {
				t.Errorf("%s as %s answered %d, want %d", paper, who, got, want)
			}
		}
	}
}

// fetch is what asking for a file answers.
func (r recordPages) fetch(who, target string) int {
	r.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, baseURL+"/api/v1/quick-export?"+url.Values{"target": {target}}.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}
