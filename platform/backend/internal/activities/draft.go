package activities

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// Draft is a school visit put on someone's plan for a day without being
// scheduled: no catalogue item, no cost and no day batch until its owner
// schedules it (activities.services.create with skip_cost_snapshot and no
// scheduled date).
type Draft struct {
	// School is the school's own id; Owner is a staff profile's.
	School, Owner, ActivityType, FY string
	On                              time.Time
	Focus, Goal                     string
}

const coreFromItsPage = "Core support must be scheduled from the Core Schools page, which reserves one of the package's slots."

// PlanDraft saves a draft for a person who may decide it, and answers its id.
// The caller has settled whether the person may.
func (s *Service) PlanDraft(ctx context.Context, p auth.Principal, d Draft, origin Origin) (string, error) {
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	sc, err := schoolByIDOrCode(ctx, s.db, d.School)
	if err != nil {
		return "", err
	}
	if sc == nil {
		return "", refuse("The recommended follow-up School no longer exists.")
	}
	if sc.closed() {
		return "", refuse("%s", rules.ClosedSchoolMessage)
	}
	if d.ActivityType == coreVisitKind {
		return "", refuse(coreFromItsPage)
	}
	if !canonicalFocus(d.Focus) {
		return "", refuse("Choose a valid canonical SSA intervention.")
	}
	collects := in(ssaCollectionTypes, d.ActivityType)
	need, err := schoolNeedOf(ctx, pgNeed{s.db}, sc.ID, sc.ClusterID, now)
	if err != nil {
		return "", err
	}
	source := ""
	if d.Focus != "" {
		source = "planner"
	}
	ev := assess(d.ActivityType, d.Focus, source, nil, need, collects, today)
	on := d.On.In(s.kampala)
	row := newRow(rowInput{now: now, day: dateOnly(on), fy: d.FY, quarter: quarterOf(on), activityType: d.ActivityType, school: *sc,
		responsible: d.Owner, goal: d.Goal, collects: collects, focus: d.Focus, reason: reasonFor(ev), need: need, evidence: ev})
	row.undated, row.draft = true, true
	pl := &plan{p: p, school: *sc, need: need, focus: d.Focus, evidence: ev, row: row, origin: origin, now: now}
	err = pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{AccessMode: pgx.ReadWrite}, func(tx pgx.Tx) error {
		// The school's visits are counted under its lock.
		if _, err := tx.Exec(ctx, `SELECT gateway_lock.lock_school($1)`, sc.ID); err != nil {
			return fmt.Errorf("activities: locking the school: %w", err)
		}
		if err := entitlement(ctx, tx, *sc, d.ActivityType, "", d.FY, now); err != nil {
			return err
		}
		if err := duplicates(ctx, tx, pl); err != nil {
			return err
		}
		return insertActivity(ctx, tx, pl.row)
	})
	if err != nil {
		return "", err
	}
	if err := s.markLedger(ctx, pl); err != nil {
		s.logger.Warn("activities: the officer's targets were not marked for a recount", "activity", row.id, "err", err)
	}
	if err := s.auditScheduled(ctx, pl); err != nil {
		s.logger.Warn("activities: the draft's audit row was not written", "activity", row.id, "err", err)
	}
	return row.id, nil
}
