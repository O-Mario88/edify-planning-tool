package perfconversation

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// WindowLabel is how a conversation's window is named.
func WindowLabel(window string) string { return rules.WindowLabels[window] }

// IsRating is whether value is one of the ratings.
func IsRating(value string) bool {
	for _, r := range rules.Ratings {
		if r[0] == value {
			return true
		}
	}
	return false
}

// Ratings are the ratings, best first, as value and name.
func Ratings() [][2]string { return rules.Ratings }

// SubjectOf is the person a review is about.
func SubjectOf(ctx context.Context, db schooldirectory.Querier, reviewID string) (Subject, error) {
	var s Subject
	err := db.QueryRow(ctx, `
SELECT sp.id, COALESCE(sp.user_id, ''), COALESCE(u.active_role, ''), COALESCE(sp.country, ''), COALESCE(r.fy, '')
FROM hr_performance_review r JOIN staff_profile sp ON sp.id = r.staff_id LEFT JOIN "user" u ON u.id = sp.user_id WHERE r.id = $1`, reviewID).
		Scan(&s.ID, &s.UserID, &s.Role, &s.Country, &s.FY)
	if err != nil {
		return s, fmt.Errorf("perfconversation: reading whose review it is: %w", err)
	}
	return s, nil
}

func (s Subject) contract(ctx context.Context, db schooldirectory.Querier, now time.Time) (allocations.Contract, error) {
	local := now.In(zone)
	return allocations.Read(ctx, db, auth.Principal{Account: auth.Account{UserID: s.UserID, ActiveRole: s.Role, StaffProfileID: s.ID}},
		s.FY, now, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC))
}

// Freeze is what take_snapshot keeps of a review: each priority's figures,
// the milestones allocated to the person with their periods, and the
// contract the conversation is held against.
func Freeze(ctx context.Context, db schooldirectory.Querier, reviewID string, now time.Time) (map[string]any, error) {
	who, err := SubjectOf(ctx, db, reviewID)
	if err != nil {
		return nil, err
	}
	type row struct {
		sequence, weight int
		outcome, layer   string
		key, target      *string
		number           *int
	}
	rows, err := db.Query(ctx, `
SELECT sequence, weight, outcome_statement, priority_layer, metric_key, target, target_number
FROM hr_performance_priority WHERE review_id = $1 ORDER BY sequence`, reviewID)
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the priorities: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.sequence, &x.weight, &x.outcome, &x.layer, &x.key, &x.target, &x.number)
	})
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the priorities: %w", err)
	}
	priorities := []any{}
	if len(list) > 0 {
		gauge, err := NewGauge(ctx, db, who)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			live, err := gauge.Live(ctx, Measure{Key: deref(x.key), Target: x.number})
			if err != nil {
				return nil, err
			}
			priorities = append(priorities, map[string]any{"sequence": x.sequence, "outcome": x.outcome, "layer": x.layer, "metric_key": x.key,
				"target": x.target, "target_number": x.number, "actual": live.Actual, "pct": live.Pct, "weight": x.weight})
		}
	}
	milestones, err := frozenMilestones(ctx, db, who)
	if err != nil {
		return nil, err
	}
	contract, err := who.contract(ctx, db, now)
	if err != nil {
		return nil, err
	}
	distributed := []any{}
	for _, r := range contract.Rows {
		target, _ := r.Target.Float64()
		actual, _ := r.Actual.Float64()
		distributed = append(distributed, map[string]any{"milestoneId": r.ID, "milestone": r.Title, "allocationIds": r.Allocations,
			"scope": contract.Scope, "target": target, "actual": actual, "pct": r.Pct, "unit": r.Unit, "weight": r.Weight})
	}
	return map[string]any{"priorities": priorities, "strategicMilestones": milestones, "distributedPriorities": distributed,
		"distributedAchievement": contract.Pct, "accountabilityScope": contract.Scope}, nil
}

func frozenMilestones(ctx context.Context, db schooldirectory.Querier, who Subject) ([]any, error) {
	rows, err := db.Query(ctx, `
SELECT a.id, sp.title, m.title, m.source_text, COALESCE(a.allocated_target, 0)::float8,
  COALESCE((SELECT jsonb_agg(jsonb_build_object('type', t.period_type, 'start', t.period_start, 'end', t.period_end, 'plan', t.planned_value::float8,
     'actual', t.actual_value::float8, 'pct', t.achievement_percentage::float8, 'source', t.actual_source) ORDER BY t.period_type, t.period_start)
    FROM hr_milestone_period_target t WHERE t.allocation_id = a.id), '[]')
FROM hr_milestone_allocation a JOIN hr_priority_milestone m ON m.id = a.milestone_id JOIN hr_strategic_priority sp ON sp.id = m.priority_id
WHERE a.employee_id = $1 AND a.status IN ('approved', 'active') AND NOT m.requires_definition AND sp.fy = $2 ORDER BY sp.sequence, m.id, a.id`, who.ID, who.FY)
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the allocated milestones: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (any, error) {
		var id, priority, title string
		var source *string
		var target float64
		var periods []any
		err := r.Scan(&id, &priority, &title, &source, &target, &periods)
		return map[string]any{"allocationId": id, "strategicPriority": priority, "milestone": title, "sourceText": source, "target": target, "periods": periods}, err
	})
	if err != nil {
		return nil, fmt.Errorf("perfconversation: reading the allocated milestones: %w", err)
	}
	if list == nil {
		list = []any{}
	}
	return list, nil
}

// Reflected is whether the employee has spoken since the window's figures
// were frozen (conversation_progress's reflection_saved): in a priority, a
// value or the review itself, by the time it was last stamped.
func Reflected(ctx context.Context, db schooldirectory.Querier, reviewID string, since *time.Time) (bool, error) {
	var said bool
	err := db.QueryRow(ctx, `
SELECT (btrim(COALESCE(r.employee_reflection, '')) <> ''
     OR EXISTS (SELECT 1 FROM hr_performance_priority p WHERE p.review_id = r.id AND (btrim(COALESCE(p.employee_reflection, '')) <> '' OR COALESCE(p.employee_rating, '') <> ''))
     OR EXISTS (SELECT 1 FROM hr_value_commitment v WHERE v.review_id = r.id AND COALESCE(v.employee_reflection, '') <> ''))
   AND (r.employee_reflection_at IS NULL OR $2::timestamptz IS NULL OR r.employee_reflection_at >= $2)
FROM hr_performance_review r WHERE r.id = $1`, reviewID, since).Scan(&said)
	if err != nil {
		return false, fmt.Errorf("perfconversation: reading whether the employee has spoken: %w", err)
	}
	return said, nil
}
