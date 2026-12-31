// Package lending is the pages of the two people who work with school loans:
// the Loan Partner who lends and collects, and the Business Transformation
// Officer who oversees every lender. Both read one set of figures, worked out
// from what was paid out and paid back, never typed.
package lending

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loans/ledger"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The five statuses people see. A loan paid out is active.
const (
	processing = "processing"
	active     = "active"
	repaid     = "repaid"
	defaulted  = "defaulted"
	canceled   = "canceled"
)

// Loan is one loan with where it stands today.
type Loan struct {
	ID, Ref, Officer                   string
	SchoolPK, Code, School             string
	District, Region                   string
	MfiID, Mfi                         string
	Use                                string
	EdTech                             bool
	Status                             string
	Approved, Disbursed                ledger.Money
	PaidOutOn                          *time.Time
	PrincipalPaid, Paid, Outstanding   ledger.Money
	Overdue                            ledger.Money
	LateSince                          *time.Time
	DaysLate                           int
	NextDue                            *time.Time
	NextAmount                         ledger.Money
	DueSoFar, PaidOfDue                ledger.Money
	DueThisMonth                       ledger.Money
	LastPayment                        *time.Time
	Salesforce, SalesforceID, SentBack string
	UseCheck                           string
	// Checked is Impact Assessment's word on the record: pending, verified or
	// returned.
	Checked string
	UseDue  *time.Time
	// Ledger is false for an older loan whose payout was never posted: its
	// figures are what the lender last reported.
	Ledger bool
}

// Late is whether an installment is past its date.
func (l Loan) Late() bool { return l.Status != canceled && l.Overdue > 0 }

// PaidOut is whether the money left the lender.
func (l Loan) PaidOut() bool {
	return l.Status == active || l.Status == repaid || l.Status == defaulted
}

// ForSalesforce is whether the loan waits for its Salesforce number: only
// one that was paid out does.
func (l Loan) ForSalesforce() bool { return l.PaidOut() && l.Salesforce == "pending" }

// ToVerify is whether somebody has to see what the loan paid for.
func (l Loan) ToVerify(today time.Time) bool {
	return l.PaidOut() && l.UseDue != nil && !l.UseDue.After(today) && !slices.Contains([]string{"verified", "awaiting_verification"}, l.UseCheck)
}

