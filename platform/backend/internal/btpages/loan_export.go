package btpages

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// LoanExportPath is the Loans page's Export.
const LoanExportPath = "/loans/export.xlsx"

var repaymentKinds = [][2]string{{"payment", "Payment"}, {"reversal", "Reversal"}}

// LoanExport is loan_excel_export_action: the month's totals, the school
// applications, the processed loans and the repayments the reader follows.
func LoanExport(db schooldirectory.Querier, now func() time.Time) func(context.Context, auth.Principal, url.Values) (string, []workbook.Sheet, bool, error) {
	return func(ctx context.Context, p auth.Principal, query url.Values) (string, []workbook.Sheet, bool, error) {
		// A lender downloads its own loans: every sheet is read within what the
		// person may see.
		if !btportfolio.Opens(p.ActiveRole, LoansPath) || !btportfolio.Holds(p, permExport) && !btportfolio.MfiUser(p.ActiveRole) {
			return "", nil, true, pagegate.ErrForbidden
		}
		e := loanExport{db: db, p: p, f: btportfolio.ReadFilters(query, loanFilterKeys), at: now()}
		sheets, err := e.sheets(ctx)
		return "uganda-monthly-loan-report", sheets, true, err
	}
}

type loanExport struct {
	db schooldirectory.Querier
	p  auth.Principal
	f  btportfolio.Filters
	at time.Time
}

// month is the report month's first day and the next month's.
func (e loanExport) month() (time.Time, time.Time, bool) {
	start, err := time.Parse("2006-01", e.f["report_month"])
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	return start, start.AddDate(0, 1, 0), true
}

func (e loanExport) sheets(ctx context.Context) ([]workbook.Sheet, error) {
	applications, err := e.applications(ctx)
	if err != nil {
		return nil, err
	}
	loans, err := e.loans(ctx)
	if err != nil {
		return nil, err
	}
	repayments, err := e.repayments(ctx)
	if err != nil {
		return nil, err
	}
	summary, err := e.summary(ctx)
	if err != nil {
		return nil, err
	}
	return []workbook.Sheet{summary, applications, loans, repayments}, nil
}

// summary is monthly_report_summary: the month's whole reach, whatever else
// the page is filtered by.
func (e loanExport) summary(ctx context.Context) (workbook.Sheet, error) {
	named := e.f["report_month"]
	if named == "" {
		named = "All dates"
	}
	sheet := workbook.Sheet{Title: "Summary", Headers: []string{"Monthly loan report", named}, NoFilter: true, NoFreeze: true}
	if start, end, ok := e.month(); ok {
		a := &btportfolio.Args{}
		from, until := a.Add(start.Format(time.DateOnly)), a.Add(end.Format(time.DateOnly))
		applications, err := btportfolio.ApplicationsWhere(ctx, e.db, e.p, e.at, a)
		if err != nil {
			return sheet, err
		}
		loans, err := btportfolio.LoansWhere(ctx, e.db, e.p, e.at, a)
		if err != nil {
			return sheet, err
		}
		zone := a.Add(btportfolio.Zone().String())
		var submitted, disbursed int64
		var value, repaid float64
		err = e.db.QueryRow(ctx, `WITH reach AS (SELECT l.id, l.disbursed_amount, l.disbursement_date FROM `+btportfolio.LoanFrom+` WHERE `+loans+`)
SELECT (SELECT count(*) FROM bt_loan_application a WHERE `+applications+`
    AND (a.submitted_at AT TIME ZONE `+zone+`)::date >= `+from+`::date AND (a.submitted_at AT TIME ZONE `+zone+`)::date < `+until+`::date),
  count(*), COALESCE(sum(r.disbursed_amount), 0)::float8,
  (SELECT COALESCE(sum(CASE t.kind WHEN 'reversal' THEN -t.amount ELSE t.amount END), 0)::float8 FROM bt_repayment_transaction t
    WHERE t.loan_id IN (SELECT id FROM reach) AND t.value_date >= `+from+`::date AND t.value_date < `+until+`::date)
FROM reach r WHERE r.disbursement_date >= `+from+`::date AND r.disbursement_date < `+until+`::date`, *a...).
			Scan(&submitted, &disbursed, &value, &repaid)
		if err != nil {
			return sheet, fmt.Errorf("btpages: totalling the loan report: %w", err)
		}
		sheet.Rows = [][]workbook.Cell{
			{workbook.Text("Applications submitted"), workbook.Int(submitted)},
			{workbook.Text("Loans disbursed"), workbook.Int(disbursed)},
			{workbook.Text("Disbursed value (" + homecountry.Currency + ")"), workbook.Number(value)},
			{workbook.Text("Net repayments (" + homecountry.Currency + ")"), workbook.Number(repaid)},
		}
	}
	sheet.Rows = append(sheet.Rows, []workbook.Cell{workbook.Text("Generated"), workbook.Text(e.at.Format(time.RFC3339))})
	return sheet, nil
}

