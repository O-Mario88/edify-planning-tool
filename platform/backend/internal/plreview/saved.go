package plreview

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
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
