package adminops

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/budgetpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

const (
	dashboardPath = "/dashboard"
	countrySSA    = "/country-profile?tab=ssa"

	deskRows        = 5
	prioritiesShown = 6
	upcomingShown   = 3
	loginDays       = 14
	loginWeeks      = 8
	extremes        = 3
)

// progressPeriod is one of the Planning Progress card's reporting periods.
type progressPeriod struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Buckets     int    `json:"buckets"`
	Description string `json:"description"`
}

// Dashboard is the Admin's /dashboard (pages/dashboards/main.html and
// partials/dashboards/admin/): the platform's own work first
// (AdminOpsDashboardService.summary), then the business overview
// (DashboardMetricsService) over the whole country.
func (s *Service) Dashboard(ctx context.Context, _ auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	d := deskRead{db: s.db, now: s.now().In(homecountry.Zone())}
	d.today = time.Date(d.now.Year(), d.now.Month(), d.now.Day(), 0, 0, 0, 0, time.UTC)
	d.fy = schooldirectory.OperationalFY(d.now)
	d.monday = d.today.AddDate(0, 0, -((int(d.today.Weekday()) + 6) % 7))

	platform, err := d.platform(ctx, query)
	if err != nil {
		return nil, err
	}
	business, err := d.business(ctx, query)
	if err != nil {
		return nil, err
	}
	tabs := &screensv1.PageLinkTabs{Tabs: []*screensv1.PageLinkTab{
		{Label: "Operations", Href: dashboardPath + "?view=operations", Active: true}, {Label: "Map", Href: dashboardPath + "?view=map"}}}
	primary := &screensv1.PageAction{Key: "plan", Label: "Open Admin My Plan", Href: MyPlanPath, Enabled: true, Primary: true}
	if platform.critical {
		primary = &screensv1.PageAction{Key: "critical", Label: "Resolve critical platform work", Href: IncidentsPath, Enabled: true, Primary: true}
	}
	return &screensv1.GetPageResponse{
		Header: &screensv1.PageHeader{Eyebrow: "Platform operations", Title: "Platform Operations",
			Description: "Full platform authority across programme delivery, finance, HR, verification, users and operations.",
			Actions:     []*screensv1.PageAction{primary, {Key: "country", Label: "Open Country Profile", Href: "/country-profile", Enabled: true}}},
		Blocks:  slices.Concat([]*screensv1.PageBlock{platform.strip, {Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}}, platform.blocks, business),
		WebPath: dashboardPath,
	}, nil
}

// deskRead is one reading of the dashboard.
type deskRead struct {
	db          schooldirectory.Querier
	now         time.Time
	today       time.Time // local, at midnight UTC
	monday      time.Time
	fy          string
	schools     int
	withoutSSA  int
	work        workCounts
	fundWaiting int
}

type platformDesk struct {
	critical bool
	strip    *screensv1.PageBlock
	blocks   []*screensv1.PageBlock
}

func toneWhen(n int, tone, otherwise string) string {
	if n > 0 {
		return tone
	}
	return otherwise
}

