// Package reviewteam reads the people a reviewer reviews and where each
// conversation stands, for the reviewer's page and To-Dos alike.
package reviewteam

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Reviewee is one person a reviewer reviews, and who the rule says that
// reviewer is (nil when no link qualifies).
type Reviewee struct {
	StaffID  string
	Name     *string
	Reviewer *string
}

// TeamReview is one hr_performance_review row and where the open window's
// conversation on it stands (performance_engine.conversation_progress):
// whether the window's figures are frozen, its sign-off, whether the employee
// has spoken since, and how many of the priorities the manager has rated.
type TeamReview struct {
	ID, StaffID, Type, Stage, Status string
	Due, SignedOff                   *time.Time
	Frozen, Reflected                bool
	Priorities, Rated                int
}

// Reader is who reviews: their role and profile, the roles that role reviews
// (REVIEWER_ROLE_FOR read the other way) and the onboarding states of someone
// who can review.
type Reader struct {
	Role, StaffID          string
	Reviewable, LiveStates []string
}

// Team is performance_engine.team_review_rows' reading for the reader's own
// supervision links: the people whose role the reader's role reviews, their
// reviews of the year by due day, and the window HR has open ("none" when
// none is).
func Team(ctx context.Context, db schooldirectory.Querier, r Reader, fy string) (people []Reviewee, reviews []TeamReview, window string, err error) {
	if len(r.Reviewable) == 0 || r.StaffID == "" {
		return nil, nil, "none", nil
	}
	rows, err := db.Query(ctx, `SELECT sp.id, u.name, (SELECT ru.name FROM staff_supervisor_assignment l JOIN staff_profile rp ON rp.id = l.supervisor_id
    JOIN "user" ru ON ru.id = rp.user_id WHERE l.supervisee_id = sp.id AND ru.active_role = $3 AND ru.is_active AND ru.deleted_at IS NULL
      AND rp.onboarding_state = ANY($4) ORDER BY rp.id LIMIT 1)
FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
WHERE sp.id IN (SELECT supervisee_id FROM staff_supervisor_assignment WHERE supervisor_id = $1)
  AND u.active_role = ANY($2) AND sp.deleted_at IS NULL AND NOT (sp.id = $1) AND u.deleted_at IS NULL
ORDER BY u.name ASC`, r.StaffID, r.Reviewable, r.Role, r.LiveStates)
	if err != nil {
		return nil, nil, "", fmt.Errorf("reviewteam: reading the reviewer's people: %w", err)
	}
	people, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Reviewee, error) {
		var p Reviewee
		return p, row.Scan(&p.StaffID, &p.Name, &p.Reviewer)
	})
	if err != nil {
		return nil, nil, "", fmt.Errorf("reviewteam: reading the reviewer's people: %w", err)
	}
	if len(people) == 0 {
		return nil, nil, "none", nil
	}
	ids := make([]string, len(people))
	for i, p := range people {
		ids[i] = p.StaffID
	}
	if err := db.QueryRow(ctx, `SELECT COALESCE((SELECT active_window FROM hr_performance_cycle WHERE fy = $1 ORDER BY id ASC LIMIT 1), 'none')`,
		fy).Scan(&window); err != nil {
		return nil, nil, "", fmt.Errorf("reviewteam: reading the open window: %w", err)
	}
	window = cmp.Or(window, "none")
	rows, err = db.Query(ctx, `
SELECT r.id, r.staff_id, r.review_type, r.stage, r.status, r.due_date, w.id IS NOT NULL, w.signed_off_at,
  (btrim(COALESCE(r.employee_reflection, '')) <> '' OR COALESCE(p.spoke, false)
    OR EXISTS (SELECT 1 FROM hr_value_commitment v WHERE v.review_id = r.id AND COALESCE(v.employee_reflection, '') <> ''))
    AND (r.employee_reflection_at IS NULL OR w.taken_at IS NULL OR r.employee_reflection_at >= w.taken_at),
  COALESCE(p.n, 0), COALESCE(p.rated, 0)
FROM hr_performance_review r LEFT JOIN hr_performance_snapshot w ON w.review_id = r.id AND w."window" = $3
LEFT JOIN LATERAL (SELECT count(*) AS n,
    count(*) FILTER (WHERE (COALESCE(q.manager_rating, '') <> '' OR btrim(COALESCE(q.manager_assessment, '')) <> '')
      AND (w.taken_at IS NULL OR q.updated_at >= w.taken_at)) AS rated,
    bool_or(btrim(COALESCE(q.employee_reflection, '')) <> '' OR COALESCE(q.employee_rating, '') <> '') AS spoke
  FROM hr_performance_priority q WHERE q.review_id = r.id) p ON true
WHERE r.staff_id = ANY($1) AND r.fy = $2 ORDER BY r.due_date ASC, r.created_at ASC`, ids, fy, window)
	if err != nil {
		return nil, nil, "", fmt.Errorf("reviewteam: reading the team's reviews: %w", err)
	}
	reviews, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (TeamReview, error) {
		var v TeamReview
		return v, row.Scan(&v.ID, &v.StaffID, &v.Type, &v.Stage, &v.Status, &v.Due, &v.Frozen, &v.SignedOff, &v.Reflected, &v.Priorities, &v.Rated)
	})
	if err != nil {
		return nil, nil, "", fmt.Errorf("reviewteam: reading the team's reviews: %w", err)
	}
	return people, reviews, window, nil
}
