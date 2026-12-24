package debriefs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// directReportRoles report to the country with no Programme Lead's team of
// their own (generate_country_report's direct_roles).
var directReportRoles = []string{"ProjectCoordinator", "ImpactAssessment", "Accountant"}

// directTeam is the team name the direct reports' themes carry.
const directTeam = "Direct reports"

// mergedCluster is one theme merged over the teams that raised it.
type mergedCluster struct {
	// first is the theme as the first team recorded it: what the merge does
	// not recount (its label, kind, dates, confidence and severity) is that
	// team's.
	first                            map[string]any
	mentions, activities             int
	debriefs, schools, places, teams map[string]bool
	sources                          []any
}

// countryReport is generate_country_report: the country's week compiled from
// its Programme Leads' finalized reports and the debriefs of the staff who
// report to the country directly, naming the teams still missing.
func countryReport(ctx context.Context, tx pgx.Tx, userID string, start, end time.Time, fy string, now time.Time) error {
	var country string
	err := tx.QueryRow(ctx, `SELECT COALESCE(country, '') FROM staff_profile WHERE user_id = $1 ORDER BY id LIMIT 1`, userID).Scan(&country)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("debriefs: reading the Director's country: %w", err)
	}
	if country == "" {
		country = "Unknown"
	}

	// Each active lead of the country with their week's current report.
	rows, err := tx.Query(ctx, `
SELECT COALESCE(u.name, ''), COALESCE(r.id, ''), COALESCE(r.status, 'missing'), COALESCE(r.version, 0), r.snapshot
FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.country = $1
LEFT JOIN LATERAL (SELECT w.id, w.status, w.version, w.snapshot FROM weekly_debrief_report w
  WHERE w.scope_kind = 'pl_team' AND w.scope_id = u.id AND w.week_start = $2 AND w.status <> 'superseded'
  ORDER BY w.version DESC LIMIT 1) r ON true
WHERE u.active_role = 'Program Lead' AND u.is_active ORDER BY u.created_at DESC`, country, start.Format(time.DateOnly))
	if err != nil {
		return fmt.Errorf("debriefs: reading the leads' reports: %w", err)
	}
	type leadReport struct {
		name, id string
		version  int
		snapshot struct {
			Totals   map[string]int   `json:"totals"`
			Clusters []map[string]any `json:"clusters"`
		}
	}
	reports := []leadReport{}
	missing := []map[string]any{}
	for rows.Next() {
		var r leadReport
		var status string
		var raw []byte
		if err := rows.Scan(&r.name, &r.id, &status, &r.version, &raw); err != nil {
			rows.Close()
			return err
		}
		if status != "finalized" {
			missing = append(missing, map[string]any{"pl": r.name, "status": status})
			continue
		}
		if err := json.Unmarshal(raw, &r.snapshot); err != nil {
			rows.Close()
			return fmt.Errorf("debriefs: reading a lead's snapshot: %w", err)
		}
		reports = append(reports, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	directIDs, err := pgxStrings(tx.Query(ctx, `SELECT u.id FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id
WHERE u.active_role = ANY($1) AND sp.country = $2 AND u.is_active`, directReportRoles, country))
	if err != nil {
		return fmt.Errorf("debriefs: reading the direct reports: %w", err)
	}
	direct, err := weekDebriefs(ctx, tx, directIDs, start, end)
	if err != nil {
		return err
	}
	consolidated, err := consolidate(ctx, tx, direct)
	if err != nil {
		return err
	}
	// Read as the stored clusters are, so both halves merge alike.
	raw, err := json.Marshal(consolidated)
	if err != nil {
		return err
	}
	var directClusters []map[string]any
	if err := json.Unmarshal(raw, &directClusters); err != nil {
		return err
	}

	m := newMerge()
	schools := map[string]bool{}
	debriefs := len(direct)
	compiled := make([]map[string]any, 0, len(reports))
	for _, r := range reports {
		debriefs += r.snapshot.Totals["debriefs"]
		compiled = append(compiled, map[string]any{"pl": r.name, "report_id": r.id, "version": r.version})
		for _, c := range r.snapshot.Clusters {
			m.add(c, r.name, true)
			addAll(schools, c["school_ids"])
		}
	}
	for _, c := range directClusters {
		m.add(c, directTeam, false)
	}
	for _, d := range direct {
		for _, id := range d.schools {
			schools[id] = true
		}
	}
	clusters := m.clusters()
	if err := trend(ctx, tx, clusters, "country", country, start); err != nil {
		return err
	}
	return storeReport(ctx, tx, "country", country, start, end, map[string]any{
		"week_start": start.Format(time.DateOnly),
		"week_end":   end.Format(time.DateOnly),
		"country":    country,
		"totals": map[string]any{
			"pl_reports_included": len(reports), "pl_reports_missing": len(missing), "direct_debriefs": len(direct),
			"debriefs": debriefs, "schools_supported": len(schools),
		},
		"missing_teams": missing,
		"pl_reports":    compiled,
		"clusters":      clusters,
	}, userID, fy, now)
}

// merge collects the teams' themes in the order they are first raised.
type merge struct {
	byTheme map[string]*mergedCluster
	order   []*mergedCluster
}

func newMerge() *merge { return &merge{byTheme: map[string]*mergedCluster{}} }

// add merges one team's theme: counts are summed, and schools and districts
// are united so one that two teams name is counted once. A lead's report
// keeps no staff ids, so its sources' debriefs stand in for them.
func (m *merge) add(c map[string]any, team string, countSources bool) {
	theme, _ := c["theme"].(string)
	x, ok := m.byTheme[theme]
	if !ok {
		x = &mergedCluster{first: c, debriefs: map[string]bool{}, schools: map[string]bool{}, places: map[string]bool{},
			teams: map[string]bool{}, sources: []any{}}
		m.byTheme[theme] = x
		m.order = append(m.order, x)
	}
	x.mentions += number(c["mentions"])
	x.activities += number(c["activities_affected"])
	x.teams[team] = true
	addAll(x.schools, c["school_ids"])
	addAll(x.places, c["districts_affected"])
	sources, _ := c["sources"].([]any)
	if countSources {
		for _, s := range sources {
			if source, ok := s.(map[string]any); ok {
				if id, ok := source["debrief_id"].(string); ok {
					x.debriefs[id] = true
				}
			}
		}
	}
	x.sources = append(x.sources, sources[:min(2, len(sources))]...)
}

// clusters are the merged themes as the report stores them: challenges, then
// suggestions, then what worked, the most staff first.
func (m *merge) clusters() []map[string]any {
	out := make([]map[string]any, 0, len(m.order))
	for _, x := range m.order {
		c := map[string]any{}
		for key, value := range x.first {
			if key != "school_ids" {
				c[key] = value
			}
		}
		c["mentions"], c["activities_affected"], c["sources"] = x.mentions, x.activities, x.sources
		c["unique_staff"] = max(number(x.first["unique_staff"]), len(x.debriefs))
		c["schools_affected"] = max(number(x.first["schools_affected"]), len(x.schools))
		c["districts_affected"], c["pl_teams"] = sortedKeys(x.places), sortedKeys(x.teams)
		out = append(out, c)
	}
	rank := map[string]int{"challenge": 0, "suggestion": 1, "positive": 2}
	kind := func(c map[string]any) int { k, _ := c["kind"].(string); return rank[k] }
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := kind(out[i]), kind(out[j]); a != b {
			return a < b
		}
		return out[i]["unique_staff"].(int) > out[j]["unique_staff"].(int)
	})
	return out
}

// number is a JSON figure as a whole number.
func number(v any) int {
	f, _ := v.(float64)
	return int(f)
}

func addAll(set map[string]bool, list any) {
	items, _ := list.([]any)
	for _, item := range items {
		if s, ok := item.(string); ok {
			set[s] = true
		}
	}
}

func pgxStrings(rows pgx.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
