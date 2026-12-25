package projectmonitoring

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolplanning"
)

// Path is the page this package answers.
const Path = "/projects/monitoring"

// ErrNotAvailable is the page refused to the reader's role, which the
// existing feed answers as a page that is not there.
var ErrNotAvailable = pagegate.ErrNotAvailable

// Service builds Project Monitoring.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
}

// NewService wires the service to the database it reads.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now}
}

// Build answers path for p with the page's query. served is false for a
// path this package does not answer.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if path != Path {
		return nil, false, nil
	}
	doors, ok := rules.Doors[p.ActiveRole]
	if !ok || !doors.Page {
		return nil, true, ErrNotAvailable
	}
	page, err := s.build(ctx, p, doors, query)
	if err != nil {
		return nil, true, err
	}
	return page, true, nil
}

// view is what the template is given.
type view struct {
	l          lens
	doors      Doors
	fy, period string
	options    []string
	stage      string
	picks      map[string]string
	selected   string
	projects   []projectRow
	open       *projectRow
	workload   *screensv1.PageBlock
	// years are the fiscal years the page reads forward (planning_horizon);
	// held is every school allocation in view; query is the page's own.
	years []string
	held  []allocation
	query url.Values
	today time.Time
}

func (s *Service) build(ctx context.Context, p auth.Principal, doors Doors, query url.Values) (*screensv1.GetPageResponse, error) {
	now := s.now()
	options := schooldirectory.FYOptions(now)
	operational := schooldirectory.OperationalFY(now)
	v := view{query: query, today: schoolDay(now), doors: doors, fy: operational, options: options, picks: map[string]string{}}
	// _monitoring_fy: the year asked for, if the selector offers it.
	if asked := strings.TrimSpace(query.Get("fy")); in(options, asked) {
		v.fy = asked
	}
	if stage := strings.TrimSpace(query.Get("stage")); stage != "" {
		for _, f := range rules.StageFilters {
			if f[0] == stage {
				v.stage = stage
			}
		}
	}
	for _, f := range rules.RowFilters {
		if value := strings.TrimSpace(query.Get(f[0])); value != "" {
			v.picks[f[0]] = value
		}
	}
	v.l = lensFor(p)
	op, _ := strconv.Atoi(operational)
	years, err := schoolplanning.Horizon(ctx, s.db, p.Country, v.fy, op, options, now)
	if err != nil {
		return nil, err
	}
	v.years, v.period = years, horizonLabel(years)
	if v.workload, err = planningpage.WorkloadLine(ctx, s.db, p, v.fy); err != nil {
		return nil, err
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, err
	}
	projects, err := projectsFor(ctx, s.db, v.l, scope)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(projects))
	for i, pr := range projects {
		ids[i] = pr.ID
	}
	if v.held, err = allocations(ctx, s.db, ids, v.l.staffID); err != nil {
		return nil, err
	}
	if len(projects) > 0 {
		if v.projects, err = s.projectRows(ctx, v, projects, ids); err != nil {
			return nil, err
		}
	}
	return v.choose(strings.TrimSpace(query.Get("project")))
}

// lensFor is what this reader may see of a project.
func lensFor(p auth.Principal) lens {
	l := lens{
		whole:    in(rules.WholeProjectRoles, p.ActiveRole),
		controls: p.ActiveRole == rules.CoordinatorRole,
		role:     p.ActiveRole,
		staffID:  p.StaffProfileID,
	}
	for _, id := range []string{p.UserID, p.StaffProfileID} {
		if id != "" {
			l.mine = append(l.mine, id)
		}
	}
	return l
}

// choose picks the open tab: the project asked for, else the first.
func (v view) choose(asked string) (*screensv1.GetPageResponse, error) {
	for i := range v.projects {
		if v.projects[i].p.ID == asked {
			v.open = &v.projects[i]
		}
	}
	if v.open == nil && len(v.projects) > 0 {
		v.open = &v.projects[0]
	}
	if v.open != nil {
		v.selected = v.open.p.ID
	}
	return page(v), nil
}

