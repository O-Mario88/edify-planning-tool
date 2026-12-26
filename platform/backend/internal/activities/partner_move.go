package activities

// A partner login moving work it has dated, from My Plan's Reschedule
// drawer (my_plan_views.reschedule_activity_action over services.reschedule
// for partner-delivered work): the new day, the work re-priced on its own
// at the partner's rate (_apply_schedule_cost_snapshot), the move's note on
// its lines, and the staff member monitoring it told. Partner-delivered
// work sits in no staff request (plan_changes.sent_unpaid_requests), so the
// move takes no week back. The first date a partner puts on work it was
// handed is another save (_partner_schedule_from_assignment), as is staff
// moving a partner's work.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/audit"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	partnerMoveEvent    = "partner_rescheduled_activity"
	partnerMoveTitle    = "A partner rescheduled their delivery"
	partnerMoveCategory = "activities"
	// partnerDated is the status a partner's dated work holds, before and
	// after it moves.
	partnerDated = "partner_scheduled"
	// datedByPartner is country_oversight.rules.DATED_BY_PARTNER.
	datedByPartner = "partner"
	// agencyExecutor is ExecutorType.CERTIFIED_PARTNER_AGENCY: work Edify
	// booked an Agency onto, on a day staff chose (dating_policy).
	agencyExecutor = "certified_partner_agency"
)

// PartnerMoveRequest is a partner login's reschedule: the activity, the
// day and reason the drawer posts, and the organisations the login acts for.
type PartnerMoveRequest struct {
	ActivityID, Date, Reason string
	PartnerIDs               []string
}

// partnerMove is the move decided before its transaction.
type partnerMove struct {
	plan      *movePlan
	work      *partnerWork
	monitorID string
	// left is the officer's day the work was still counted on, and costs its
	// day kept to be priced without it.
	left  *cancelPlan
	costs int64
	// end is the last day the work moves to, nil for a single day's.
	end *string
	// byStaff is staff moving an Agency booking: the day stays whoever's it
	// was, and the partner is told.
	byStaff bool
}

// datedBy is date_author.
func (mv *partnerMove) datedBy() string {
	if mv.byStaff {
		return mv.work.datedBy
	}
	return datedByPartner
}