func (e loanExport) applications(ctx context.Context) (workbook.Sheet, error) {
	sheet := workbook.Sheet{Title: "Applications", Headers: []string{"Reference", "Submitted", "School ID", "School", "District", "Portfolio owner",
		"Applicant", "Phone", "Purpose", "Preferred lender", "Requested amount (" + homecountry.Currency + ")", "Term months", "Frequency", "Status", "Next follow-up"}}
	a := &btportfolio.Args{}
	where, err := btportfolio.ApplicationsWhere(ctx, e.db, e.p, e.at, a)
	if err != nil {
		return sheet, err
	}
	zone := a.Add(btportfolio.Zone().String())
	if status := e.f["application_status"]; status != "" {
		where += " AND a.status = " + a.Add(status)
	}
	if start, end, ok := e.month(); ok {
		where += " AND (a.submitted_at AT TIME ZONE " + zone + ")::date >= " + a.Add(start.Format(time.DateOnly)) +
			"::date AND (a.submitted_at AT TIME ZONE " + zone + ")::date < " + a.Add(end.Format(time.DateOnly)) + "::date"
	}
	rows, err := e.db.Query(ctx, `SELECT a.id, (a.submitted_at AT TIME ZONE `+zone+`)::date, COALESCE(s.school_id, ''), s.name, COALESCE(d.name, ''),
  COALESCE(s.account_owner_name_raw, ''), a.applicant_name, a.applicant_phone, p.label, COALESCE(m.name, ''),
  a.requested_amount::float8, a.requested_term_months, a.repayment_frequency, a.status, a.next_follow_up_on
FROM bt_loan_application a JOIN school s ON s.id = a.school_id JOIN bt_loan_purpose p ON p.id = a.purpose_id
  LEFT JOIN district d ON d.id = s.district_id LEFT JOIN bt_mfi_organization m ON m.id = a.preferred_mfi_id
WHERE `+where+` ORDER BY a.submitted_at DESC, s.name`, *a...)
	if err != nil {
		return sheet, fmt.Errorf("btpages: exporting the loan applications: %w", err)
	}
	sheet.Rows, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) ([]workbook.Cell, error) {
		var id, code, school, district, owner, applicant, phone, purpose, lender, frequency, status string
		var submitted, next *time.Time
		var amount *float64
		var months *int64
		err := r.Scan(&id, &submitted, &code, &school, &district, &owner, &applicant, &phone, &purpose, &lender, &amount, &months, &frequency, &status, &next)
		return []workbook.Cell{textCell(id), dateCell(submitted), textCell(code), textCell(school), textCell(district),
			textCell(owner), textCell(applicant), textCell(phone), textCell(purpose), textCell(lender), numberCell(amount),
			countCell(months), textCell(btportfolio.Label(btportfolio.Rules.Loans.RepaymentFrequencies, frequency)),
			textCell(btportfolio.Label(btportfolio.Rules.Loans.ApplicationStatuses, status)), dateCell(next)}, err
	})
	if err != nil {
		return sheet, fmt.Errorf("btpages: exporting the loan applications: %w", err)
	}
	return sheet, nil
}