func (s *Service) projectRows(ctx context.Context, v view, projects []project, ids []string) ([]projectRow, error) {
	l := v.l
	list, err := enrolments(ctx, s.db, l, ids)
	if err != nil {
		return nil, err
	}
	byProject := map[string][]enrolment{}
	schoolIDs, assigners := []string{}, []string{}
	codes := []string{}
	for _, pr := range projects {
		for _, c := range pr.targetList() {
			if c != "" && !in(codes, c) {
				codes = append(codes, c)
			}
		}
	}
	for _, e := range list {
		byProject[e.ProjectID] = append(byProject[e.ProjectID], e)
		if !in(schoolIDs, e.SchoolPK) {
			schoolIDs = append(schoolIDs, e.SchoolPK)
		}
		if e.AssignedBy != "" && !in(assigners, e.AssignedBy) {
			assigners = append(assigners, e.AssignedBy)
		}
	}
	work, err := readWork(ctx, s.db, ids, schoolIDs, v.years, s.now())
	if err != nil {
		return nil, err
	}
	sites, priced := map[string]siteWork{}, map[string]bool{}
	for _, pr := range projects {
		for _, e := range byProject[pr.ID] {
			site := work.at(e, pr)
			sites[e.ID] = site
			for _, c := range []string{e.Matched, e.SupportArea, site.impCode} {
				if isIntervention(c) && !in(codes, c) {
					codes = append(codes, c)
				}
			}
			if site.costed() {
				for _, id := range site.speaks.costOf {
					priced[id] = true
				}
			}
		}
	}
	if err := work.readCosts(ctx, s.db, keysOf(priced)); err != nil {
		return nil, err
	}
	readings, err := focusReadings(ctx, s.db, codes, schoolIDs)
	if err != nil {
		return nil, err
	}
	names, err := peopleNames(ctx, s.db, assigners)
	if err != nil {
		return nil, err
	}
	totals, err := enrolledTotals(ctx, s.db, l, ids, schoolIDs)
	if err != nil {
		return nil, err
	}
	readsWhole := l.whole || l.controls
	counts, err := activityTotals(ctx, s.db, readsWhole, ids, schoolIDs, v.years)
	if err != nil {
		return nil, err
	}
	mayWithdraw := l.controls || in(rules.WithdrawAnySchoolRoles, l.role) || !l.whole
	out := []projectRow{}
	for _, pr := range projects {
		mine := byProject[pr.ID]
		if !readsWhole && len(mine) == 0 {
			continue
		}
		row := projectRow{p: pr, mine: len(mine), schools: len(mine), totals: counts[pr.ID],
			capacity: capacityLine(v.held, pr.ID, l.staffID, readsWhole)}
		if n, ok := totals[pr.ID]; ok {
			row.schools = n
		}
		for _, e := range mine {
			r := schoolRowOf(e, pr, sites[e.ID], names, readings)
			r.Cost, r.Overdue = work.costAt(r.site), r.site.overdue(work.today)
			if mayWithdraw {
				r.LeaveURL = "/projects/capacity/withdraw?enrolment=" + e.ID
			}
			if l.controls && in(rules.OpenStatuses, pr.Status) {
				r.ScheduleURL = "/planning/schedule-modal?school_id=" + url.QueryEscape(e.SchoolPK) + "&project_id=" + url.QueryEscape(pr.ID)
				r.PartnerURL = "/projects/planning/bulk-partner?assignments=" + url.QueryEscape(e.ID)
			}
			row.everyone = append(row.everyone, r)
			if r.matches(v.stage, v.picks) {
				row.rows = append(row.rows, r)
			}
		}
		cohort := mine
		if readsWhole {
			if cohort, err = allEnrolments(ctx, s.db, pr.ID); err != nil {
				return nil, err
			}
		}
		row.impact = projectImpact(cohort)
		out = append(out, row)
	}
	return out, nil
}

// enrolledTotals is _activity_totals' enrolled_total: each project's current
// enrolments, bounded by the reader's schools unless they read whole.
func enrolledTotals(ctx context.Context, q schooldirectory.Querier, l lens, ids, schoolIDs []string) (map[string]int, error) {
	out := map[string]int{}
	whole := l.whole || l.controls
	if !whole && len(schoolIDs) == 0 {
		return out, nil
	}
	sql := `
SELECT a.project_id, COUNT(a.id) FROM project_school_assignment a INNER JOIN school s ON a.school_id = s.id
WHERE s.deleted_at IS NULL AND s.operational_status = ANY($1) AND a.project_id = ANY($2)`
	args := []any{rules.OperatingStatuses, ids}
	if !whole {
		sql += ` AND a.school_id = ANY($3)`
		args = append(args, schoolIDs)
	}
	rows, err := q.Query(ctx, sql+` GROUP BY a.project_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("projectmonitoring: counting the enrolments: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("projectmonitoring: counting the enrolments: %w", err)
		}
		out[id] = n
	}
	return out, rows.Err()
}

// horizonLabel is fy_policy.horizon_label.
func horizonLabel(years []string) string {
	switch len(years) {
	case 0:
		return ""
	case 1:
		return "FY " + years[0]
	}
	low, high := years[0], years[0]
	for _, y := range years {
		if y < low {
			low = y
		}
		if y > high {
			high = y
		}
	}
	return "FY " + low + "–" + high
}