const loansSQL = `SELECT l.id, l.external_loan_reference, COALESCE(l.assigned_officer_reference, ''), COALESCE(s.id, ''), COALESCE(s.school_id, ''), COALESCE(s.name, ''),
  COALESCE(d.name, ''), COALESCE(g.name, ''), COALESCE(m.id, ''), COALESCE(m.name, ''),
  COALESCE((SELECT string_agg(CASE WHEN a.intended_output ~ '^[0-9]' THEN a.intended_output ELSE q.label END, ', ' ORDER BY a.planned_amount DESC, a.id)
    FROM bt_loan_purpose_allocation a JOIN bt_loan_purpose q ON q.id = a.purpose_id WHERE a.loan_id = l.id), p.label, ''),
  COALESCE(p.is_edtech, FALSE) OR EXISTS (SELECT 1 FROM bt_loan_purpose_allocation a JOIN bt_loan_purpose q ON q.id = a.purpose_id WHERE a.loan_id = l.id AND q.is_edtech),
  l.status, COALESCE(l.approved_amount, 0)::text, COALESCE(paid.total, CASE WHEN posted.any THEN 0 ELSE l.disbursed_amount END, 0)::text, COALESCE(paid.first, l.disbursement_date),
  COALESCE(back.principal, 0)::text, COALESCE(back.total, 0)::text, COALESCE(old.outstanding, 0)::text,
  COALESCE(due.overdue, 0)::text, due.since, due.next_due, COALESCE(due.next_amount, 0)::text, COALESCE(due.so_far, 0)::text, COALESCE(due.paid_of_due, 0)::text,
  COALESCE(due.this_month, 0)::text, back.last, l.salesforce_status, COALESCE(l.salesforce_loan_id, ''), COALESCE(l.salesforce_return_reason, ''),
  COALESCE(v.status, ''), v.due_date, posted.any, l.ia_validation_status
FROM ` + btportfolio.LoanFrom + `
  LEFT JOIN bt_mfi_organization m ON m.id = l.mfi_id LEFT JOIN district d ON d.id = s.district_id LEFT JOIN region g ON g.id = s.region_id
  CROSS JOIN LATERAL (SELECT EXISTS (SELECT 1 FROM bt_loan_disbursement x WHERE x.loan_id = l.id) AS any) posted
  LEFT JOIN LATERAL (SELECT sum(x.amount) AS total, min(x.value_date) AS first FROM bt_loan_disbursement x
    WHERE x.loan_id = l.id AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = x.id)) paid ON TRUE
  LEFT JOIN LATERAL (SELECT sum(CASE t.kind WHEN 'reversal' THEN -t.amount ELSE t.amount END) AS total,
      sum(CASE t.kind WHEN 'reversal' THEN -1 ELSE 1 END * COALESCE((SELECT sum(a.amount) FROM bt_repayment_allocation a WHERE a.transaction_id = t.id AND a.component = 'principal'), 0)) AS principal,
      max(t.value_date) FILTER (WHERE t.kind = 'payment' AND NOT EXISTS (SELECT 1 FROM bt_repayment_transaction r WHERE r.reversal_of_id = t.id)) AS last
    FROM bt_repayment_transaction t WHERE t.loan_id = l.id AND t.value_date <= {today}::date) back ON TRUE
  LEFT JOIN LATERAL (SELECT sum(i.asked - i.got) FILTER (WHERE i.due_date < {today}::date AND i.got < i.asked) AS overdue,
      min(i.due_date) FILTER (WHERE i.due_date < {today}::date AND i.got < i.asked) AS since,
      min(i.due_date) FILTER (WHERE i.due_date >= {today}::date AND i.got < i.asked) AS next_due,
      (array_agg(i.asked - i.got ORDER BY i.due_date, i.installment_number) FILTER (WHERE i.due_date >= {today}::date AND i.got < i.asked))[1] AS next_amount,
      sum(i.asked) FILTER (WHERE i.due_date <= {today}::date) AS so_far, sum(i.got) FILTER (WHERE i.due_date <= {today}::date) AS paid_of_due,
      sum(i.asked - i.got) FILTER (WHERE date_trunc('month', i.due_date) = date_trunc('month', {today}::date)) AS this_month
    FROM (SELECT x.due_date, x.installment_number, x.principal_due + x.interest_due + x.fee_due AS asked,
        COALESCE((SELECT sum(CASE t.kind WHEN 'reversal' THEN -a.amount ELSE a.amount END) FROM bt_repayment_allocation a
          JOIN bt_repayment_transaction t ON t.id = a.transaction_id WHERE a.installment_id = x.id AND t.value_date <= {today}::date), 0) AS got
      FROM bt_loan_repayment_installment x WHERE x.loan_id = l.id
        AND x.schedule_version = (SELECT max(z.schedule_version) FROM bt_loan_repayment_installment z WHERE z.loan_id = l.id)) i) due ON TRUE
  LEFT JOIN LATERAL (SELECT r.outstanding_amount AS outstanding FROM bt_repayment_snapshot r WHERE r.loan_id = l.id ORDER BY r.as_of_date DESC, r.created_at DESC LIMIT 1) old ON TRUE
  LEFT JOIN LATERAL (SELECT q.status, q.due_date FROM bt_loan_verification_requirement q WHERE q.loan_id = l.id ORDER BY q.due_date DESC, q.id LIMIT 1) v ON TRUE
WHERE `

// today is the day in the country the app is kept in.
func today(now time.Time) time.Time { return ledger.DayOf(now.In(homecountry.Zone())) }

