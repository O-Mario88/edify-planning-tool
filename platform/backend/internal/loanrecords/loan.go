package loanrecords

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

type referral struct {
	id, caseID, schoolID, school, mfi, mfiName, purpose string
	purposeActive                                       bool
}

// record is a loan as a save reads it, locked.
type record struct {
	id, status, salesforce, schoolID, mfi, purpose, approved, defaultReason string
	certified, locked                                                       bool
	defaultedOn                                                             *time.Time
}

// SaveLoan is register_or_update_loan: a lending partner's loan record made
// from a referral, or the uncertified, undisbursed one under the same
// reference corrected. Money moves only through the ledger, so a disbursed
// state or amount is refused.
func (d Desk) SaveLoan(ctx context.Context, p auth.Principal, form map[string]string, origin activities.Origin) error {
	if !btportfolio.Holds(p, permLoanWrite) {
		return refuse("Only an authorized MFI Admin or MFI Loan Officer may enter or update loan facts.")
	}
	v := values(form)
	reference, err := v.limited("externalLoanReference", "External loan reference", 128)
	if err != nil {
		return err
	}
	if reference == "" {
		return refuse("External loan reference is required.")
	}
	return d.run(ctx, p, origin, func(s *save) error {
		r, err := s.referral(ctx, v.text("referralId"))
		if err != nil {
			return err
		}
		if err := s.memberOf(ctx, r.mfi); err != nil {
			return err
		}
		status := v.text("status")
		if status == "" {
			status = "processing"
		}
		if status != "processing" && status != "canceled" {
			return refuse("Disbursed, active, repaid and defaulted states are ledger-derived; post the governed financial event instead.")
		}
		if v["disbursementDate"] != "" || v["disbursedAmount"] != "" {
			return refuse("Disbursement facts cannot be entered on a loan record; post a facility-backed disbursement.")
		}
		loan, found, err := s.loanUnder(ctx, r.mfi, reference)
		if err != nil {
			return err
		}
		approved, err := v.money("approvedAmount", "Approved amount", false, false)
		if err != nil {
			return err
		}
		if found {
			if err := s.ownLoan(ctx, loan.id); err != nil {
				return err
			}
			switch {
			case loan.certified:
				return refuse("This loan is certified. Submit an amendment instead of rewriting it.")
			case slices.Contains(btportfolio.Rules.Loans.DisbursedStatuses, loan.status):
				return refuse("A financially posted loan cannot be rewritten. Submit a governed amendment or financial reversal.")
			case loan.locked:
				// Both are written with their two decimal places.
				proposed := ""
				if approved != nil {
					proposed = approved.String()
				}
				changed := []string{}
				for _, f := range [][3]string{{"school_id", loan.schoolID, r.schoolID}, {"purpose_id", loan.purpose, r.purpose},
					{"approved_amount", loan.approved, proposed}} {
					if f[1] != f[2] {
						changed = append(changed, f[0])
					}
				}
				if len(changed) > 0 {
					return refuse("Salesforce-confirmed loan identity is locked. Submit an audited amendment request to change: %s.",
						strings.Join(changed, ", "))
				}
			}
		}
		term, err := v.whole("termMonths", "Term months")
		if err != nil {
			return err
		}
		if term != nil && (*term <= 0 || *term > 32767) {
			return refuse("Term months must be greater than zero.")
		}
		officer, err := v.limited("assignedOfficerReference", "Responsible loan officer reference", 64)
		if err != nil {
			return err
		}
		requested, err := v.money("requestedAmount", "Requested amount", false, false)
		if err != nil {
			return err
		}
		processed, err := v.day("processingDate", "Processing date", false)
		if err != nil {
			return err
		}
		approvedAt, err := v.moment("approvedAt", "Approved at")
		if err != nil {
			return err
		}
		frequency, err := v.limited("repaymentFrequency", "Repayment frequency", 32)
		if err != nil {
			return err
		}
		installment, err := v.money("installmentAmount", "Installment amount", false, false)
		if err != nil {
			return err
		}
		maturity, err := v.day("maturityDate", "Maturity date", false)
		if err != nil {
			return err
		}
		defaulted, err := v.day("defaultClassifiedAt", "Default classification date", false)
		if err != nil {
			return err
		}
		facts := []any{r.schoolID, r.caseID, r.id, r.purpose, officer, numeric(requested), numeric(approved), processed, approvedAt, term,
			frequency, numeric(installment), maturity, status, defaulted, v.text("defaultReason")}
		if !found {
			loan.id = cuid.New()
			_, err := s.tx.Exec(ctx, `INSERT INTO bt_mfi_loan (id, created_at, updated_at, source, environment, mfi_id, external_loan_reference,
  registered_by, submitted_by, submitted_at, currency, school_id, case_id, referral_id, purpose_id, assigned_officer_reference,
  requested_amount, approved_amount, processing_date, approved_at, term_months, repayment_frequency, installment_amount, maturity_date,
  status, default_classified_at, default_reason, salesforce_status, salesforce_confirmation_note, salesforce_return_reason,
  salesforce_return_note, ia_validation_status, ia_return_reason, impact_status)
VALUES ($17, $18, $18, 'manual_upload', 'production', $19, $20, $21, $21, $18, '`+homecountry.Currency+`', $1, $2, $3, $4, $5, $6::numeric, $7::numeric,
  $8::date, $9, $10, $11, $12::numeric, $13::date, $14, $15::date, $16, 'pending', '', '', '', 'pending', '', 'not_due')`,
				append(facts, loan.id, s.now, r.mfi, reference, s.p.UserID)...)
			if violates(err, "uniq_bt_mfi_external_loan_reference") {
				return refuse("Someone has just recorded a loan under that reference. Open the page again.")
			}
			if err != nil {
				return fmt.Errorf("loanrecords: recording the loan: %w", err)
			}
			if err := s.history(ctx, loan.id, "lifecycle", "", status, "MFI submitted loan record"); err != nil {
				return err
			}
			if err := s.history(ctx, loan.id, "salesforce", "", "pending", "Salesforce confirmation required"); err != nil {
				return err
			}
			if err := s.auditLoan(ctx, "bt.loan.submitted", loan.id, map[string]any{"lifecycle_status": status, "mfi_id": r.mfi}); err != nil {
				return err
			}
			return s.tell(ctx, loan.id, "", []string{roleBTO}, activities.Notice{Event: "bt.loan.submitted", Priority: "high",
				Title: "Loan ready for Salesforce confirmation", Body: r.school + " · " + r.mfiName + " submitted a governed loan record."})
		}
		if _, err := s.tx.Exec(ctx, `UPDATE bt_mfi_loan SET school_id = $1, case_id = $2, referral_id = $3, purpose_id = $4,
  assigned_officer_reference = $5, requested_amount = $6::numeric, approved_amount = $7::numeric, processing_date = $8::date,
  approved_at = $9, term_months = $10, repayment_frequency = $11, installment_amount = $12::numeric, maturity_date = $13::date,
  status = $14, default_classified_at = $15::date, default_reason = $16, disbursed_amount = NULL, disbursement_date = NULL,
  disbursement_confirmed_at = NULL, updated_at = $18 WHERE id = $17`, append(facts, loan.id, s.now)...); err != nil {
			return fmt.Errorf("loanrecords: correcting the loan: %w", err)
		}
		if loan.salesforce == "returned" {
			if err := s.history(ctx, loan.id, "salesforce", "returned", "pending", "MFI corrected and resubmitted the returned loan"); err != nil {
				return err
			}
			if _, err := s.tx.Exec(ctx, `UPDATE bt_mfi_loan SET salesforce_status = 'pending', submitted_by = $2, submitted_at = $3 WHERE id = $1`,
				loan.id, s.p.UserID, s.now); err != nil {
				return fmt.Errorf("loanrecords: resubmitting the loan: %w", err)
			}
		}
		if err := s.history(ctx, loan.id, "lifecycle", loan.status, status, v.text("statusReason")); err != nil {
			return err
		}
		return s.auditLoan(ctx, "bt.loan.updated", loan.id, map[string]any{"lifecycle_status": status, "mfi_id": r.mfi})
	})
}

