package projectprofile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// project is the record.
type project struct {
	id, name, code, category, status, focus, manager string
	intervention                                     string
	stored                                           []string // target_interventions
	startFY, endFY                                   string
	ceiling                                          *int64
	decidedAt                                        *time.Time
	decidedBy, decision                              string
}

// targets is target_intervention_list.
func (p project) targets() []string {
	if p.intervention != "" && !slices.Contains(p.stored, p.intervention) {
		return append(slices.Clone(p.stored), p.intervention)
	}
	return p.stored
}

func readProject(ctx context.Context, db schooldirectory.Querier, id string) (project, error) {
	pr := project{id: id}
	err := db.QueryRow(ctx, `SELECT name, COALESCE(code, ''), category, status, school_focus, COALESCE(manager_staff_id, ''),
  COALESCE(intervention, ''), COALESCE(target_interventions, '[]'::jsonb), COALESCE(measurement_start_fy, ''),
  COALESCE(measurement_end_fy, ''), budget_ceiling_ugx, status_changed_at, COALESCE(status_changed_by, ''), COALESCE(status_reason, '')
FROM project WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&pr.name, &pr.code, &pr.category, &pr.status, &pr.focus, &pr.manager,
		&pr.intervention, &pr.stored, &pr.startFY, &pr.endFY, &pr.ceiling, &pr.decidedAt, &pr.decidedBy, &pr.decision)
	if errors.Is(err, pgx.ErrNoRows) {
		return pr, projectcapacity.ErrNoProject
	}
	if err != nil {
		return pr, fmt.Errorf("projectprofile: reading the project: %w", err)
	}
	return pr, nil
}

// delivery is the figures of the project's own work.
type delivery struct {
	total, closed, filed int
	planned              int64
	decider              string
}

func readDelivery(ctx context.Context, db schooldirectory.Querier, pr project) (delivery, error) {
	var d delivery
	err := db.QueryRow(ctx, `SELECT
  (SELECT count(*) FROM activity WHERE project_id = $1 AND deleted_at IS NULL AND `+workcount.Planned("")+`),
  (SELECT count(*) FROM activity WHERE project_id = $1 AND deleted_at IS NULL AND status = 'closed'),
  (SELECT count(*) FROM activity WHERE project_id = $1 AND deleted_at IS NULL),
  (SELECT COALESCE(sum(l.amount), 0)::bigint FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
    WHERE a.project_id = $1 AND a.deleted_at IS NULL AND `+workcount.Standing("a")+`),
  COALESCE((SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $2 AND sp.deleted_at IS NULL),
           (SELECT name FROM "user" WHERE id = $2), '')`, pr.id, pr.decidedBy).Scan(&d.total, &d.closed, &d.filed, &d.planned, &d.decider)
	if err != nil {
		return d, fmt.Errorf("projectprofile: reading the project's delivery: %w", err)
	}
	return d, nil
}

// school is one row of portfolio_rows.
type school struct {
	projectcapacity.Enrolment
	code, name, district, owner, addedBy string
	added                                time.Time
	eligibility, band                    string
	score                                *float64
	kind, cluster                        string
	planned, delivered                   int
	visit                                schooldirectory.VisitStatus
	training, partner                    string
	leaving                              projectcapacity.Leaving
}

// planning is the row's planning_status.
func (s school) planning() string {
	if s.planned == 0 {
		return "No project activity planned"
	}
	return fmt.Sprintf("%d planned · %d delivered", s.planned, s.delivered)
}

// ssa is the baseline the enrolment is measured from.
func (s school) ssa() string {
	if s.score == nil {
		return "Not captured"
	}
	out := strings.TrimSuffix(allocations.FloatFormatFloat(*s.score, 1), ".0")
	if s.band != "" {
		out += " · " + s.band
	}
	return out
}

// current is current_enrolments: enrolment a's school s is operating.
const current = `s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened')`

// readSchools is portfolio_rows: the schools in the project today, by name.
func readSchools(ctx context.Context, db schooldirectory.Querier, projectID, fy string) ([]school, error) {
	rows, err := db.Query(ctx, `SELECT a.id, a.school_id, COALESCE(a.assigned_staff_id, ''), COALESCE(a.assigned_by, ''),
  COALESCE(s.school_id, ''), s.name, COALESCE(d.name, ''),
  COALESCE(NULLIF((SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = s.account_owner_id AND sp.deleted_at IS NULL), ''),
           NULLIF(s.account_owner_name_raw, ''), 'Unassigned'),
  COALESCE(NULLIF((SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = a.assigned_by AND sp.deleted_at IS NULL), ''),
           (SELECT u.name FROM "user" u WHERE u.id = a.assigned_by), '—'),
  a.created_at, COALESCE(NULLIF(a.matched_intervention, ''), NULLIF(a.assignment_reason, ''), 'Recorded without an SSA match'),
  a.baseline_score, COALESCE(a.baseline_band, ''), COALESCE(s.school_type, ''), COALESCE(s.cluster_id, ''),
  (SELECT count(*) FROM activity v WHERE v.project_id = a.project_id AND v.school_id = a.school_id AND v.deleted_at IS NULL
     AND v.status NOT IN ('cancelled', 'rejected', 'not_planned', 'deferred')),
  (SELECT count(*) FROM activity v WHERE v.project_id = a.project_id AND v.school_id = a.school_id AND v.deleted_at IS NULL
     AND v.status IN ('ia_verified', 'accountant_confirmed', 'completed', 'closed')),
  COALESCE((SELECT p.name || '|' || h.status FROM partner_assignment h JOIN partner p ON p.id = h.partner_id
     WHERE h.project_id = a.project_id AND h.school_id = a.school_id
       AND NOT (h.status IN ('returned', 'cancelled') OR (h.status = 'returned_to_staff' AND h.resolved_at IS NOT NULL))
     ORDER BY h.created_at DESC LIMIT 1), '')
FROM project_school_assignment a JOIN school s ON s.id = a.school_id LEFT JOIN district d ON d.id = s.district_id
WHERE a.project_id = $1 AND `+current+` ORDER BY s.name, a.id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("projectprofile: reading the schools: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (school, error) {
		var sc school
		err := row.Scan(&sc.ID, &sc.SchoolID, &sc.AssignedStaff, &sc.AssignedBy, &sc.code, &sc.name, &sc.district, &sc.owner, &sc.addedBy,
			&sc.added, &sc.eligibility, &sc.score, &sc.band, &sc.kind, &sc.cluster, &sc.planned, &sc.delivered, &sc.partner)
		return sc, err
	})
	if err != nil {
		return nil, fmt.Errorf("projectprofile: reading a school: %w", err)
	}
	if len(out) == 0 {
		return out, nil
	}
	ids, refs := make([]string, len(out)), make([]schooldirectory.SchoolRef, len(out))
	for i, sc := range out {
		ids[i], refs[i] = sc.SchoolID, schooldirectory.SchoolRef{ID: sc.SchoolID, SchoolType: sc.kind, ClusterID: sc.cluster}
	}
	visits, err := schooldirectory.VisitStatusesOf(ctx, db, ids, fy)
	if err != nil {
		return nil, err
	}
	training, err := schooldirectory.CoveragesOf(ctx, db, refs, fy)
	if err != nil {
		return nil, err
	}
	for i := range out {
		sc := &out[i]
		sc.visit, sc.training = visits[sc.SchoolID], training[sc.SchoolID].Label
		sc.partner = partnerStatus(sc.partner)
	}
	return out, nil
}

// partnerStatus is the partner holding the school's project work and where
// the hand-over stands, from "name|status".
func partnerStatus(held string) string {
	at := strings.LastIndex(held, "|")
	if at < 0 {
		return "Not assigned"
	}
	return held[:at] + " · " + title(strings.ReplaceAll(held[at+1:], "_", " "))
}

func enrolments(list []school) []projectcapacity.Enrolment {
	out := make([]projectcapacity.Enrolment, len(list))
	for i, sc := range list {
		out[i] = sc.Enrolment
	}
	return out
}

// priority is a staff member the project is assigned to.
type priority struct {
	staffID, name, role, responsibility string
	due                                 *time.Time
}

func readPriorities(ctx context.Context, db schooldirectory.Querier, projectID string) ([]priority, error) {
	rows, err := db.Query(ctx, `SELECT a.staff_id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), a.responsibility, a.due_date
FROM project_staff_assignment a JOIN staff_profile sp ON sp.id = a.staff_id JOIN "user" u ON u.id = sp.user_id
WHERE a.project_id = $1 AND a.is_active ORDER BY u.name, a.fy, a.id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("projectprofile: reading the staff priorities: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (priority, error) {
		var p priority
		err := row.Scan(&p.staffID, &p.name, &p.role, &p.responsibility, &p.due)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("projectprofile: reading a staff priority: %w", err)
	}
	return out, nil
}

type person struct {
	id, name, role string
	roles          []string
}

// activeStaff is every live staff record behind an active account, by name.
func activeStaff(ctx context.Context, db schooldirectory.Querier) ([]person, error) {
	rows, err := db.Query(ctx, `SELECT sp.id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), u.roles FROM staff_profile sp
JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL AND u.status = 'active' AND u.deleted_at IS NULL ORDER BY u.name, sp.id`)
	if err != nil {
		return nil, fmt.Errorf("projectprofile: reading the staff: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (person, error) {
		var p person
		err := row.Scan(&p.id, &p.name, &p.role, &p.roles)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("projectprofile: reading a staff member: %w", err)
	}
	return out, nil
}

// partners is _project_partner_choices: who may take new work, and any the
// project already lists; and which it lists.
func partners(ctx context.Context, db schooldirectory.Querier, projectID string) (offered [][2]string, chosen []string, err error) {
	rows, err := db.Query(ctx, `SELECT p.id, p.name, l.partner_id IS NOT NULL FROM partner p
LEFT JOIN project_partner_assignment l ON l.partner_id = p.id AND l.project_id = $1
WHERE p.deleted_at IS NULL AND (l.partner_id IS NOT NULL OR (p.active_status AND p.partner_role IS DISTINCT FROM 'loan'
  AND p.id NOT IN (SELECT partner_id FROM partner_hold WHERE lifted_at IS NULL)))
ORDER BY lower(p.name), p.id`, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("projectprofile: reading the partners: %w", err)
	}
	var id, name string
	var listed bool
	if _, err := pgx.ForEachRow(rows, []any{&id, &name, &listed}, func() error {
		offered = append(offered, [2]string{id, name})
		if listed {
			chosen = append(chosen, id)
		}
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("projectprofile: reading a partner: %w", err)
	}
	return offered, chosen, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func count(n int) string { return strconv.Itoa(n) }
