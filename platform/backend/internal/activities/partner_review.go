package activities

// A school's multiple-Partner review (support_responsibility.
// sync_multiple_partner_exception, which every hand-over whose status
// changes asks after commit: partners.signals.
// on_partner_assignment_support_changed): opened, renamed, reopened or
// resolved as the number of Partners holding the school's live support
// moves past one. The hand-overs themselves are never altered.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const multiplePartnerFix = "More than one Partner holds live support at this school. Withdraw or return all but one assignment " +
	"from Partner Monitoring; no new Partner can be assigned until then."

// partnerReviewEnabled is visibility_enabled() with no reader: the global
// switch, on unless its setting says otherwise (_truthy, fallback True).
func partnerReviewEnabled() bool {
	v, set := os.LookupEnv("PARTNER_SUPPORTED_SCHOOL_PLANNING_VISIBILITY_ENABLED")
	if !set {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// SyncPartnerReview keeps the school's review in step with its live
// Partners, in its own transaction. It never undoes the write that asked.
func (s *Service) SyncPartnerReview(ctx context.Context, schoolID string) {
	if schoolID == "" || !partnerReviewEnabled() {
		return
	}
	if err := s.syncPartnerReview(ctx, schoolID); err != nil {
		s.logger.Warn("activities: the school's multiple-Partner review was not kept", "school", schoolID, "err", err)
	}
}

func (s *Service) syncPartnerReview(ctx context.Context, schoolID string) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	now := s.now()
	key := "school:" + schoolID + "|dq:" + rules.MultiplePartnerIssueType
	// live_partner_ids: active_assignment_q of the operational year.
	var names []string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(p.name ORDER BY p.name COLLATE "C"), '{}') FROM partner p WHERE p.id IN (
  SELECT pa.partner_id FROM partner_assignment pa LEFT JOIN activity sa ON sa.id = pa.scheduled_activity_id
  WHERE pa.school_id = $1 AND pa.status IS DISTINCT FROM 'returned_to_staff'
    AND (pa.scheduled_activity_id IS NULL
      OR (sa.deleted_at IS NULL AND NOT COALESCE(sa.status = ANY($2), false) AND sa.fy >= $3)))`,
		schoolID, rules.ClosedHandoverActivityStatuses, schooldirectory.OperationalFY(now)).Scan(&names); err != nil {
		return fmt.Errorf("activities: reading the school's live partners: %w", err)
	}
	var openID, openValue *string
	err = tx.QueryRow(ctx, `SELECT id, current_value FROM data_quality_issue WHERE condition_key = $1 AND status = 'open'
ORDER BY created_at DESC LIMIT 1`, key).Scan(&openID, &openValue)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("activities: reading the school's review: %w", err)
	}
	joined := strings.Join(names, ", ")
	switch {
	case len(names) > 1 && openID == nil:
		var reopen *string
		err := tx.QueryRow(ctx, `SELECT id FROM data_quality_issue WHERE condition_key = $1 AND status = 'resolved'
ORDER BY resolved_at DESC NULLS LAST LIMIT 1`, key).Scan(&reopen)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("activities: reading the school's resolved review: %w", err)
		}
		if reopen != nil {
			_, err = tx.Exec(ctx, `UPDATE data_quality_issue SET issue_type = $2, severity = 'critical', field_name = 'partner_assignment',
  status = 'open', resolved_at = NULL, current_value = $3, suggested_fix = $4, updated_at = $5 WHERE id = $1`,
				*reopen, rules.MultiplePartnerIssueType, joined, multiplePartnerFix, now)
		} else {
			_, err = tx.Exec(ctx, `INSERT INTO data_quality_issue (created_at, updated_at, id, issue_type, severity, field_name,
  current_value, suggested_fix, status, school_id, condition_key)
VALUES ($1, $1, $2, $3, 'critical', 'partner_assignment', $4, $5, 'open', $6, $7)`, now, cuid.New(), rules.MultiplePartnerIssueType,
				joined, multiplePartnerFix, schoolID, key)
		}
		if err != nil {
			return fmt.Errorf("activities: opening the school's review: %w", err)
		}
	case len(names) > 1 && (openValue == nil || *openValue != joined):
		if _, err := tx.Exec(ctx, `UPDATE data_quality_issue SET current_value = $2, updated_at = $3 WHERE id = $1`,
			*openID, joined, now); err != nil {
			return fmt.Errorf("activities: renaming the school's review: %w", err)
		}
	case len(names) <= 1 && openID != nil:
		if _, err := tx.Exec(ctx, `UPDATE data_quality_issue SET status = 'resolved', resolved_at = $2, updated_at = $2 WHERE id = $1`,
			*openID, now); err != nil {
			return fmt.Errorf("activities: resolving the school's review: %w", err)
		}
	}
	return tx.Commit(ctx)
}
