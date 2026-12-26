package activities

// The staff group Reschedule and Cancel for ticks the first save's group
// does not take together: trainings, meetings, work at Core schools, an
// in-school Training with its visit, a partner's work, a mix of them. It is
// group_actions' own second way (`_one_at_a_time`): each unit is changed as
// its single save changes it, in the group's order, and one that is refused
// is left with its reason while the rest go through. Django absent only.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
)

const groupPartnersDate = "A partner's work keeps the date the partner set."

// mixedPick is one tick, or the half of a pair a tick brings with it, and
// the ids that change with it (Pick.unit), the Training first.
type mixedPick struct {
	GroupPick
	unit []string
}

// withPair is _with_pair.
func withPair(blocked string) string {
	return "Left as it is: " + strings.ToLower(blocked) + " on the same day could not be changed, and the two go together."
}

// mixedPicks is `selection`: the ticks the reader can see, each pair whole,
// each marked with why the action will not take it.
func (s *Service) mixedPicks(ctx context.Context, p auth.Principal, ids []string, cancel bool) ([]mixedPick, error) {
	picks := []mixedPick{}
	at := map[string]bool{}
	add := func(id string, unit []string) error {
		if at[id] {
			return nil
		}
		pick, err := s.mixedPick(ctx, p, id, cancel)
		if err != nil || pick == nil {
			return err
		}
		pick.unit = unit
		at[id] = true
		picks = append(picks, *pick)
		return nil
	}
	for _, id := range ids {
		a, err := readPlanned(ctx, s.db, id)
		if err != nil {
			return nil, err
		}
		if a == nil {
			continue
		}
		visible, err := myplan.ActivityVisible(ctx, s.db, p, id, s.now())
		if err != nil {
			return nil, err
		}
		if !visible {
			// It did not come from a tick box the reader was shown.
			continue
		}
		unit := []string{a.id}
		if a.pairID != "" {
			unit = []string{a.id, a.pairID}
			if a.activityType != "in_school_training" {
				unit[0], unit[1] = a.pairID, a.id
			}
		}
		for _, member := range unit {
			if err := add(member, unit); err != nil {
				return nil, err
			}
		}
	}
	said := map[string]mixedPick{}
	for _, pick := range picks {
		said[pick.ActivityID] = pick
	}
	for i := range picks {
		for _, member := range picks[i].unit {
			if other := said[member]; picks[i].Refusal == "" && other.Refusal != "" {
				picks[i].Refusal = withPair(other.Title)
			}
		}
	}
	sort.SliceStable(picks, func(i, j int) bool {
		a, b := picks[i], picks[j]
		if a.Day.IsZero() != b.Day.IsZero() {
			return b.Day.IsZero()
		}
		if !a.Day.Equal(b.Day) {
			return a.Day.Before(b.Day)
		}
		if wa, wb := strings.ToLower(a.Where), strings.ToLower(b.Where); wa != wb {
			return wa < wb
		}
		return a.Title < b.Title
	})
	return picks, nil
}

