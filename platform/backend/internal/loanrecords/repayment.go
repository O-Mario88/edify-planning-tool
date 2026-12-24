package loanrecords

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

var monthText = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}$`)

// repaymentHealth is _repayment_status.
func repaymentHealth(days int, supplied string) string {
	switch {
	case supplied == "restructured":
		return supplied
	case days > 90:
		return "overdue_90_plus"
	case days > 30:
		return "overdue_31_90"
	case days > 0:
		return "overdue_1_30"
	}
	return "current"
}

// AddSnapshot is add_repayment_snapshot: a disbursed loan's repayment
// position on a day, one a day, never rewritten.
func (d Desk) AddSnapshot(ctx context.Context, p auth.Principal, form map[string]string, origin activities.Origin) error {
	if !btportfolio.Holds(p, permRepaymentWrite) {
		return refuse("Only an authorized MFI Admin or MFI Loan Officer may update repayment data.")
	}
	v := values(form)
	return d.run(ctx, p, origin, func(s *save) error {
		loan, found, err := s.read(ctx, "id = $1", v.text("loanId"))
		if err != nil {
			return err
		}
		if !found {
			return refuse("Loan not found.")
		}
		if err := s.memberOf(ctx, loan.mfi); err != nil {
			return err
		}
		if err := s.ownLoan(ctx, loan.id); err != nil {
			return err
		}
		if !slices.Contains(btportfolio.Rules.Loans.DisbursedStatuses, loan.status) {
			return refuse("Repayment data can be added only after disbursement.")
		}
		asOf, err := v.day("asOfDate", "As-of date", true)
		if err != nil {
			return err
		}
		if asOf.After(s.today()) {
			return refuse("As-of date cannot be in the future.")
		}
		days := 0
		if n, err := v.whole("daysInArrears", "Days in arrears"); err != nil {
			return err
		} else if n != nil {
			days = *n
		}
		if days < 0 {
			return refuse("Days in arrears cannot be negative.")
		}
		if days > 2147483647 {
			return refuse("Days in arrears must be a whole number.")
		}
		health := repaymentHealth(days, v.text("status"))
		outstanding, err := v.money("outstandingAmount", "Outstanding amount", true, true)
		if err != nil {
			return err
		}
		lifecycle := v.text("loanStatus")
		if lifecycle == "" {
			lifecycle = loan.status
		}
		if !known(btportfolio.Rules.LoanStatuses, lifecycle) {
			return refuse("Unknown loan lifecycle status.")
		}
		if lifecycle == "repaid" && outstanding.Sign() != 0 {
			return refuse("A repaid loan must have a zero outstanding balance.")
		}
		defaulted, err := v.day("defaultClassifiedAt", "Default classification date", false)
		if err != nil {
			return err
		}
		reason := v.text("defaultReason")
		if reason == "" {
			reason = loan.defaultReason
		}
		if lifecycle == statusDefault {
			if defaulted == nil && loan.defaultedOn == nil {
				return refuse("A defaulted loan requires its classification date.")
			}
			if reason == "" {
				return refuse("A defaulted loan requires a classification reason.")
			}
		}
		if loan.status == statusDefault && lifecycle == "active" && v.text("statusReason") == "" {
			return refuse("Moving a defaulted loan back to Active requires a restructuring or recovery reason.")
		}
		month := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, time.UTC)
		if raw := v.text("reportingMonth"); raw != "" {
			if monthText.MatchString(raw) {
				raw += "-01"
			}
			m, err := time.Parse("2006-1-2", raw)
			if err != nil {
				return refuse("Reporting month must be a valid date.")
			}
			month = time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
		amounts := []any{}
		for _, f := range [][2]string{{"amountDueDuringPeriod", "Amount due during period"}, {"amountPaidDuringPeriod", "Amount paid during period"},
			{"principalRepaid", "Principal repaid"}, {"amountCurrentlyDue", "Amount currently due"}, {"amountOverdue", "Amount overdue"}} {
			if _, sent := v[f[0]]; !sent {
				v[f[0]] = "0"
				if f[0] == "amountDueDuringPeriod" && v["amountCurrentlyDue"] != "" {
					v[f[0]] = v["amountCurrentlyDue"]
				}
			}
			m, err := v.money(f[0], f[1], true, true)
			if err != nil {
				return err
			}
			amounts = append(amounts, numeric(m))
		}
		next, err := v.day("nextPaymentDate", "Next payment date", false)
		if err != nil {
			return err
		}
		last, err := v.day("lastPaymentDate", "Last payment date", false)
		if err != nil {
			return err
		}
		restructuring, err := v.limited("restructuringStatus", "Restructuring status", 64)
		if err != nil {
			return err
		}
		_, err = s.tx.Exec(ctx, `INSERT INTO bt_repayment_snapshot (amount_due_during_period, amount_paid_during_period, principal_repaid,
  amount_currently_due, amount_overdue, id, created_at, updated_at, loan_id, as_of_date, reporting_month, outstanding_amount,
  days_in_arrears, next_payment_date, last_payment_date, status, restructuring_status, submitted_by, certified)
