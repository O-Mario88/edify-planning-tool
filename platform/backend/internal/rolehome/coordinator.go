package rolehome

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectspage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaypage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

const (
	queueShown  = 8
	noticesRead = 20
)

var coordinatorViews = [][2]string{{"today", "Today"}, {"operations", "Operations"}, {mapView, "Map"}}

// Coordinator is the Project Coordinator's dashboard: their day first, then
// the portfolio and everything waiting on them in one queue
// (apps.projects.dashboard_service and dashboard_views).
type Coordinator struct {
	DB  schooldirectory.Querier
	Now func() time.Time
	// Todos is the reader's To-Do list, as the page of that name reads it.
	Todos *todos.Service
	// Today draws the reader's day.
	Today *todaypage.Service
	Map   CountryMap
}

// Page is the dashboard.
func (c Coordinator) Page(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	view := viewOf(query, coordinatorViews)
	home, err := projectspage.HomeOf(ctx, c.DB, p, c.Now())
	if err != nil {
		return nil, err
	}
	queue, err := c.queue(ctx, p, home.Queue)
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{pagedraw.Strip("Project delivery",
		&screensv1.PageMetric{Label: "Active projects", Value: fmt.Sprintf("%d / %d", home.Active, home.Projects), Note: "With work in the plan", Href: "/projects"},
		&screensv1.PageMetric{Label: "Planned activities", Value: count(home.InPlan), Note: "In the plan this year", Href: "/projects/my-plan"},
		&screensv1.PageMetric{Label: "Evidence pending", Value: count(home.Evidence), Note: "Awaiting proof", Href: "/projects/my-plan"},
		&screensv1.PageMetric{Label: "Planned cost", Value: home.Budget, Note: "From the schedules", Href: "/projects/planning"},
		&screensv1.PageMetric{Label: "Needs attention", Value: count(len(queue)), Note: "In one queue", Href: Path + "?view=operations"}),
		viewTabs(view, coordinatorViews, nil, [2]string{"/todos", "To-Do"}, [2]string{"/actions/mine", "My Actions"})}
	switch view {
	case mapView:
		regions, err := regionTable(ctx, c.Map, "")
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, regions)
	case "operations":
		blocks = append(blocks, queueList(p, queue), home.Next, home.Today, home.Watch, home.Portfolio)
	default:
		day, err := c.Today.Workbench(ctx, p)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, day...)
	}
	return &screensv1.GetPageResponse{WebPath: Path, Blocks: blocks, Header: &screensv1.PageHeader{
		Eyebrow: "Project delivery", Title: "Project Delivery",
		Description: "Track project delivery, planned work, and evidence for this period.",
		Actions:     []*screensv1.PageAction{open("Open projects", "/projects", false), open("Plan project work", "/projects/planning", true)}}}, nil
}

// queue adds the notices that ask for something and the To-Do list to the
// projects' own concerns, once for each place they lead, most urgent first.
func (c Coordinator) queue(ctx context.Context, p auth.Principal, list []projectspage.Concern) ([]projectspage.Concern, error) {
	seen := map[string]bool{}
	for _, x := range list {
		seen[x.URL] = true
	}
	add := func(x projectspage.Concern) {
		if !seen[x.URL] {
			seen[x.URL] = true
			list = append(list, x)
		}
	}
	rows, err := c.DB.Query(ctx, `SELECT title, COALESCE(NULLIF(body, ''), title), COALESCE(NULLIF(target_route, ''), '/notifications/'), priority,
  COALESCE(NULLIF(action_label, ''), 'Open') FROM notification WHERE recipient_id = $1 AND status = 'unread' AND resolved_at IS NULL AND action_required
 ORDER BY CASE priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 ELSE 2 END, created_at, id LIMIT $2`, p.UserID, noticesRead)
	if err != nil {
		return nil, fmt.Errorf("rolehome: reading the notices that ask for something: %w", err)
	}
	var title, body, to, priority, label string
	if _, err := pgx.ForEachRow(rows, []any{&title, &body, &to, &priority, &label}, func() error {
		x := projectspage.Concern{Title: title, Project: "Notification", Issue: "Action requested", Detail: body, URL: to, Action: label, Tone: "info", Priority: 2}
		switch priority {
		case "urgent":
			x.Tone, x.Priority = "danger", 0
		case "high":
			x.Tone, x.Priority = "warning", 1
		}
		add(x)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("rolehome: reading the notices that ask for something: %w", err)
	}
	own, _, err := c.Todos.HomeQueue(ctx, p)
	if err != nil {
		return nil, err
	}
	rank := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3}
	for _, t := range own.Rows {
		at, known := rank[t.Priority]
		if !known {
			at = 3
		}
		add(projectspage.Concern{Title: orElse(t.Linked, t.Title), Project: orElse(t.Category, "To-Do"), Issue: orElse(t.StatusLabel, "Needs review"),
			Detail: orElse(t.Description, t.Title), Tone: orElse(t.StatusTone, "info"), Priority: at, URL: orElse(t.ActionURL, "/todos"),
			Action: orElse(t.ActionLabel, "Open")})
	}
	slices.SortStableFunc(list, func(a, b projectspage.Concern) int { return a.Priority - b.Priority })
	return list, nil
}

// queueList is the first of the queue. An item's action shows only for a
// page the reader may open: Clusters, say, does not open to a coordinator.
func queueList(p auth.Principal, queue []projectspage.Concern) *screensv1.PageBlock {
	out := &screensv1.PageList{Title: "What needs my attention today?", Count: strconv.Itoa(len(queue)) + " open",
		Subtitle: "One queue for readiness, overdue work, partner follow-up, evidence, and reviews.",
		Empty:    "You are caught up. No project delivery exceptions need attention right now."}
	if len(queue) > queueShown {
		out.Subtitle += fmt.Sprintf(" The %d most urgent are shown.", queueShown)
	}
	tones := map[string]string{"danger": "alert", "warning": "caution", "success": "good"}
	for _, x := range queue[:min(len(queue), queueShown)] {
		line := x.Issue + " · " + x.Detail
		if x.Due != nil {
			line += " Due " + x.Due.Format("2 Jan 2006") + "."
		}
		item := &screensv1.PageListItem{Title: x.Title, Lines: []string{x.Project, line}, Tone: orElse(tones[x.Tone], "info")}
		if pageaccess.CanOpen(p.ActiveRole, false, x.URL) {
			item.Actions = []*screensv1.PageAction{{Key: "button", Label: x.Action, Enabled: true, Href: x.URL}}
		}
		out.Items = append(out.Items, item)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: out}}
}
