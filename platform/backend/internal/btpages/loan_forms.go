package btpages

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/closedschools"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
)

// opens is a table cell's button that opens a drawer.
func opens(label, href string) *screensv1.PageCell {
	return &screensv1.PageCell{Actions: []*screensv1.PageAction{{Key: "button", Label: label, Enabled: true, Href: href, Drawer: true}}}
}

type applicationRow struct {
	id, code, schoolPK, school, owner, amount, purpose, frequency, applicant, phone, status string
	months                                                                                  int
	submitted                                                                               time.Time
	next                                                                                    *time.Time
}

// Applications is that card for a page that is not this service's own.
func (s *Service) Applications(ctx context.Context, p auth.Principal, query url.Values) ([]*screensv1.PageBlock, error) {
	return s.applications(ctx, p, btportfolio.ReadFilters(query, loanFilterKeys), s.now(), query)
}

// applications is the School loan applications card: the latest 200 under
// the application status and report month, each with its follow-up.
func (s *Service) applications(ctx context.Context, p auth.Principal, f btportfolio.Filters, now time.Time, query url.Values) ([]*screensv1.PageBlock, error) {
	a := &btportfolio.Args{}
	where, err := btportfolio.ApplicationsWhere(ctx, s.db, p, now, a)
	if err != nil {
		return nil, err
	}
	if v := f["application_status"]; v != "" {
		where += " AND a.status = " + a.Add(v)
	}
	if m := f["report_month"]; len(m) == 7 && m[4] == '-' {
		if start, err := time.Parse(time.DateOnly, m+"-01"); err == nil {
			local := "(a.submitted_at AT TIME ZONE '" + btportfolio.Zone().String() + "')::date"
			where += " AND " + local + " >= " + a.Add(start.Format(time.DateOnly)) + "::date AND " + local + " < " +
				a.Add(start.AddDate(0, 1, 0).Format(time.DateOnly)) + "::date"
		}
	}
	rows, err := s.db.Query(ctx, `SELECT a.id, COALESCE(s.school_id, ''), s.id, s.name, COALESCE(s.account_owner_name_raw, ''), a.requested_amount::text, p.label,
  a.repayment_frequency, a.requested_term_months, a.applicant_name, a.applicant_phone, a.submitted_at, a.status, a.next_follow_up_on
FROM bt_loan_application a JOIN school s ON s.id = a.school_id JOIN bt_loan_purpose p ON p.id = a.purpose_id
WHERE `+where+` ORDER BY a.submitted_at DESC LIMIT `+strconv.Itoa(btportfolio.Rules.Loans.RowLimit), *a...)
	if err != nil {
		return nil, fmt.Errorf("btpages: reading the loan applications: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (applicationRow, error) {
		var x applicationRow
		return x, r.Scan(&x.id, &x.code, &x.schoolPK, &x.school, &x.owner, &x.amount, &x.purpose, &x.frequency, &x.months, &x.applicant,
			&x.phone, &x.submitted, &x.status, &x.next)
	})
	if err != nil {
		return nil, fmt.Errorf("btpages: reading the loan applications: %w", err)
	}
	head := panel("School loan applications", "Share the application link with interested schools, then keep each request moving until it becomes a processed loan.",
		text("Copy link"), &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: "Open form", Href: "/loan-applications/apply"}}}}})
	columns := []string{"School ID", "School", "Request", "Applicant", "Submitted", "Status", "Next follow-up"}
	mayUpdate := slices.Contains(btportfolio.Rules.Loans.ApplicationUpdateRoles, p.ActiveRole)
	if mayUpdate {
		columns = append(columns, "Record follow-up")
	}
	if len(list) == 0 {
		return []*screensv1.PageBlock{head, emptyTable(columns, "No loan applications found", "Share the application link with an interested school or adjust the filters.")}, nil
	}
	shown, pager := paged(list, "applications_page", query)
	out := []*screensv1.PageRow{}
	for _, x := range shown {
		cells, err := applicationCells(x, slices.Contains(btportfolio.Rules.SchoolLinkRoles, p.ActiveRole))
		if err != nil {
			return nil, err
		}
		if mayUpdate {
			cells = append(cells, opens("Update", loanrecords.FollowUpPath(x.id)))
		}
		out = append(out, &screensv1.PageRow{Cells: cells})
	}
	blocks := []*screensv1.PageBlock{head, table(columns, out)}
	if pager != nil {
		blocks = append(blocks, pager)
	}
	return blocks, nil
}

