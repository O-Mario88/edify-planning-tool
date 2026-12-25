package activities

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// NoteAmendedMove is what a save of the activity row leaves behind when an
// approved budget amendment moves it: the schedule trail, and the owner's
// years to rebuild. It is called before the move, in the move's transaction.
func NoteAmendedMove(ctx context.Context, tx pgx.Tx, id string, to, now time.Time) error {
	var status string
	p := livePlan{}
	err := tx.QueryRow(ctx, `SELECT status, activity_type, responsible_staff_id, planned_date FROM activity WHERE id = $1`, id).
		Scan(&status, &p.kind, &p.owner, &p.planned)
	if err != nil {
		return fmt.Errorf("activities: reading the amended work: %w", err)
	}
	if p.planned == nil || !p.planned.Equal(to) {
		var from *string
		if p.planned != nil {
			day := p.planned.Format(time.DateOnly)
			from = &day
		}
		if _, err := tx.Exec(ctx, `INSERT INTO activity_schedule_change (id, kind, from_day, to_day, from_status,
  to_status, reason, changed_at, activity_id) VALUES ($1, 'rescheduled', $2, $3, $4, $4, '', $5, $6)`, cuid.New(), from,
			to.Format(time.DateOnly), status, now, id); err != nil {
			return fmt.Errorf("activities: writing the amended work's trail: %w", err)
		}
	}
	if err := markOwnerLedger(ctx, tx, &p, now); err != nil {
		return err
	}
	if p.planned != nil && schooldirectory.FYOfDay(*p.planned) == schooldirectory.FYOfDay(to) {
		return nil
	}
	p.planned = &to
	return markOwnerLedger(ctx, tx, &p, now)
}
