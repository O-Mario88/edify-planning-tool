//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
)

// ledgerFixture is a lender with a facility that received two million, and a
// school with an open support record.
type ledgerFixture struct {
	mfi, facility, purpose, school, caseID string
}

func newLedgerFixture(t *testing.T, ctx context.Context) ledgerFixture {
	t.Helper()
	x := ledgerFixture{mfi: "it-ledger-mfi", facility: "it-ledger-fac", caseID: "it-ledger-case"}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	clear := func() {
		t.Helper()
		const mine = `(SELECT id FROM bt_mfi_loan WHERE mfi_id = 'it-ledger-mfi')`
		tx, err := admin.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		for _, sql := range []string{
			`DELETE FROM bt_repayment_allocation WHERE transaction_id IN (SELECT id FROM bt_repayment_transaction WHERE loan_id IN ` + mine + `)`,
			`DELETE FROM bt_repayment_transaction WHERE loan_id IN ` + mine + ` AND kind = 'reversal'`,
			`DELETE FROM bt_repayment_transaction WHERE loan_id IN ` + mine,
			`DELETE FROM bt_loan_repayment_installment WHERE loan_id IN ` + mine, `DELETE FROM bt_loan_disbursement WHERE loan_id IN ` + mine,
			`DELETE FROM bt_funding_facility_allocation WHERE facility_id = 'it-ledger-fac'`, `DELETE FROM bt_loan_purpose_allocation WHERE loan_id IN ` + mine,
			`DELETE FROM bt_enrolment_snapshot WHERE loan_id IN ` + mine, `DELETE FROM bt_loan_status_history WHERE loan_id IN ` + mine,
			`DELETE FROM bt_loan_verification_requirement WHERE loan_id IN ` + mine, `DELETE FROM bt_loan_impact_assessment WHERE loan_id IN ` + mine,
			`CREATE TEMP TABLE it_cases ON COMMIT DROP AS SELECT DISTINCT case_id AS id FROM bt_mfi_loan WHERE mfi_id = 'it-ledger-mfi' UNION SELECT 'it-ledger-case'`,
			`DELETE FROM bt_mfi_loan WHERE mfi_id = 'it-ledger-mfi'`, `DELETE FROM bt_finance_referral WHERE mfi_id = 'it-ledger-mfi'`,
			`DELETE FROM bt_case_trigger WHERE case_id IN (SELECT id FROM it_cases)`, `DELETE FROM bt_case WHERE id IN (SELECT id FROM it_cases)`,
			`DELETE FROM bt_funding_facility_tranche WHERE facility_id = 'it-ledger-fac'`, `DELETE FROM bt_funding_facility WHERE id = 'it-ledger-fac'`,
			`DELETE FROM bt_mfi_organization WHERE id = 'it-ledger-mfi'`} {
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	if err := admin.QueryRow(ctx, `SELECT id FROM bt_loan_purpose WHERE active ORDER BY code LIMIT 1`).Scan(&x.purpose); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRow(ctx, `SELECT id FROM school WHERE deleted_at IS NULL AND id NOT IN (SELECT school_id FROM bt_case) ORDER BY id LIMIT 1`).Scan(&x.school); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO bt_mfi_organization (id, created_at, updated_at, source, environment, code, name, contact_name, contact_email, contact_phone, active,
  data_sharing_agreement_active, country_code) VALUES ('it-ledger-mfi', now(), now(), 'test', 'test', 'IT-LEDGER', 'Integration Ledger Lender', '', '', '', true, true, 'UG')`)
	exec(`INSERT INTO bt_funding_facility (created_at, updated_at, id, external_reference, name, country_code, currency, commitment_amount, revolving, starts_on, status,
  agreement_reference, created_by, mfi_id, facility_type, funding_source, geographic_restrictions, interest_structure, permitted_purpose_codes, reporting_conditions,
  school_eligibility_restrictions, approved_by, approved_at, approved_amount)
VALUES (now(), now(), 'it-ledger-fac', 'it', 'Integration facility', 'UG', 'UGX', 2000000, true, CURRENT_DATE - 400, 'active', '', 'it', 'it-ledger-mfi', 'term', 'test',
  '{}', '{}', '[]', '{}', '{}', 'it', now(), 2000000)`)
	exec(`INSERT INTO bt_funding_facility_tranche (created_at, updated_at, id, external_reference, idempotency_key, amount, received_on, value_date, evidence_reference,
  confirmed_by, confirmed_at, facility_id, currency, exchange_rate, payment_reference, reconciliation_status, source_account)
VALUES (now(), now(), 'it-ledger-tr', 'it', 'it-ledger-tr', 2000000, CURRENT_DATE - 300, CURRENT_DATE - 300, '', 'it', now(), 'it-ledger-fac', 'UGX', 1, '', 'pending', '')`)
	exec(`INSERT INTO bt_case (id, created_at, updated_at, source, environment, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id)
VALUES ('it-ledger-case', now(), now(), 'test', 'test', 'active', '2027', '', '', '', $1)`, x.school)
	return x
}

func refused(t *testing.T, what string, err error, words string) {
	t.Helper()
	var no *loans.LedgerRefusal
	if !errors.As(err, &no) || !strings.Contains(no.Message, words) {
		t.Fatalf("%s: got %v, want a refusal saying %q", what, err, words)
	}
}

// One loan through the lender's whole workflow: referred, registered,
// planned, paid out from a facility, scheduled, repaid, corrected, repaid in
// full. Every money rule refuses in words a person can act on.
func TestALoanGoesFromReferralToFullyRepaid(t *testing.T) {
	ctx := context.Background()
	x := newLedgerFixture(t, ctx)
	nl := loans.NewNativeLedger(gateway)
	today := ledger.DayOf(time.Now().UTC())
	paidOn := today.AddDate(0, 0, -100)
	do := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	amount := ledger.Shillings(1_500_000)
	referral, err := nl.CreateReferral(ctx, loans.ReferralRequest{CaseID: x.caseID, MFIID: x.mfi, PurposeID: x.purpose, Requested: amount,
		IntendedUse: "Two classrooms", ConsentRecordedAt: time.Now()})
	do("the referral", err)
	loan, err := nl.RegisterLoan(ctx, loans.LoanRegistration{ReferralID: referral, ExternalReference: "IT-1", OfficerReference: "O-1", Approved: amount, Requested: amount})
	do("the registration", err)
	again, err := nl.RegisterLoan(ctx, loans.LoanRegistration{ReferralID: referral, ExternalReference: "IT-1", OfficerReference: "O-2", Approved: amount, Requested: amount})
	do("handing it to another officer", err)
	var officer, currency string
	var submitted bool
	do("reading the registration", admin.QueryRow(ctx, `SELECT assigned_officer_reference, currency, submitted_at IS NOT NULL FROM bt_mfi_loan WHERE id = $1`, loan).Scan(&officer, &currency, &submitted))
	if again != loan || officer != "O-2" || currency != "UGX" || !submitted {
		t.Fatalf("registered again as %s, officer %s, currency %s, submitted %v", again, officer, currency, submitted)
	}
	do("the purpose plan", nl.SetPurposePlan(ctx, loan, []loans.PurposeLine{{PurposeID: x.purpose, Amount: amount, IntendedOutput: "Two classrooms"}}))
	do("the baseline", nl.RecordEnrolmentBaseline(ctx, loan, 240, paidOn, "everyone", "register"))

	pay := loans.DisbursementPosting{LoanID: loan, IdempotencyKey: "it-pay-1", ExternalReference: "D-1", Amount: amount, Sequence: 1, DisbursedOn: paidOn, ValueDate: paidOn}
	_, err = nl.PostDisbursement(ctx, pay)
	refused(t, "paying out with nothing set aside", err, "No money is set aside")
	_, err = nl.ReserveFacility(ctx, x.facility, loan, ledger.Shillings(1_600_000), "it-all-0")
	refused(t, "setting aside more than was approved", err, "no more than the approved amount")
	_, err = nl.ReserveFacility(ctx, x.facility, loan, amount, "it-all-1")
	do("setting the money aside", err)
	over := pay
	over.Amount, over.IdempotencyKey = amount+1, "it-pay-over"
	_, err = nl.PostDisbursement(ctx, over)
	refused(t, "paying out too much", err, "more than was approved")
	_, err = nl.PostDisbursement(ctx, pay)
	do("the payout", err)

	var status, impact string
	var paid string
	var checks, assessments int
	do("reading the payout", admin.QueryRow(ctx, `SELECT status, impact_status, disbursed_amount::text, (SELECT count(*) FROM bt_loan_verification_requirement WHERE loan_id = l.id),
  (SELECT count(*) FROM bt_loan_impact_assessment WHERE loan_id = l.id) FROM bt_mfi_loan l WHERE id = $1`, loan).Scan(&status, &impact, &paid, &checks, &assessments))
	if status != "disbursed" || impact != "due" || paid != "1500000.00" || checks != 1 || assessments != 1 {
		t.Fatalf("after the payout: %s, impact %s, paid %s, %d use checks, %d assessments", status, impact, paid, checks, assessments)
	}

	terms := ledger.Terms{Principal: amount, Method: ledger.MethodFlat, Rate: ledger.Rate{PPM: 20_000}}
	for i := range 3 {
		terms.DueDates = append(terms.DueDates, paidOn.AddDate(0, i+1, 0))
	}
	schedule, err := ledger.BuildSchedule(terms)
	do("the schedule", err)
	short := append([]ledger.Installment(nil), schedule...)
	short[0].Principal -= 100
	refused(t, "a schedule that returns less", nl.PostSchedule(ctx, loan, 1, short), "exactly what was paid out")
	do("posting the schedule", nl.PostSchedule(ctx, loan, 1, schedule))

	store := loans.NewStore(gateway)
	repay := func(key string, sum ledger.Money) (string, error) {
		t.Helper()
		_, book, _, err := store.LedgerBook(ctx, loan)
		do("reading the ledger", err)
		split, _ := ledger.Allocate(sum, book.Installments, book.AllocatedAsOf(today), ledger.DefaultOrder)
		return nl.PostRepayment(ctx, loans.RepaymentPosting{LoanID: loan, IdempotencyKey: key, ExternalReference: key, Amount: sum, ReceivedOn: today, ValueDate: today, Allocations: split})
	}
	owed := func() ledger.Money {
		t.Helper()
		m, err := btportfolio.MetricsOf(ctx, gateway, []string{loan}, "2027", btportfolio.Filters{}, time.Now())
		do("the portfolio's figures", err)
		return m.Outstanding
	}
	first, err := repay("it-rep-1", ledger.Shillings(530_000)) // 30,000 interest, then principal
	do("the first repayment", err)
	if got := owed(); got != ledger.Shillings(1_000_000) {
		t.Fatalf("after 530,000 the school owes %s", got)
	}
	_, err = nl.PostRepayment(ctx, loans.RepaymentPosting{LoanID: loan, IdempotencyKey: "it-rep-x", ExternalReference: "it-rep-1", Amount: 100, ReceivedOn: today, ValueDate: today})
	refused(t, "the same reference twice", err, "already recorded")
	_, err = nl.PostRepayment(ctx, loans.RepaymentPosting{LoanID: loan, IdempotencyKey: "it-rep-y", ExternalReference: "y", Amount: ledger.Shillings(100), ReceivedOn: today,
		ValueDate: today, Allocations: []ledger.Allocation{{InstallmentID: schedule0(t, ctx, loan), Component: ledger.Interest, Amount: ledger.Shillings(100)}}})
	refused(t, "settling interest twice", err, "more than an installment asks for")

	_, err = nl.ReverseRepayment(ctx, first, "it-rev-0", " ", "", "")
	refused(t, "a reversal without a reason", err, "Say why")
	reversal, err := nl.ReverseRepayment(ctx, first, "it-rev-1", "Typed on the wrong loan", "R-1", "")
	do("the reversal", err)
	if got := owed(); got != amount {
		t.Fatalf("after the reversal the school owes %s", got)
	}
	_, err = nl.ReverseRepayment(ctx, first, "it-rev-2", "again", "R-2", "")
	refused(t, "reversing twice", err, "already reversed")
	_, err = nl.ReverseRepayment(ctx, reversal, "it-rev-3", "again", "R-3", "")
	refused(t, "reversing a reversal", err, "Only a payment")

	_, err = repay("it-rep-2", ledger.Shillings(1_590_000))
	do("repaying it all", err)
	do("reading the end", admin.QueryRow(ctx, `SELECT status FROM bt_mfi_loan WHERE id = $1`, loan).Scan(&status))
	if status != "repaid" || owed() != 0 {
		t.Fatalf("repaid in full the loan is %s and owes %s", status, owed())
	}
	// What came back into a revolving facility can be lent again.
	var original, recovered string
	do("the facility", gateway.QueryRow(ctx, `SELECT gateway_loans_ledger.facility_available($1, 'original')::text, gateway_loans_ledger.facility_available($1, 'recovered')::text`, x.facility).Scan(&original, &recovered))
	if original != "500000.00" || recovered != "1500000.00" {
		t.Fatalf("the facility can lend %s of its money and %s of what came back", original, recovered)
	}
}

func schedule0(t *testing.T, ctx context.Context, loan string) string {
	t.Helper()
	var id string
	if err := admin.QueryRow(ctx, `SELECT id FROM bt_loan_repayment_installment WHERE loan_id = $1 AND installment_number = 1`, loan).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Two loans racing for one facility's last money: one is paid, the other is
// told what is left. A lender's own money needs no facility.
func TestAFacilityNeverLendsMoreThanItReceived(t *testing.T) {
	ctx := context.Background()
	x := newLedgerFixture(t, ctx)
	paid := time.Now().UTC().AddDate(0, 0, -10)
	add := func(number, facility string, amount int64) error {
		body, err := json.Marshal(map[string]any{"mfi_id": x.mfi, "school_id": x.school, "reference": number, "facility_id": facility, "amount": amount,
			"approved_on": paid.AddDate(0, 0, -5).Format(time.DateOnly), "paid_on": paid.Format(time.DateOnly), "term_months": 1, "frequency": "monthly", "currency": "UGX",
			"zone": "Africa/Kampala", "learners": 100, "installment": amount,
			"purposes": []map[string]any{{"purpose_id": x.purpose, "amount": amount, "intended_output": "1"}},
			"schedule": []map[string]any{{"number": 1, "due_date": paid.AddDate(0, 1, 0).Format(time.DateOnly), "principal": amount, "interest": 0, "fee": 0}}})
		if err != nil {
			return err
		}
		tx, err := gateway.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT gateway_loans_ledger.add_loan($1::jsonb, $2)`, string(body), "it-actor"); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = add("RACE-"+cuid.New(), x.facility, 1_500_000) })
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("two loans of 1,500,000 from 2,000,000: %v and %v", errs[0], errs[1])
	}
	lost := errs[0]
	if lost == nil {
		lost = errs[1]
	}
	if !strings.Contains(lost.Error(), "UGX 500,000 left to lend") {
		t.Fatalf("the loan that lost was told %v", lost)
	}
	if err := add("OWN-1", "", 9_000_000); err != nil {
		t.Fatalf("a loan from the lender's own money: %v", err)
	}
	if err := add("OWN-1", "", 9_000_000); err == nil || !strings.Contains(err.Error(), "already have a loan with this number") {
		t.Fatalf("the same loan number twice: %v", err)
	}
	var loansMade, cases int
	var source string
	if err := admin.QueryRow(ctx, `SELECT count(*), count(DISTINCT case_id), (SELECT capital_source FROM bt_loan_disbursement d JOIN bt_mfi_loan o ON o.id = d.loan_id
  WHERE o.external_loan_reference = 'OWN-1' AND o.mfi_id = $1) FROM bt_mfi_loan WHERE mfi_id = $1`, x.mfi).Scan(&loansMade, &cases, &source); err != nil || loansMade != 2 || cases != 1 || source != "lender_own" {
		t.Fatalf("%d loans on %d support records, own money recorded as %q: %v", loansMade, cases, source, err)
	}
}
