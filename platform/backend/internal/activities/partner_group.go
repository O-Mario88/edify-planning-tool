package activities

// A partner login moving the work it ticked on its calendar, together
// (activity_group_views.group_reschedule_view over group_actions.reschedule
// for a partner principal): each tick it may see (can_view_record: its
// organisation's work, a team member's at its own schools), work already
// carried out left with its reason, and every other moved as the partner's
// own reschedule moves it (services.reschedule), in one transaction where
// each is undone alone when refused (`_together`): the second visit meeting
// the day the first took is refused as a duplicate. A tick the single
// partner move does not take is left to its own page. Its
// group cancel (group_actions.cancel) is the same: called-off and finished
// work left, every other cancelled as the partner's own cancel calls it off,
// its hand-over waiting again or closed, the partner told.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// _refusal's words for work already delivered, finished or called off.
const (
	groupCarriedOut = "Already carried out, so it keeps its date."
	groupFinished   = "Already completed. Cancel it from its own record."
	// groupOnItsOwn leaves a tick the partner's single change does not take:
	// half of an in-school training pair.
	groupOnItsOwn     = "Open this activity to change it on its own."
	groupUntitledWork = "Activity"
)

// group_actions._FINISHED_STATUSES and _CALLED_OFF_STATUSES.
var (
	groupFinishedStatuses = []string{"completed", "ia_verified", "accountant_confirmed", "closed"}
	groupCalledOff        = []string{"cancelled", "rejected"}
)

// executedStatuses is editing.EXECUTED_STATUSES.
var executedStatuses = []string{"evidence_uploaded", "evidence_accepted", "salesforce_id_required", "submitted_to_pl",
	"awaiting_ia_verification", "ia_verified", "accountant_confirmed", "completed", "closed"}

// partnerRoles are the roles can_view_record reads a partner's work for.
var partnerRoles = []string{"PartnerAdmin", "PartnerFieldOfficer"}

// PartnerReach is the organisations a partner login works for, and a team
// member's schools (nil for a login that leads its team).
type PartnerReach struct {
	Partners, Schools []string
}

// partnerTick is one ticked activity the partner may see, as `_pick` reads it.
type partnerTick struct {
	GroupPick
	status string
	paired bool
}

// partnerTicks is `selection` for a partner login: the ticks it may see, in
// the group's order, each left with _refusal's reason for the action (work
// already carried out for a move; called off or finished for a cancel).
func (s *Service) partnerTicks(ctx context.Context, p auth.Principal, ids []string, reach PartnerReach, cancel bool) ([]partnerTick, error) {
	if !in(partnerRoles, p.ActiveRole) || len(reach.Partners) == 0 || p.InActingAppointment || rules.CalendarBlocksRefuse {
		return nil, handOn("not a partner login moving its own work")
	}
	ticks := []partnerTick{}
	for _, id := range ids {
		var t partnerTick
		var school, kind string
		var planned, scheduled *time.Time
		err := s.db.QueryRow(ctx, `
SELECT a.id, COALESCE(a.status, ''), COALESCE(a.school_id, ''), COALESCE(a.activity_name_snapshot, ''), COALESCE(a.activity_type, ''),
       COALESCE(s.name, c.name, NULLIF(a.venue, ''), d.name, ''), a.planned_date, a.scheduled_date,
       (a.paired_school_visit_id IS NOT NULL OR EXISTS (SELECT 1 FROM activity o WHERE o.paired_school_visit_id = a.id))
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster c ON c.id = a.cluster_id
LEFT JOIN district d ON d.id = a.event_district_id
WHERE a.id = $1 AND a.deleted_at IS NULL AND a.assigned_partner_id = ANY($2)`, id, reach.Partners).
			Scan(&t.ActivityID, &t.status, &school, &t.Title, &kind, &t.Where, &planned, &scheduled, &t.paired)
		if errors.Is(err, pgx.ErrNoRows) {
			// An id the reader cannot see is dropped without a word.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("activities: reading a ticked activity: %w", err)
		}
		if reach.Schools != nil && !in(reach.Schools, school) {
			continue
		}
		if t.Title == "" {
			// get_activity_type_display.
			t.Title = rules.PartnerInvoice.ActivityTypeLabels[kind]
		}
		if t.Title == "" {
			t.Title = groupUntitledWork
		}
		if t.Where == "" {
			t.Where = groupProgrammeWork
		}
		switch {
		case planned != nil:
			t.Day = *planned
		case scheduled != nil:
			t.Day = dateOnly(scheduled.In(s.kampala))
		}
		switch {
		case cancel && in(groupCalledOff, t.status):
			t.Refusal = groupAlreadyOff
		case cancel && in(groupFinishedStatuses, t.status):
			t.Refusal = groupFinished
		case !cancel && in(executedStatuses, t.status):
			t.Refusal = groupCarriedOut
		case t.paired:
			t.Refusal = groupOnItsOwn
		}
		ticks = append(ticks, t)
	}
	sort.SliceStable(ticks, func(i, j int) bool {
		a, b := ticks[i], ticks[j]
		if !a.Day.Equal(b.Day) {
			return a.Day.Before(b.Day)
		}
		if fa, fb := strings.ToLower(a.Where), strings.ToLower(b.Where); fa != fb {
			return fa < fb
		}
		return a.Title < b.Title
	})
	return ticks, nil
}