// Read is every loan a person may see, under a condition on loan l and school
// s ("" for all of them), the latest first.
func Read(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time, also func(*btportfolio.Args) string) ([]Loan, error) {
	a := &btportfolio.Args{}
	where, err := scoped(ctx, db, p, now, a)
	if err != nil {
		return nil, err
	}
	if also != nil {
		where += also(a)
	}
	return read(ctx, db, now, where, a)
}

// scoped is btportfolio.LoansWhere, and for a Program Lead the schools of
// their own team.
func scoped(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time, a *btportfolio.Args) (string, error) {
	if p.ActiveRole != rolePL {
		return btportfolio.LoansWhere(ctx, db, p, now, a)
	}
	scope, err := schooldirectory.ResolveScope(ctx, db, p, now)
	if err != nil {
		return "", fmt.Errorf("lending: resolving the reader's schools: %w", err)
	}
	args := []any(*a)
	reach := schooldirectory.AnalyticsReach(scope, &args)
	*a = args
	return "l.deleted_at IS NULL AND l.school_id IN (SELECT s.id FROM school s WHERE " + reach + ")", nil
}

func read(ctx context.Context, db schooldirectory.Querier, now time.Time, where string, a *btportfolio.Args) ([]Loan, error) {
	on := today(now)
	sql := strings.ReplaceAll(loansSQL, "{today}", a.Add(on.Format(time.DateOnly))) + where + ` ORDER BY COALESCE(paid.first, l.disbursement_date, l.created_at::date) DESC, l.created_at DESC, l.id`
	rows, err := db.Query(ctx, sql, *a...)
	if err != nil {
		return nil, fmt.Errorf("lending: reading the loans: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Loan, error) {
		var x Loan
		var approved, disbursed, principal, paid, old, overdue, next, soFar, paidOfDue, month string
		if err := r.Scan(&x.ID, &x.Ref, &x.Officer, &x.SchoolPK, &x.Code, &x.School, &x.District, &x.Region, &x.MfiID, &x.Mfi, &x.Use, &x.EdTech,
			&x.Status, &approved, &disbursed, &x.PaidOutOn, &principal, &paid, &old, &overdue, &x.LateSince, &x.NextDue, &next, &soFar, &paidOfDue, &month,
			&x.LastPayment, &x.Salesforce, &x.SalesforceID, &x.SentBack, &x.UseCheck, &x.UseDue, &x.Ledger, &x.Checked); err != nil {
			return x, err
		}
		for _, m := range []struct {
			raw  string
			into *ledger.Money
		}{{approved, &x.Approved}, {disbursed, &x.Disbursed}, {principal, &x.PrincipalPaid}, {paid, &x.Paid}, {old, &x.Outstanding}, {overdue, &x.Overdue},
			{next, &x.NextAmount}, {soFar, &x.DueSoFar}, {paidOfDue, &x.PaidOfDue}, {month, &x.DueThisMonth}} {
			v, err := ledger.ParseMoney(m.raw)
			if err != nil {
				return x, err
			}
			*m.into = v
		}
		return x.settled(on), nil
	})
	if err != nil {
		return nil, fmt.Errorf("lending: reading the loans: %w", err)
	}
	return list, nil
}

// settled works out what follows from the figures read.
func (l Loan) settled(on time.Time) Loan {
	if l.Status == "disbursed" {
		l.Status = active
	}
	if l.Ledger {
		l.Outstanding = max(0, l.Disbursed-l.PrincipalPaid)
	}
	if l.Status == canceled || l.Status == processing {
		l.Overdue, l.LateSince, l.NextDue, l.NextAmount, l.DueThisMonth = 0, nil, nil, 0, 0
	}
	if l.LateSince != nil {
		l.DaysLate = int(on.Sub(*l.LateSince).Hours() / 24)
	}
	return l
}

