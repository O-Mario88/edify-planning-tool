package activities

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// sessionCredits are the invited Core schools whose package has room for
// this group training on the staff side (credit_cluster_session). They are
// read before the session is written, so it never counts against itself.
func (s *Service) sessionCredits(ctx context.Context, tx pgx.Tx, gp *groupPlan) ([]school, error) {
	row := gp.plan.row
	if row.activityType != rules.GroupTraining.ActivityType {
		return nil, nil
	}
	universal, err := namesUniversalCourse(ctx, tx, creditWork{kind: row.activityType, cluster: gp.cluster.ID, course: row.trainingCourseID, item: gp.plan.item.ID})
	if err != nil || universal {
		return nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id, school_id, name, school_type FROM school WHERE id = ANY ($1) AND school_type = $2 AND deleted_at IS NULL ORDER BY id`,
		gp.invited, coreSchoolType)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the invited Core schools: %w", err)
	}
	core, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sc school, err error) {
		return sc, r.Scan(&sc.ID, &sc.Code, &sc.Name, &sc.Type)
	})
	if err != nil {
		return nil, fmt.Errorf("activities: reading the invited Core schools: %w", err)
	}
	open := []school{}
	for _, sc := range core {
		split, err := visitgate.SplitOf(ctx, tx, schoolprofile.GateRules(), visitgate.School{ID: sc.ID, Code: sc.Code, Name: sc.Name, Type: sc.Type},
			row.fy, schooldirectory.OperationalFY(gp.plan.now))
		if err != nil {
			return nil, err
		}
		if !split.HasPackage || split.StaffTrainings < coreSideCap {
			open = append(open, sc)
		}
	}
	return open, nil
}

// creditSession links the session to each of these schools' next open
// training slot. A package with none left keeps the session on the school's
// history only.
func (s *Service) creditSession(ctx context.Context, tx pgx.Tx, gp *groupPlan, schools []school) error {
	pl := gp.plan
	for _, sc := range schools {
		planID, _, err := planForCredit(ctx, tx, sc.Code, pl.row.fy, s.kampala, pl.now)
		if errors.Is(err, ErrPackageCreditHandedOn) {
			if _, err := tx.Exec(ctx, `SELECT gateway_desk.heal_core_packages($1, $2, $3, $4)`, pl.row.fy, pl.p.UserID, pl.p.Name, pl.now); err != nil {
				return fmt.Errorf("activities: making the year's Core packages: %w", err)
			}
			if planID, _, err = planForCredit(ctx, tx, sc.Code, pl.row.fy, s.kampala, pl.now); errors.Is(err, ErrPackageCreditHandedOn) {
				continue
			}
		}
		if err != nil {
			return err
		}
		if planID == "" {
			continue
		}
		slots, err := lockedSlots(ctx, tx, planID, "training")
		if err != nil {
			return err
		}
		for _, slot := range slots {
			if coreSlotTaken(slot.status) {
				continue
			}
			month, week := int32(pl.row.plannedMonth), int32(pl.row.plannedWeek)
			staff := pl.row.responsible
			if err := linkSlot(ctx, tx, slot.id, pl.row.id, creditWork{status: sessionStatus, delivery: "staff", staff: &staff, scheduled: &pl.row.scheduled,
				planned: &pl.row.plannedDate, plannedMonth: &month, plannedWeek: &week}, s.kampala, pl.now); err != nil {
				return err
			}
			if err := resyncPlanCompletion(ctx, tx, planID, pl.now); err != nil {
				return err
			}
			break
		}
	}
	return nil
}

// sessionStatus is a new session's own.
const sessionStatus = "scheduled"