VALUES ($1::numeric, $2::numeric, $3::numeric, $4::numeric, $5::numeric, $6, $7, $7, $8, $9::date, $10::date, $11::numeric, $12, $13::date,
  $14::date, $15, $16, $17, FALSE)`, append(amounts, cuid.New(), s.now, loan.id, asOf, month, numeric(outstanding), days, next, last,
			health, restructuring, s.p.UserID)...)
		if violates(err, "uniq_bt_loan_repayment_as_of") {
			return refuse("A repayment snapshot already exists for that date.")
		}
		if err != nil {
			return fmt.Errorf("loanrecords: recording the repayment snapshot: %w", err)
		}
		classified := loan.defaultedOn
		if lifecycle == statusDefault {
			if classified == nil {
				classified = defaulted
			}
		} else {
			reason = loan.defaultReason
		}
		if _, err := s.tx.Exec(ctx, `UPDATE bt_mfi_loan SET last_repayment_data_date = $2::date, status = $3, default_classified_at = $4::date,
  default_reason = $5, updated_at = $6 WHERE id = $1`, loan.id, asOf, lifecycle, classified, reason, s.now); err != nil {
			return fmt.Errorf("loanrecords: bringing the loan to its snapshot: %w", err)
		}
		if err := s.history(ctx, loan.id, "repayment", "", health, "Repayment snapshot as at "+asOf.Format(time.DateOnly)); err != nil {
			return err
		}
		if err := s.history(ctx, loan.id, "lifecycle", loan.status, lifecycle, v.text("statusReason")); err != nil {
			return err
		}
		return s.arrears(ctx, loan, health, days)
	})
}

// arrears is _route_repayment_risk_notification.
func (s *save) arrears(ctx context.Context, loan record, health string, days int) error {
	const event = "bt.loan.arrears_threshold"
	if !slices.Contains(btportfolio.Rules.Loans.AtRiskRepayment, health) {
		return s.settle(ctx, event, "MfiLoan", loan.id)
	}
	school, err := s.schoolName(ctx, loan.schoolID)
	if err != nil {
		return err
	}
	priority := "high"
	if days > 90 {
		priority = "urgent"
	}
	return s.tell(ctx, loan.id, "", []string{roleBTO, roleCD}, activities.Notice{Event: event, Priority: priority,
		Title: "School loan crossed an arrears threshold", Body: fmt.Sprintf("%s · %d days in arrears.", school, days)})
}

func (s *save) schoolName(ctx context.Context, id string) (string, error) {
	var name string
	if err := s.tx.QueryRow(ctx, `SELECT name FROM school WHERE id = $1`, id).Scan(&name); err != nil {
		return "", fmt.Errorf("loanrecords: reading the loan's school: %w", err)
	}
	return name, nil
}
