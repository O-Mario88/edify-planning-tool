//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	loansv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/loans/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/loans/v1/loansv1connect"
)

const webLoans = `(SELECT id FROM bt_mfi_loan WHERE external_loan_reference LIKE 'WEB-%')`

// clearWebLoans takes away what this test adds, once it is over.
func clearWebLoans(t *testing.T) {
	t.Helper()
	clear(t,
		`DELETE FROM bt_repayment_allocation WHERE transaction_id IN (SELECT id FROM bt_repayment_transaction WHERE loan_id IN `+webLoans+`)`,
		`DELETE FROM bt_repayment_transaction WHERE loan_id IN `+webLoans+` AND kind = 'reversal'`,
		`DELETE FROM bt_repayment_transaction WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_loan_repayment_installment WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_loan_disbursement WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_purpose_asset_output WHERE allocation_id IN (SELECT id FROM bt_loan_purpose_allocation WHERE loan_id IN `+webLoans+`)`,
		`DELETE FROM bt_loan_purpose_allocation WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_enrolment_snapshot WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_loan_status_history WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_loan_use_result WHERE requirement_id IN (SELECT id FROM bt_loan_verification_requirement WHERE loan_id IN `+webLoans+`)`,
		`DELETE FROM bt_loan_verification_requirement WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_loan_impact_assessment WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_salesforce_confirmation WHERE loan_id IN `+webLoans,
		`CREATE TABLE it_web_cases AS SELECT DISTINCT case_id AS id FROM bt_mfi_loan WHERE id IN `+webLoans,
		`UPDATE bt_mfi_loan SET facility_id = NULL WHERE id IN `+webLoans,
		`DELETE FROM bt_funding_facility_allocation WHERE loan_id IN `+webLoans,
		`DELETE FROM bt_mfi_loan WHERE id IN `+webLoans,
		`DELETE FROM bt_case_trigger WHERE case_id IN (SELECT id FROM it_web_cases)`,
		`DELETE FROM bt_case WHERE id IN (SELECT id FROM it_web_cases)`,
		`DROP TABLE it_web_cases`,
		`DELETE FROM bt_funding_facility_tranche_reversal WHERE tranche_id IN (SELECT id FROM bt_funding_facility_tranche WHERE external_reference LIKE 'WEB-%')`,
		`DELETE FROM bt_funding_facility_tranche WHERE external_reference LIKE 'WEB-%'`,
		`DELETE FROM bt_funding_facility WHERE name = 'Money from Edify'`)
}

func day(n int) string { return time.Now().AddDate(0, 0, n).Format(time.DateOnly) }

