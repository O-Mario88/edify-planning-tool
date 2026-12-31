package exports

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/coreoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/decisionlog"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/escalations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// kind is one export: its title and what it lists. Every list is read
// through the scope of the page it belongs to, so a file never holds a
// record its reader could not open on that page: an officer's own schools, a
// Program Lead's team, a director's country.
type kind struct {
	title string
	rows  func(ctx context.Context, r reading) (table, error)
}

type table struct {
	headers []string
	rows    [][]workbook.Cell
	cut     bool // there were more rows than a file holds
}

// reading is one request for a list.
type reading struct {
	m       *Manager
	p       auth.Principal
	filters map[string]string
}

var kinds = map[string]kind{
	"school_directory": {"School Directory", func(ctx context.Context, r reading) (table, error) {
		query := url.Values{}
		for k, v := range r.filters {
			query.Set(k, v)
		}
		return cells(schooldirectory.NewService(r.m.pool, r.m.now).ExportRows(ctx, r.p, query))
	}},
	"country_map_schools": {"Schools on the map", func(ctx context.Context, r reading) (table, error) {
		return cells(schooldirectory.NewService(r.m.pool, r.m.now).ReachRows(ctx, r.p))
	}},
	"core_schools":     {"Core Schools", coreSchools},
	"clusters":         {"Clusters", clusters},
	"cluster_schools":  {"Schools by cluster", clusterSchools},
	"completed_visits": {"Completed work", completedWork},
	"ssa_records":      {"School Self-Assessments", assessments},
	"finance_weekly":   {"Advances", advances},
	"escalations":      {"Escalations", escalated},
	"leave_requests":   {"Personal Time Off", ownLeave},
	"debriefs":         {"Debriefs", debriefed},
	"decision_log":     {"Decision Log", decided},
}

func cells(headers []string, rows [][]workbook.Cell, err error) (table, error) {
	return table{headers: headers, rows: rows}, err
}

// statement is a query under construction, its values numbered as added.
type statement struct{ args []any }

func (s *statement) arg(v any) string {
	s.args = append(s.args, v)
	return fmt.Sprintf("$%d", len(s.args))
}

// reach is the schools (aliased s) the reader may read, a Program Lead's
// team's included, and their own country's only.
func (r reading) reach(ctx context.Context, s *statement) (string, error) {
	scope, err := schooldirectory.ResolveScope(ctx, r.m.pool, r.p, r.m.now())
	if err != nil {
		return "", err
	}
	where := schooldirectory.ReadScope(scope, s.arg)
	if r.p.Country != nil && r.p.ActiveRole != "Admin" && !country.IsRegional(r.p.ActiveRole) {
		where += " AND " + country.SchoolIn("s", s.arg([]string{r.p.Country.ID}))
	}
	return where, nil
}

// list runs the query for text columns. A list longer than the largest file
// is cut there, and the file says so.
func (r reading) list(ctx context.Context, s *statement, headers []string, sql string) (table, error) {
	rows, err := r.m.pool.Query(ctx, sql+fmt.Sprintf(" LIMIT %d", maxExportRows+1), s.args...)
	if err != nil {
		return table{}, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) ([]workbook.Cell, error) {
		values, err := row.Values()
		if err != nil {
			return nil, err
		}
		line := make([]workbook.Cell, len(values))
		for i, v := range values {
			switch v := v.(type) {
			case nil:
				line[i] = workbook.Text("")
			case int64:
				line[i] = workbook.Int(v)
			case int32:
				line[i] = workbook.Int(int64(v))
			case float64:
				line[i] = workbook.Number(v)
			default:
				line[i] = workbook.Text(fmt.Sprint(v))
			}
		}
		return line, nil
	})
	return cutAt(maxExportRows, table{headers: headers, rows: out}), err
}

// cutAt is the table with at most so many rows, marked when there were more.
func cutAt(most int, t table) table {
	if len(t.rows) > most {
		t.rows, t.cut = t.rows[:most], true
	}
	return t
}

const schoolPlaces = `
LEFT JOIN district d ON d.id = s.district_id
LEFT JOIN sub_region sr ON sr.id = COALESCE(s.sub_region_id, d.sub_region_id)
LEFT JOIN cluster c ON c.id = s.cluster_id AND c.deleted_at IS NULL`

func (r reading) district(s *statement) string {
	if v := r.filters["district"]; v != "" {
		d := s.arg(v)
		return ` AND (d.id = ` + d + ` OR lower(d.name) = lower(` + d + `))`
	}
	return ""
}

