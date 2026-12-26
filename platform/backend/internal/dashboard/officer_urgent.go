package dashboard

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const urgentShown = 8

// urgentOrder is urgent_attention's precedence: the SSA first, then the
// support a school is owed, then its weakest intervention.
var urgentOrder = []string{"no_ssa", "no_visit_or_training", "no_training", "no_visit",
	"intervention_critical", "intervention_warning", "intervention_follow_up"}

// parkedWork is planned work that no longer counts as planned
// (urgent_attention._LIVE).
var parkedWork = []string{"cancelled", "rejected", "deferred"}

// officerUrgentView is the officer's Urgent schools tab
// (cceo/week.html over monthly_urgent_schools): the schools in their
// portfolio with work planned this month, each once under what it most needs.
func (s *Service) officerUrgentView(
	ctx context.Context, p auth.Principal, owners []string, today, now time.Time, query url.Values,
) (*screensv1.GetPageResponse, bool, error) {
	home, err := s.readHome(ctx, owners, today)
	if err != nil {
		return nil, true, err
	}
	tabs := &screensv1.PageLinkTabs{Scrolls: true}
	for _, v := range rules.Officer.Views {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: v[1], Href: Path + "?view=" + v[0], Active: v[0] == "operations"})
	}
	t, err := s.urgentThisMonth(ctx, p, today, now)
	if err != nil {
		return nil, true, err
	}
	return &screensv1.GetPageResponse{
		Header: home.header(today),
		Blocks: []*screensv1.PageBlock{home.strip(), {Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}},
			pagedraw.Paged(t, query, "urgent_schools_page")},
		WebPath:   Path,
		Selection: myplan.ActivityBar(),
	}, true, nil
}

func (s *Service) urgentThisMonth(ctx context.Context, p auth.Principal, today, now time.Time) (*screensv1.PageTable, error) {
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, err
	}
	fy := operationalFY(now)
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	args := []any{fy, month, month.AddDate(0, 1, 0), parkedWork}
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	where := schooldirectory.ReadScope(scope, arg)
	active := arg(rules.Lead.ActiveActionStates)
	list, err := s.db.Query(ctx, `SELECT DISTINCT ON (s.id) s.id, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(d.name, ''),
  COALESCE(s.shipping_address, ''), s.school_type, a.activity_type, a.planned_date, bool_or(a.activity_type LIKE '%ssa%') OVER (PARTITION BY s.id),
  EXISTS (SELECT 1 FROM team_action t WHERE t.school_id = s.id AND t.fy = $1 AND t.state = ANY(`+active+`))
FROM activity a JOIN school s ON s.id = a.school_id LEFT JOIN district d ON d.id = s.district_id
WHERE a.fy = $1 AND a.planned_date >= $2 AND a.planned_date < $3 AND a.deleted_at IS NULL AND NOT COALESCE(a.status = ANY($4), false) AND `+where+`
ORDER BY s.id, a.planned_date, a.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the officer's urgent schools: %w", err)
	}
	defer list.Close()
	type school struct {
		id, code, name, district, address, kind string
		schoolType                              *string
		planned                                 time.Time
		ssaPlanned, sent                        bool
		issue                                   planningoversight.UrgentIssue
	}
	var schools []school
	var asked []planningoversight.UrgentSchool
	for list.Next() {
		var x school
		if err := list.Scan(&x.id, &x.code, &x.name, &x.district, &x.address, &x.schoolType, &x.kind, &x.planned, &x.ssaPlanned, &x.sent); err != nil {
			return nil, fmt.Errorf("dashboard: an urgent school: %w", err)
		}
		schools, asked = append(schools, x), append(asked, planningoversight.UrgentSchool{ID: x.id, Type: x.schoolType})
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the officer's urgent schools: %w", err)
	}
	oversight := planningoversight.NewService(s.db, s.now)
	issues, err := oversight.UrgentIssues(ctx, asked, fy)
	if err != nil {
		return nil, err
	}
	// A school somebody was already asked to act on is theirs, and one whose
	// support is complete needs nothing.
	urgent := schools[:0]
	for _, x := range schools {
		if x.sent {
			continue
		}
		owed := false
		if x.issue, owed = issues[x.id]; !owed {
			if x.issue, err = oversight.Weakest(ctx, x.id); err != nil {
				return nil, err
			}
		}
		if x.issue.Severity != "normal" {
			urgent = append(urgent, x)
		}
	}
	slices.SortFunc(urgent, func(a, b school) int {
		if d := slices.Index(urgentOrder, a.issue.Key) - slices.Index(urgentOrder, b.issue.Key); d != 0 {
			return d
		}
		if d := a.planned.Compare(b.planned); d != 0 {
			return d
		}
		return strings.Compare(a.name, b.name)
	})
	urgent = urgent[:min(len(urgent), urgentShown)]
	t := pagedraw.Table("Schools Needing Urgent Attention", "No schools require urgent action in your portfolio.",
		"District", "School ID", "School Name", "Staff Name", "Priority issue", "Shipping address", "Recommended response", "Action")
	t.Subtitle = fmt.Sprintf("%d urgent · choose direct support or assign the response to a partner", len(urgent))
	recorded := func(v string) string {
		if v == "" {
			return "Not recorded"
		}
		return v
	}
	for _, x := range urgent {
		label, href := urgentAction(x.issue.Key, x.ssaPlanned), "/planning/schedule-modal?school_id="+url.QueryEscape(x.code)
		main := button(label, href, true)
		if label == "" {
			main = button("View Recommendation", "/schools/"+x.code, false)
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: recorded(x.district)}, {Text: x.code}, {Text: x.name, Href: "/schools/" + x.code, Strong: true}, {Text: p.Name},
			{Text: x.issue.Label, Badge: true, Tone: "danger"}, {Text: recorded(x.address)},
			{Text: titled(x.kind) + ": " + shortDay(&x.planned)},
			actions(main, button("Assign", "/planning/assign-partner-modal?school_id="+url.QueryEscape(x.code), true)),
		}})
	}
	return t, nil
}

// urgentAction is what the resolver names for an issue; empty for a school
// whose weakest intervention decides, which is read, not scheduled.
func urgentAction(issue string, ssaPlanned bool) string {
	switch issue {
	case "no_ssa":
		if ssaPlanned {
			return "Complete SSA"
		}
		return "Schedule SSA"
	case "no_visit_or_training":
		return "Open Planning"
	case "no_training":
		return "Plan Training"
	case "no_visit":
		return "Plan Visit"
	}
	return ""
}
