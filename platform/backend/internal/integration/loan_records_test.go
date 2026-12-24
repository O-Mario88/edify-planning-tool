//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// The Loans page is Go's for a lending partner and for the staff who act on
// its records: a loan is entered from a referral, confirmed in Salesforce,
// verified by Impact Assessment, its repayments recorded, and a school's
// application followed up until it is that loan.
func TestALendersLoanGoesFromItsRecordToItsRepayments(t *testing.T) {
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	clear := func() {
		for _, sql := range []string{
			`DELETE FROM bt_loan_application_follow_up WHERE application_id = 'lr-app'`, `DELETE FROM bt_loan_application WHERE id = 'lr-app'`,
			`DELETE FROM bt_repayment_snapshot WHERE loan_id IN (SELECT id FROM bt_mfi_loan WHERE referral_id = 'lr-ref')`,
			`DELETE FROM bt_salesforce_confirmation WHERE loan_id IN (SELECT id FROM bt_mfi_loan WHERE referral_id = 'lr-ref')`,
			`DELETE FROM bt_loan_status_history WHERE loan_id IN (SELECT id FROM bt_mfi_loan WHERE referral_id = 'lr-ref')`,
			`DELETE FROM bt_mfi_loan WHERE referral_id = 'lr-ref'`, `DELETE FROM bt_finance_referral WHERE id = 'lr-ref'`,
			`DELETE FROM bt_case WHERE id = 'lr-case'`} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("%s: %v", sql, err)
			}
		}
	}
	clear()
	t.Cleanup(clear)
	lenderAdmin := userIDOf(t, "mfi-admin@edify.org")
	exec(`INSERT INTO bt_case (id, created_at, updated_at, source, environment, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id)
SELECT 'lr-case', now(), now(), 'test', 'production', 'referred', '2027', '', '', '', id FROM school WHERE deleted_at IS NULL
  AND id NOT IN (SELECT school_id FROM bt_case) ORDER BY id LIMIT 1`)
	exec(`INSERT INTO bt_finance_referral (id, created_at, updated_at, source, environment, currency, intended_use, consent_recorded_at, status,
  referred_by, decision_reason, purpose_id, mfi_id, case_id)
SELECT 'lr-ref', now(), now(), 'test', 'production', 'UGX', '', now(), 'accepted', user_id, '', (SELECT id FROM bt_loan_purpose WHERE active ORDER BY id LIMIT 1),
  mfi_id, 'lr-case' FROM bt_mfi_membership WHERE user_id = $1`, lenderAdmin)
	exec(`INSERT INTO bt_loan_application (id, created_at, updated_at, source, environment, applicant_name, applicant_role, applicant_phone,
  applicant_email, requested_amount, currency, intended_use, requested_term_months, repayment_frequency, status, consent_recorded_at,
  submitted_at, purpose_id, school_id)
SELECT 'lr-app', now(), now(), 'test', 'production', 'Head Teacher', 'Head', '0772000000', '', 5000000, 'UGX', 'Beds', 12, 'termly', 'approved', now(), now(),
  r.purpose_id, c.school_id FROM bt_finance_referral r JOIN bt_case c ON c.id = r.case_id WHERE r.id = 'lr-ref'`)

	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	lender := token(t, lenderAdmin, "MfiPartnerAdmin", time.Hour)
	bto := token(t, userIDOf(t, "business-transformation@edify.org"), "BusinessTransformationOfficer", time.Hour)
	ia := token(t, userIDOf(t, "ia@edify.org"), "ImpactAssessment", time.Hour)
	page := func(bearer string) []*screensv1.PageBlock {
		t.Helper()
		a, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: "/loans"}, bearer))
		if err != nil {
			t.Fatalf("the Loans page: %v", err)
		}
		return a.Msg.GetBlocks()
	}
	form := func(blocks []*screensv1.PageBlock, key string) *screensv1.PageForm {
		for _, b := range blocks {
			if f := b.GetForm(); f != nil && f.GetKey() == key {
				return f
			}
		}
		return nil
	}
	action := func(blocks []*screensv1.PageBlock, label string) string {
		for _, b := range blocks {
			for _, r := range b.GetTable().GetRows() {
				for _, c := range r.GetCells() {
					for _, a := range c.GetActions() {
						if a.GetLabel() == label && a.GetDrawer() {
							return a.GetHref()
						}
					}
				}
			}
		}
		return ""
	}
	save := func(bearer, path, form string, values map[string]string) string {
		t.Helper()
		a, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Form: form, Values: values}, bearer))
		if err != nil {
			t.Fatalf("saving %s %s: %v", path, form, err)
		}
		if a.Msg.GetSaved() {
			return a.Msg.GetMessage()
		}
		return "refused: " + a.Msg.GetError()
	}
	open := func(bearer, path string) *screensv1.GetDrawerResponse {
		t.Helper()
		a, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: path}, bearer))
		if err != nil {
			t.Fatalf("opening %s: %v", path, err)
		}
		return a.Msg
	}
	want := func(got, wanted string) {
		t.Helper()
		if got != wanted {
			t.Fatalf("got %q, want %q", got, wanted)
		}
	}

	// The lender enters the loan from its referral, and corrects it.
	blocks := page(lender)
	enter := form(blocks, "/loans/save")
	if enter == nil || form(blocks, "/loans/repayment-snapshots") == nil || len(enter.GetItems()[0].GetField().GetOptions()) != 2 {
		t.Fatalf("the lender's forms: %v", enter)
	}
	if form(page(bto), "/loans/save") != nil {
		t.Fatal("Business Transformation was given the lender's form")
	}
	loan := map[string]string{"referralId": "lr-ref", "externalLoanReference": "LR-1", "status": "processing", "approvedAmount": "4000000", "termMonths": "12"}
	want(save(bto, "/loans", "/loans/save", loan), "refused: Only an authorized MFI Admin or MFI Loan Officer may enter or update loan facts.")
	loan["status"] = "active"
	if got := save(lender, "/loans", "/loans/save", loan); !strings.Contains(got, "ledger-derived") {
		t.Fatalf("an active loan was typed in: %q", got)
	}
	loan["status"] = "processing"
	want(save(lender, "/loans", "/loans/save", loan), "Loan record saved.")
	loan["termMonths"] = "18"
	want(save(lender, "/loans", "/loans/save", loan), "Loan record saved.")
	var id string
	var told int
	if err := admin.QueryRow(ctx, `SELECT l.id, (SELECT count(*) FROM notification n WHERE n.context_id = l.id AND n.source_event_type = 'bt.loan.submitted')
FROM bt_mfi_loan l WHERE l.referral_id = 'lr-ref' AND l.term_months = 18`).Scan(&id, &told); err != nil || told == 0 {
		t.Fatalf("the loan's row: %q, %d told, %v", id, told, err)
	}

	// Business Transformation confirms it, once, by its Salesforce ID.
	at := action(page(bto), "Complete")
	want(at, "/loans/"+id+"/drawer")
	if d := open(bto, at).GetDrawer(); d.GetSubmitLabel() != "Confirm & complete" {
		t.Fatalf("the confirmation: %v", d)
	}
	if d := open(lender, at).GetDrawer(); d == nil || d.GetCanSubmit() {
		t.Fatalf("the lender's view: %v", d)
	}
	if a := open(token(t, userIDOf(t, "cceo1@edify.org"), "CCEO", time.Hour), "/loans/nothing/drawer"); a.GetRefusal() != "This loan is outside your governed scope." {
		t.Fatalf("a loan nobody has: %v", a)
	}
	if got := save(ia, at, "", map[string]string{"decision": "verified"}); got != "refused: Salesforce confirmation is required before IA validation." {
		t.Fatalf("IA before Salesforce: %q", got)
	}
	if got := save(bto, at, "", map[string]string{"salesforceLoanId": "19650"}); !strings.Contains(got, "Loan-<number>") {
		t.Fatalf("a malformed ID: %q", got)
	}
	want(save(bto, at, "", map[string]string{"salesforceLoanId": "Loan-919650"}), "Salesforce Loan ID Loan-919650 confirmed.")
	want(save(lender, "/loans", "/loans/save", loan), "Loan record saved.")
	loan["approvedAmount"] = "4500000"
	want(save(lender, "/loans", "/loans/save", loan),
		"refused: Salesforce-confirmed loan identity is locked. Submit an audited amendment request to change: approved_amount.")

	// Impact Assessment returns it with a reason, or verifies it.
	if d := open(ia, at).GetDrawer(); d.GetSubmitLabel() != "Submit IA decision" {
		t.Fatalf("the validation: %v", d)
	}
	want(save(ia, at, "", map[string]string{"decision": "returned"}), "refused: A return reason is required.")
	want(save(ia, at, "", map[string]string{"decision": "verified"}), "Loan verified as a programme record.")

	// Its repayments, once it is disbursed.
	position := map[string]string{"loanId": id, "asOfDate": "2026-11-30", "outstandingAmount": "3000000", "reportingMonth": "2026-11",
		"amountDueDuringPeriod": "0", "amountPaidDuringPeriod": "0", "principalRepaid": "0", "amountCurrentlyDue": "0", "amountOverdue": "0", "daysInArrears": "45"}
	want(save(lender, "/loans", "/loans/repayment-snapshots", position), "refused: Repayment data can be added only after disbursement.")
	exec(`UPDATE bt_mfi_loan SET status = 'active', disbursed_amount = 4000000, disbursement_date = '2026-10-01', disbursement_confirmed_at = now() WHERE id = $1`, id)
	if f := form(page(lender), "/loans/repayment-snapshots"); len(f.GetItems()[0].GetField().GetOptions()) != 2 {
		t.Fatalf("the disbursed loans: %v", f.GetItems()[0])
	}
	want(save(lender, "/loans", "/loans/repayment-snapshots", position), "Repayment snapshot recorded.")
	want(save(lender, "/loans", "/loans/repayment-snapshots", position), "refused: A repayment snapshot already exists for that date.")
	arrears := func(state string, wanted bool) {
		t.Helper()
		var live int
		if err := admin.QueryRow(ctx, `SELECT count(*) FROM notification WHERE context_id = $1 AND source_event_type = 'bt.loan.arrears_threshold'
  AND resolved_at IS NULL`, id).Scan(&live); err != nil || (live > 0) != wanted {
			t.Fatalf("%s: %d live arrears notices, %v", state, live, err)
		}
	}
	arrears("45 days", true)
	position["asOfDate"], position["daysInArrears"] = "2026-12-01", "0"
	want(save(lender, "/loans", "/loans/repayment-snapshots", position), "Repayment snapshot recorded.")
	arrears("caught up", false)

	// The school's application becomes that loan.
	follow := action(page(bto), "Update")
	want(follow, "/loan-applications/lr-app/follow-up")
	if d := open(bto, follow).GetDrawer(); d.GetSubmitLabel() != "Save follow-up" {
		t.Fatalf("the follow-up: %v", d)
	}
	if a := open(lender, follow); a.GetRefusal() == "" {
		t.Fatal("a lender opened a school's application")
	}
	want(save(bto, follow, "", map[string]string{"status": "processing", "note": "Back"}), "refused: A approved application cannot move directly to processing.")
	want(save(bto, follow, "", map[string]string{"status": "converted", "note": "Paid"}), "refused: Select the processed loan before marking this converted.")
	want(save(bto, follow, "", map[string]string{"status": "converted", "note": "Paid", "linkedLoanId": id}), "Loan application follow-up recorded.")

	var history, audits, follows int
	if err := admin.QueryRow(ctx, `SELECT (SELECT count(*) FROM bt_loan_status_history WHERE loan_id = $1),
  (SELECT count(*) FROM audit_log WHERE subject_id = $1 AND action LIKE 'bt.loan.%'),
  (SELECT count(*) FROM bt_loan_application_follow_up WHERE application_id = 'lr-app' AND new_status = 'converted')`, id).
		Scan(&history, &audits, &follows); err != nil || history != 6 || audits != 5 || follows != 1 {
		t.Fatalf("history %d, audits %d, follow-ups %d, %v", history, audits, follows, err)
	}
	for _, x := range [][2]string{{"mfi-officer@edify.org", "MfiLoanOfficer"}, {"cd@edify.org", "CountryDirector"}, {"rvp@edify.org", "RegionalVicePresident"}} {
		page(token(t, userIDOf(t, x[0]), x[1], time.Hour))
	}
}