// mixedPick is _pick with _refusal.
func (s *Service) mixedPick(ctx context.Context, p auth.Principal, id string, cancel bool) (*mixedPick, error) {
	a, err := readPlanned(ctx, s.db, id)
	if err != nil || a == nil {
		return nil, err
	}
	where := a.school.Name
	if a.schoolID == "" && a.clusterID == "" {
		if err := s.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(a.venue, ''), d.name, '') FROM activity a
LEFT JOIN district d ON d.id = a.event_district_id WHERE a.id = $1`, id).Scan(&where); err != nil {
			return nil, fmt.Errorf("activities: reading where the work is: %w", err)
		}
	}
	if where == "" {
		where = groupProgrammeWork
	}
	pick := &mixedPick{GroupPick: GroupPick{ActivityID: a.id, Title: a.name, Where: where, Day: a.plannedDate,
		Partners: a.delivery == "partner"}}
	switch {
	case cancel && in(groupCalledOff, a.status):
		pick.Refusal = groupAlreadyOff
	case cancel && in(groupFinishedStatuses, a.status):
		pick.Refusal = groupFinished
	case !cancel && in(executedStatuses, a.status):
		pick.Refusal = groupCarriedOut
	case !cancel && a.delivery == "partner":
		pick.Refusal = groupPartnersDate
	case !cancel && a.status == "awaiting_owner_approval":
		pick.Refusal = awaitingOwner
	}
	if pick.Refusal != "" {
		return pick, nil
	}
	err = s.MayChangePlan(ctx, p, id)
	var refusal *Refusal
	switch {
	case errors.As(err, &refusal):
		pick.Refusal = refusal.Message
	case errors.Is(err, ErrHandOn):
		pick.Refusal = groupOnItsOwn
	case err != nil:
		return nil, err
	}
	return pick, nil
}

// mixedSelection is GroupSelection for these ticks.
func (s *Service) mixedSelection(ctx context.Context, p auth.Principal, ids []string, cancel bool) (ready, left []GroupPick, moneyMoved int, err error) {
	picks, err := s.mixedPicks(ctx, p, ids, cancel)
	if err != nil {
		return nil, nil, 0, err
	}
	readyIDs := []string{}
	for _, pick := range picks {
		if pick.Refusal != "" {
			left = append(left, pick.GroupPick)
			continue
		}
		ready, readyIDs = append(ready, pick.GroupPick), append(readyIDs, pick.ActivityID)
	}
	if cancel && len(readyIDs) > 0 {
		moneyMoved, err = s.moneyMoved(ctx, readyIDs)
	}
	return ready, left, moneyMoved, err
}

// moveMixed is group_actions.reschedule one unit at a time.
func (s *Service) moveMixed(ctx context.Context, p auth.Principal, ids []string, req GroupRequest, origin Origin) (GroupAnswer, error) {
	posted, reason := strings.TrimSpace(req.Date), strings.TrimSpace(req.Reason)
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
	picks, err := s.mixedPicks(ctx, p, ids, false)
	if err != nil {
		return GroupAnswer{}, err
	}
	days := map[string]time.Time{}
	for _, pick := range picks {
		days[pick.ActivityID] = pick.Day
	}
	onDay := func(id string) bool { return sameDay(days[id], day) }
	for i := range picks {
		there := true
		for _, member := range picks[i].unit {
			there = there && onDay(member)
		}
		if picks[i].Refusal == "" && there {
			picks[i].Refusal = groupAlreadyOnDay
		}
	}
	answer := s.eachUnit(ctx, picks, func(unit []string) error {
		// Moving one half of a pair brings the other to its day.
		id := unit[0]
		if len(unit) > 1 && onDay(id) {
			id = unit[1]
		}
		_, err := s.Reschedule(ctx, p, MoveRequest{ActivityID: id, Date: posted, Reason: reason, Sessions: true}, origin)
		return err
	})
	s.auditLeft(ctx, p, origin, groupMoveAuditName, answer, map[string]any{"new_date": posted, "reason": reason, "group": true})
	count := len(answer.Done)
	answer.Message = fmt.Sprintf("%d %s moved to %s.", count, activityWord(count), longDate(day))
	finishAnswer(&answer, groupMovedVerb)
	return answer, nil
}

// cancelMixed is group_actions.cancel one unit at a time.
func (s *Service) cancelMixed(ctx context.Context, p auth.Principal, ids []string, req GroupRequest, origin Origin) (GroupAnswer, error) {
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		return GroupAnswer{}, refuse("%s", groupCancelReason)
	}
	if utf8.RuneCountInString(reason) > maxCancelReason {
		return GroupAnswer{}, refuse("Keep the reason under %d characters.", maxCancelReason+1)
	}
	picks, err := s.mixedPicks(ctx, p, ids, true)
	if err != nil {
		return GroupAnswer{}, err
	}
	answer := s.eachUnit(ctx, picks, func(unit []string) error {
		_, err := s.Cancel(ctx, p, CancelRequest{ActivityID: unit[0], Reason: reason, Sessions: true}, origin)
		return err
	})
	s.auditLeft(ctx, p, origin, groupCancelAuditName, answer, map[string]any{"reason": reason, "group": true})
	count := len(answer.Done)
	answer.Message = fmt.Sprintf("%d %s cancelled.", count, activityWord(count))
	finishAnswer(&answer, groupCancelledVerb)
	return answer, nil
}

// eachUnit is _one_at_a_time: every unit nothing holds back is changed, and
// one the change refuses is left with the refusal's words.
func (s *Service) eachUnit(ctx context.Context, picks []mixedPick, change func(unit []string) error) GroupAnswer {
	answer := GroupAnswer{Done: []GroupPick{}, Refused: []GroupPick{}}
	result := map[string]string{}
	for _, pick := range picks {
		if pick.Refusal != "" {
			answer.Refused = append(answer.Refused, pick.GroupPick)
			continue
		}
		why, tried := result[pick.unit[0]]
		if !tried {
			err := change(pick.unit)
			var refusal *Refusal
			switch {
			case errors.As(err, &refusal):
				why = refusal.Message
			case errors.Is(err, ErrHandOn):
				why = groupOnItsOwn
			case err != nil:
				s.logger.Error("activities: a group change failed", "activity", pick.ActivityID, "err", err)
				why = groupUnexpected
			}
			result[pick.unit[0]] = why
		}
		if why != "" {
			pick.Refusal = why
			answer.Refused = append(answer.Refused, pick.GroupPick)
			continue
		}
		answer.Done = append(answer.Done, pick.GroupPick)
	}
	return answer
}

// auditLeft writes the view's row for each tick left. Each one changed has
// its own from the save that changed it.
func (s *Service) auditLeft(ctx context.Context, p auth.Principal, origin Origin, action string, answer GroupAnswer, payload map[string]any) {
	for _, pick := range answer.Refused {
		s.auditGroupRow(ctx, p, origin, action, pick.ActivityID, false, pick.Refusal, payload)
	}
}
