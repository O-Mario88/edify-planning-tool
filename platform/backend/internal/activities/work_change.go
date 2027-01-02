package activities

// Moving and calling off any staff plan (services.reschedule, services.cancel
// through apps.activities.pairs), for the work the first saves hand on: a
// Core School's package visit, a project's visit, a cluster training, an
// in-school Training with its School Visit, and programme work. The rules are
// the services' own; the money goes through the same day settlement, or the
// single cost writer for work that has no shared day.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// begunStatuses is editing.BEGUN_STATUSES: started and never submitted.
var begunStatuses = []string{"in_progress", "completion_started"}

const (
	awaitingOwner = "This visit is still waiting for the school owner's approval. " +
		"Withdraw it and request again for a different date, or wait for their decision."
	schedulingNotYours = "Your role reviews and pays for this work rather than scheduling it. " +
		"Ask the staff member who owns the activity to move it."
	weekAlreadySent = "This week's request has already been sent for approval. Have it returned before changing the planned activities and daily cost shares."
)

// planned is one staff plan as a change reads it.
type planned struct {
	moved
	name, clusterID, projectID, delivery, pairID string
	school                                       school
	end                                          *time.Time
	begun                                        bool
}

// readPlanned reads the plan with its other half's id, "" for none.
func readPlanned(ctx context.Context, q Querier, id string) (*planned, error) {
	var a planned
	var planDay, scheduled *time.Time
	var district [3]string
	err := q.QueryRow(ctx, `
SELECT a.id, a.activity_type, a.status, COALESCE(a.purpose_type, ''), COALESCE(a.school_id, ''), COALESCE(a.responsible_staff_id, ''),
       COALESCE(a.daily_visit_batch_id, ''), COALESCE(a.catalogue_item_id, ''), COALESCE(a.activity_name_snapshot, ''),
       a.scheduled_date, a.planned_date, a.reschedule_count, COALESCE(a.cluster_id, ''), COALESCE(a.project_id, ''),
       COALESCE(a.delivery_type, ''), a.end_date, a.execution_started_at IS NOT NULL,
       COALESCE(CASE WHEN a.activity_type = 'in_school_training' THEN a.paired_school_visit_id
                     WHEN a.activity_type = 'school_visit' THEN (SELECT o.id FROM activity o WHERE o.paired_school_visit_id = a.id
                       AND o.activity_type = 'in_school_training' AND o.deleted_at IS NULL LIMIT 1) END, ''),
       COALESCE(s.name, c.name, ''), COALESCE(d.id, ''), COALESCE(d.name, ''), COALESCE(d.district_type, '')
  FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster c ON c.id = a.cluster_id
  LEFT JOIN district d ON d.id = COALESCE(s.district_id, c.district_id)
 WHERE a.id = $1 AND a.deleted_at IS NULL`, id).Scan(&a.id, &a.activityType, &a.status, &a.purpose, &a.schoolID, &a.responsible,
		&a.batchID, &a.itemID, &a.nameSnapshot, &scheduled, &planDay, &a.count, &a.clusterID, &a.projectID, &a.delivery, &a.end,
		&a.begun, &a.pairID, &a.school.Name, &district[0], &district[1], &district[2])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the plan: %w", err)
	}
	a.name = a.nameSnapshot
	if a.name == "" {
		a.name = myplan.TypeLabel(a.activityType)
	}
	if a.schoolID != "" {
		sc, err := schoolByIDOrCode(ctx, q, a.schoolID)
		if err != nil {
			return nil, err
		}
		if sc != nil {
			a.school = *sc
		}
	} else {
		a.school.DistrictID, a.school.DistrictName, a.school.DistrictType = district[0], district[1], district[2]
	}
	if scheduled != nil {
		a.scheduled = *scheduled
	}
	if planDay != nil {
		a.plannedDate = *planDay
	} else if scheduled != nil {
		a.plannedDate = *scheduled
	}
	return &a, nil
}

