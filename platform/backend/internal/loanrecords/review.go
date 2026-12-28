package loanrecords

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

var salesforceLoanID = regexp.MustCompile(`^Loan-[0-9]+$`)

const linkedElsewhere = "That Salesforce Loan ID is already linked to another loan."

// ConfirmSalesforce is confirm_salesforce_loan: Business Transformation says
// the loan is in Salesforce, by its Loan ID and nothing else. It returns the
// ID.
func (d Desk) ConfirmSalesforce(ctx context.Context, p auth.Principal, loanID string, form map[string]string, origin activities.Origin) (string, error) {
	if !btportfolio.Holds(p, permConfirm) {
		return "", refuse("Only a Business Transformation Officer may confirm Salesforce loan IDs.")
	}
	salesforceID := values(form).text("salesforceLoanId")
	return salesforceID, d.run(ctx, p, origin, func(s *save) error {
		loan, found, err := s.read(ctx, "id = $1", loanID)
		if err != nil {
			return err
		}
		if !found {
			return refuse("Loan not found.")
		}
		if loan.salesforce == "returned" {
			return refuse("The MFI must correct and resubmit this returned loan first.")
		}
		var active, submitted, disbursed, elsewhere bool
		if err := s.tx.QueryRow(ctx, `SELECT m.active, l.submitted_at IS NOT NULL, l.disbursed_amount IS NOT NULL AND l.disbursement_date IS NOT NULL,
  EXISTS (SELECT 1 FROM bt_mfi_loan o WHERE o.salesforce_loan_id = $2 AND o.id <> l.id)
FROM bt_mfi_loan l JOIN bt_mfi_organization m ON m.id = l.mfi_id WHERE l.id = $1`, loan.id, salesforceID).
			Scan(&active, &submitted, &disbursed, &elsewhere); err != nil {
			return fmt.Errorf("loanrecords: reading the loan's submission: %w", err)
		}
		switch {
		case !active || !submitted:
			return refuse("The loan must be submitted by an active authorized MFI.")
		case loan.status == "canceled", !disbursed && !slices.Contains(btportfolio.Rules.Loans.DisbursedStatuses, loan.status):
			return refuse("Only a loan that was paid out goes to Salesforce.")
		case !disbursed:
			return refuse("Disbursed loan information is incomplete.")
		case !salesforceLoanID.MatchString(salesforceID) || len(salesforceID) > 32:
			return refuse("Salesforce Loan ID must use the format Loan-<number>, for example Loan-19650.")
		case elsewhere:
			return refuse(linkedElsewhere)
		}
		key := "salesforce-confirm:" + loan.id + ":" + salesforceID
		var held, heldID string
		err = s.tx.QueryRow(ctx, `SELECT loan_id, salesforce_loan_id FROM bt_salesforce_confirmation WHERE idempotency_key = $1`, key).Scan(&held, &heldID)
		if err == nil {
			if held != loan.id || heldID != salesforceID {
				return refuse("Idempotency key was already used for another Salesforce confirmation.")
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("loanrecords: reading the earlier confirmation: %w", err)
		}
		_, err = s.tx.Exec(ctx, `UPDATE bt_mfi_loan SET salesforce_loan_id = $2, salesforce_status = 'confirmed', salesforce_entry_date = $3::date,
  salesforce_confirmation_note = '', salesforce_confirmed_by = $4, salesforce_confirmed_at = $5, updated_at = $5 WHERE id = $1`,
			loan.id, salesforceID, s.today(), s.p.UserID, s.now)
		if violates(err, "") {
			return refuse(linkedElsewhere)
		}
		if err != nil {
			return fmt.Errorf("loanrecords: confirming the loan: %w", err)
		}
		if err := s.history(ctx, loan.id, "salesforce", loan.salesforce, "confirmed", "Salesforce entry confirmed"); err != nil {
			return err
		}
		sum := sha256.Sum256(fmt.Appendf(nil, `{"loanId": "%s", "salesforceLoanId": "%s", "status": "confirmed"}`, loan.id, salesforceID))
		if _, err := s.tx.Exec(ctx, `INSERT INTO bt_salesforce_confirmation (id, created_at, updated_at, loan_id, status, salesforce_loan_id, reason,
  payload_sha256, idempotency_key, recorded_by, recorded_at) VALUES ($1, $2, $2, $3, 'confirmed', $4, '', $5, $6, $7, $2)`,
			cuid.New(), s.now, loan.id, salesforceID, hex.EncodeToString(sum[:]), key, s.p.UserID); err != nil {
			return fmt.Errorf("loanrecords: recording the confirmation: %w", err)
		}
		if err := s.auditLoan(ctx, "bt.loan.salesforce_confirmed", loan.id, map[string]any{"salesforce_loan_id": salesforceID,
			"salesforce_entry_date": s.today().Format(time.DateOnly)}); err != nil {
			return err
		}
		school, err := s.schoolName(ctx, loan.schoolID)
		if err != nil {
			return err
		}
		if err := s.tell(ctx, loan.id, loan.mfi, []string{roleIA}, activities.Notice{Event: "bt.loan.salesforce_confirmed", Priority: "medium",
			Title: "Salesforce confirmation complete", Body: school + " · " + salesforceID + " is ready for IA validation."}); err != nil {
			return err
		}
		if err := s.settle(ctx, "bt.loan.submitted", "MfiLoan", loan.id); err != nil {
			return err
		}
		return s.enqueueReconciliation(ctx, loan.id)
	})
}

// Validate is validate_loan_by_ia: Impact Assessment verifies a confirmed
// loan's record or returns it with a reason. It says which.
func (d Desk) Validate(ctx context.Context, p auth.Principal, loanID string, form map[string]string, origin activities.Origin) (string, error) {
	if !btportfolio.Holds(p, permValidate) {
		return "", refuse("Only Impact Assessment may validate a submitted loan record.")
	}
	v := values(form)
	decision, reason := v.text("decision"), v.text("reason")
	return decision, d.run(ctx, p, origin, func(s *save) error {
		loan, found, err := s.read(ctx, "id = $1", loanID)
		if err != nil {
			return err
		}
		switch {
		case !found:
			return refuse("Loan not found.")
		case loan.salesforce != "confirmed":
			return refuse("Salesforce confirmation is required before IA validation.")
		case decision != "verified" && decision != "returned":
			return refuse("Choose Verify or Return.")
		case decision == "returned" && reason == "":
			return refuse("A return reason is required.")
		}
		var before string
		if err := s.tx.QueryRow(ctx, `SELECT ia_validation_status FROM bt_mfi_loan WHERE id = $1`, loan.id).Scan(&before); err != nil {
			return fmt.Errorf("loanrecords: reading the loan's validation: %w", err)
		}
		kept := ""
		if decision == "returned" {
			kept = reason
		}
		if _, err := s.tx.Exec(ctx, `UPDATE bt_mfi_loan SET ia_validation_status = $2, ia_validated_by = $3, ia_validated_at = $4, ia_return_reason = $5,
  updated_at = $4 WHERE id = $1`, loan.id, decision, s.p.UserID, s.now, kept); err != nil {
			return fmt.Errorf("loanrecords: validating the loan: %w", err)
		}
		why := reason
		if why == "" {
			why = "IA verified the programme record"
		}
		if err := s.history(ctx, loan.id, "ia_validation", before, decision, why); err != nil {
			return err
		}
		if err := s.auditLoan(ctx, "bt.loan.ia_"+decision, loan.id, map[string]any{"decision": decision, "reason": reason}); err != nil {
			return err
		}
		if decision == "returned" {
			school, err := s.schoolName(ctx, loan.schoolID)
			if err != nil {
				return err
			}
			if err := s.tell(ctx, loan.id, loan.mfi, []string{roleBTO}, activities.Notice{Event: "bt.loan.ia_returned", Priority: "high",
				Title: "IA returned a loan record", Body: school + " · " + reason}); err != nil {
				return err
			}
		}
		return s.settle(ctx, "bt.loan.salesforce_confirmed", "MfiLoan", loan.id)
	})
}