func applicationCells(x applicationRow, linked bool) ([]*screensv1.PageCell, error) {
	r := btportfolio.Rules.Loans
	amount, err := ugxOr(&x.amount, "")
	if err != nil {
		return nil, err
	}
	owner := x.owner
	if owner == "" {
		owner = "No portfolio owner"
	}
	school := &screensv1.PageCell{Text: closedschools.Collapse(x.school + " " + owner)}
	if linked && x.school != "" {
		school.Href = "/schools/" + url.PathEscape(x.schoolPK)
	}
	submitted := x.submitted.In(btportfolio.Zone())
	return []*screensv1.PageCell{{Text: x.code}, school,
		{Text: closedschools.Collapse(fmt.Sprintf("%s %s · %s · %d months", amount, x.purpose, btportfolio.Label(r.RepaymentFrequencies, x.frequency), x.months))},
		{Text: closedschools.Collapse(x.applicant + " " + x.phone)}, {Text: dmy(&submitted, "")},
		badgeCell(btportfolio.Label(r.ApplicationStatuses, x.status), ""), {Text: dmy(x.next, "Complete")}}, nil
}

func asked(f *screensv1.DrawerField) *screensv1.PageFormItem {
	return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
}

func typed(name, label, kind string) *screensv1.PageFormItem {
	f := &screensv1.DrawerField{Name: name, Label: label, Kind: kind}
	if strings.HasSuffix(label, "("+homecountry.Currency+")") {
		f.Placeholder = "0"
	}
	return asked(f)
}

func short(name, label string, most int32, required bool, help string) *screensv1.PageFormItem {
	return asked(&screensv1.DrawerField{Name: name, Label: label, Kind: "text", MaxLength: &most, Required: required, Help: help})
}

func options(first string, choices [][2]string) []*screensv1.DrawerOption {
	out := []*screensv1.DrawerOption{}
	if first != "" {
		out = append(out, &screensv1.DrawerOption{Label: first})
	}
	for _, c := range choices {
		out = append(out, &screensv1.DrawerOption{Value: c[0], Label: c[1]})
	}
	return out
}

func pageForm(f *screensv1.PageForm) *screensv1.PageBlock {
	f.CanSave = true
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: f}}
}

// pairs reads a list of values and their words.
func (s *Service) pairs(ctx context.Context, what, sql string, args ...any) ([][2]string, error) {
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("btpages: reading %s: %w", what, err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]string, error) {
		var x [2]string
		return x, r.Scan(&x[0], &x[1])
	})
	if err != nil {
		return nil, fmt.Errorf("btpages: reading %s: %w", what, err)
	}
	return list, nil
}

// loanForm is "Create or update a loan" and the purposes it may use.
func (s *Service) loanForm(ctx context.Context, p auth.Principal, now time.Time) ([]*screensv1.PageBlock, error) {
	a := &btportfolio.Args{}
	where, err := btportfolio.ReferralsWhere(ctx, s.db, p, now, a)
	if err != nil {
		return nil, err
	}
	referrals, err := s.pairs(ctx, "the referrals", `SELECT r.id, s.name || ' · ' || m.name || ' · ' || p.label
FROM bt_finance_referral r JOIN bt_case c ON c.id = r.case_id JOIN school s ON s.id = c.school_id
  JOIN bt_mfi_organization m ON m.id = r.mfi_id JOIN bt_loan_purpose p ON p.id = r.purpose_id
WHERE `+where+` AND p.active AND r.status NOT IN ('declined', 'withdrawn') ORDER BY s.name, m.name`, *a...)
	if err != nil {
		return nil, err
	}
	purposes, err := s.pairs(ctx, "the loan purposes", `SELECT id, label FROM bt_loan_purpose WHERE active ORDER BY label`)
	if err != nil {
		return nil, err
	}
	approved := panel("Approved loan purposes", "New referrals and loan records must use one of these "+homecountry.Name+" categories.")
	for _, x := range purposes {
		approved.GetPanel().Badges = append(approved.GetPanel().Badges, &screensv1.PageBadge{Text: x[1], Tone: "info"})
	}
	return []*screensv1.PageBlock{approved, pageForm(&screensv1.PageForm{Title: "Create or update a loan",
		Text: "The selected referral supplies the governed school, MFI, and loan purpose.", Key: loanrecords.SaveLoanKey, SubmitLabel: "Save loan record",
		Items: []*screensv1.PageFormItem{
			asked(&screensv1.DrawerField{Name: "referralId", Label: "Governed referral", Kind: "select", Required: true, Options: options("Select a referral", referrals)}),
			short("externalLoanReference", "External loan reference", 128, true, ""),
			asked(&screensv1.DrawerField{Name: "status", Label: "Status", Kind: "select", Required: true, Value: btportfolio.Rules.LoanStatuses[0][0],
				Options: options("", btportfolio.Rules.LoanStatuses)}),
			typed("approvedAmount", "Approved amount ("+homecountry.Currency+")", "text"),
			typed("requestedAmount", "Requested amount ("+homecountry.Currency+")", "text"),
			typed("disbursedAmount", "Disbursed amount ("+homecountry.Currency+")", "text"),
			typed("approvedAt", "Approved at", "date"),
			typed("processingDate", "Processing date", "date"),
			typed("disbursementDate", "Disbursement date", "date"),
			typed("termMonths", "Term (months)", "number"),
			short("repaymentFrequency", "Repayment frequency", 32, false, ""),
			typed("installmentAmount", "Installment amount ("+homecountry.Currency+")", "text"),
			typed("maturityDate", "Maturity date", "date"),
			short("assignedOfficerReference", "Responsible loan officer reference", 64, false, ""),
			typed("defaultClassifiedAt", "Default classification date", "date"),
			short("statusReason", "Status change reason", 255, false, "Required when a defaulted loan returns to Active."),
		}})}, nil
}