// platform is _platform_operations.html and the summary above it.
func (d *deskRead) platform(ctx context.Context, query url.Values) (platformDesk, error) {
	r := rules.Dashboard
	var critical, unacknowledged, security, jobs, slow, overdue, unscheduled, open, untriaged, maintenance int
	if err := d.db.QueryRow(ctx, `
SELECT i.critical, i.unacknowledged, i.security, i.jobs, i.slow, w.overdue, w.unscheduled, t.open, t.untriaged,
  (SELECT count(*) FROM admin_maintenance_template WHERE active AND next_due_date <= $1)
FROM (SELECT count(*) FILTER (WHERE severity = $2) AS critical, count(*) FILTER (WHERE status = 'open') AS unacknowledged,
        count(*) FILTER (WHERE category = $3) AS security, count(*) FILTER (WHERE category = $4) AS jobs, count(*) FILTER (WHERE category = $5) AS slow
      FROM admin_system_incident WHERE NOT status = ANY($6)) i,
  (SELECT count(*) FILTER (WHERE due_date < $1) AS overdue, count(*) FILTER (WHERE status = $7) AS unscheduled
   FROM admin_ops_work_item WHERE status = ANY($8)) w,
  (SELECT count(*) FILTER (WHERE NOT status = ANY($9)) AS open, count(*) FILTER (WHERE status = $10) AS untriaged FROM admin_support_ticket) t`,
		d.today, r.Critical, r.Security, r.JobFailure, r.Performance, rules.ClosedIncidentStatuses, rules.BacklogStatus, r.ActiveWorkStatuses,
		rules.ClosedTicketStatuses, rules.UntriagedTicketStatus).
		Scan(&critical, &unacknowledged, &security, &jobs, &slow, &overdue, &unscheduled, &open, &untriaged, &maintenance); err != nil {
		return platformDesk{}, fmt.Errorf("adminops: the dashboard's platform counts: %w", err)
	}
	metric := func(label string, n int, helper, tone, href string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: fmt.Sprint(n), Helper: helper, Tone: tone, Href: href}
	}
	out := platformDesk{strip: pagedraw.Strip("Platform operations summary",
		metric("Critical Incidents", critical, fmt.Sprintf("%d open and unacknowledged", unacknowledged), toneWhen(critical, "danger", "success"), IncidentsPath),
		metric("Open Platform Support Tickets", open, fmt.Sprintf("%d awaiting triage", untriaged), toneWhen(untriaged, "warning", "neutral"), SupportPath),
		metric("Overdue Admin Work", overdue, fmt.Sprintf("%d still unscheduled", unscheduled), toneWhen(overdue, "danger", "neutral"), MyPlanPath),
		metric("Background Job Incidents", jobs, "Failed or overdue jobs", toneWhen(jobs, "warning", "neutral"), IncidentsPath),
		metric("Slow or Unhealthy Routes", slow, "Open SLO breaches", toneWhen(slow, "warning", "neutral"), IncidentsPath),
		metric("Open Security Alerts", security, "Open security incidents", toneWhen(security, "danger", "success"), IncidentsPath),
		metric("Platform Maintenance Due", maintenance, "Templates at or past their date", toneWhen(maintenance, "warning", "neutral"), MaintenancePath))}

	// A critical row leads to where its next step is taken: its incident, the
	// support queue for a ticket's, and otherwise the Admin's own plan.
	now := pagedraw.Table("Critical Now", "Nothing critical is open. Incidents and critical tickets appear here the moment they are detected.", "Work", "Kind", "Next step")
	if err := d.each(ctx, "critical work", `SELECT reference, title, category, status, next_action, incident_id, ticket_id FROM admin_ops_work_item
WHERE status = ANY($1) AND severity = $2 ORDER BY scheduled_date, id LIMIT $3`, []any{r.ActiveWorkStatuses, r.Critical, deskRows}, func(row pgx.Rows) error {
		var reference, title, category, status, next string
		var incident, ticket *string
		if err := row.Scan(&reference, &title, &category, &status, &next, &incident, &ticket); err != nil {
			return err
		}
		href := MyPlanPath
		if incident != nil && *incident != "" {
			href = IncidentsPath + "/" + *incident
		} else if ticket != nil && *ticket != "" {
			href = SupportPath
		}
		if next == "" {
			next = label(rules.WorkItemStatuses, status)
		}
		out.critical = true
		now.Rows = append(now.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: reference + " · " + title, Href: href, Strong: true},
			{Text: label(rules.WorkItemCategories, category)}, {Text: next, Href: href}}})
		return nil
	}); err != nil {
		return out, err
	}
	now.HeaderLink = &screensv1.PageLink{Text: "All incidents", Href: IncidentsPath}

	recent := pagedraw.Table("Recent Incidents", "No open incidents. Server errors, broken routes, SLO breaches and failed jobs are detected automatically.",
		"Incident", "Times seen", "Status")
	if err := d.each(ctx, "recent incidents", `SELECT id, reference, title, occurrence_count, severity, status FROM admin_system_incident
WHERE NOT status = ANY($1) ORDER BY last_detected_at DESC, id LIMIT $2`, []any{rules.ClosedIncidentStatuses, deskRows}, func(row pgx.Rows) error {
		var id, reference, title, severity, status string
		var times int
		if err := row.Scan(&id, &reference, &title, &times, &severity, &status); err != nil {
			return err
		}
		tone := map[string]string{"critical": "danger", "high": "warning"}[severity]
		if tone == "" {
			tone = "info"
		}
		recent.Rows = append(recent.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: reference + " · " + title, Href: IncidentsPath + "/" + id},
			{Text: fmt.Sprintf("%d×", times)}, {Text: label(rules.IncidentStatuses, status), Badge: true, Tone: tone}}})
		return nil
	}); err != nil {
		return out, err
	}
	signins, err := d.signins(ctx, query)
	if err != nil {
		return out, err
	}
	out.blocks = append([]*screensv1.PageBlock{pagedraw.Block(now), pagedraw.Block(recent)}, signins...)
	return out, nil
}