// MayChangePlan is _get_for_execution with _assert_may_schedule for a staff
// plan: a refusal in the services' words, or ErrHandOn for work a partner
// delivers and for a reader whose access Go does not decide.
func (s *Service) MayChangePlan(ctx context.Context, p auth.Principal, id string) error {
	if p.InActingAppointment {
		return handOn("an acting appointment")
	}
	access, err := myplan.ReadActivityAccess(ctx, s.db, p, id, s.now())
	if err != nil {
		return err
	}
	if !access.Decided || !access.Found {
		return handOn("work the reader's access is not decided for")
	}
	if !access.Visible || !access.Runnable {
		if in(rules.Doors.Requesters, p.ActiveRole) {
			return refuse(schedulingNotYours)
		}
		return refuse(teamReadOnly)
	}
	return nil
}

// planOf reads the plan p may change, and the half that follows it.
func (s *Service) planOf(ctx context.Context, p auth.Principal, id string) (asked, other *planned, err error) {
	if asked, err = readPlanned(ctx, s.db, strings.TrimSpace(id)); err != nil {
		return nil, nil, err
	}
	if asked == nil || asked.delivery == "partner" {
		return nil, nil, handOn("no staff plan")
	}
	if err := s.MayChangePlan(ctx, p, asked.id); err != nil {
		return nil, nil, err
	}
	if asked.pairID != "" {
		if other, err = readPlanned(ctx, s.db, asked.pairID); err != nil {
			return nil, nil, err
		}
		if other != nil && !isPlan(other.status) {
			other = nil
		}
	}
	return asked, other, nil
}

func isPlan(status string) bool {
	return status == "planned" || in(movableStatuses, status) || in(begunStatuses, status)
}

// ofPair says which half refused, and why.
func ofPair(a *planned, verb string, err error) error {
	var no *Refusal
	if !errors.As(err, &no) {
		return err
	}
	return refuse("The %s on the same day could not be %s, and the two go together, so neither was changed. %s",
		strings.ToLower(myplan.TypeLabel(a.activityType)), verb, no.Message)
}