// moveAgencyBooking is staff moving work Edify booked a Certified Partner
// Agency onto, on a day staff chose. Any other partner work is dated by its
// partner alone (dating_policy.refusal).
func (s *Service) moveAgencyBooking(ctx context.Context, p auth.Principal, req MoveRequest, origin Origin) (MoveAnswer, error) {
	var executor, partner, name string
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(a.executor_type, ''), COALESCE(a.assigned_partner_id, ''), COALESCE(p.name, '')
FROM activity a LEFT JOIN partner p ON p.id = a.assigned_partner_id WHERE a.id = $1`, strings.TrimSpace(req.ActivityID)).
		Scan(&executor, &partner, &name); err != nil {
		return MoveAnswer{}, fmt.Errorf("activities: reading the partner's work: %w", err)
	}
	if err := s.MayChangePlan(ctx, p, req.ActivityID); err != nil {
		return MoveAnswer{}, err
	}
	if executor != agencyExecutor {
		if name == "" {
			name = "The partner"
		}
		return MoveAnswer{}, refuse("%s chooses the date for this work. Assign the school to the partner and they schedule it; "+
			"to take the work back, withdraw it from the partner.", name)
	}
	return s.movePartnerWork(ctx, p, PartnerMoveRequest{ActivityID: req.ActivityID, Date: req.Date, Reason: req.Reason, PartnerIDs: []string{partner}}, true, origin)
}

// MovePartnerWork moves the partner's dated work, or refuses it in the
// existing words, or hands it on (ErrHandOn). The caller has asked
// can_view_record.
func (s *Service) MovePartnerWork(ctx context.Context, p auth.Principal, req PartnerMoveRequest, origin Origin) (MoveAnswer, error) {
	return s.movePartnerWork(ctx, p, req, false, origin)
}

func (s *Service) movePartnerWork(ctx context.Context, p auth.Principal, req PartnerMoveRequest, byStaff bool, origin Origin) (MoveAnswer, error) {
	mv, err := s.preparePartnerMove(ctx, p, req, origin)
	if err != nil {
		return MoveAnswer{}, err
	}
	mv.byStaff = byStaff
	if err := s.writePartnerMove(ctx, mv); err != nil {
		return MoveAnswer{}, err
	}
	s.tellMonitorOfMove(ctx, mv)
	if err := s.auditMoved(ctx, mv.plan); err != nil {
		s.logger.Warn("activities: the reschedule audit row was not written", "activity", mv.work.id, "err", err)
	}
	pl := mv.plan
	return MoveAnswer{ActivityID: pl.a.id, Status: partnerDated, PlannedDate: pl.newDay.Format(time.DateOnly), FY: pl.fy,
		RescheduleCount: pl.a.count + 1, Message: rules.Move.SavedMessage}, nil
}

// partnerMoveTarget is the work a partner login moves, read with every
// reason Go hands its move on that does not turn on the day or the reason.
type partnerMoveTarget struct {
	w               *partnerWork
	sc              *school
	itemID, monitor string
	count           int
}

// readPartnerMoveTarget reads the work and hands on what Go does not move.
func (s *Service) readPartnerMoveTarget(ctx context.Context, p auth.Principal, activityID string, partners []string) (
	*partnerMoveTarget, error) {
	if p.InActingAppointment || len(partners) == 0 || rules.CalendarBlocksRefuse {
		return nil, handOn("not a partner login moving its own work")
	}
	w, err := readPartnerWork(ctx, s.db, strings.TrimSpace(activityID), partners)
	if err != nil {
		return nil, err
	}
	if w != nil && in(executedStatuses, w.status) {
		return nil, refuse("This activity has already been carried out, so it can no longer be rescheduled. Only an activity that is still scheduled can be.")
	}
	if w != nil && in(offPlanStatuses, w.status) {
		return nil, refuse("This activity is no longer planned, so it has no day to move. Schedule it again instead.")
	}
	if w == nil || w.paired {
		return nil, handOn("not the partner's own work, or one half of a pair")
	}
	var itemID string
	var count int
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(catalogue_item_id, ''), reschedule_count
FROM activity WHERE id = $1`, w.id).Scan(&itemID, &count); err != nil {
		return nil, fmt.Errorf("activities: reading the partner's work: %w", err)
	}
	// A cluster's session has no school, so no school's rule meets its day.
	sc := &school{}
	if w.schoolID != "" {
		if sc, err = schoolByIDOrCode(ctx, s.db, w.schoolID); err != nil {
			return nil, err
		}
		if sc == nil || sc.ID != w.schoolID {
			return nil, handOn("no school")
		}
	}
	monitor := w.monitor
	if monitor == "" {
		monitor = w.responsible
	}
	return &partnerMoveTarget{w: w, sc: sc, itemID: itemID, count: count, monitor: monitor}, nil
}

// preparePartnerMove is the view and `reschedule` up to its transaction.
func (s *Service) preparePartnerMove(ctx context.Context, p auth.Principal, req PartnerMoveRequest, origin Origin) (*partnerMove, error) {
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	t, err := s.readPartnerMoveTarget(ctx, p, req.ActivityID, req.PartnerIDs)
	if err != nil {
		return nil, err
	}
	w, sc, itemID, count, monitor := t.w, t.sc, t.itemID, t.count, t.monitor
	// assert_operating, then the posted day (_parse_date, assert_date_plannable).
	if sc.closed() {
		return nil, refuse("%s", rules.ClosedSchoolMessage)
	}
	posted, reason := strings.TrimSpace(req.Date), strings.TrimSpace(req.Reason)
	if posted == "" {
		return nil, refuse("Invalid date: ")
	}
	if !isoDate.MatchString(posted) {
		return nil, refuse("Invalid date: %s", posted)
	}
	newDay, err := time.ParseInLocation(time.DateOnly, posted, s.kampala)
	if err != nil {
		return nil, refuse("Invalid date: %s", posted)
	}
	if newDay.Before(today) {
		return nil, refuse("%s has passed. Schedule work from %s onwards.", longDate(newDay), longDate(today))
	}
	newFY := schooldirectory.FYOfDay(newDay)
	var it *item
	if itemID != "" {
		if it, err = itemByID(ctx, s.db, itemID); err != nil {
			return nil, err
		}
	}
	w.moved.count = count
	a := w.moved
	var end *string
	pl := &movePlan{
		p: p, a: a, school: *sc, item: it, reason: reason, posted: posted,
		scheduled: newDay, newDay: newDay, fy: newFY, quarter: quarterOf(newDay),
		month: int(newDay.Month()), week: min(5, (newDay.Day()-1)/7+1), origin: origin, now: now,
	}
	pl.session = w.schoolID == ""
	if w.end != nil && !w.plannedDate.IsZero() {
		// Work over several days keeps its length.
		day := newDay.AddDate(0, 0, int(dateOnly(*w.end).Sub(dateOnly(w.plannedDate)).Hours()/24)).Format(time.DateOnly)
		end = &day
	}
	var left *cancelPlan
	if w.batchID != "" {
		asker, ok := s.pricing.(CancelPricing)
		if !ok {
			return nil, fmt.Errorf("activities: the pricing cannot check the day left")
		}
		verdict, err := asker.CancelCheck(ctx, w.id, reason)
		if err != nil {
			return nil, err
		}
		left = &cancelPlan{p: p, a: a, reason: reason, verdict: verdict, origin: origin, now: now}
	}
	return &partnerMove{plan: pl, work: w, end: end, left: left, monitorID: monitor}, nil
}

