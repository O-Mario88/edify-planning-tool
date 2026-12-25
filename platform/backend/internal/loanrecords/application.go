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
)

// FollowUp is update_application: a school's application moved along, or its
// next follow-up set, with the note the next person reads.
func (d Desk) FollowUp(ctx context.Context, p auth.Principal, id string, form map[string]string, origin activities.Origin) error {
	rules := btportfolio.Rules.Loans
	if !slices.Contains(rules.ApplicationUpdateRoles, p.ActiveRole) {
		return refuse("Your active role cannot update loan applications.")
	}
	v := values(form)
	return d.run(ctx, p, origin, func(s *save) error {
		args := &btportfolio.Args{}
		where, err := btportfolio.ApplicationsWhere(ctx, s.tx, p, s.now, args)
		if err != nil {
			return err
		}
		var before, schoolID, purpose, lender string
		err = s.tx.QueryRow(ctx, `SELECT a.status, a.school_id, a.purpose_id, COALESCE(a.preferred_mfi_id, '') FROM bt_loan_application a
WHERE `+where+` AND a.id = `+args.Add(id)+` FOR UPDATE OF a`, *args...).Scan(&before, &schoolID, &purpose, &lender)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse("Loan application not found in your scope.")
		}
		if err != nil {
			return fmt.Errorf("loanrecords: reading the application: %w", err)
		}
		after, note := v.text("status"), v.text("note")
		if !known(rules.ApplicationStatuses, after) {
			return refuse("Choose a valid application status.")
		}
		if !slices.Contains(rules.ApplicationTransitions[before], after) {
			return refuse("A %s application cannot move directly to %s.", strings.ToLower(btportfolio.Label(rules.ApplicationStatuses, before)),
				strings.ToLower(btportfolio.Label(rules.ApplicationStatuses, after)))
		}
		if note == "" {
			return refuse("Add a follow-up note so the next person has context.")
		}
		terminal := slices.Contains(rules.TerminalApplications, after)
		var next, processed *time.Time
		if terminal {
			processed = &s.now
		} else {
			if v.text("nextFollowUpOn") == "" {
				return refuse("Set the next follow-up date for an open application.")
			}
			if next, err = v.day("nextFollowUpOn", "Next follow-up date", true); err != nil {
				return refuse("Next follow-up date must be valid.")
			}
		}
		var linked *string
		if after == "converted" {
			loan := v.text("linkedLoanId")
			if loan == "" {
				return refuse("Select the processed loan before marking this converted.")
			}
			var mfi, status string
			err := s.tx.QueryRow(ctx, `SELECT mfi_id, status FROM bt_mfi_loan WHERE id = $1 AND school_id = $2 AND purpose_id = $3 AND deleted_at IS NULL`,
				loan, schoolID, purpose).Scan(&mfi, &status)
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				return refuse("The linked loan must belong to the same school and loan purpose.")
			case err != nil:
				return fmt.Errorf("loanrecords: reading the processed loan: %w", err)
			case lender != "" && mfi != lender:
				return refuse("The linked loan must use the selected lending partner.")
			case status == "canceled":
				return refuse("A cancelled loan cannot be linked to an application.")
			}
			linked = &loan
		}
		_, err = s.tx.Exec(ctx, `UPDATE bt_loan_application SET status = $2, next_follow_up_on = $3::date, reviewed_by = $4, reviewed_at = $5,
  linked_loan_id = $6, processed_at = $7, updated_at = $5 WHERE id = $1`, id, after, next, s.p.UserID, s.now, linked, processed)
		if violates(err, "bt_loan_application_linked_loan_id_key") {
			return refuse("That loan is already linked to another application.")
		}
		if err != nil {
			return fmt.Errorf("loanrecords: moving the application: %w", err)
		}
		if _, err := s.tx.Exec(ctx, `INSERT INTO bt_loan_application_follow_up (id, created_at, updated_at, application_id, previous_status,
  new_status, note, next_follow_up_on, recorded_by) VALUES ($1, $2, $2, $3, $4, $5, $6, $7::date, $8)`,
			cuid.New(), s.now, id, before, after, note, next, s.p.UserID); err != nil {
			return fmt.Errorf("loanrecords: recording the follow-up: %w", err)
		}
		if terminal {
			for _, event := range []string{"bt.loan_application.submitted", "bt.loan_application.follow_up"} {
				if err := s.settle(ctx, event, "loan_application", id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