// Totals are the figures of many loans: the same on the web, the phone and in
// every table.
type Totals struct {
	// Loans are all of them, also those not paid out or canceled; Lent are
	// the ones paid out, which every other figure here is about.
	Loans, Lent, Active, Late, Schools        int
	ForSalesforce, ToVerify, UseDue, UseSeen  int
	Disbursed, Outstanding, Overdue, PaidBack ledger.Money
	DueSoFar, PaidOfDue, DueThisMonth         ledger.Money
	// Reported are the loans whose figures were only typed. They are counted,
	// and their money is left out.
	Reported int
}

// Collected is what came in of what has fallen due, as a percentage; ok is
// false when nothing has.
func (t Totals) Collected() (percent int, ok bool) {
	if t.DueSoFar <= 0 {
		return 0, false
	}
	return int(int64(t.PaidOfDue) * 100 / int64(t.DueSoFar)), true
}

// UseChecked is how many of the use checks that fell due are confirmed. UseDue
// already holds the confirmed ones.
func (t Totals) UseChecked() string {
	if t.UseDue == 0 {
		return "—"
	}
	return strconv.Itoa(t.UseSeen) + " of " + strconv.Itoa(t.UseDue)
}

// Sum adds loans up.
func Sum(list []Loan, on time.Time) Totals {
	var t Totals
	schools := map[string]bool{}
	for _, l := range list {
		t.Loans++
		if l.ForSalesforce() {
			t.ForSalesforce++
		}
		if !l.PaidOut() {
			continue
		}
		t.Lent++
		schools[l.SchoolPK] = true
		if l.Status == active {
			t.Active++
		}
		if l.Late() {
			t.Late++
		}
		if l.ToVerify(on) {
			t.ToVerify++
		}
		if l.UseDue != nil && !l.UseDue.After(on) {
			t.UseDue++
			if l.UseCheck == "verified" {
				t.UseSeen++
			}
		}
		if !l.Ledger {
			t.Reported++
			continue
		}
		t.Disbursed += l.Disbursed
		t.Outstanding += l.Outstanding
		t.Overdue += l.Overdue
		t.PaidBack += l.PrincipalPaid
		t.DueSoFar += l.DueSoFar
		t.PaidOfDue += l.PaidOfDue
		t.DueThisMonth += l.DueThisMonth
	}
	t.Schools = len(schools)
	return t
}

// amount is money in full, in the country's currency.
func amount(m ledger.Money) string {
	return homecountry.Currency + " " + desk.Thousands(m.Whole())
}

// short is money for a headline figure: 808.8M.
func short(m ledger.Money) string { return brief(homecountry.Currency, m.Whole()) }

// brief is short in a country's own currency.
func brief(currency string, whole int64) string {
	n := float64(whole)
	for _, s := range []struct {
		size float64
		mark string
	}{{1e9, "B"}, {1e6, "M"}} {
		if n >= s.size {
			return currency + " " + strings.TrimSuffix(fmt.Sprintf("%.1f", n/s.size), ".0") + s.mark
		}
	}
	return currency + " " + desk.Thousands(whole)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return desk.Thousands(int64(n)) + " " + many
}

// Figures are a lender's totals for the phone's Home, by its own keys.
func (s *Service) Figures(ctx context.Context, p auth.Principal) (map[string]string, error) {
	list, err := Read(ctx, s.pool, p, s.now(), nil)
	if err != nil {
		return nil, err
	}
	t := Sum(list, today(s.now()))
	var got ledger.Money
	for _, l := range list {
		if l.Ledger {
			got += l.Paid
		}
	}
	return map[string]string{"active": strconv.Itoa(t.Active), "overdue_loans": strconv.Itoa(t.Late), "disbursed": amount(t.Disbursed), "collected": amount(got),
		"outstanding": amount(t.Outstanding), "overdue_amount": amount(t.Overdue), "collection_rate": percent(t.Collected())}, nil
}