// PartnerGroupSelection is the group Reschedule drawer's lists for a partner
// login: the ticks that move and those left with their reason. A tick Go's
// single partner move does not take hands the drawer on.
func (s *Service) PartnerGroupSelection(ctx context.Context, p auth.Principal, raw []string, reach PartnerReach) (
	ready, left []GroupPick, err error) {
	ids, err := groupIDs(raw)
	if err != nil {
		return nil, nil, err
	}
	ticks, err := s.partnerTicks(ctx, p, ids, reach, false)
	if err != nil {
		return nil, nil, err
	}
	ready, left = []GroupPick{}, []GroupPick{}
	for _, t := range ticks {
		if t.Refusal != "" {
			left = append(left, t.GroupPick)
			continue
		}
		if _, err := s.readPartnerMoveTarget(ctx, p, t.ActivityID, reach.Partners); errors.Is(err, ErrHandOn) {
			t.Refusal = groupOnItsOwn
			left = append(left, t.GroupPick)
			continue
		} else if err != nil {
			return nil, nil, err
		}
		ready = append(ready, t.GroupPick)
	}
	return ready, left, nil
}

// PartnerGroupReschedule moves every tick that can move to the posted day,
// or refuses the group in the existing words, or hands it on (ErrHandOn).
func (s *Service) PartnerGroupReschedule(ctx context.Context, p auth.Principal, req GroupRequest, reach PartnerReach,
	origin Origin) (GroupAnswer, error) {
	ids, err := groupIDs(req.ActivityIDs)
	if err != nil {
		return GroupAnswer{}, err
	}
	posted, reason := strings.TrimSpace(req.Date), strings.TrimSpace(req.Reason)
	if posted != "" && !isoDate.MatchString(posted) {
		return GroupAnswer{}, refuse("%s", groupChooseDate)
	}
	// group_actions.reschedule: the day, then the reason, before the ticks.
	day, err := time.ParseInLocation(time.DateOnly, posted, s.kampala)
	if err != nil {
		return GroupAnswer{}, refuse("%s", groupChooseDate)
	}
	if reason == "" {
		return GroupAnswer{}, refuse("%s", groupMoveReason)
	}
	if err := openDays(ctx, s.db, day, day); err != nil {
		return GroupAnswer{}, err
	}
	ticks, err := s.partnerTicks(ctx, p, ids, reach, false)
	if err != nil {
		return GroupAnswer{}, err
	}
	picks := make([]groupPick, len(ticks))
	for i, t := range ticks {
		picks[i] = groupPick{GroupPick: t.GroupPick}
		if picks[i].Refusal == "" && sameDay(t.Day, day) {
			picks[i].Refusal = groupAlreadyOnDay
		}
	}
	moves, err := s.preparePartnerGroup(ctx, p, picks, posted, reason, reach, origin)
	if err != nil {
		return GroupAnswer{}, err
	}
	if err := s.writePartnerGroup(ctx, picks, moves); err != nil {
		return GroupAnswer{}, err
	}
	for _, mv := range moves {
		if pickOf(picks, mv.work.id).Refusal == "" {
			s.tellMonitorOfMove(ctx, mv)
		}
	}
	answer := groupOutcome(picks)
	s.afterGroup(ctx, p, origin, groupMoveAuditName, answer,
		map[string]any{"new_date": posted, "reason": reason, "group": true}, nil, 0, "")
	count := len(answer.Done)
	answer.Message = fmt.Sprintf("%d %s moved to %s.", count, activityWord(count), longDate(day))
	finishAnswer(&answer, groupMovedVerb)
	return answer, nil
}