// signins is the sign-ins panel: fourteen days and eight weeks, newest
// first, every one listed even when nobody signed in.
func (d *deskRead) signins(ctx context.Context, query url.Values) ([]*screensv1.PageBlock, error) {
	perDay := map[string]int{}
	first := d.monday.AddDate(0, 0, -7*(loginWeeks-1))
	if err := d.each(ctx, "sign-ins", `SELECT (e.at AT TIME ZONE '`+homecountry.ZoneName+`')::date, count(*) FROM login_event e JOIN "user" u ON u.id = e.user_id
WHERE u.deleted_at IS NULL AND e.at >= ($1::date::timestamp AT TIME ZONE '`+homecountry.ZoneName+`') GROUP BY 1`, []any{first}, func(row pgx.Rows) error {
		var day time.Time
		var n int
		if err := row.Scan(&day, &n); err != nil {
			return err
		}
		perDay[day.Format(time.DateOnly)] = n
		return nil
	}); err != nil {
		return nil, err
	}
	within := func(from time.Time, days int) int {
		n := 0
		for i := range days {
			n += perDay[from.AddDate(0, 0, i).Format(time.DateOnly)]
		}
		return n
	}
	var last7 int
	if err := d.db.QueryRow(ctx, `SELECT count(*) FROM login_event e JOIN "user" u ON u.id = e.user_id WHERE u.deleted_at IS NULL AND e.at >= $1`,
		d.now.AddDate(0, 0, -7)).Scan(&last7); err != nil {
		return nil, fmt.Errorf("adminops: the week's sign-ins: %w", err)
	}
	days := pagedraw.Table("Sign-ins", "", "Day", "Sign-ins")
	days.Subtitle = fmt.Sprintf("%d today · %d this week · %d in 7 days", within(d.today, 1), within(d.monday, 7), last7)
	for back := range loginDays {
		day := d.today.AddDate(0, 0, -back)
		days.Rows = append(days.Rows, pagedraw.Row(day.Format("Mon 2 Jan"), fmt.Sprint(within(day, 1))))
	}
	weeks := pagedraw.Table("", "", "Week of", "Sign-ins")
	for back := range loginWeeks {
		week := d.monday.AddDate(0, 0, -7*back)
		weeks.Rows = append(weeks.Rows, pagedraw.Row(week.Format("2 Jan"), fmt.Sprint(within(week, 7))))
	}
	return []*screensv1.PageBlock{pagedraw.Paged(days, query, "signins_page"), pagedraw.Block(weeks)}, nil
}

// each reads rows one at a time.
func (d *deskRead) each(ctx context.Context, what, sql string, args []any, scan func(pgx.Rows) error) error {
	list, err := d.db.Query(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("adminops: the dashboard's %s: %w", what, err)
	}
	defer list.Close()
	for list.Next() {
		if err := scan(list); err != nil {
			return fmt.Errorf("adminops: the dashboard's %s: %w", what, err)
		}
	}
	if err := list.Err(); err != nil {
		return fmt.Errorf("adminops: the dashboard's %s: %w", what, err)
	}
	return nil
}

// workCounts are the year's work in somebody's plan, by horizon.
type workCounts struct {
	week, month, evidence                int
	monthPlan, monthDone, quarter, qDone int
	year, yearDone                       int
}

// business is the Platform Business Overview.
func (d *deskRead) business(ctx context.Context, query url.Values) ([]*screensv1.PageBlock, error) {
	r := rules.Dashboard
	if err := d.db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE current_fy_ssa_status IS DISTINCT FROM 'done')
FROM school WHERE deleted_at IS NULL AND operational_status IN ('active', 'reopened')`).Scan(&d.schools, &d.withoutSSA); err != nil {
		return nil, fmt.Errorf("adminops: the dashboard's schools: %w", err)
	}
	month := time.Date(d.today.Year(), d.today.Month(), 1, 0, 0, 0, 0, time.UTC)
	quarter := "Q" + strconv.Itoa((int(d.today.Month())+2)/3%4+1)
	on := `COALESCE((scheduled_date AT TIME ZONE '` + homecountry.ZoneName + `')::date, planned_date)`
	w := &d.work
	if err := d.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE `+on+` BETWEEN $2 AND $3), count(*) FILTER (WHERE `+on+` BETWEEN $4 AND $5),
  count(*) FILTER (WHERE status = ANY($6) AND evidence_status = 'none'),
  count(*) FILTER (WHERE planned_month = $7), count(*) FILTER (WHERE planned_month = $7 AND status = ANY($6)),
  count(*) FILTER (WHERE quarter = $8), count(*) FILTER (WHERE quarter = $8 AND status = ANY($6)),
  count(*), count(*) FILTER (WHERE status = ANY($6))
FROM activity WHERE deleted_at IS NULL AND fy = $1 AND status = ANY($9) AND `+workcount.Dated(""),
		d.fy, d.monday, d.monday.AddDate(0, 0, 6), month, month.AddDate(0, 1, -1), r.CompletedStatuses, int(d.today.Month()), quarter, workcount.Rules.Planned).
		Scan(&w.week, &w.month, &w.evidence, &w.monthPlan, &w.monthDone, &w.quarter, &w.qDone, &w.year, &w.yearDone); err != nil {
		return nil, fmt.Errorf("adminops: the dashboard's work: %w", err)
	}
	var due int64
	if err := d.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status LIKE 'submitted%'), COALESCE(sum(total_amount) FILTER (WHERE status = 'confirmed_for_advance'), 0)::bigint