// writePartnerMove is the move's transaction.
func (s *Service) writePartnerMove(ctx context.Context, mv *partnerMove) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite, IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("activities: opening the move: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := s.partnerMoveInTx(ctx, tx, mv); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("activities: committing the move: %w", err)
	}
	return nil
}

// partnerMoveInTx is the move inside the caller's transaction: the lock, the
// duplicate test, the row, the timeline row, the price and the note on the
// lines.
func (s *Service) partnerMoveInTx(ctx context.Context, tx pgx.Tx, mv *partnerMove) error {
	pl, w := mv.plan, mv.work
	pricer, ok := s.pricing.(interface {
		PriceAloneForInTx(ctx context.Context, tx pgx.Tx, activityID, actorID, actorRole, fallback string, inputs map[string]any) error
	})
	if !ok {
		return handOn("the pricing cannot price work on its own")
	}
	var status string
	var scheduled *time.Time
	var count int
	if err := tx.QueryRow(ctx, `SELECT status, scheduled_date, reschedule_count FROM activity WHERE id = $1 FOR UPDATE`,
		w.id).Scan(&status, &scheduled, &count); err != nil {
		return fmt.Errorf("activities: locking the partner's work: %w", err)
	}
	if status != w.status || (scheduled != nil) != w.hasScheduled || (scheduled != nil && !scheduled.Equal(w.scheduled)) ||
		count != pl.a.count {
		return handOn("the work changed before its lock")
	}
	if err := openUntil(ctx, tx, pl.newDay, mv.end); err != nil {
		return err
	}
	if err := reserveForMove(ctx, tx, w.id, pl.fy, pl.now); err != nil {
		return err
	}
	if err := moveDuplicate(ctx, tx, pl); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE activity SET scheduled_date = $2, fy = $3, quarter = $4, planned_date = $5,
  planned_month = $6, planned_week = $7, reschedule_count = reschedule_count + 1, last_reason = $8,
  status = $9, partner_date_set_by = $10, updated_at = $11, end_date = $12::date WHERE id = $1`,
		w.id, pl.scheduled, pl.fy, pl.quarter, pl.newDay.Format(time.DateOnly), pl.month, pl.week,
		pl.reason, partnerDated, mv.datedBy(), pl.now, mv.end); err != nil {
		return fmt.Errorf("activities: moving the partner's work: %w", err)
	}
	if err := unmarkStart(ctx, tx, w.id, w.status); err != nil {
		return err
	}
	if !sameDay(pl.a.plannedDate, pl.newDay) {
		kind, from, why := "rescheduled", audit.Text(pl.a.plannedDate.Format(time.DateOnly)), truncateRunes(pl.reason, 512)
		if pl.a.plannedDate.IsZero() {
			kind, from, why = "scheduled", nil, ""
		}
		if _, err := tx.Exec(ctx, `INSERT INTO activity_schedule_change (id, kind, from_day, to_day, from_status,
  to_status, reason, changed_at, activity_id) VALUES ($1, $9, $2, $3, $4, $5, $6, $7, $8)`,
			cuid.New(), from, pl.newDay.Format(time.DateOnly), w.status, partnerDated,
			why, pl.now, w.id, kind); err != nil {
			return fmt.Errorf("activities: writing the schedule trail: %w", err)
		}
	}
	if err := MirrorSlots(ctx, tx, w.id, s.kampala, pl.now); err != nil {
		return err
	}
	if mv.left != nil {
		// A partner's work is priced on its own, off any officer's day.
		if _, err := tx.Exec(ctx, `UPDATE activity SET daily_visit_batch_id = NULL WHERE id = $1`, w.id); err != nil {
			return fmt.Errorf("activities: leaving the day: %w", err)
		}
		if _, err := tx.Exec(ctx, `SELECT gateway_money.withdraw_unmoved_advances($1)`, w.id); err != nil {
			return fmt.Errorf("activities: withdrawing the advances: %w", err)
		}
		row, err := keepCancelCosts(ctx, tx, mv.left)
		if err != nil {
			return err
		}
		mv.costs = row
	}
	inputs, err := storedCostInputs(ctx, tx, w.id)
	if err != nil {
		return err
	}
	// The cost is the work's owner's, calculated in their name
	// (_funding_owner_id), whoever moved it; a partner's work has none, so
	// it is calculated in the name of the login that moved it.
	if err := pricer.PriceAloneForInTx(ctx, tx, w.id, "", "", pl.p.UserID, inputs); err != nil {
		return err
	}
	// handle_reschedule notes a move from a scheduled moment only.
	if w.hasScheduled && !w.scheduled.Equal(pl.scheduled) {
		if err := noteMoveOnLines(ctx, tx, w.id, w.scheduled, pl.newDay, pl.reason, pl.now); err != nil {
			return err
		}
	}
	return nil
}

// storedCostInputs is _costing_input over the stored activity, as a move
// posts no costing field: what the snapshot's calculation_inputs keep.
func storedCostInputs(ctx context.Context, tx pgx.Tx, id string) (map[string]any, error) {
	var activityType, delivery, fy string
	var item, profile, project *string
	var teachers, leaders, other, expected, printing, photocopy, copies *int
	var planned, end *time.Time
	var facilitated bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(activity_type, ''), COALESCE(delivery_type, ''), COALESCE(fy, ''),
  catalogue_item_id, costing_profile_snapshot, project_id, teachers_attended, leaders_attended, other_participants,
  expected_participants, printing_pages, photocopy_pages, photocopy_copies, planned_date, end_date,
  COALESCE(facilitating_partner_id, '') <> ''
FROM activity WHERE id = $1`, id).Scan(&activityType, &delivery, &fy, &item, &profile, &project, &teachers, &leaders,
		&other, &expected, &printing, &photocopy, &copies, &planned, &end, &facilitated); err != nil {
		return nil, fmt.Errorf("activities: reading the work's costing inputs: %w", err)
	}
	days := 1
	if end != nil && planned != nil {
		days = int(end.Sub(*planned).Hours()/24) + 1
	}
	inputs := map[string]any{
		"activityType": activityType, "catalogueItemId": optString(text(item)), "costingProfile": optString(text(profile)),
		"deliveryType": delivery, "teachersAttended": intOrNil(teachers), "leadersAttended": intOrNil(leaders),
		"otherParticipants": intOrNil(other), "expectedParticipants": intOrNil(expected),
		"printingPages": intOrNil(printing), "photocopyPages": intOrNil(photocopy), "photocopyCopies": intOrNil(copies),
		"districtType": nil, "plannedDate": nil, "accommodationKey": nil, "nights": nil,
		"projectId": optString(text(project)), "fy": fy, "facilitated": facilitated, "days": days,
	}
	if planned != nil {
		inputs["plannedDate"] = planned.Format(time.DateOnly)
	}
	// The snapshot keeps the input the catalogue's costing profile resolved:
	// its activity type is the profile's (costing_service, pricing.Profiled).
	if prof := text(profile); prof != "" {
		if resolved, ok := pricing.CostingProfile(prof); ok {
			inputs["activityType"] = resolved
		}
	}
	if in, err := pricingInput(ctx, tx, id); err == nil {
		inputs["accommodationKey"] = in.AccommodationKey
		if in.DistrictType != "" {
			inputs["districtType"] = in.DistrictType
		}
	}
	return inputs, nil
}