// reschedulePlan is pairs.reschedule for the plans Reschedule hands on.
func (s *Service) reschedulePlan(ctx context.Context, p auth.Principal, req MoveRequest, origin Origin) (MoveAnswer, error) {
	asked, other, err := s.planOf(ctx, p, req.ActivityID)
	if err != nil {
		return MoveAnswer{}, err
	}
	pl, err := s.preparePlanMove(ctx, p, asked, req, origin)
	if err != nil {
		return MoveAnswer{}, err
	}
	pl.edited = req.Edited
	moves := []*movePlan{pl}
	halves := []*planned{asked}
	if other != nil && !sameDay(other.plannedDate, pl.newDay) {
		half, err := s.preparePlanMove(ctx, p, other, req, origin)
		if err != nil {
			return MoveAnswer{}, ofPair(other, "moved", err)
		}
		half.edited = req.Edited
		moves, halves = append(moves, half), append(halves, other)
	}
	rows := make([]int64, len(moves))
	err = s.inWriteTx(ctx, func(tx pgx.Tx) error {
		for i, m := range moves {
			if m.verdict.TakesBack && (i == 0 || len(moves[0].taken) == 0) {
				if err := takeBackWeeks(ctx, tx, m); err != nil {
					return err
				}
			}
			if err := s.movePlanInTx(ctx, tx, m, halves[i]); err != nil {
				if i > 0 {
					return ofPair(halves[i], "moved", err)
				}
				return err
			}
			if m.a.batchID != "" {
				if rows[i], err = keepMoveCosts(ctx, tx, m); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return MoveAnswer{}, err
	}
	for i, m := range moves {
		s.afterPlanMove(ctx, m, rows[i], asked.id)
	}
	return MoveAnswer{ActivityID: asked.id, Status: "rescheduled", PlannedDate: pl.newDay.Format(time.DateOnly), FY: pl.fy,
		RescheduleCount: asked.count + 1, Message: rules.Move.SavedMessage}, nil
}

func (s *Service) inWriteTx(ctx context.Context, do func(pgx.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite, IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("activities: opening the change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := do(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("activities: committing the change: %w", err)
	}
	return nil
}

// preparePlanMove is reschedule up to its transaction.
func (s *Service) preparePlanMove(ctx context.Context, p auth.Principal, a *planned, req MoveRequest, origin Origin) (*movePlan, error) {
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	switch {
	case a.schoolID != "" && a.school.closed():
		return nil, refuse("%s", rules.ClosedSchoolMessage)
	case a.status == "awaiting_owner_approval":
		return nil, refuse(awaitingOwner)
	case in(executedStatuses, a.status):
		return nil, refuse("This activity has already been carried out, so it can no longer be rescheduled. Only an activity that is still scheduled can be.")
	case !isPlan(a.status) && !strings.HasPrefix(a.status, "returned"):
		return nil, refuse("This activity is no longer planned, so it has no day to move. Schedule it again instead.")
	}
	posted, reason := strings.TrimSpace(req.Date), strings.TrimSpace(req.Reason)
	newDay, err := time.ParseInLocation(time.DateOnly, posted, s.kampala)
	if err != nil {
		return nil, refuse("Invalid date: %s", posted)
	}
	if newDay.Before(today) {
		return nil, refuse("%s has passed. Schedule work from %s onwards.", longDate(newDay), longDate(today))
	}
	ownerUID, err := fundingOwner(ctx, s.db, a.responsible, p.UserID)
	if err != nil {
		return nil, err
	}
	mover, ok := s.pricing.(MovePricing)
	if !ok {
		return nil, fmt.Errorf("activities: the pricing cannot check a move")
	}
	verdict, err := mover.MoveCheck(ctx, a.id, posted, reason)
	if err != nil {
		return nil, err
	}
	if verdict.Refusal != "" {
		return nil, &Refusal{Message: verdict.Refusal}
	}
	if verdict.LeftFrozen {
		return nil, refuse(weekAlreadySent)
	}
	weeks, months, err := lineBuckets(ctx, s.db, a.id)
	if err != nil {
		return nil, err
	}
	var it *item
	if a.itemID != "" {
		if it, err = itemByID(ctx, s.db, a.itemID); err != nil {
			return nil, err
		}
	}
	home, err := staffHomeOf(ctx, s.db, a.responsible)
	if err != nil {
		return nil, err
	}
	mv := a.moved
	mv.nameSnapshot = a.name
	return &movePlan{p: p, a: mv, school: a.school, item: it, home: home, ownerUID: ownerUID, reason: reason, posted: posted,
		scheduled: newDay, newDay: newDay, fy: schooldirectory.FYOfDay(newDay), quarter: quarterOf(newDay), month: int(newDay.Month()),
		week: min(5, (newDay.Day()-1)/7+1), weeks: weeks, months: months, verdict: verdict, origin: origin, now: now,
		session: a.schoolID == "" && a.clusterID != "", clusterName: a.school.Name}, nil
}

// movePlanInTx writes one plan's new day: its row, its days between start
// and end, its timeline and its package slots.
func (s *Service) movePlanInTx(ctx context.Context, tx pgx.Tx, pl *movePlan, a *planned) error {
	var status, batch string
	var count int
	if err := tx.QueryRow(ctx, `SELECT status, COALESCE(daily_visit_batch_id, ''), reschedule_count FROM activity WHERE id = $1 FOR UPDATE`,
		a.id).Scan(&status, &batch, &count); err != nil {
		return fmt.Errorf("activities: locking the plan: %w", err)
	}
	if status != a.status || batch != a.batchID || count != a.count {
		return refuse("This activity changed while you were moving it. Open it again.")
	}
	var end *string
	if a.end != nil {
		day := pl.newDay.AddDate(0, 0, int(dateOnly(*a.end).Sub(dateOnly(a.plannedDate)).Hours()/24)).Format(time.DateOnly)
		end = &day
	}
	if err := openUntil(ctx, tx, pl.newDay, end); err != nil {
		return err
	}
	if err := reserveForMove(ctx, tx, a.id, pl.fy, pl.now); err != nil {
		return err
	}
	if a.schoolID != "" {
		if err := moveDuplicate(ctx, tx, pl); err != nil {
			return err
		}
	}
	if a.batchID != "" {
		joined, err := s.joinMovedDay(ctx, tx, pl)
		if err != nil {
			return err
		}
		pl.newBatch = joined
	}
	if _, err := tx.Exec(ctx, `UPDATE activity SET scheduled_date = $2, fy = $3, quarter = $4, planned_date = $5, planned_month = $6,
  planned_week = $7, reschedule_count = reschedule_count + 1, last_reason = $8, status = 'rescheduled',
  daily_visit_batch_id = NULLIF($9, ''), end_date = $10::date, updated_at = $11 WHERE id = $1`, a.id, pl.scheduled, pl.fy, pl.quarter, pl.newDay.Format(time.DateOnly), pl.month, pl.week, pl.reason,
		pl.newBatch, end, pl.now); err != nil {
		return fmt.Errorf("activities: moving the plan: %w", err)
	}
	if err := unmarkStart(ctx, tx, a.id, a.status); err != nil {
		return err
	}
	if !sameDay(a.plannedDate, pl.newDay) {
		if err := writeTrail(ctx, tx, a.id, "rescheduled", a.plannedDate, pl.newDay, a.status, "rescheduled", truncateRunes(pl.reason, 512), pl.now); err != nil {
			return err
		}
	}
	return MirrorSlots(ctx, tx, a.id, s.kampala, pl.now)
}

// unmarkStart takes back the start of moved work that had begun: it starts
// again on its new day.
func unmarkStart(ctx context.Context, tx pgx.Tx, id, was string) error {
	if !in(begunStatuses, was) {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_desk.unmark_start($1)`, id); err != nil {
		return fmt.Errorf("activities: unmarking the start: %w", err)
	}
	return nil
}

// afterPlanMove is what follows the commit: the ledger, the money, the audit
// row and the notices the move answers.
func (s *Service) afterPlanMove(ctx context.Context, pl *movePlan, row int64, asked string) {
	warn := func(what string, err error) {
		if err != nil {
			s.logger.Warn("activities: "+what, "activity", pl.a.id, "err", err)
		}
	}
	if in(rules.LedgerCreditedTypes, pl.a.activityType) {
		warn("the target ledger was not marked", s.markOwnerYears(ctx, pl.a.responsible, pl.a.plannedDate, pl.newDay))
	}
	if row != 0 {
		warn("the costs to follow were not settled; the sweep takes them", s.pricing.Settle(ctx, []int64{row}, pl.a.id))
	} else {
		s.RepriceSession(ctx, pl.a.id)
	}
	if len(pl.taken) > 0 {
		s.tellTakenBack(ctx, pl)
	}
	payload := map[string]any{"new_date": pl.posted, "reason": pl.reason}
	if pl.a.id != asked {
		payload["moved_with"] = asked
	}
	if !pl.edited {
		warn("the reschedule audit row was not written", s.auditPlan(ctx, pl.p, "reschedule_activity", pl.a.id, true, "", payload, pl.origin))
	}
	warn("the overdue reminder was not closed", s.settlePlanNotices(ctx, pl.a.id))
	s.tellMovedOwner(ctx, pl)
}

// cancelPlanned is pairs.cancel for the plans Cancel hands on.
func (s *Service) cancelPlanned(ctx context.Context, p auth.Principal, req CancelRequest, origin Origin) (CancelAnswer, error) {
	asked, other, err := s.planOf(ctx, p, req.ActivityID)
	if err != nil {
		return CancelAnswer{}, err
	}
	refused := func(err error) (CancelAnswer, error) {
		var no *Refusal
		if errors.As(err, &no) {
			if err := s.auditPlan(ctx, p, "cancel_activity", asked.id, false, no.Message, nil, origin); err != nil {
				s.logger.Warn("activities: the cancel audit row was not written", "activity", asked.id, "err", err)
			}
		}
		return CancelAnswer{}, err
	}
	reason := strings.TrimSpace(req.Reason)
	switch {
	case reason == "":
		return refused(refuse("%s", cancelReasonRequired))
	case utf8.RuneCountInString(reason) > maxCancelReason:
		return refused(refuse("Keep the reason under %d characters.", maxCancelReason+1))
	}
	// The Training is called off first: the visit going first would leave a
	// Training whose visit is gone, which is priced as the visit day.
	halves := []*planned{asked}
	if other != nil {
		halves = append(halves, other)
		if other.activityType == "in_school_training" {
			halves[0], halves[1] = other, asked
		}
	}
	stops := make([]*cancelPlan, len(halves))
	for i, a := range halves {
		if stops[i], err = s.preparePlanStop(ctx, p, a, reason, origin); err != nil {
			if a.id != asked.id {
				err = ofPair(a, "cancelled", err)
			}
			return refused(err)
		}
	}
	rows := make([]int64, len(stops))
	err = s.inWriteTx(ctx, func(tx pgx.Tx) (err error) {
		for i, stop := range stops {
			if err := s.cancelInTx(ctx, tx, stop); err != nil {
				return closureRefusal(err)
			}
			if rows[i], err = keepCancelCosts(ctx, tx, stop); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return refused(err)
	}
	for i, stop := range stops {
		s.afterPlanStop(ctx, stop, rows[i], asked.id)
	}
	return CancelAnswer{ActivityID: asked.id, Status: "cancelled", Reason: reason, Message: rules.Move.SavedMessage}, nil
}

func (s *Service) preparePlanStop(ctx context.Context, p auth.Principal, a *planned, reason string, origin Origin) (*cancelPlan, error) {
	asker, ok := s.pricing.(CancelPricing)
	if !ok {
		return nil, fmt.Errorf("activities: the pricing cannot check a cancel")
	}
	verdict, err := asker.CancelCheck(ctx, a.id, reason)
	if err != nil {
		return nil, err
	}
	if verdict.Refusal != "" {
		return nil, &Refusal{Message: verdict.Refusal}
	}
	return &cancelPlan{p: p, a: a.moved, reason: reason, verdict: verdict, origin: origin, now: s.now()}, nil
}

// afterPlanStop is what follows a cancel's commit: the milestone credit it
// had earned withdrawn, the ledger, the money, the people whose sent request
// still holds it, the audit row and the notices the cancel answers.
func (s *Service) afterPlanStop(ctx context.Context, stop *cancelPlan, row int64, asked string) {
	warn := func(what string, err error) {
		if err != nil {
			s.logger.Warn("activities: "+what, "activity", stop.a.id, "err", err)
		}
	}
	if in(rules.LedgerCreditedTypes, stop.a.activityType) && !stop.a.plannedDate.IsZero() {
		warn("the target ledger was not marked", s.markOwnerYears(ctx, stop.a.responsible, stop.a.plannedDate))
	}
	if row != 0 {
		warn("the costs to follow were not settled; the sweep takes them", s.pricing.Settle(ctx, []int64{row}, stop.a.id))
	}
	if stop.verdict.FrozenWeeks {
		warn("the sent weekly request's people were not told", s.tellFrozenWeek(ctx, stop))
	}
	payload := map[string]any{"reason": stop.reason}
	if stop.a.id != asked {
		payload["cancelled_with"] = asked
	}
	warn("the cancel audit row was not written", s.auditPlan(ctx, stop.p, "cancel_activity", stop.a.id, true, cancelledAuditReason, payload, stop.origin))
	warn("the overdue reminder was not closed", s.settlePlanNotices(ctx, stop.a.id))
}