func (s *save) referral(ctx context.Context, id string) (referral, error) {
	var r referral
	err := s.tx.QueryRow(ctx, `SELECT r.id, r.case_id, c.school_id, s.name, r.mfi_id, m.name, r.purpose_id, p.active
FROM bt_finance_referral r JOIN bt_case c ON c.id = r.case_id JOIN school s ON s.id = c.school_id
  JOIN bt_mfi_organization m ON m.id = r.mfi_id JOIN bt_loan_purpose p ON p.id = r.purpose_id
WHERE r.id = $1 AND r.deleted_at IS NULL`, id).
		Scan(&r.id, &r.caseID, &r.schoolID, &r.school, &r.mfi, &r.mfiName, &r.purpose, &r.purposeActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, refuse("A valid Edify referral is required. Historical portfolio loans must use the governed import workflow.")
	}
	if err != nil {
		return r, fmt.Errorf("loanrecords: reading the referral: %w", err)
	}
	if !r.purposeActive {
		return r, refuse("The selected referral uses a retired loan purpose. Create a new referral with an active governed purpose.")
	}
	return r, nil
}

const recordColumns = `id, status, salesforce_status, school_id, mfi_id, purpose_id, COALESCE(approved_amount::text, ''), default_reason,
  certified_at IS NOT NULL, salesforce_status = 'confirmed', default_classified_at`

func (s *save) read(ctx context.Context, where string, args ...any) (record, bool, error) {
	var r record
	err := s.tx.QueryRow(ctx, `SELECT `+recordColumns+` FROM bt_mfi_loan WHERE deleted_at IS NULL AND `+where+` FOR UPDATE`, args...).
		Scan(&r.id, &r.status, &r.salesforce, &r.schoolID, &r.mfi, &r.purpose, &r.approved, &r.defaultReason, &r.certified, &r.locked, &r.defaultedOn)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("loanrecords: reading the loan: %w", err)
	}
	return r, true, nil
}

func (s *save) loanUnder(ctx context.Context, mfi, reference string) (record, bool, error) {
	return s.read(ctx, "mfi_id = $1 AND external_loan_reference = $2", mfi, reference)
}