// A lender adds a loan and its payments on the web; Business Transformation
// follows it; the school's officer checks what it paid for.
func TestALenderRunsALoanOnTheWeb(t *testing.T) {
	r := asPeople(t)
	clearWebLoans(t)
	page := func(who, path string) string {
		t.Helper()
		body, err := r.get(who, path)
		if err != nil {
			t.Fatalf("%s %s: %v", who, path, err)
		}
		return body
	}
	hides := func(who, path string, words ...string) {
		t.Helper()
		body := page(who, path)
		for _, w := range words {
			if strings.Contains(body, w) {
				t.Errorf("%s reads %q on %s", who, w, path)
			}
		}
	}
	lender := r.one(`SELECT mfi_id FROM bt_mfi_membership WHERE user_id = '` + userIDOf(t, "mfi-admin@edify.org") + `'`)
	const visit = "it-web-visit"
	clear(t, `DELETE FROM activity WHERE id = '`+visit+`'`)
	r.is(`INSERT INTO activity SELECT (jsonb_populate_record(a, jsonb_build_object('id', '`+visit+`', 'status', 'scheduled', 'planned_date', CURRENT_DATE - 2, 'actual_delivery_date', NULL, 'responsible_staff_id', s.account_owner_id, 'school_id', s.id))).*
FROM activity a, school s WHERE s.account_owner_id = '`+r.staffOf("cceo")+`' AND s.deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM bt_case c WHERE c.school_id = s.id)
  AND a.deleted_at IS NULL AND a.activity_type = 'school_visit' ORDER BY s.id, a.id LIMIT 1 RETURNING status`, "scheduled")
	school := r.one(`SELECT school_id FROM activity WHERE id = '` + visit + `'`)
	name := r.one(`SELECT name FROM school WHERE id = '` + school + `'`)

	// Edify's money can be lent once the lender says that it arrived.
	at := "/loans/lenders/" + lender
	money := map[string]string{"amount": "12,000,000", "sent": day(-140), "reference": "WEB-TT-1", "source": "Edify"}
	r.declined(r.press("cd", at+"/money", "", money))
	r.declined(r.press("mfi-admin", at+"/money", "", money))
	r.kept(r.fills("business-transformation", at+"/money", money), "asked to say that it arrived")
	tranche := r.newest("bt_funding_facility_tranche", `external_reference = 'WEB-TT-1'`)
	r.told("mfi-admin", "bt.facility.money_sent", tranche, 1)
	r.shows("mfi-admin", "/mfi-portal/dashboard", "UGX 12,000,000")
	answer := "/loans/lenders/money/" + tranche + "/answer"
	r.declined(r.press("mfi-officer", answer, "", map[string]string{"arrived": "yes"}))
	r.kept(r.fills("mfi-admin", answer, map[string]string{"arrived": "yes"}), "You can lend it now")
	r.declined(r.press("mfi-admin", answer, "", map[string]string{"arrived": "no", "reason": "x"}))

	// The loan: one form, and the plan is worked out.
	purpose := r.one(`SELECT id FROM bt_loan_purpose WHERE code = 'CLASSROOM_CONSTRUCTION'`)
	loan := map[string]string{"school": school, "learners": "240", "reference": "WEB-1", "amount": "12,000,000", "paid_on": day(-130), "purpose": purpose, "count": "2",
		"payments": "3", "frequency": "termly", "first_payment": day(-10), "method": "declining_balance", "rate": "3", "money": r.one(`SELECT facility_id FROM bt_funding_facility_tranche WHERE id = '` + tranche + `'`)}
	with := func(changes ...string) map[string]string {
		out := map[string]string{}
		for k, v := range loan {
			out[k] = v
		}
		for i := 0; i < len(changes); i += 2 {
			out[changes[i]] = changes[i+1]
		}
		return out
	}
	r.declined(r.press("business-transformation", "/loans/add", "", loan))
	r.refused(r.press("mfi-admin", "/loans/add", "", with("first_payment", day(-131))), "after the loan was paid out")
	r.refused(r.press("mfi-admin", "/loans/add", "", with("rate", "")), "interest")
	r.refused(r.press("mfi-admin", "/loans/add", "", with("paid_on", day(1))), "future")
	r.kept(r.fills("mfi-admin", "/loans/add", loan), "3 payments, the first of UGX 4,360,000")
	r.declined(r.press("mfi-admin", "/loans/add", "", loan)) // The same number, or a second press.
	id := r.newest("bt_mfi_loan", `external_loan_reference = 'WEB-1'`)
	here := "/loans/" + id
	r.shows("mfi-admin", "/loans?show=overdue", name)
	r.shows("mfi-admin", here, "10 days late")
	r.shows("mfi-admin", here, "2 classrooms")
	r.refused(r.press("mfi-admin", "/loans/add", "", with("reference", "WEB-2")), "nothing left to lend")

	// Business Transformation sends it back, the lender corrects it, and its
	// Salesforce number is confirmed.
	r.shows("business-transformation", "/loans?show=salesforce", name)
	r.declined(r.press("mfi-admin", here+"/send-back", "", map[string]string{"reason": "no"}))
	r.kept(r.fills("business-transformation", here+"/send-back", map[string]string{"reason": "Which classrooms?"}), "Sent back")
	r.told("mfi-admin", "bt.loan.sent_back", id, 1)
	r.shows("mfi-admin", "/mfi-portal/dashboard", "Which classrooms?")
	use := "use_" + r.one(`SELECT id FROM bt_loan_purpose_allocation WHERE loan_id = '`+id+`'`)
	r.refused(r.press("mfi-admin", here+"/correct", "", map[string]string{"reference": "WEB-1", use: "2 new classrooms"}), "what you corrected")
	r.kept(r.fills("mfi-admin", here+"/correct", map[string]string{"reference": "WEB-1", use: "2 new classrooms", "note": "Two for P1"}), "corrected")
	r.declined(r.press("mfi-admin", "/loans/salesforce/confirm", "", map[string]string{"sf_" + id: "777001"}))
	r.kept(r.press("business-transformation", "/loans/salesforce/confirm?loan="+id, "", map[string]string{"sf_" + id: "777001"}), "1 loan confirmed")
	r.is(`SELECT salesforce_status || '/' || salesforce_loan_id FROM bt_mfi_loan WHERE id = '`+id+`'`, "confirmed/Loan-777001")

	// Payments: split by the plan, never twice, never more than is owed, and
	// taken back only by the administrator.
	pay := map[string]string{"loan": id, "amount": "4,360,000", "received": day(-1), "reference": "WEB-R1"}
	r.declined(r.press("business-transformation", "/loans/pay", "", pay))
	r.refused(r.press("mfi-admin", "/loans/pay", "", map[string]string{"loan": id, "amount": "90,000,000", "received": day(-1), "reference": "WEB-R0"}), "more than this loan still asks for")
	r.kept(r.press("mfi-admin", "/loans/pay?loan="+id, "", pay), "UGX 4,000,000 to principal, UGX 360,000 to interest and fees. Principal left: UGX 8,000,000.")
	r.refused(r.press("mfi-admin", "/loans/pay", "", pay), "already recorded")
	hides("mfi-admin", "/loans?show=overdue", name)
	first := r.newest("bt_repayment_transaction", `loan_id = '`+id+`'`)
	back := here + "/payments/" + first + "/reverse"
	r.declined(r.press("mfi-officer", back, "", map[string]string{"reason": "wrong"}))
	r.kept(r.fills("mfi-admin", back, map[string]string{"reason": "Wrong school"}), "Principal left: UGX 12,000,000")
	r.declined(r.press("mfi-admin", back, "", map[string]string{"reason": "again"}))
	r.kept(r.press("mfi-admin", "/loans/pay", "", pay), "Principal left: UGX 8,000,000")

	// The phone's Home counts the same loans as the web's.
	clear(t, `DELETE FROM partner WHERE id = 'it-web-lender'`)
	r.put(`INSERT INTO partner SELECT (jsonb_populate_record(p, jsonb_build_object('id', 'it-web-lender', 'name', 'Web Lender', 'user_id', NULL, 'partner_role', 'loan', 'loan_lender_id', '` + lender + `'))).* FROM partner p ORDER BY p.id LIMIT 1`)
	home, err := loansv1connect.NewLendingServiceClient(http.DefaultClient, baseURL).GetLenderHome(context.Background(), authed(&loansv1.GetLenderHomeRequest{}, r.tokens["mfi-admin"]))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range home.Msg.GetKpis() {
		if want, ok := map[string]string{"active": "1", "outstanding": "UGX 8,000,000", "collected": "UGX 4,360,000", "overdue_loans": "0", "collection_rate": "100%"}[k.GetKey()]; ok && k.GetValue() != want {
			t.Errorf("the phone's %s is %s, not %s", k.GetKey(), k.GetValue(), want)
		}
	}

	// A question about the loan, and its answer.
	r.kept(r.fills("business-transformation", here+"/note", map[string]string{"words": "Are the walls up?"}), "Sent to")
	r.shows("mfi-admin", "/mfi-portal/dashboard", "Are the walls up?")
	r.shows("mfi-admin", "/todos", "Are the walls up?")
	r.kept(r.fills("mfi-admin", here+"/note", map[string]string{"words": "Up to the roof."}), "Sent to Edify")
	r.shows("business-transformation", "/business-transformation/overview", "Up to the roof.")
	hides("mfi-admin", "/mfi-portal/dashboard", "Are the walls up?")

	// The school's officer sees what it is for and no amount, and checks it on
	// a visit.
	r.is(`UPDATE bt_loan_verification_requirement SET due_date = CURRENT_DATE - 1 WHERE loan_id = '`+id+`' RETURNING 'due'`, "due")
	r.shows("cceo", "/loans?show=verify", name)
	r.shows("cceo", "/todos", here)
	for _, path := range []string{"/loans", here} {
		hides("cceo", path, "UGX", "12,000,000")
	}
	allocation := strings.TrimPrefix(use, "use_")
	check := map[string]string{"visit": visit, "seen_" + allocation: "2", "work_" + allocation: "1", "in_use": "weekly"}
	r.declined(r.press("mfi-admin", here+"/use-check", "", check))
	r.refused(r.press("cceo", here+"/use-check", "", check), "Say what you found")
	check["notes"] = "One has no roof"
	r.kept(r.fills("cceo", here+"/use-check", check), "")
	r.shows("business-transformation", here, "One has no roof")
	hides("mfi-admin", here, "One has no roof")
	hides("cceo", "/loans?show=verify", `"text":"Record check"`)

	// Those with no part in it cannot open it.
	for _, who := range []string{"hr", "accountant", "coordinator"} {
		if _, err := r.get(who, here); err == nil {
			t.Errorf("%s opens the loan", who)
		}
	}
	if _, err := r.get("mfi-admin", "/loans/lenders"); err == nil {
		t.Error("a lender reads every lender")
	}

	// A loan that was being processed is paid out with the same form.
	r.put(`INSERT INTO bt_mfi_loan SELECT (jsonb_populate_record(l, jsonb_build_object('id', 'it-web-wait', 'external_loan_reference', 'WEB-3', 'status', 'processing', 'salesforce_status', 'pending', 'salesforce_loan_id', NULL,
  'disbursed_amount', NULL, 'disbursement_date', NULL, 'facility_id', NULL, 'approved_amount', 3000000))).* FROM bt_mfi_loan l WHERE l.id = '` + id + `'`)
	if r.press("business-transformation", "/loans/salesforce/confirm?loan=it-web-wait", "", map[string]string{"sf_it-web-wait": "777003"}).GetSaved() {
		t.Error("a loan that is not paid out got a Salesforce number")
	}
	r.kept(r.fills("mfi-admin", "/loans/add?loan=it-web-wait", map[string]string{"learners": "240", "paid_on": day(-2), "count": "1", "payments": "2", "first_payment": day(30), "method": "none", "money": ""}), "2 payments, the first of UGX 1,500,000")
	r.is(`SELECT status || '/' || external_loan_reference FROM bt_mfi_loan WHERE id = 'it-web-wait'`, "disbursed/WEB-3")
	r.shows("mfi-admin", "/loans/it-web-wait", "UGX 3M")
	r.declined(r.press("mfi-admin", "/loans/add?loan=it-web-wait", "", with("reference", "WEB-3")))

	// What there is to settle becomes a meeting's agenda.
	r.shows("business-transformation", at, "Plan meeting")
	startRegion(t)
	r.opensDrawer("business-transformation", "/regional/meetings/plan?lender="+lender, "Loan review with", "1. ")
	// The first day that is not a public holiday.
	planned := false
	for ahead := 3; ahead < 13 && !planned; ahead++ {
		planned = r.fills("business-transformation", "/regional/meetings/plan?lender="+lender, map[string]string{"day": day(ahead), "time": "10:00"}).GetSaved()
	}
	if !planned {
		t.Error("a meeting with the lender could not be planned in ten days")
	}
	r.is(`SELECT count(*)::text FROM org_structure.online_session WHERE title LIKE 'Loan review with%' AND agenda LIKE '1. %' AND status = 'planned'`, "1")
}
