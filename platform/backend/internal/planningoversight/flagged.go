package planningoversight

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// flagged_schools.team_flagged_schools for the team: the schools the team
// plans at in the month, each under its highest unresolved problem as
// urgent_attention.resolve_urgent_issue classifies it, grouped by the
// officer who owns the first visit, five officers and fifty schools a page.

const (
	flaggedOwnersPerPage = 5
	tablePageSize        = 50
)

type flaggedRow struct {
	pk, code, name, district, key, label, severity string
	planned                                        *time.Time
	delegated                                      bool
}

type flaggedGroup struct {
	owner, name         string
	rows                []flaggedRow
	critical, delegated int
}

type flaggedSchools struct {
	groups []flaggedGroup
	total  int
}

// monthBounds is the month the flagged schools read: the chosen month,
// else today's, of the page's year.
func monthBounds(per pagePeriod, now time.Time) (string, time.Time, time.Time) {
	month := int(now.In(zone).Month())
	if per.Kind == "month" {
		month = per.Month
	}
	year, _ := strconv.Atoi(per.FY)
	if month < 10 {
		year++
	}
	first := time.Date(year-1, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	return per.FY, first, first.AddDate(0, 1, 0)
}

// interventionIssue is _resolve_issue's last case: a school with its support
// in is flagged under its weakest intervention, by the score's band.
func interventionIssue(top activities.RankedIntervention) (key, label, severity string) {
	key, severity = "intervention_follow_up", "warning"
	band := "Strong"
	switch {
	case top.Score < 5:
		key, band, severity = "intervention_critical", "Critical", "critical"
	case top.Score < 6:
		key, band = "intervention_warning", "Warning"
	case top.Score < 8:
		band = "Improving"
	}
	name := top.Intervention
	if l := schooldirectory.InterventionLabel(top.Intervention); l != "" {
		name = l
	}
	return key, name + " · " + strconv.FormatFloat(top.Score, 'f', 1, 64) + " " + band, severity
}

// flaggedFor is team_flagged_schools (team nil: the country's).
func (s *Service) flaggedFor(ctx context.Context, team []string, per pagePeriod, now time.Time) (flaggedSchools, error) {
	fy, start, end := monthBounds(per, now)
	rows, err := s.db.Query(ctx, `
SELECT a.school_id, COALESCE(a.responsible_staff_id, ''), a.planned_date,
  COALESCE(s.school_id, ''), COALESCE(s.name, ''), s.school_type, COALESCE(d.name, '')
FROM activity a JOIN school s ON s.id = a.school_id LEFT JOIN district d ON d.id = s.district_id
WHERE a.fy = $1 AND a.planned_date >= $2::date AND a.planned_date < $3::date AND a.deleted_at IS NULL
  AND (a.status IS NULL OR NOT a.status = ANY($4)) AND ($5::text[] IS NULL OR a.responsible_staff_id = ANY($5))
ORDER BY a.planned_date, a.id`, fy, start, end, rules.TeamPlan.NotPlannedStatuses, team)
	if err != nil {
		return flaggedSchools{}, fmt.Errorf("planningoversight: reading the month's planned schools: %w", err)
	}
	type school struct {
		pk, owner, code, name, district string
		schoolType                      *string
		planned                         *time.Time
	}
	order, firstOf := []string{}, map[string]school{}
	for rows.Next() {
		var sc school
		if err := rows.Scan(&sc.pk, &sc.owner, &sc.planned, &sc.code, &sc.name, &sc.schoolType, &sc.district); err != nil {
			rows.Close()
			return flaggedSchools{}, fmt.Errorf("planningoversight: reading the month's planned schools: %w", err)
		}
		if _, seen := firstOf[sc.pk]; !seen {
			firstOf[sc.pk] = sc
			order = append(order, sc.pk)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return flaggedSchools{}, err
	}
	if len(order) == 0 {
		return flaggedSchools{}, nil
	}
	f := rules.TeamPlan.Flagged
	delegated, err := s.idSet(ctx, `SELECT DISTINCT school_id FROM team_action WHERE school_id = ANY($1) AND fy = $2 AND state = ANY($3)`, order, fy, f.ActiveActionStates)
	if err != nil {
		return flaggedSchools{}, err
	}
	facts, err := s.supportFacts(ctx, order, fy)
	if err != nil {
		return flaggedSchools{}, err
	}
	owners := []string{}
	for _, pk := range order {
		owners = append(owners, firstOf[pk].owner)
	}
	names, err := s.staffNames(ctx, owners)
	if err != nil {
		return flaggedSchools{}, err
	}
	// Everything owed is in: the problem is the weakest intervention.
	settled := []string{}
	for _, pk := range order {
		if _, owed := facts.owes(pk, firstOf[pk].schoolType); !owed {
			settled = append(settled, pk)
		}
	}
	weakest := map[string]activities.RankedIntervention{}
	if err := activities.RankedInterventionsFor(ctx, s.db, settled, 1, func(pk string, ranked []activities.RankedIntervention) {
		if len(ranked) > 0 {
			weakest[pk] = ranked[0]
		}
	}); err != nil {
		return flaggedSchools{}, err
	}
	out := flaggedSchools{}
	index := map[[2]string]int{}
	for _, pk := range order {
		sc := firstOf[pk]
		row := flaggedRow{pk: pk, code: sc.code, name: sc.name, district: sc.district, planned: sc.planned, delegated: delegated[pk]}
		issue, owed := facts.owes(pk, sc.schoolType)
		switch {
		case owed:
			row.key, row.label, row.severity = issue.Key, issue.Label, issue.Severity
		default:
			top, any := weakest[pk]
			if !any {
				continue // "Support complete" is not a flag
			}
			row.key, row.label, row.severity = interventionIssue(top)
		}
		owner := sc.owner
		name := first(names[owner].name, "Unassigned")
		key := [2]string{owner, name}
		i, ok := index[key]
		if !ok {
			i = len(out.groups)
			index[key] = i
			out.groups = append(out.groups, flaggedGroup{owner: owner, name: name})
		}
		g := &out.groups[i]
		g.rows = append(g.rows, row)
		if row.severity == "critical" {
			g.critical++
		}
		if row.delegated {
			g.delegated++
		}
		out.total++
	}
	for i := range out.groups {
		slices.SortStableFunc(out.groups[i].rows, func(x, y flaggedRow) int {
			if c := f.Precedence[x.key] - f.Precedence[y.key]; c != 0 {
				return c
			}
			if c := compareDay(x.planned, y.planned); c != 0 {
				return c
			}
			return compareText(x.name, y.name)
		})
	}
	slices.SortStableFunc(out.groups, func(x, y flaggedGroup) int {
		if x.critical != y.critical {
			return y.critical - x.critical
		}
		if len(x.rows) != len(y.rows) {
			return len(y.rows) - len(x.rows)
		}
		return compareText(x.name, y.name)
	})
	return out, nil
}

// supportFacts is urgent_attention.support_facts: which of the schools have
// the year's confirmed SSA, a verified visit and a training behind them.
type supportFacts struct{ ssa, visited, trained map[string]bool }

func (s *Service) supportFacts(ctx context.Context, schools []string, fy string) (supportFacts, error) {
	f := rules.TeamPlan.Flagged
	ssa, err := s.idSet(ctx, `SELECT DISTINCT school_id FROM ssa_record WHERE school_id = ANY($1) AND fy = $2 AND verification_status = 'confirmed' AND deleted_at IS NULL`, schools, fy)
	if err != nil {
		return supportFacts{}, err
	}
	visited, err := s.idSet(ctx, `SELECT DISTINCT school_id FROM activity WHERE school_id = ANY($1) AND activity_type = ANY($2) AND fy = $3 AND status = ANY($4) AND deleted_at IS NULL`,
		schools, f.VisitTypes, fy, f.IAVerifiedStatuses)
	if err != nil {
		return supportFacts{}, err
	}
	trained, err := s.idSet(ctx, `
SELECT a.school_id FROM activity a WHERE a.school_id = ANY($1) AND a.activity_type = ANY($2) AND a.status = ANY($3)
  AND a.deleted_at IS NULL AND a.fy = $6
UNION SELECT c.school_id FROM cluster_activity_attendance c JOIN activity a ON a.id = c.activity_id
  WHERE c.school_id = ANY($1) AND c.attended AND a.activity_type = ANY($4) AND a.status = ANY($5) AND a.deleted_at IS NULL AND a.fy = $6
UNION SELECT x FROM activity a, unnest(a.attended_school_ids) x
  WHERE a.activity_type = ANY($4) AND a.status = ANY($5) AND a.deleted_at IS NULL AND a.fy = $6 AND x = ANY($1)`,
		schools, f.SchoolTrainingTypes, f.SchoolTrainingDoneStatuses, f.ClusterTrainingTypes, f.ClusterCreditStatuses, fy)
	if err != nil {
		return supportFacts{}, err
	}
	return supportFacts{ssa, visited, trained}, nil
}

// UrgentIssue is what a school most urgently needs (_resolve_issue).
type UrgentIssue struct {
	Key, Label, Severity, Detail string
	// Area is the weakest intervention, once everything owed is in.
	Area string
}

// owes is _resolve_issue's order over the support a school is owed; false
// when all of it is in and its weakest intervention decides.
func (f supportFacts) owes(pk string, schoolType *string) (UrgentIssue, bool) {
	training := f.trained[pk] || (schoolType != nil && !slices.Contains(rules.TeamPlan.Flagged.TrainedTypes, *schoolType))
	switch {
	case !f.ssa[pk]:
		return UrgentIssue{Key: "no_ssa", Label: "No SSA", Severity: "critical",
			Detail: "Current verified SSA is required before intervention performance can be determined."}, true
	case !f.visited[pk] && !training:
		return UrgentIssue{Key: "no_visit_or_training", Label: "No Visit or Training", Severity: "critical",
			Detail: "Verified SSA exists, but no required support is completed."}, true
	case !training:
		return UrgentIssue{Key: "no_training", Label: "No Training", Severity: "high"}, true
	case !f.visited[pk]:
		return UrgentIssue{Key: "no_visit", Label: "No Visit", Severity: "high"}, true
	}
	return UrgentIssue{}, false
}

// UrgentSchool is one school whose issue is asked for.
type UrgentSchool struct {
	ID   string
	Type *string
}

// UrgentIssues are the schools' issues, those owed no support left out;
// Weakest reads one of those.
func (s *Service) UrgentIssues(ctx context.Context, schools []UrgentSchool, fy string) (map[string]UrgentIssue, error) {
	ids := make([]string, len(schools))
	for i, x := range schools {
		ids[i] = x.ID
	}
	facts, err := s.supportFacts(ctx, ids, fy)
	if err != nil {
		return nil, err
	}
	out := map[string]UrgentIssue{}
	for _, x := range schools {
		if issue, owed := facts.owes(x.ID, x.Type); owed {
			out[x.ID] = issue
		}
	}
	return out, nil
}

// Weakest is the issue of a school with its support in: its weakest
// intervention, or that its support is complete.
func (s *Service) Weakest(ctx context.Context, school string) (UrgentIssue, error) {
	ranked, err := activities.RankedInterventions(ctx, s.db, school, 1)
	if err != nil {
		return UrgentIssue{}, err
	}
	if len(ranked) == 0 {
		return UrgentIssue{Key: "intervention_follow_up", Label: "Support complete", Severity: "normal"}, nil
	}
	key, label, severity := interventionIssue(ranked[0])
	return UrgentIssue{Key: key, Label: label, Severity: severity, Area: ranked[0].Intervention}, nil
}

// compareText is Python's str ordering (by code point).
func compareText(a, b string) int { return strings.Compare(a, b) }

func (s *Service) idSet(ctx context.Context, sql string, args ...any) (map[string]bool, error) {
	out := map[string]bool{}
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("planningoversight: reading the schools' support: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id *string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("planningoversight: reading the schools' support: %w", err)
		}
		if id != nil {
			out[*id] = true
		}
	}
	return out, rows.Err()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return strconv.Itoa(n) + " " + one
	}
	return strconv.Itoa(n) + " " + many
}