FROM weekly_fund_request WHERE fy = $1`, d.fy).Scan(&d.fundWaiting, &due); err != nil {
		return nil, fmt.Errorf("adminops: the dashboard's fund requests: %w", err)
	}
	var partners int
	if err := d.db.QueryRow(ctx, `SELECT count(*) FROM partner WHERE deleted_at IS NULL AND active_status`).Scan(&partners); err != nil {
		return nil, fmt.Errorf("adminops: the dashboard's partners: %w", err)
	}
	first := (int(d.today.Month())-1)/3*3 + 1
	var weekCost, monthCost, quarterCost, yearCost int64
	if err := d.db.QueryRow(ctx, `SELECT COALESCE(sum(l.amount) FILTER (WHERE l.planned_date BETWEEN $2 AND $3), 0)::bigint,
  COALESCE(sum(l.amount) FILTER (WHERE l.month = $4), 0)::bigint, COALESCE(sum(l.amount) FILTER (WHERE l.month = ANY($5)), 0)::bigint, COALESCE(sum(l.amount), 0)::bigint
FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id
WHERE l.fiscal_year = $1 AND a.deleted_at IS NULL AND NOT a.status = ANY($6)`,
		d.fy, d.monday, d.monday.AddDate(0, 0, 6), int(d.today.Month()), []int{first, first + 1, first + 2}, r.NonFundableStatuses).Scan(&weekCost, &monthCost, &quarterCost, &yearCost); err != nil {
		return nil, fmt.Errorf("adminops: the dashboard's budget: %w", err)
	}
	today, err := d.todaysWork(ctx)
	if err != nil {
		return nil, err
	}
	schools, err := d.prioritySchools(ctx)
	if err != nil {
		return nil, err
	}
	clusters, err := d.clusters(ctx)
	if err != nil {
		return nil, err
	}
	progress, err := d.progress(ctx, query.Get("progress_period"))
	if err != nil {
		return nil, err
	}
	ssa, err := d.interventions(ctx)
	if err != nil {
		return nil, err
	}
	money := func(n int64) string { return budgetpage.CompactIn(homecountry.Currency, n) }
	metric := func(label, value, helper, href string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: value, Helper: helper, Href: href}
	}
	heading := pagedraw.Card("Platform Business Overview", "", pagedraw.Text("Use the business workspaces in the sidebar to read, write and execute actions across the platform.", ""))
	return slices.Concat([]*screensv1.PageBlock{heading}, today, []*screensv1.PageBlock{schools, clusters}, progress, []*screensv1.PageBlock{ssa,
		pagedraw.Strip("Partner Support Overview", metric("Assigned Partners", fmt.Sprint(partners), "Active", "/partners"),
			metric("Planned Visits", fmt.Sprint(w.month), "This month", ""), metric("Evidence Pending", fmt.Sprint(w.evidence), "Submissions", ""),
			metric("Payments Due", money(due), "This month", "")),
		pagedraw.Strip("Budget & Fund Request Snapshot", metric("This Week", money(weekCost), "Planned value", "/finance/fund-allocation"),
			metric("This Month", money(monthCost), "Planned value", ""), metric("This Quarter", money(quarterCost), "Planned value", ""),
			metric("This FY", money(yearCost), "Planned value", "")),
		d.attention(), d.recommended(),
		pagedraw.Card("Quick Actions", "", pagedraw.Links("Schedule Activity", "/planning", "Create Cluster", "/clusters", "New Request", "/fund-requests/weekly")),
		d.targets(),
		pagedraw.Strip("Execution Summary", metric("This Week", fmt.Sprint(w.week), "scheduled", ""), metric("This Month", fmt.Sprint(w.month), "scheduled", ""),
			metric("This Quarter", fmt.Sprint(w.quarter), "scheduled", ""), metric("This FY", fmt.Sprint(w.year), "scheduled", ""))}), nil
}

// todaysWork is Today's Priorities and Upcoming Today: what is scheduled for
// today across the country.
func (d *deskRead) todaysWork(ctx context.Context) ([]*screensv1.PageBlock, error) {
	r := rules.Dashboard
	priorities := pagedraw.Table("Today’s Priorities", "Nothing scheduled for today. Your next scheduled activity will appear here.", "Activity", "Time", "Related to", "Status")
	priorities.HeaderLink = &screensv1.PageLink{Text: "View Calendar", Href: "/calendar"}
	upcoming := &screensv1.PageDataRows{}
	if err := d.each(ctx, "work today", `SELECT a.activity_type, a.scheduled_date, COALESCE(s.name, ''), COALESCE(d.name, ''), COALESCE(a.focus_intervention, ''), a.status
FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN district d ON d.id = s.district_id
WHERE a.deleted_at IS NULL AND a.fy = $1 AND NOT a.status = ANY($2) AND (a.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date = $3
ORDER BY a.scheduled_date, a.id LIMIT $4`, []any{d.fy, r.NotInPlanStatuses, d.today, prioritiesShown}, func(row pgx.Rows) error {
		var kind, school, district, focus, status string
		var at time.Time
		if err := row.Scan(&kind, &at, &school, &district, &focus, &status); err != nil {
			return err
		}
		clock := at.In(homecountry.Zone()).Format("03:04 PM")
		state, tone := "Scheduled", "info"
		switch {
		case slices.Contains(r.CompletedStatuses, status):
			state, tone = "Completed", "success"
		case status == "in_progress" || status == "completion_started":
			state, tone = "Started", "warning"
		}
		about := school
		if about == "" {
			about = "—"
		}
		priorities.Rows = append(priorities.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: label(r.ActivityTypes, kind), Strong: true},
			{Text: clock}, {Text: about}, {Text: state, Badge: true, Tone: tone}}})
		if len(upcoming.Rows) < upcomingShown {
			where := "General Coaching"
			if focus != "" {
				where = schooldirectory.InterventionLabel(focus)
			}
			if district != "" {
				where += " · " + district
			}
			title := school
			if title == "" {
				title = "Cluster Activity"
			}
			upcoming.Rows = append(upcoming.Rows, &screensv1.PageDataRow{Label: title, Meta: where, Value: clock})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	priorities.Subtitle = fmt.Sprintf("%d scheduled today", len(priorities.Rows))
	next := pagedraw.Text("Nothing scheduled for today.", "")
	if len(upcoming.Rows) > 0 {
		next = &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: upcoming}}
	}
	return []*screensv1.PageBlock{pagedraw.Block(priorities),
		pagedraw.Card("Upcoming Today", "", next, pagedraw.Links("View all today’s activities", "/planning"))}, nil
}

// prioritySchools is the worst five of the open SSA recommendations, then the
// schools with no assessment this year.
func (d *deskRead) prioritySchools(ctx context.Context) (*screensv1.PageBlock, error) {
	t := pagedraw.Table("Priority Schools", "No priority schools in this scope.", "School ID", "School", "District", "Weakest area", "Readiness", "Action")
	t.HeaderLink = &screensv1.PageLink{Text: "View all priority schools", Href: "/schools"}
	var seen []string
	add := func(id, code, name, district, weakest, readiness, tone, action, href string) {
		seen = append(seen, id)
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: code}, {Text: name, Href: "/schools/" + code, Strong: true}, {Text: district},
			{Text: weakest}, {Text: readiness, Badge: true, Tone: tone}, {Text: action, Href: href}}})
	}
	if err := d.each(ctx, "priority schools", `SELECT s.id, COALESCE(s.school_id, ''), s.name, COALESCE(d.name, '—'), r.intervention, r.score_band
FROM ssa_recommendation r JOIN school s ON s.id = r.school_id LEFT JOIN district d ON d.id = s.district_id
WHERE r.state = ANY($1) AND r.fy = $2 AND s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened')
ORDER BY r.rank, r.score, s.name, r.id LIMIT $3`, []any{rules.Dashboard.LiveRecommendationStates, d.fy, deskRows}, func(row pgx.Rows) error {
		var id, code, name, district, intervention, band string
		if err := row.Scan(&id, &code, &name, &district, &intervention, &band); err != nil {
			return err
		}
		tone := map[string]string{"critical": "danger", "warning": "warning"}[strings.ToLower(band)]
		if tone == "" {
			tone = "success"
		}
		if band == "" {
			band = "Assessed"
		}
		add(id, code, name, district, schooldirectory.InterventionLabel(intervention), band, tone, "Plan support", "/planning")
		return nil
	}); err != nil {
		return nil, err
	}
	if left := deskRows - len(t.Rows); left > 0 {
		if err := d.each(ctx, "schools not assessed", `SELECT s.id, COALESCE(s.school_id, ''), s.name, COALESCE(d.name, '—') FROM school s LEFT JOIN district d ON d.id = s.district_id
WHERE s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') AND s.current_fy_ssa_status IS DISTINCT FROM 'done' AND NOT s.id = ANY($1)
ORDER BY s.name, s.id LIMIT $2`, []any{append([]string{}, seen...), left}, func(row pgx.Rows) error {
			var id, code, name, district string
			if err := row.Scan(&id, &code, &name, &district); err != nil {
				return err
			}
			add(id, code, name, district, "Not assessed", "No SSA", "warning", "Collect SSA", "/planning?intent=ssa")
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return pagedraw.Block(t), nil
}

// clusters is Cluster Performance: the average of this year's SSA records at
// each cluster's schools.
func (d *deskRead) clusters(ctx context.Context) (*screensv1.PageBlock, error) {
	t := pagedraw.Table("Cluster Performance", "No clusters configured yet.", "Cluster", "Avg SSA", "Trend", "Status")
	t.HeaderLink = &screensv1.PageLink{Text: "View All", Href: "/clusters"}
	return pagedraw.Block(t), d.each(ctx, "clusters", `SELECT c.id, c.name, (SELECT avg(r.average_score)::float8 FROM school_cluster_assignment a
   JOIN ssa_record r ON r.school_id = a.school_id AND r.fy = $1 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' WHERE a.cluster_id = c.id)
FROM cluster c WHERE c.deleted_at IS NULL ORDER BY c.name, c.id LIMIT $2`, []any{d.fy, deskRows}, func(row pgx.Rows) error {
		var id, name string
		var average *float64
		if err := row.Scan(&id, &name, &average); err != nil {
			return err
		}
		score, state, tone := "Not measured", "No SSA", "warning"
		if average != nil {
			score, state = strconv.FormatFloat(*average, 'f', 1, 64)+"/10", "Attention"
			if *average >= 5 {
				state, tone = "Good", "success"
			}
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: name, Href: "/clusters/" + id, Strong: true}, {Text: score},
			{Text: "History unavailable"}, {Text: state, Badge: true, Tone: tone}}})
		return nil
	})
}

type bucket struct {
	label      string
	start, end time.Time
}

// buckets is planning_progress.buckets_for: a period's stretches, oldest
// first. The year begins in October.
func buckets(p progressPeriod, today, monday time.Time) []bucket {
	out := make([]bucket, 0, p.Buckets)
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	year := func(at time.Time) int {
		if at.Month() >= time.October {
			return at.Year() + 1
		}
		return at.Year()
	}
	for back := p.Buckets - 1; back >= 0; back-- {
		switch p.Key {
		case "month":
			start := month.AddDate(0, -back, 0)
			out = append(out, bucket{start.Format("Jan 06"), start, start.AddDate(0, 1, -1)})
		case "quarter":
			start := month.AddDate(0, -((int(month.Month())-1)%3)-3*back, 0)
			out = append(out, bucket{fmt.Sprintf("%d Q%d", year(start), (int(start.Month())+2)/3%4+1), start, start.AddDate(0, 3, -1)})
		case "fy":
			y := year(today) - back
			out = append(out, bucket{fmt.Sprintf("FY %d", y), time.Date(y-1, time.October, 1, 0, 0, 0, 0, time.UTC), time.Date(y, time.September, 30, 0, 0, 0, 0, time.UTC)})
		default:
			start := monday.AddDate(0, 0, -7*back)
			out = append(out, bucket{start.Format("02 Jan"), start, start.AddDate(0, 0, 6)})
		}
	}
	return out
}

// progress is Planning Progress over the period chosen, the week's when it is
// not one of them. A stretch with nothing planned says so, never 0%.
func (d *deskRead) progress(ctx context.Context, asked string) ([]*screensv1.PageBlock, error) {
	periods := rules.Dashboard.ProgressPeriods
	chosen := periods[max(0, slices.IndexFunc(periods, func(p progressPeriod) bool { return p.Key == strings.ToLower(asked) }))]
	tabs := &screensv1.PageLinkTabs{}
	for _, p := range periods {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: p.Label, Href: dashboardPath + "?progress_period=" + p.Key, Active: p.Key == chosen.Key})
	}
	windows := buckets(chosen, d.today, d.monday)
	totals, done := make([]int, len(windows)), make([]int, len(windows))
	if err := d.each(ctx, "planning progress", `SELECT planned_date, count(*), count(*) FILTER (WHERE status = ANY($3)) FROM activity
WHERE deleted_at IS NULL AND planned_date BETWEEN $1 AND $2 GROUP BY 1`,
		[]any{windows[0].start, windows[len(windows)-1].end, rules.Dashboard.CompletedStatuses}, func(row pgx.Rows) error {
			var day time.Time
			var n, finished int
			if err := row.Scan(&day, &n, &finished); err != nil {
				return err
			}
			for i, w := range windows {
				if !day.Before(w.start) && !day.After(w.end) {
					totals[i] += n
					done[i] += finished
				}
			}
			return nil
		}); err != nil {
		return nil, err
	}
	chart := &screensv1.PageChart{Title: "Planning Progress", Subtitle: chosen.Description, Max: 100, AxisTitle: "Completed %"}
	series := &screensv1.PageSeries{Name: "Completion"}
	t := pagedraw.Table("", "", "Period", "Planned", "Completed", "Completion")
	for i, w := range windows {
		share, words := 0.0, "Nothing planned"
		if totals[i] > 0 {
			share = math.RoundToEven(float64(done[i]) * 100 / float64(totals[i]))
			words = fmt.Sprintf("%.0f%%", share)
		}
		chart.Categories, series.Values = append(chart.Categories, w.label), append(series.Values, share)
		t.Rows = append(t.Rows, pagedraw.Row(w.label, fmt.Sprint(totals[i]), fmt.Sprint(done[i]), words))
	}
	chart.Series = []*screensv1.PageSeries{series}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}, {Kind: &screensv1.PageBlock_Chart{Chart: chart}}, pagedraw.Block(t)}, nil
}

// interventions is the SSA Performance Snapshot: the strongest and weakest
// interventions this year, beside last year's; one not measured yet this
// year is ranked on last year's.
func (d *deskRead) interventions(ctx context.Context) (*screensv1.PageBlock, error) {
	year, _ := strconv.Atoi(d.fy)
	before := strconv.Itoa(year - 1)
	means := map[[2]string]float64{}
	if err := d.each(ctx, "SSA scores", `WITH latest AS (SELECT DISTINCT ON (r.school_id, r.fy) r.id, r.fy FROM ssa_record r JOIN school s ON s.id = r.school_id
  WHERE s.deleted_at IS NULL AND r.fy = ANY($1) AND r.deleted_at IS NULL AND r.verification_status = ANY($2)
  ORDER BY r.school_id, r.fy, r.date_of_ssa DESC, r.created_at DESC, r.id DESC)
SELECT l.fy, c.intervention, round(avg(c.score)::numeric, 2)::float8 FROM latest l JOIN ssa_score c ON c.ssa_record_id = l.id WHERE c.score IS NOT NULL GROUP BY 1, 2`,
		[]any{[]string{d.fy, before}, rules.Dashboard.CurrentSSAStatuses}, func(row pgx.Rows) error {
			var fy, key string
			var mean float64
			if err := row.Scan(&fy, &key, &mean); err != nil {
				return err
			}
			means[[2]string{fy, key}] = mean
			return nil
		}); err != nil {
		return nil, err
	}
	type reading struct {
		name, was string
		now       float64
	}
	var all []reading
	hadBefore := false
	for _, choice := range rules.Dashboard.Interventions {
		current, measured := means[[2]string{d.fy, choice[0]}]
		previous, had := means[[2]string{before, choice[0]}]
		hadBefore = hadBefore || had
		switch {
		case measured && had:
			all = append(all, reading{choice[1], fmt.Sprintf("%.1f in %s", previous, yearLabel(year-1)), current})
		case measured:
			all = append(all, reading{choice[1], "", current})
		case had:
			all = append(all, reading{choice[1], "Not measured yet this year", previous})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].now != all[j].now {
			return all[i].now > all[j].now
		}
		return all[i].name < all[j].name
	})
	best := all[:min(len(all), extremes)]
	weakest := slices.Clone(all[len(best):])
	weakest = weakest[max(0, len(weakest)-extremes):]
	slices.Reverse(weakest)
	group := func(title, empty string, list []reading) []*screensv1.PagePanelItem {
		items := []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Heading{Heading: title}}}
		if len(list) == 0 {
			return append(items, pagedraw.Text(empty, ""))
		}
		for _, x := range list {
			value := fmt.Sprintf("%.1f", x.now)
			if x.was != "" {
				value += " · " + x.was
			}
			items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: &screensv1.PageMeter{Label: x.name, Value: value, Fraction: min(1, x.now/10)}}})
		}
		return items
	}
	years := yearLabel(year)
	if hadBefore {
		years += " beside " + yearLabel(year-1)
	}
	items := append(group("Best performing interventions", "No verified SSA scores yet.", best),
		group("Weakest interventions", "No low-performing interventions identified.", weakest)...)
	return pagedraw.Card("SSA Performance Snapshot", years, append(items, pagedraw.Links("View Report", "/reports"))...), nil
}

// yearLabel is fy_label: "FY 2025/26" for the year that ends in 2026.
func yearLabel(end int) string { return fmt.Sprintf("FY %d/%02d", end-1, end%100) }

func many(n int, one, more string) string {
	if n == 1 {
		return one
	}
	return more
}

// attention is Attention Needed: what is open now, and nothing when all is
// clear.
func (d *deskRead) attention() *screensv1.PageBlock {
	links := &screensv1.PageLinks{}
	add := func(text, caption, href string) {
		links.Links = append(links.Links, &screensv1.PageLink{Text: text, Caption: caption, Href: href})
	}
	if d.withoutSSA > 0 {
		add(fmt.Sprintf("%d schools", d.withoutSSA), "Missing a verified SSA this year", countrySSA)
	}
	if d.fundWaiting > 0 {
		add(fmt.Sprintf("%d fund requests", d.fundWaiting), "Awaiting approval", "/fund-requests/weekly")
	}
	if d.work.evidence > 0 {
		add(fmt.Sprintf("%d evidence submissions", d.work.evidence), "Not yet uploaded", "/evidence/")
	}
	if len(links.Links) == 0 {
		return pagedraw.Card("Attention Needed", "", pagedraw.Text("Nothing needs attention right now.", ""))
	}
	return pagedraw.Card("Attention Needed", fmt.Sprintf("%d open", len(links.Links)), &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: links}})
}

// recommended is Next Recommended Action, from the same counts.
func (d *deskRead) recommended() *screensv1.PageBlock {
	title, detail, label, href := "All critical queues are clear", "Nothing needs action right now.", "Review system health", "/system-health"
	switch {
	case d.fundWaiting > 0:
		title = "Confirm pending fund " + many(d.fundWaiting, "request", "requests")
		detail = fmt.Sprintf("%d weekly fund %s awaiting approval.", d.fundWaiting, many(d.fundWaiting, "request", "requests"))
		label, href = "Review Fund Requests", "/fund-requests/weekly"
	case d.withoutSSA > 0:
		title = "Close the SSA coverage gap"
		detail = fmt.Sprintf("%d %s missing a verified SSA this year.", d.withoutSSA, many(d.withoutSSA, "school", "schools"))
		label, href = "Open Country Profile", countrySSA
	case d.work.evidence > 0:
		title = "Upload outstanding evidence"
		detail = fmt.Sprintf("%d completed %s still need evidence.", d.work.evidence, many(d.work.evidence, "activity", "activities"))
		label, href = "Go to Evidence", "/evidence/"
	}
	return pagedraw.Card("Next Recommended Action", title, pagedraw.Text(detail, ""), pagedraw.Links(label, href))
}

// targets is Team Target Progress: the share of the plan done by month,
// quarter and year.
func (d *deskRead) targets() *screensv1.PageBlock {
	list := &screensv1.PageDataRows{}
	for _, h := range []struct {
		name        string
		total, done int
	}{{"Monthly Target", d.work.monthPlan, d.work.monthDone}, {"Quarterly Target", d.work.quarter, d.work.qDone}, {"FY Target", d.work.year, d.work.yearDone}} {
		share := budgetpage.Percentage(int64(h.done), int64(h.total))
		state, tone := "Behind", "danger"
		if share >= 60 {
			state, tone = "On track", "success"
		} else if share >= 40 {
			state, tone = "At risk", "warning"
		}
		value := fmt.Sprintf("%d%%", share)
		if h.total == 0 {
			state, tone, value = "Nothing planned", "neutral", "N/A"
		}
		list.Rows = append(list.Rows, &screensv1.PageDataRow{Label: h.name, Meta: state, Value: value, Tone: tone})
	}
	return pagedraw.Card("Team Target Progress", "", &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: list}})
}