// preparePartnerGroup prepares each tick that is to move through the single
// partner move's own preparation, in the group's order: one it refuses is
// left with those words, as `_change` leaves it, and one Go's single move does
// not take is left to its own page.
func (s *Service) preparePartnerGroup(ctx context.Context, p auth.Principal, picks []groupPick, posted, reason string,
	reach PartnerReach, origin Origin) ([]*partnerMove, error) {
	moves := []*partnerMove{}
	for i := range picks {
		if picks[i].Refusal != "" {
			continue
		}
		mv, err := s.preparePartnerMove(ctx, p, PartnerMoveRequest{ActivityID: picks[i].ActivityID, Date: posted,
			Reason: reason, PartnerIDs: reach.Partners}, origin)
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal):
			picks[i].Refusal = refusal.Message
			continue
		case errors.Is(err, ErrHandOn):
			picks[i].Refusal = groupOnItsOwn
			continue
		case err != nil:
			return nil, err
		}
		moves = append(moves, mv)
	}
	return moves, nil
}

// writePartnerGroup is `_together` (and `_one_at_a_time` for a single move,
// which ends the same): the moves in one transaction, each in a savepoint of
// its own and undone to it when refused, that refusal left on its tick.
func (s *Service) writePartnerGroup(ctx context.Context, picks []groupPick, moves []*partnerMove) error {
	if len(moves) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite, IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("activities: opening the group: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, mv := range moves {
		point, err := tx.Begin(ctx)
		if err != nil {
			return fmt.Errorf("activities: opening the move's savepoint: %w", err)
		}
		err = s.partnerMoveInTx(ctx, point, mv)
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal):
			if err := point.Rollback(ctx); err != nil {
				return fmt.Errorf("activities: undoing the move: %w", err)
			}
			pickOf(picks, mv.work.id).Refusal = refusal.Message
			continue
		case err != nil:
			return err
		}
		if err := point.Commit(ctx); err != nil {
			return fmt.Errorf("activities: keeping the move: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("activities: committing the group: %w", err)
	}
	return nil
}

// partnerCancelTarget is a tick a partner's group cancel takes: its own
// dated work at a school, as its single cancel takes it; nil for one that is
// changed from its own page.
func (s *Service) partnerCancelTarget(ctx context.Context, id string, partners []string) (*partnerWork, error) {
	w, err := readPartnerWork(ctx, s.db, id, partners)
	if err != nil {
		return nil, err
	}
	if w == nil || w.paired {
		return nil, nil
	}
	return w, nil
}

// moneyMoved is money_moved_ids' count: the ticks whose advance has already
// been paid out, which a cancel does not take back.
func (s *Service) moneyMoved(ctx context.Context, ids []string) (int, error) {
	var moved int
	if err := s.db.QueryRow(ctx, `SELECT count(DISTINCT activity_id) FROM advance_request
WHERE activity_id = ANY($1) AND status = ANY($2)`, ids, rules.Cancel.MoneyMovedAdvanceStatuses).Scan(&moved); err != nil {
		return 0, fmt.Errorf("activities: reading the ticks' advances: %w", err)
	}
	return moved, nil
}

// PartnerGroupCancelSelection is the group Cancel drawer's lists for a
// partner login, and how many ticks have money moved.
func (s *Service) PartnerGroupCancelSelection(ctx context.Context, p auth.Principal, raw []string, reach PartnerReach) (
	ready, left []GroupPick, moneyMoved int, err error) {
	ids, err := groupIDs(raw)
	if err != nil {
		return nil, nil, 0, err
	}
	ticks, err := s.partnerTicks(ctx, p, ids, reach, true)
	if err != nil {
		return nil, nil, 0, err
	}
	ready, left = []GroupPick{}, []GroupPick{}
	readyIDs := []string{}
	for _, t := range ticks {
		if t.Refusal != "" {
			left = append(left, t.GroupPick)
			continue
		}
		w, err := s.partnerCancelTarget(ctx, t.ActivityID, reach.Partners)
		if err != nil {
			return nil, nil, 0, err
		}
		if w == nil {
			t.Refusal = groupOnItsOwn
			left = append(left, t.GroupPick)
			continue
		}
		ready, readyIDs = append(ready, t.GroupPick), append(readyIDs, t.ActivityID)
	}
	moneyMoved, err = s.moneyMoved(ctx, readyIDs)
	return ready, left, moneyMoved, err
}

