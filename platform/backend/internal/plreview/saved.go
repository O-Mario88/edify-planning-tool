package plreview

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
)

// delivered are the states whose save may be the one that judges a
// project's work (projects.signals.VERIFIED_DELIVERY_STATUSES).
var delivered = []string{"ia_verified", "accountant_confirmed", "closed"}

// RaiseSaved raises what saving a completed activity raises, once another
// save has written it in tx: the Business Transformation bridge, the owner's
// mark on the targets ledger and, for a project's verified work at a school, the project's impact refresh.
func RaiseSaved(ctx context.Context, tx pgx.Tx, activityID string, savedAt time.Time) error {
	var status, school, project string
	var confirmed *time.Time
	if err := tx.QueryRow(ctx, `SELECT status, COALESCE(school_id, ''), COALESCE(project_id, ''), ia_confirmed_at FROM activity WHERE id = $1`,
		activityID).Scan(&status, &school, &project, &confirmed); err != nil {
		return fmt.Errorf("plreview: reading the saved activity: %w", err)
	}
	if err := RaiseActivitySaved(ctx, tx, activityID, status, confirmed, savedAt); err != nil {
		return err
	}
	review, _, err := readReview(ctx, tx, activityID)
	if err != nil {
		return err
	}
	if mark, ok := workMark(review); ok {
		if _, err := tx.Exec(ctx, `SELECT gateway_pl_review.mark_ledger($1, $2, $3)`, mark.owner, mark.fy, savedAt); err != nil {
			return fmt.Errorf("plreview: marking the ledger: %w", err)
		}
	}
	if project == "" || school == "" || !slices.Contains(delivered, status) {
		return nil
	}
	version := savedAt
	if confirmed != nil {
		version = *confirmed
	}
	return raiseEvents(ctx, tx, []outboxEvent{{Type: "projects.impact.refresh",
		Key: "projects.impact:" + school + ":activity:" + activityID + ":" + pythonISO(version), Payload: map[string]string{"schoolId": school}}}, savedAt)
}

// ReverseProgress is reverse_activity_progress: the milestone progress
// invalidated work had earned is given back, and the figures follow.
func ReverseProgress(ctx context.Context, tx pgx.Tx, activityID, reason string, now time.Time) error {
	rows, err := tx.Query(ctx, `SELECT milestone_id FROM gateway_money_desk.reverse_credits($1, $2, $3)`, activityID, reason, now)
	if err != nil {
		return fmt.Errorf("plreview: giving back the work's progress: %w", err)
	}
	milestones, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("plreview: giving back the work's progress: %w", err)
	}
	for _, m := range milestones {
		if err := refreshPeriodTargets(ctx, tx, m, now); err != nil {
			return err
		}
	}
	return nil
}

// Verified is what follows verified work beside its row, in the save's own
// transaction: its recommendations settled, a loan-use visit linked, its
// package slots mirrored, the save's events raised, and the milestone credit
// it earns.
func Verified(ctx context.Context, tx pgx.Tx, activityID string, kampala *time.Location, now time.Time) error {
	review, _, err := readReview(ctx, tx, activityID)
	if err != nil {
		return err
	}
	if err := settleRecommendations(ctx, tx, review, now); err != nil {
		return err
	}
	if err := linkLoanVisit(ctx, tx, activityID, now); err != nil {
		return err
	}
	if err := activities.MirrorSlots(ctx, tx, activityID, kampala, now); err != nil {
		return err
	}
	if err := RaiseSaved(ctx, tx, activityID, now); err != nil {
		return err
	}
	plan, err := planProgress(ctx, tx, review)
	if err != nil || len(plan.credits) == 0 && len(plan.revive) == 0 {
		return err
	}
	return writeProgress(ctx, tx, activityID, plan, now)
}

// ReturnNote is return_notes.compose: the reasons ticked and the words
// written, as one note cut to the column.
func ReturnNote(reasons []string, written string) string { return composeReturnNote(reasons, written) }

// FitNote is return_notes.fit.
func FitNote(note string) string { return fitNote(note) }

// UploadedFormName is what the form this kind of work is verified from is
// called (form_document.form_name).
func UploadedFormName(profile, activityType string) string {
	return uploadedFormName(profile, activityType)
}