func coreSchools(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	scope, err := schooldirectory.ResolveScope(ctx, r.m.pool, r.p, r.m.now())
	if err != nil {
		return table{}, err
	}
	reach, err := coreoversight.Reach(ctx, r.m.pool, scope, &s.args)
	if err != nil {
		return table{}, err
	}
	year := ""
	if fy := r.filters["fy"]; fy != "" {
		year = ` AND r.fy = ` + s.arg(fy)
	}
	return r.list(ctx, s, []string{"School ID", "School", "District", "Sub-region", "Cluster", "School type", "Latest SSA score", "SSA year"}, `
SELECT s.school_id, s.name, d.name, sr.name, c.name, s.school_type, round(ssa.average_score::numeric, 2)::float8, ssa.fy
FROM school s`+schoolPlaces+`
LEFT JOIN LATERAL (SELECT r.average_score, r.fy FROM ssa_record r
  WHERE r.school_id = s.id AND r.deleted_at IS NULL AND r.verification_status = 'confirmed'`+year+`
  ORDER BY r.date_of_ssa DESC LIMIT 1) ssa ON true
WHERE s.deleted_at IS NULL AND s.operational_status IN ('active','reopened')
  AND lower(COALESCE(s.school_type, '')) IN ('core','core_trained','core_graduate','champion')
  AND (`+reach+`)`+r.district(s)+` ORDER BY s.name, s.id`)
}

func clusters(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	reach, err := r.reach(ctx, s)
	if err != nil {
		return table{}, err
	}
	return r.list(ctx, s, []string{"Cluster ID", "Cluster", "District", "Sub-region", "Schools"}, `
SELECT c.id, c.name, cd.name, csr.name, count(s.id)
FROM cluster c JOIN school s ON s.cluster_id = c.id
LEFT JOIN district cd ON cd.id = c.district_id LEFT JOIN sub_region csr ON csr.id = cd.sub_region_id
WHERE c.deleted_at IS NULL AND (`+reach+`)
GROUP BY c.id, c.name, cd.name, csr.name ORDER BY c.name, c.id`)
}

func clusterSchools(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	reach, err := r.reach(ctx, s)
	if err != nil {
		return table{}, err
	}
	one := ""
	if id := r.filters["cluster_id"]; id != "" {
		one = ` AND c.id = ` + s.arg(id)
	}
	return r.list(ctx, s, []string{"Cluster", "School ID", "School", "District", "School type"}, `
SELECT c.name, s.school_id, s.name, d.name, s.school_type
FROM school s`+schoolPlaces+`
WHERE c.id IS NOT NULL AND (`+reach+`)`+one+` ORDER BY c.name, s.name, s.id`)
}

func completedWork(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	reach, err := r.reach(ctx, s)
	if err != nil {
		return table{}, err
	}
	year := ""
	if fy := r.filters["fy"]; fy != "" {
		year = ` AND a.fy = ` + s.arg(fy)
	}
	return r.list(ctx, s, []string{"Activity ID", "School ID", "School", "District", "Work", "Status", "Financial year", "Planned date"}, `
SELECT a.id, s.school_id, s.name, d.name, initcap(replace(a.activity_type, '_', ' ')), initcap(replace(a.status, '_', ' ')), a.fy,
  to_char(a.planned_date, 'YYYY-MM-DD')
FROM activity a JOIN school s ON s.id = a.school_id`+schoolPlaces+`
WHERE a.deleted_at IS NULL AND `+workcount.Completed("a")+`
  AND (`+reach+`)`+year+` ORDER BY a.planned_date DESC NULLS LAST, a.id`)
}

func assessments(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	reach, err := r.reach(ctx, s)
	if err != nil {
		return table{}, err
	}
	year := ""
	if fy := r.filters["fy"]; fy != "" {
		year = ` AND r.fy = ` + s.arg(fy)
	}
	return r.list(ctx, s, []string{"SSA ID", "School ID", "School", "District", "Financial year", "Assessed on", "Average score", "Verification"}, `
SELECT r.id, s.school_id, s.name, d.name, r.fy, to_char(r.date_of_ssa, 'YYYY-MM-DD'), round(r.average_score::numeric, 2)::float8,
  initcap(replace(r.verification_status, '_', ' '))
FROM ssa_record r JOIN school s ON s.id = r.school_id`+schoolPlaces+`
WHERE r.deleted_at IS NULL AND (`+reach+`)`+year+` ORDER BY r.date_of_ssa DESC, r.id`)
}