// partnerCancelPlan is one tick's cancel, decided before the group's
// transaction.
type partnerCancelPlan struct {
	pl      *cancelPlan
	w       *partnerWork
	outcome string
	costs   int64
}

// PartnerGroupCancel cancels every tick that is still live, or refuses the
// group in the existing words, or hands it on (ErrHandOn).
func (s *Service) PartnerGroupCancel(ctx context.Context, p auth.Principal, req GroupRequest, reach PartnerReach,
	origin Origin) (GroupAnswer, error) {
	ids, err := groupIDs(req.ActivityIDs)
	if err != nil {
		return GroupAnswer{}, err
	}
	// group_actions.cancel: the reason, before the ticks.
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return GroupAnswer{}, refuse("%s", groupCancelReason)
	}
	if utf8.RuneCountInString(reason) > maxCancelReason {
		return GroupAnswer{}, refuse("Keep the reason under %d characters.", maxCancelReason+1)
	}
	ticks, err := s.partnerTicks(ctx, p, ids, reach, true)
	if err != nil {
		return GroupAnswer{}, err
	}
	picks := make([]groupPick, len(ticks))
	for i, t := range ticks {
		picks[i] = groupPick{GroupPick: t.GroupPick}
	}
	plans, err := s.preparePartnerCancels(ctx, p, picks, reason, reach, origin)
	if err != nil {
		return GroupAnswer{}, err
	}
	if err := s.writePartnerCancels(ctx, picks, plans); err != nil {
		return GroupAnswer{}, err
	}
	for _, c := range plans {
		if pickOf(picks, c.w.id).Refusal == "" {
			s.tellPartnerOfCancel(ctx, c.pl, c.w, c.outcome)
			if c.costs != 0 {
				s.settleBefore(ctx, c.costs, c.w.id)
			}
		}
	}
	answer := groupOutcome(picks)
	s.afterGroup(ctx, p, origin, groupCancelAuditName, answer, map[string]any{"reason": reason, "group": true}, nil, 0, "")
	count := len(answer.Done)
	answer.Message = fmt.Sprintf("%d %s cancelled.", count, activityWord(count))
	finishAnswer(&answer, groupCancelledVerb)
	return answer, nil
}

// preparePartnerCancels prepares each live tick through the single partner
// cancel's checks, in the group's order: one they refuse is left with those
// words.
func (s *Service) preparePartnerCancels(ctx context.Context, p auth.Principal, picks []groupPick, reason string,
	reach PartnerReach, origin Origin) ([]*partnerCancelPlan, error) {
	plans := []*partnerCancelPlan{}
	for i := range picks {
		if picks[i].Refusal != "" {
			continue
		}
		w, err := s.partnerCancelTarget(ctx, picks[i].ActivityID, reach.Partners)
		if err != nil {
			return nil, err
		}
		if w == nil {
			picks[i].Refusal = groupOnItsOwn
			continue
		}
		pl, err := s.partnerCancelChecks(ctx, p, w, PartnerCancelRequest{ActivityID: w.id, Reason: reason}, origin)
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal) && pl != nil:
			picks[i].Refusal = refusal.Message
			continue
		case err != nil:
			return nil, err
		}
		plans = append(plans, &partnerCancelPlan{pl: pl, w: w})
	}
	return plans, nil
}

// writePartnerCancels is `_together` for the cancels: one transaction, each
// cancel and its hand-over's undo in a savepoint of its own and undone to it
// when refused.
func (s *Service) writePartnerCancels(ctx context.Context, picks []groupPick, plans []*partnerCancelPlan) error {
	if len(plans) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadWrite, IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return fmt.Errorf("activities: opening the group: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, c := range plans {
		point, err := tx.Begin(ctx)
		if err != nil {
			return fmt.Errorf("activities: opening the cancel's savepoint: %w", err)
		}
		err = s.cancelInTx(ctx, point, c.pl)
		if err == nil {
			c.outcome, err = s.undoHandOverScheduling(ctx, point, c.pl, c.w)
		}
		if err == nil {
			c.costs, err = keepCancelCosts(ctx, point, c.pl)
		}
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal):
			if err := point.Rollback(ctx); err != nil {
				return fmt.Errorf("activities: undoing the cancel: %w", err)
			}
			pickOf(picks, c.w.id).Refusal = refusal.Message
			continue
		case err != nil:
			return err
		}
		if err := point.Commit(ctx); err != nil {
			return fmt.Errorf("activities: keeping the cancel: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("activities: committing the group: %w", err)
	}
	return nil
}