// flaggedBlocks is flagged_schools.html.
func flaggedBlocks(f flaggedSchools, r Reader, query url.Values) []*screensv1.PageBlock {
	if len(f.groups) == 0 {
		return []*screensv1.PageBlock{panel(flaggedTitle, flaggedSubtitle, text(flaggedNone))}
	}
	blocks := []*screensv1.PageBlock{panel(flaggedTitle, flaggedSubtitle,
		text(plural(f.total, "school", "schools")+" · "+plural(len(f.groups), "staff member", "staff members")))}
	const ownersParam = "flagged-owners"
	ownerPage, ownerPages, from, to := windowOf(query, ownersParam, len(f.groups), flaggedOwnersPerPage)
	for i, g := range f.groups[from:to] {
		param := "f" + strconv.Itoa(from+i+1) + "_page"
		number, pages, start, end := pageOf(query, param, len(g.rows))
		line := strconv.Itoa(len(g.rows)) + " flagged"
		if g.critical > 0 {
			line += " · " + strconv.Itoa(g.critical) + " critical"
		}
		if g.delegated > 0 {
			line += " · " + strconv.Itoa(g.delegated) + " already assigned"
		}
		rows := []*screensv1.PageRow{}
		for _, row := range g.rows[start:end] {
			code := row.code
			if code == "" {
				code = "ID unavailable"
			}
			school := row.name
			if row.district != "" {
				school += " " + row.district
			}
			schoolCell := &screensv1.PageCell{Text: school}
			if r.OpenSchool {
				schoolCell.Href = "/schools/" + row.pk
			}
			planned := "—"
			if row.planned != nil {
				planned = strconv.Itoa(row.planned.Day()) + " " + row.planned.Month().String()[:3]
			}
			status := "Not yet assigned"
			if row.delegated {
				status = "Assigned"
			}
			rows = append(rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
				{Text: code}, schoolCell, {Text: row.label}, {Text: planned}, {Text: status},
			}})
		}
		table := &screensv1.PageTable{Columns: columns("School ID", "School", "Issue", "Planned", "Status"), Rows: rows}
		if pages > 1 {
			table.Pager = pager(number, pages, len(g.rows), end-start, query, param)
			table.Footnote = table.Pager.GetSummary()
		}
		blocks = append(blocks, panel("", "", text(g.name), text(line)), &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}})
	}
	if ownerPages > 1 {
		blocks = append(blocks, ownersPager(ownerPage, ownerPages, len(f.groups), query, ownersParam))
	}
	return blocks
}

// ownersPager is the staff list's pager: its line, and a link to each page.
func ownersPager(number, pages, total int, query url.Values, param string) *screensv1.PageBlock {
	first := (number-1)*flaggedOwnersPerPage + 1
	links := []*screensv1.PageLink{}
	for n := 1; n <= pages; n++ {
		if n != number {
			links = append(links, &screensv1.PageLink{Text: "Page " + strconv.Itoa(n), Href: "?" + carried(query, param) + param + "=" + strconv.Itoa(n)})
		}
	}
	return panel("", "", text(fmt.Sprintf("Showing %d–%d of %d staff members", first, min(first+flaggedOwnersPerPage-1, total), total)),
		&screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}})
}

func columns(labels ...string) []*screensv1.PageColumn {
	out := make([]*screensv1.PageColumn, len(labels))
	for i, l := range labels {
		out[i] = &screensv1.PageColumn{Label: l}
	}
	return out
}