func intOrNil(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

// noteMoveOnLines is LeaveBudgetImpactService.handle_reschedule: the move's
// trail on each of the work's cost lines that has none yet.
func noteMoveOnLines(ctx context.Context, tx pgx.Tx, id string, oldDate, newDay time.Time, reason string, now time.Time) error {
	note := followNote{Kind: "reschedule_note", Activity: id, Old: pyISO(oldDate.UTC()), New: pyISO(newDay), Reason: reason}
	trail, write, err := note.trail()
	if err != nil || !write {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT gateway_day_money.note_lines($1, $2, $3)`, id, trail, now); err != nil {
		return fmt.Errorf("activities: noting the move on its lines: %w", err)
	}
	return nil
}

// tellMonitorOfMove is §8.4's notice: the staff member monitoring the work
// is told the partner moved it, with both days and the reason.
func (s *Service) tellMonitorOfMove(ctx context.Context, mv *partnerMove) {
	pl, w := mv.plan, mv.work
	if mv.costs != 0 {
		s.settleBefore(ctx, mv.costs, w.id)
	}
	if err := s.settlePlanNotices(ctx, w.id); err != nil {
		s.logger.Warn("activities: the overdue reminder was not closed", "activity", w.id, "err", err)
	}
	// Only a move is told: the same day again moves nothing. Work with no
	// scheduled moment left its planned day (services.reschedule's
	// left_day).
	left := w.plannedDate
	moved := !sameDay(left, pl.newDay)
	if w.hasScheduled {
		left, moved = w.scheduled.In(s.kampala), !w.scheduled.Equal(pl.scheduled)
	}
	if !moved {
		return
	}
	if mv.byStaff {
		s.tellPartnerOfMove(ctx, mv)
		return
	}
	if mv.monitorID == "" {
		return
	}
	user, err := fundingOwner(ctx, s.db, mv.monitorID, mv.monitorID)
	if err != nil || user == "" {
		return
	}
	work := w.called()
	why := strings.TrimSpace(pl.reason)
	if why == "" {
		why = "—"
	}
	days := "is now on " + pl.newDay.Format("2 Jan 2006")
	if !left.IsZero() {
		days = fmt.Sprintf("moved from %s to %s", left.Format("2 Jan 2006"), pl.newDay.Format("2 Jan 2006"))
	}
	body := fmt.Sprintf("%s for %s %s. Reason: %s", work, w.place, days, why)
	notice := scheduledNotice{title: partnerMoveTitle, body: body, event: partnerMoveEvent, category: partnerMoveCategory,
		contextType: "activity", route: "/my-plan/" + w.id, label: partnerActivityLabel, recipient: user}
	if err := s.sendNotice(ctx, w.id, pl.p.UserID, pl.origin, notice); err != nil {
		s.logger.Warn("activities: the monitor was not told of the move", "activity", w.id, "err", err)
	}
}

// tellPartnerOfMove is _notify_partner_schedule_change for a booking staff
// moved: the partner did not move it, and is told both days.
func (s *Service) tellPartnerOfMove(ctx context.Context, mv *partnerMove) {
	pl, w := mv.plan, mv.work
	var user string
	if err := s.db.QueryRow(ctx, `SELECT COALESCE(user_id, '') FROM partner WHERE id = $1`, w.partner).Scan(&user); err != nil || user == "" {
		return
	}
	body := strings.TrimSpace(fmt.Sprintf("%s for %s has moved from %s to %s. %s", w.called(), w.place,
		w.plannedDate.Format("2 Jan 2006"), pl.newDay.Format("2 Jan 2006"), strings.TrimSpace(pl.reason)))
	notice := scheduledNotice{title: "A booking you hold has been moved", body: body, event: "partner_booking_rescheduled",
		category: partnerCancelCategory, priority: highPriority, contextType: "Activity", route: "/my-plan/" + w.id,
		label: partnerActivityLabel, recipient: user}
	if err := s.sendNotice(ctx, w.id, pl.p.UserID, pl.origin, notice); err != nil {
		s.logger.Warn("activities: the partner was not told of the move", "activity", w.id, "err", err)
	}
}