// snapshotForm is "Record repayment position", for the loans the register
// lists that have been disbursed.
func snapshotForm(list []loanRow) *screensv1.PageBlock {
	disbursed := [][2]string{}
	for _, x := range list {
		if x.disbursedOn != nil {
			disbursed = append(disbursed, [2]string{x.id, x.school + " · " + x.mfi + " · " + x.ref})
		}
	}
	zero := func(name, label, kind string) *screensv1.PageFormItem {
		return asked(&screensv1.DrawerField{Name: name, Label: label, Kind: kind, Required: true, Value: "0"})
	}
	return pageForm(&screensv1.PageForm{Title: "Record repayment position",
		Text: "A dated snapshot executes portfolio monitoring without rewriting prior submissions.", Key: loanrecords.SnapshotKey,
		SubmitLabel: "Record repayment snapshot", Items: []*screensv1.PageFormItem{
			asked(&screensv1.DrawerField{Name: "loanId", Label: "Loan", Kind: "select", Required: true, Options: options("Select a disbursed loan", disbursed)}),
			asked(&screensv1.DrawerField{Name: "asOfDate", Label: "As-of date", Kind: "date", Required: true}),
			asked(&screensv1.DrawerField{Name: "outstandingAmount", Label: "Outstanding amount (" + homecountry.Currency + ")", Kind: "text", Required: true}),
			asked(&screensv1.DrawerField{Name: "reportingMonth", Label: "Reporting month", Kind: "text", Required: true, Placeholder: "2027-03",
				Help: "The year and month, for example 2027-03."}),
			zero("amountDueDuringPeriod", "Amount due in period ("+homecountry.Currency+")", "text"),
			zero("amountPaidDuringPeriod", "Amount paid in period ("+homecountry.Currency+")", "text"),
			zero("principalRepaid", "Principal repaid ("+homecountry.Currency+")", "text"),
			zero("amountCurrentlyDue", "Currently due ("+homecountry.Currency+")", "text"),
			zero("amountOverdue", "Overdue amount ("+homecountry.Currency+")", "text"),
			zero("daysInArrears", "Days in arrears", "number"),
			typed("lastPaymentDate", "Last payment date", "date"),
			typed("nextPaymentDate", "Next payment date", "date"),
			asked(&screensv1.DrawerField{Name: "loanStatus", Label: "Current loan lifecycle", Kind: "select",
				Options: options("Keep current lifecycle", btportfolio.Rules.LoanStatuses)}),
			short("restructuringStatus", "Restructuring status", 64, false, ""),
			asked(&screensv1.DrawerField{Name: "status", Label: "Repayment classification", Kind: "select",
				Options: options("Derive from days past due", [][2]string{{"restructured", "Restructured"}})}),
			typed("defaultClassifiedAt", "Default classification date", "date"),
			short("statusReason", "Lifecycle change reason", 255, false, "Required for restructuring or recovery transitions."),
		}})
}