// advances are the advances of the people whose money the reader works on: a
// Program Lead's own and team's, and otherwise the reader's country's.
func advances(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	where := "TRUE"
	switch {
	case r.p.ActiveRole == "Program Lead":
		scope, err := schooldirectory.ResolveScope(ctx, r.m.pool, r.p, r.m.now())
		if err != nil {
			return table{}, err
		}
		where = `(ar.responsible_user_id = ` + s.arg(r.p.UserID) + ` OR ar.responsible_user_id IN (SELECT user_id FROM staff_profile WHERE id = ANY(` +
			s.arg(scope.SupervisedStaffIDs) + `)))`
	case r.p.Country != nil && r.p.ActiveRole != "Admin":
		where = country.AccountIn("ar.responsible_user_id", s.arg(r.p.Country.ID))
	case r.p.ActiveRole != "Admin":
		where = "FALSE"
	}
	if fy := r.filters["fy"]; fy != "" {
		where += ` AND ar.fy = ` + s.arg(fy)
	}
	in := " (" + homecountry.Currency + ")"
	return r.list(ctx, s, []string{"Advance ID", "For", "Financial year", "Planned date", "Requested" + in, "Disbursed" + in, "Accounted" + in,
		"Returned" + in, "Status"}, `
SELECT ar.id, u.name, ar.fy, to_char(ar.planned_date, 'YYYY-MM-DD'), COALESCE(ar.amount, 0)::bigint, COALESCE(ar.disbursed_amount, 0)::bigint,
  COALESCE(ar.accounted_amount, 0)::bigint, COALESCE(ar.returned_amount, 0)::bigint, initcap(replace(ar.status, '_', ' '))
FROM advance_request ar LEFT JOIN "user" u ON u.id = ar.responsible_user_id
WHERE `+where+` ORDER BY ar.planned_date DESC NULLS LAST, ar.id`)
}

func escalated(ctx context.Context, r reading) (table, error) {
	where, args, err := escalations.Listed(ctx, r.m.pool, r.p)
	if err != nil {
		return table{}, err
	}
	t, err := r.list(ctx, &statement{args: args}, []string{"Raised on", "Raised by", "Category", "Severity", "Subject", "Decided by", "Status", "Decision"}, `
SELECT to_char(created_at AT TIME ZONE '`+homecountry.ZoneName+`', 'YYYY-MM-DD'), raised_by_name, category, initcap(severity), subject, addressed_role,
  initcap(replace(status, '_', ' ')), initcap(replace(decision, '_', ' '))
FROM leadership_escalation WHERE `+where+` ORDER BY created_at DESC, id`)
	if err != nil {
		return table{}, err
	}
	for _, row := range t.rows {
		row[2] = workbook.Text(escalations.CategoryLabel(row[2].String()))
		row[5] = workbook.Text(escalations.AddresseeLabel(row[5].String()))
	}
	return t, nil
}

// ownLeave is the reader's own leave, which is what Personal Time Off lists
// for everyone; other people's is on Leave Approvals and the Leave Tracker.
func ownLeave(ctx context.Context, r reading) (table, error) {
	s := &statement{}
	return r.list(ctx, s, []string{"Leave type", "From", "To", "Days", "Status"}, `
SELECT COALESCE(t.label, initcap(replace(l.type, '_', ' '))), l.start_date, l.end_date, COALESCE(l.days_charged, l.days)::float8, initcap(replace(l.status, '_', ' '))
FROM leave l LEFT JOIN leave_type_policy t ON t.leave_type = l.type
WHERE l.staff_id = `+s.arg(r.p.StaffProfileID)+` ORDER BY l.start_date DESC, l.id`)
}

func debriefed(ctx context.Context, r reading) (table, error) {
	where, args, err := debriefs.Listed(ctx, r.m.pool, r.p, r.m.now())
	if err != nil {
		return table{}, err
	}
	return r.list(ctx, &statement{args: args}, []string{"Date", "By", "Title", "Status", "Risk", "Summary"}, `
SELECT to_char(d.date, 'YYYY-MM-DD'), u.name, d.title, initcap(replace(d.status, '_', ' ')), initcap(d.risk_level), d.summary
FROM daily_debrief d LEFT JOIN "user" u ON u.id = d.submitted_by_user_id
WHERE d.deleted_at IS NULL AND `+where+` ORDER BY d.date DESC NULLS LAST, d.id`)
}

func decided(ctx context.Context, r reading) (table, error) {
	rows, err := decisionlog.NewService(r.m.pool, r.m.now).ExportRows(ctx, r.p)
	if err != nil {
		return table{}, err
	}
	out := make([][]workbook.Cell, len(rows))
	for i, row := range rows {
		out[i] = workbook.Texts(row...)
	}
	return table{headers: decisionlog.ExportHeaders, rows: out}, nil
}

// refused says whether err is the reader being told no.
func refused(err error) bool {
	var refusal workbook.Refusal
	return errors.Is(err, pagegate.ErrNotAvailable) || errors.Is(err, pagegate.ErrForbidden) || errors.As(err, &refusal) ||
		errors.Is(err, schooldirectory.ErrForbidden)
}

// strings of the table for the PDF.
func (t table) texts() [][]string {
	out := make([][]string, len(t.rows))
	for i, row := range t.rows {
		out[i] = make([]string, len(row))
		for c, cell := range row {
			out[i][c] = strings.TrimPrefix(cell.String(), "'")
		}
	}
	return out
}
