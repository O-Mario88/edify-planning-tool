package activities

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

// reserveCeiling holds the officer's training ceiling for one write
// (training_ceilings.reserve): the ceiling's row is locked before anything is
// counted, so two saves cannot both take the last place.
func reserveCeiling(ctx context.Context, q pgx.Tx, staffID, courseID, fy string, schools []string, now time.Time) error {
	set, err := ceilingSet(ctx, q, staffID, courseID, fy)
	if err != nil || !set {
		return err
	}
	if _, err := q.Exec(ctx, `SELECT gateway_desk.hold_ceiling($1, $2, $3)`, staffID, courseID, fy); err != nil {
		return fmt.Errorf("activities: locking the training ceiling: %w", err)
	}
	return ceilingRoom(ctx, q, staffID, courseID, fy, schools, now)
}

// ceilingRoom refuses schools the ceiling has no place for.
func ceilingRoom(ctx context.Context, q Querier, staffID, courseID, fy string, schools []string, now time.Time) error {
	refusal, err := trainingsummary.Reserve(ctx, q, staffID, courseID, fy, schools, now)
	if err != nil {
		return fmt.Errorf("activities: counting the training's schools: %w", err)
	}
	if refusal != "" {
		return refuse("%s", refusal)
	}
	return nil
}

// reserveForMove is reserve_for_move: a training moving into another
// financial year takes its schools' places under that year's ceiling. A
// project's training holds none.
func reserveForMove(ctx context.Context, tx pgx.Tx, id, fy string, now time.Time) error {
	var staff, course string
	var schools []string
	err := tx.QueryRow(ctx, `
SELECT COALESCE(CASE WHEN a.delivery_type = 'partner' THEN COALESCE(NULLIF(a.monitored_by_staff_id, ''),
         NULLIF(a.responsible_staff_id, ''), s.account_owner_id) ELSE a.responsible_staff_id END, ''),
       COALESCE(a.training_course_id, CASE WHEN i.is_training_course THEN i.id END, ''),
       CASE WHEN a.school_id IS NOT NULL THEN ARRAY[a.school_id::text]
            WHEN a.cluster_id IS NOT NULL THEN ARRAY(SELECT c.school_id::text FROM cluster_activity_attendance c
              WHERE c.activity_id = a.id AND (c.invited OR c.attended) ORDER BY 1)
            ELSE ARRAY[]::text[] END
  FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id
 WHERE a.id = $1 AND a.project_id IS NULL AND a.fy IS DISTINCT FROM $2`, id, fy).Scan(&staff, &course, &schools)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("activities: reading the training being moved: %w", err)
	}
	if staff == "" || course == "" || len(schools) == 0 {
		return nil
	}
	return reserveCeiling(ctx, tx, staff, course, fy, schools, now)
}
