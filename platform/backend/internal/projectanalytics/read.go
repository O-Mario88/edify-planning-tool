package projectanalytics

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusteroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectplanning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// filters is the query as get_analytics cleans it.
type filters struct{ fy, region, district, project, partner, intervention, status, search string }

type option struct{ id, name string }

type school struct {
	id, name, code, district, country string
	enrolment                         int
}

type act struct {
	id, project, school, partner, status, evidence, ia, focus string
	attended                                                  []string
	planned                                                   *time.Time
	dated                                                     bool // it has a planned or a scheduled day
	teachers, leaders, moved                                  int
	costMissing                                               bool
	budget                                                    int64
}

func (a act) delivered() bool { return slices.Contains(rules.DeliveredStatuses, a.status) }

// supported is _supported_school_ids: the schools an activity may influence,
// capped to its project's own.
func (a act) supported(assigned map[string]bool) []string {
	out := []string{}
	for _, id := range append([]string{a.school}, a.attended...) {
		if id != "" && assigned[id] && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// reading is one confirmed score, by the time it was taken.
type reading struct {
	at    time.Time
	score float64
}

type data struct {
	f                  filters
	fyOptions          []string
	projects           []projectplanning.Project // in scope, by name
	declared           map[string]string         // project → its own intervention
	districts          []option
	partners           []option
	partnerNames       map[string]string
	assigned           map[string]map[string]bool // project → schools, under the filters
	schools            map[string]school
	acts               []act
	past               map[string][]act // year → delivered work, for the overview
	readings           map[[2]string][]reading
	book               clusteroversight.RuleBook
	included           []projectplanning.Project
	confirmedSSASchool map[string]int
}

func dbErr(what string, err error) error {
	return fmt.Errorf("projectanalytics: reading %s: %w", what, err)
}

func collect[T any](ctx context.Context, q schooldirectory.Querier, what string, scan func(pgx.Rows) (T, error), sql string, args ...any) ([]T, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, dbErr(what, err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, dbErr(what, err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, dbErr(what, err)
	}
	return out, nil
}

func scanString(rows pgx.Rows) (string, error) { var s string; return s, rows.Scan(&s) }
func scanOption(rows pgx.Rows) (option, error) { var o option; return o, rows.Scan(&o.id, &o.name) }

func clean(value string, allowed func(string) bool, fallback string) string {
	value = strings.TrimSpace(value)
	if value != "" && allowed(value) {
		return value
	}
	return fallback
}

func likeEscape(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s) + "%"
}

// yearRange is get_fy_date_range: the year's first moment and the next's.
func yearRange(fy int) (time.Time, time.Time) {
	return time.Date(fy-1, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(fy, 10, 1, 0, 0, 0, 0, time.UTC)
}

var actColumns = `a.id, a.project_id, COALESCE(a.school_id, ''), COALESCE(a.assigned_partner_id, ''), a.status, a.evidence_status,
  a.ia_verification_status, COALESCE(a.focus_intervention, ''), a.attended_school_ids, a.planned_date,
  COALESCE(a.teachers_attended, 0), COALESCE(a.leaders_attended, 0), COALESCE(a.reschedule_count, 0), a.cost_missing,
  COALESCE((SELECT SUM(l.amount) FROM activity_schedule_cost_line l WHERE l.activity_id = a.id), 0)::bigint, ` + workcount.Dated("a")

func scanAct(rows pgx.Rows) (act, error) {
	var a act
	err := rows.Scan(&a.id, &a.project, &a.school, &a.partner, &a.status, &a.evidence, &a.ia, &a.focus, &a.attended,
		&a.planned, &a.teachers, &a.leaders, &a.moved, &a.costMissing, &a.budget, &a.dated)
	return a, err
}

// read gathers what get_analytics reads for the reader's projects.
func read(ctx context.Context, q schooldirectory.Querier, list []projectplanning.Project, query url.Values, now time.Time) (*data, error) {
	d := &data{projects: list, fyOptions: schooldirectory.FYOptions(now), declared: map[string]string{},
		partnerNames: map[string]string{}, assigned: map[string]map[string]bool{}, schools: map[string]school{},
		past: map[string][]act{}, readings: map[[2]string][]reading{}, confirmedSSASchool: map[string]int{}}
	d.f = filters{
		fy:       clean(query.Get("fy"), func(v string) bool { return slices.Contains(d.fyOptions, v) }, schooldirectory.OperationalFY(now)),
		region:   strings.TrimSpace(query.Get("region")),
		district: strings.TrimSpace(query.Get("district")),
		project:  strings.TrimSpace(query.Get("project")),
		partner:  strings.TrimSpace(query.Get("partner")),
		intervention: clean(query.Get("intervention"), func(v string) bool {
			return slices.ContainsFunc(rules.Interventions, func(i [3]string) bool { return i[0] == v })
		}, ""),
		status: clean(query.Get("impact_status"), func(v string) bool { return rules.StatusFilters[v] != nil }, ""),
		search: strings.TrimSpace(query.Get("q")),
	}
	ids := make([]string, len(list))
	for i, p := range list {
		ids[i] = p.ID
	}
	if !slices.Contains(ids, d.f.project) {
		d.f.project = ""
	}
	rows, err := collect(ctx, q, "the projects' interventions", scanOption,
		`SELECT id, COALESCE(intervention, '') FROM project WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		d.declared[r.id] = r.name
	}
	if d.districts, err = collect(ctx, q, "the districts", scanOption, `
SELECT d.id, d.name FROM district d WHERE EXISTS (SELECT 1 FROM project_school_assignment psa JOIN school s ON s.id = psa.school_id
  WHERE s.district_id = d.id AND psa.project_id = ANY($1)) AND ($2 = '' OR d.region_id = $2) ORDER BY d.name`, ids, d.f.region); err != nil {
		return nil, err
	}
	const inYear = `a.deleted_at IS NULL AND a.project_id = ANY($1) AND (a.fy = $2 OR a.fiscal_year = $2)`
	if d.partners, err = collect(ctx, q, "the partners", scanOption, `
SELECT p.id, p.name FROM partner p WHERE p.id IN (SELECT a.assigned_partner_id FROM activity a WHERE `+inYear+`) ORDER BY p.name`, ids, d.f.fy); err != nil {
		return nil, err
	}
	for _, p := range d.partners {
		d.partnerNames[p.id] = p.name
	}
	if _, ok := d.partnerNames[d.f.partner]; !ok {
		d.f.partner = ""
	}

	// The assignments under the place and project filters, with their schools.
	type enrolment struct {
		project string
		school  school
	}
	enrolments, err := collect(ctx, q, "the projects' schools", func(rows pgx.Rows) (enrolment, error) {
		var e enrolment
		err := rows.Scan(&e.project, &e.school.id, &e.school.name, &e.school.code, &e.school.district, &e.school.country, &e.school.enrolment)
		return e, err
	}, `
SELECT psa.project_id, s.id, s.name, COALESCE(s.school_id, ''), COALESCE(s.district_id, ''), COALESCE(r.country, ''), COALESCE(s.enrollment, 0)
FROM project_school_assignment psa JOIN school s ON s.id = psa.school_id LEFT JOIN region r ON r.id = s.region_id
WHERE psa.project_id = ANY($1) AND ($2 = '' OR s.region_id = $2) AND ($3 = '' OR s.district_id = $3) AND ($4 = '' OR psa.project_id = $4)`,
		ids, d.f.region, d.f.district, d.f.project)
	if err != nil {
		return nil, err
	}
	for _, e := range enrolments {
		if d.assigned[e.project] == nil {
			d.assigned[e.project] = map[string]bool{}
		}
		d.assigned[e.project][e.school.id] = true
		d.schools[e.school.id] = e.school
	}
	candidates := map[string]bool{}
	for id := range d.assigned {
		candidates[id] = true
	}
	keep := func(what, sql string, args ...any) error {
		found, err := collect(ctx, q, what, scanString, sql, args...)
		if err != nil {
			return err
		}
		for id := range candidates {
			if !slices.Contains(found, id) {
				delete(candidates, id)
			}
		}
		return nil
	}
	if d.f.partner != "" {
		if err := keep("the partner's projects", `SELECT DISTINCT a.project_id FROM activity a WHERE `+inYear+` AND a.assigned_partner_id = $3`, ids, d.f.fy, d.f.partner); err != nil {
			return nil, err
		}
	}
	if d.f.intervention != "" {
		if err := keep("the intervention's projects", `
SELECT a.project_id FROM activity a WHERE `+inYear+` AND a.focus_intervention = $3
UNION SELECT id FROM project WHERE id = ANY($1) AND intervention = $3`, ids, d.f.fy, d.f.intervention); err != nil {
			return nil, err
		}
	}
	if d.f.search != "" {
		if err := keep("the projects searched for", `
SELECT psa.project_id FROM project_school_assignment psa JOIN project pr ON pr.id = psa.project_id
JOIN school s ON s.id = psa.school_id LEFT JOIN district di ON di.id = s.district_id
WHERE psa.project_id = ANY($1) AND (UPPER(pr.name) LIKE UPPER($3) OR UPPER(s.name) LIKE UPPER($3)
  OR UPPER(s.school_id) LIKE UPPER($3) OR UPPER(di.name) LIKE UPPER($3))
UNION SELECT a.project_id FROM activity a JOIN partner p ON p.id = a.assigned_partner_id
WHERE `+inYear+` AND UPPER(p.name) LIKE UPPER($3)`, ids, d.f.fy, likeEscape(d.f.search)); err != nil {
			return nil, err
		}
	}
	included := []string{}
	for _, p := range list {
		if candidates[p.ID] {
			d.included = append(d.included, p)
			included = append(included, p.ID)
		}
	}

	all, err := collect(ctx, q, "the project work", scanAct, `
SELECT `+actColumns+` FROM activity a WHERE `+inYear+` AND a.status NOT IN ('cancelled', 'rejected', 'deferred')
ORDER BY a.planned_date, a.created_at, a.id`, included, d.f.fy)
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if (d.f.partner == "" || a.partner == d.f.partner) && len(a.supported(d.assigned[a.project])) > 0 {
			d.acts = append(d.acts, a)
		}
	}

	// The overview's years: delivered work of each, whoever delivered it.
	year, _ := strconv.Atoi(d.f.fy)
	for y := max(2025, year-3); y <= year; y++ {
		fy := strconv.Itoa(y)
		if d.past[fy], err = collect(ctx, q, "the earlier years' work", scanAct, `
SELECT `+actColumns+` FROM activity a WHERE `+inYear+` AND a.status = ANY($3) ORDER BY a.id`, included, fy, rules.DeliveredStatuses); err != nil {
			return nil, err
		}
	}
	return d, d.readSSA(ctx, q, year)
}

// readSSA is the confirmed scores the comparisons draw on, every published
// change rule, and the year's confirmed records a school.
func (d *data) readSSA(ctx context.Context, q schooldirectory.Querier, year int) error {
	schools := make([]string, 0, len(d.schools))
	for id := range d.schools {
		schools = append(schools, id)
	}
	slices.Sort(schools)
	_, end := yearRange(year)
	type score struct {
		school, intervention string
		r                    reading
	}
	scores, err := collect(ctx, q, "the confirmed SSA scores", func(rows pgx.Rows) (score, error) {
		var s score
		err := rows.Scan(&s.school, &s.intervention, &s.r.score, &s.r.at)
		return s, err
	}, `
SELECT r.school_id, sc.intervention, sc.score::float8, r.date_of_ssa FROM ssa_score sc JOIN ssa_record r ON r.id = sc.ssa_record_id
WHERE r.school_id = ANY($1) AND r.verification_status = 'confirmed' AND r.deleted_at IS NULL AND r.date_of_ssa < $2
ORDER BY r.date_of_ssa, r.id`, schools, end)
	if err != nil {
		return err
	}
	for _, s := range scores {
		key := [2]string{s.school, s.intervention}
		d.readings[key] = append(d.readings[key], s.r)
	}
	published, err := collect(ctx, q, "the change rules", func(rows pgx.Rows) (clusteroversight.ChangeRule, error) {
		var r clusteroversight.ChangeRule
		err := rows.Scan(&r.Intervention, &r.Country, &r.Direction, &r.Threshold)
		return r, err
	}, `
SELECT m.intervention, COALESCE(m.country, ''), COALESCE(m.expected_direction, ''), m.min_meaningful_change::float8
FROM activity_intervention_mapping m WHERE m.active AND m.intervention IS NOT NULL AND m.status = $1
ORDER BY m.effective_from DESC, m.version DESC, m.updated_at DESC`, rules.PublishedMappingStatus)
	if err != nil {
		return err
	}
	d.book = clusteroversight.NewRuleBook(published)
	confirmed, err := collect(ctx, q, "the year's confirmed SSA records", scanString, `
SELECT school_id FROM ssa_record WHERE school_id = ANY($1) AND fy = $2 AND verification_status = 'confirmed' AND deleted_at IS NULL`, schools, d.f.fy)
	if err != nil {
		return err
	}
	for _, id := range confirmed {
		d.confirmedSSASchool[id]++
	}
	return nil
}

func round(x float64, digits int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', digits, 64), 64)
	return v
}

func whole(x float64) int { return int(math.RoundToEven(x)) }
