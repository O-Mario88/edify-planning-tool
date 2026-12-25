package activities

import (
	"context"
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
