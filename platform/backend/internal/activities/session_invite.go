package activities

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

// NoOneInvited is editing._set_invited's refusal of an empty list.
const NoOneInvited = "Invite at least one school, or cancel this session if it is no longer happening."

// SetInvited is set_invited_schools for a planned cluster session: the
// member schools it now invites, under the officer's training ceiling, with
// the head count and each Core School's package slot following the list. It
// answers whether the session is to be priced again once this commits.
func (s *Service) SetInvited(ctx context.Context, tx pgx.Tx, p auth.Principal, id string, invited []string, now time.Time) (bool, error) {
	if len(invited) == 0 {
		return false, refuse(NoOneInvited)
	}
	var kind, meeting, clusterID, project, responsible, course, item, fy string
	var scheduled, planned time.Time
	var month, week int
	var courseItem bool
	err := tx.QueryRow(ctx, `SELECT a.activity_type, COALESCE(a.meeting_kind, ''), COALESCE(a.cluster_id, ''), COALESCE(a.project_id, ''),
  COALESCE(a.responsible_staff_id, ''), COALESCE(a.training_course_id, ''), COALESCE(a.catalogue_item_id, ''), COALESCE(a.fy, ''),
  a.scheduled_date, a.planned_date, COALESCE(a.planned_month, 0), COALESCE(a.planned_week, 0), COALESCE(i.is_training_course, false)
  FROM activity a LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id WHERE a.id = $1 FOR UPDATE OF a`, id).Scan(&kind, &meeting,
		&clusterID, &project, &responsible, &course, &item, &fy, &scheduled, &planned, &month, &week, &courseItem)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && clusterID == "") {
		return false, refuse("Only a cluster activity invites schools by name.")
	}
	if err != nil {
		return false, fmt.Errorf("activities: reading the session: %w", err)
	}
	if err := checkInvitations(ctx, tx, clusterID, invited); err != nil {
		return false, err
	}
	type place struct {
		id, code string
		holds    bool
	}
	rows, err := tx.Query(ctx, `SELECT c.school_id, s.school_id, c.attended OR (c.invited AND c.is_guest) FROM cluster_activity_attendance c
  JOIN school s ON s.id = c.school_id WHERE c.activity_id = $1 AND (c.invited OR c.attended)`, id)
	if err != nil {
		return false, fmt.Errorf("activities: reading the invitations: %w", err)
	}
	held, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x place, err error) { return x, r.Scan(&x.id, &x.code, &x.holds) })
	if err != nil {
		return false, fmt.Errorf("activities: reading the invitations: %w", err)
	}
	added := slices.Clone(invited)
	for _, h := range held {
		added = slices.DeleteFunc(added, func(x string) bool { return x == h.id })
	}
	if course == "" && courseItem {
		course = item
	}
	if project == "" && len(added) > 0 && myplan.IsTraining(kind, meeting) {
		if _, err := tx.Exec(ctx, `SELECT gateway_desk.hold_ceiling($1, $2, $3)`, responsible, course, fy); err != nil {
			return false, fmt.Errorf("activities: holding the training's ceiling: %w", err)
		}
		over, err := trainingsummary.Reserve(ctx, tx, responsible, course, fy, added, now)
		if err != nil {
			return false, err
		}
		if over != "" {
			return false, refuse("%s", over)
		}
	}
	// Every Core school on the list is owed its slot (credit_cluster_session),
	// one invited before and never credited included.
	stays := slices.Clone(invited)
	for _, h := range held {
		if h.holds {
			stays = append(stays, h.id)
		}
	}
	rows, err = tx.Query(ctx, `SELECT s.id FROM school s WHERE s.id = ANY ($1) AND NOT EXISTS (SELECT 1 FROM core_activity_slot c
  WHERE c.activity_id = $2 AND c.school_id = s.school_id AND c.activity_type = 'training')`, stays, id)
	if err != nil {
		return false, fmt.Errorf("activities: reading the session's package slots: %w", err)
	}
	owed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, fmt.Errorf("activities: reading the session's package slots: %w", err)
	}
	gp := &groupPlan{invited: owed, cluster: cluster{ID: clusterID}, plan: &plan{p: p, now: now}}
	pl := gp.plan
	pl.item.ID = item
	pl.row.id, pl.row.activityType, pl.row.trainingCourseID, pl.row.fy = id, kind, course, fy
	pl.row.responsible, pl.row.scheduled, pl.row.plannedDate = responsible, scheduled, planned
	pl.row.plannedMonth, pl.row.plannedWeek = month, week
	credits, err := s.sessionCredits(ctx, tx, gp)
	if err != nil {
		return false, err
	}
	var recounted bool
	if err := tx.QueryRow(ctx, `SELECT gateway_desk.set_invited($1, $2, $3, $4)`, id, invited, p.UserID, now).Scan(&recounted); err != nil {
		return false, fmt.Errorf("activities: saving the invitations: %w", err)
	}
	for _, h := range held {
		if !h.holds && !slices.Contains(invited, h.id) {
			if err := s.giveBackSlots(ctx, tx, id, h.code, now); err != nil {
				return false, err
			}
		}
	}
	return recounted, s.creditSession(ctx, tx, gp, credits)
}

// MarkCredited marks the plan's owner for the year of its day once a change
// to it commits, as every save of credited work does (targets.ledger_sync).
func (s *Service) MarkCredited(ctx context.Context, id string) {
	var kind, owner string
	var day *time.Time
	err := s.db.QueryRow(ctx, `SELECT activity_type, COALESCE(responsible_staff_id, ''), planned_date FROM activity WHERE id = $1`, id).Scan(&kind, &owner, &day)
	if err == nil && day != nil && in(rules.LedgerCreditedTypes, kind) {
		err = s.markOwnerYears(ctx, owner, *day)
	}
	if err != nil {
		s.logger.Warn("activities: the target ledger was not marked", "activity", id, "err", err)
	}
}
