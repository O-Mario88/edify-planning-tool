package myplan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Reminded is one piece of a team's work a Programme Lead may remind its
// officer about, with the words the reminder uses.
type Reminded struct {
	ID, TypeLabel, Where string
	// Owner is who answers for it (a staff profile or a user).
	Owner string
	Day   *time.Time
}

const remindColumns = `SELECT a.id, COALESCE(a.activity_type, ''), COALESCE(NULLIF(s.name, ''), NULLIF(c.name, ''), 'your assigned area'),
  COALESCE(NULLIF(a.responsible_staff_id, ''), a.monitored_by_staff_id, ''), COALESCE(a.planned_date, ` + localDay + `)
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster c ON c.id = a.cluster_id
WHERE a.id = $5 AND a.deleted_at IS NULL AND `

func reminded(ctx context.Context, db schooldirectory.Querier, sql string, args ...any) (*Reminded, error) {
	var r Reminded
	err := db.QueryRow(ctx, remindColumns+sql, args...).Scan(&r.ID, &r.TypeLabel, &r.Where, &r.Owner, &r.Day)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("myplan: the work to remind of: %w", err)
	}
	r.TypeLabel = TypeLabel(r.TypeLabel)
	return &r, nil
}

// TeamPastDue is team_past_due_activity: a team's own live work past its
// day, nil for any other.
func TeamPastDue(ctx context.Context, db schooldirectory.Querier, team []string, id string, today time.Time) (*Reminded, error) {
	return reminded(ctx, db, `NOT COALESCE(a.status = ANY($4), false) AND `+pastWhere+` AND `+staffPlanWhere,
		team, today.Format(time.DateOnly), rules.Plan.PartnerOnlyStatuses, rules.PastDue.TerminalStatuses, id)
}

// TeamWeekWork is team_week_activity: work an officer delivers themselves,
// not completed, due by the end of this week; nil for any other.
func TeamWeekWork(ctx context.Context, db schooldirectory.Querier, team []string, id string, today time.Time) (*Reminded, error) {
	settled := append(append(append(append([]string{}, rules.Plan.CompletedWorkStatuses...), rules.Week.WithIAStatuses...),
		rules.Week.AwaitingLeadStatuses...), rules.Week.ReleasedStatuses...)
	nextWeek := ResolveWeek("", today).AddDate(0, 0, 7)
	return reminded(ctx, db, `a.responsible_staff_id = ANY($1) AND a.delivery_type IS DISTINCT FROM $3
AND NOT COALESCE(a.status = ANY($4), false) AND (a.planned_date < $2 OR (a.planned_date IS NULL AND `+localDay+` < $2))`,
		team, nextWeek.Format(time.DateOnly), "partner", settled, id)
}

// Late is staff work whose day passed between since and today and that is
// still live: what its owner is told of the morning after.
func Late(ctx context.Context, db schooldirectory.Querier, since, today time.Time) ([]Reminded, error) {
	rows, err := db.Query(ctx, `SELECT a.id, COALESCE(NULLIF(a.activity_name_snapshot, ''), a.activity_type, ''),
  COALESCE(NULLIF(s.name, ''), NULLIF(c.name, ''), ''), COALESCE(NULLIF(sp.user_id, ''), a.responsible_staff_id), a.planned_date
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster c ON c.id = a.cluster_id
  LEFT JOIN staff_profile sp ON sp.id = a.responsible_staff_id AND sp.deleted_at IS NULL
WHERE a.deleted_at IS NULL AND COALESCE(a.responsible_staff_id, '') <> '' AND a.delivery_type IS DISTINCT FROM 'partner'
  AND COALESCE(a.end_date, a.planned_date) >= $1 AND COALESCE(a.end_date, a.planned_date) < $2
  AND NOT COALESCE(a.status = ANY($3), false) AND NOT COALESCE(a.status = ANY($4), false)
ORDER BY a.planned_date, a.id`, since.Format(time.DateOnly), today.Format(time.DateOnly),
		rules.Plan.PartnerOnlyStatuses, rules.PastDue.TerminalStatuses)
	if err != nil {
		return nil, fmt.Errorf("myplan: reading late work: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Reminded, error) {
		var r Reminded
		err := row.Scan(&r.ID, &r.TypeLabel, &r.Where, &r.Owner, &r.Day)
		r.TypeLabel = TypeLabel(r.TypeLabel)
		return r, err
	})
}