func (e loanExport) loans(ctx context.Context) (workbook.Sheet, error) {
	sheet := workbook.Sheet{Title: "Processed loans", Headers: []string{"Lending partner", "School ID", "School", "Purpose", "Loan reference", "Status",
		"Approved amount (" + homecountry.Currency + ")", "Disbursed amount (" + homecountry.Currency + ")", "Disbursement date", "Term months", "Repayment frequency", "Last repayment update"}}
	a := &btportfolio.Args{}
	where, err := btportfolio.LoansWhere(ctx, e.db, e.p, e.at, a)
	if err != nil {
		return sheet, err
	}
	where += btportfolio.FilterLoans(e.f, a)
	rows, err := e.db.Query(ctx, `SELECT COALESCE(m.name, ''), COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(p.label, ''), l.external_loan_reference, l.status,
  l.approved_amount::float8, l.disbursed_amount::float8, l.disbursement_date, l.term_months, l.repayment_frequency, l.last_repayment_data_date
FROM `+btportfolio.LoanFrom+` LEFT JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE `+where+` ORDER BY m.name, s.name, l.external_loan_reference`, *a...)
	if err != nil {
		return sheet, fmt.Errorf("btpages: exporting the loans: %w", err)
	}
	sheet.Rows, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) ([]workbook.Cell, error) {
		var lender, code, school, purpose, reference, status, frequency string
		var approved, disbursed *float64
		var months *int64
		var paidOut, last *time.Time
		err := r.Scan(&lender, &code, &school, &purpose, &reference, &status, &approved, &disbursed, &paidOut, &months, &frequency, &last)
		return []workbook.Cell{textCell(lender), textCell(code), textCell(school), textCell(purpose), textCell(reference),
			textCell(btportfolio.Label(btportfolio.Rules.LoanStatuses, status)), numberCell(approved), numberCell(disbursed), dateCell(paidOut),
			countCell(months), textCell(frequency), dateCell(last)}, err
	})
	if err != nil {
		return sheet, fmt.Errorf("btpages: exporting the loans: %w", err)
	}
	return sheet, nil
}

// repayments are every repayment of the loans the reader follows, narrowed
// only by the report month, as the existing workbook's are.
func (e loanExport) repayments(ctx context.Context) (workbook.Sheet, error) {
	sheet := workbook.Sheet{Title: "Repayments", Headers: []string{"Value date", "Received on", "School ID", "School", "Lending partner", "Loan reference",
		"Transaction reference", "Type", "Signed amount (" + homecountry.Currency + ")", "Evidence reference", "Reason"}}
	a := &btportfolio.Args{}
	where, err := btportfolio.LoansWhere(ctx, e.db, e.p, e.at, a)
	if err != nil {
		return sheet, err
	}
	if start, end, ok := e.month(); ok {
		where += " AND t.value_date >= " + a.Add(start.Format(time.DateOnly)) + "::date AND t.value_date < " + a.Add(end.Format(time.DateOnly)) + "::date"
	}
	rows, err := e.db.Query(ctx, `SELECT t.value_date, t.received_on, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(m.name, ''), l.external_loan_reference,
  t.external_reference, t.kind, (CASE t.kind WHEN 'reversal' THEN -t.amount ELSE t.amount END)::float8, t.evidence_reference, t.reason
FROM `+btportfolio.LoanFrom+` JOIN bt_repayment_transaction t ON t.loan_id = l.id LEFT JOIN bt_mfi_organization m ON m.id = l.mfi_id
WHERE `+where+` ORDER BY t.value_date, t.posted_at, t.id`, *a...)
	if err != nil {
		return sheet, fmt.Errorf("btpages: exporting the repayments: %w", err)
	}
	sheet.Rows, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) ([]workbook.Cell, error) {
		var value, received *time.Time
		var code, school, lender, loan, reference, kind, evidence, reason string
		var amount *float64
		err := r.Scan(&value, &received, &code, &school, &lender, &loan, &reference, &kind, &amount, &evidence, &reason)
		return []workbook.Cell{dateCell(value), dateCell(received), textCell(code), textCell(school), textCell(lender), textCell(loan),
			textCell(reference), textCell(btportfolio.Label(repaymentKinds, kind)), numberCell(amount), textCell(evidence), textCell(reason)}, err
	})
	if err != nil {
		return sheet, fmt.Errorf("btpages: exporting the repayments: %w", err)
	}
	return sheet, nil
}

// textCell writes words a school or lender typed so that a spreadsheet never
// runs them as a formula.
func textCell(words string) workbook.Cell { return workbook.Text(workbook.SpreadsheetText(words)) }

func dateCell(day *time.Time) workbook.Cell {
	if day == nil {
		return workbook.Empty()
	}
	return workbook.Date(*day)
}

func numberCell(amount *float64) workbook.Cell {
	if amount == nil {
		return workbook.Empty()
	}
	return workbook.Number(*amount)
}

func countCell(n *int64) workbook.Cell {
	if n == nil {
		return workbook.Empty()
	}
	return workbook.Int(*n)
}
