package activities

// A partner login moving the work it ticked on its calendar, together
// (activity_group_views.group_reschedule_view over group_actions.reschedule
// for a partner principal): each tick it may see (can_view_record: its
// organisation's work, a team member's at its own schools), work already
// carried out left with its reason, and every other moved as the partner's
// own reschedule moves it (services.reschedule), in one transaction where
// each is undone alone when refused (`_together`): the second visit meeting
// the day the first took is refused as a duplicate. Go takes a group only
// when every tick it would move is one its single partner move takes;
// anything else hands the whole group on, and nothing is written.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// groupCarriedOut is _refusal's words for work already delivered.
const groupCarriedOut = "Already carried out, so it keeps its date."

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
// the group's order, work already carried out left with its reason.
func (s *Service) partnerTicks(ctx context.Context, p auth.Principal, ids []string, reach PartnerReach) ([]partnerTick, error) {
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
		if t.paired || t.Title == "" {
			return nil, handOn("a ticked half of a pair, or work of a type with no name")
		}
		if t.Where == "" {
			t.Where = groupProgrammeWork
		}
		switch {
		case planned != nil:
			t.Day = *planned
		case scheduled != nil:
			t.Day = dateOnly(scheduled.In(s.kampala))
		default:
			return nil, handOn("a ticked activity with no day")
		}
		if in(executedStatuses, t.status) {
			t.Refusal = groupCarriedOut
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
	ticks, err := s.partnerTicks(ctx, p, ids, reach)
	if err != nil {
		return nil, nil, err
	}
	ready, left = []GroupPick{}, []GroupPick{}
	for _, t := range ticks {
		if t.Refusal != "" {
			left = append(left, t.GroupPick)
			continue
		}
		if _, err := s.readPartnerMoveTarget(ctx, p, t.ActivityID, reach.Partners); err != nil {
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
		return GroupAnswer{}, handOn("a date in another form")
	}
	// group_actions.reschedule: the day, then the reason, before the ticks.
	day, err := time.ParseInLocation(time.DateOnly, posted, s.kampala)
	if err != nil {
		return GroupAnswer{}, refuse("%s", groupChooseDate)
	}
	if reason == "" {
		return GroupAnswer{}, refuse("%s", groupMoveReason)
	}
	ticks, err := s.partnerTicks(ctx, p, ids, reach)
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
// left with those words, as `_change` leaves it; anything it hands on hands
// the whole group on, before anything is written.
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
