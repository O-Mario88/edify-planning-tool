package dashboard

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmerollout"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// LeadDrawer is the read-only drawers the Programme Lead dashboard's views
// open over the lead's own team (pl_dashboard_service.drilldown), and
// CCEODrawer the one an officer's View opens
// (pl_analytics_service.drilldown's "cceo").
type (
	LeadDrawer struct{ s *Service }
	CCEODrawer struct{ s *Service }
)

// LeadDrawerPath and CCEODrawerPath are where they open.
const (
	LeadDrawerPath = leadDrillPath
	CCEODrawerPath = cceoDrillPath
)

// NewLeadDrawer and NewCCEODrawer are the drawers over db.
func NewLeadDrawer(db schooldirectory.Querier, now func() time.Time) LeadDrawer {
	return LeadDrawer{NewService(db, now)}
}

func NewCCEODrawer(db schooldirectory.Querier, now func() time.Time) CCEODrawer {
	return CCEODrawer{NewService(db, now)}
}

const (
	drawerActivities = 150
	riskShown        = 20
	approvalsShown   = 15
)

// forLead reads the team a drawer is about, for the roles that may ask.
func (s *Service) forLead(ctx context.Context, p auth.Principal, query url.Values) (*leadCtx, error) {
	if p.ActiveRole != rules.Lead.Role && p.ActiveRole != "Admin" {
		return nil, pagegate.ErrNotAvailable
	}
	now := s.now()
	fy := strings.TrimSpace(query.Get("fy"))
	if !slices.Contains(schooldirectory.FYOptions(now), fy) {
		fy = operationalFY(now)
	}
	return s.leadContext(ctx, p, fy, now)
}

func drawer(title, subtitle string, blocks ...*screensv1.PageBlock) *screensv1.PageDrawer {
	d := &screensv1.PageDrawer{Title: title, Subtitle: subtitle, CancelLabel: "Close"}
	for _, b := range blocks {
		d.Items = append(d.Items, &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Block{Block: b}})
	}
	return d
}

// Drawer answers approvals, cceos, overload, leave_conflicts, week and
// sf_backlog; anything else is the approvals.
func (d LeadDrawer) Drawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, bool, error) {
	s := d.s
	c, err := s.forLead(ctx, p, query)
	if err != nil {
		return nil, true, err
	}
	switch strings.TrimSpace(query.Get("drill")) {
	case "cceos":
		people, err := s.officerFigures(ctx, c)
		if err == nil {
			err = s.withDelivery(ctx, c, people)
		}
		if err != nil {
			return nil, true, err
		}
		t := pagedraw.Table("", "No supervised CCEOs.", "CCEO", "District", "Schools", "Verified", "Backlog", "Risk")
		for _, r := range people {
			district := r.district
			if district == "" {
				district = "—"
			}
			row := pagedraw.Row(r.name, district, fmt.Sprint(len(r.schools)), fmt.Sprintf("%d of %d", r.verified, r.planned), fmt.Sprint(r.backlog))
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: r.risk, Badge: true, Tone: riskTone(r.risk)})
			t.Rows = append(t.Rows, row)
		}
		return drawer("Your officers", fmt.Sprintf("%d supervised CCEOs · FY %s", len(c.team), c.fy), pagedraw.Paged(t, query, "cceos_page")), true, nil
	case "overload":
		heavy, err := s.overloaded(ctx, c)
		if err != nil {
			return nil, true, err
		}
		t := pagedraw.Table("", "No overloaded staff.", "Officer", "Schools", "This week")
		for _, x := range heavy {
			t.Rows = append(t.Rows, pagedraw.Row(x.name, fmt.Sprint(x.schools), fmt.Sprint(x.week)))
		}
		return drawer("Overloaded officers", "Above healthy school or weekly capacity", pagedraw.Block(t)), true, nil
	case "leave_conflicts":
		conflicts, err := s.leaveConflicts(ctx, c)
		if err != nil {
			return nil, true, err
		}
		t := pagedraw.Table("", "No leave overlaps scheduled work.", "Officer", "Leave", "Status", "Scheduled")
		for _, x := range conflicts {
			t.Rows = append(t.Rows, pagedraw.Row(x.name, shortDay(&x.start)+"–"+shortDay(&x.end), x.status, fmt.Sprint(x.activities)))
		}
		return drawer("Leave conflicts", fmt.Sprintf("Leave in the next %d days that overlaps scheduled work", rules.Lead.LeaveLookaheadDays), pagedraw.Block(t)), true, nil
	case "sf_backlog":
		t, n, err := s.drawerWork(ctx, c, `a.status = ANY($4) AND a.activity_type = ANY($5) AND COALESCE(a.salesforce_activity_id, '') = ''`,
			rules.Lead.CompletedStatuses, slices.Concat(rules.Lead.VisitTypes, rules.Lead.TrainingTypes))
		if err != nil {
			return nil, true, err
		}
		return drawer("Activity SF IDs pending", fmt.Sprintf("%d completed activities without an Activity SF ID", n), pagedraw.Paged(t, query, "activities_page")), true, nil
	case "week":
		monday := c.today.AddDate(0, 0, -((int(c.today.Weekday()) + 6) % 7))
		t, n, err := s.drawerWork(ctx, c, `COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date) BETWEEN $4 AND $5`,
			monday, monday.AddDate(0, 0, 6))
		if err != nil {
			return nil, true, err
		}
		return drawer("Your team this week", fmt.Sprintf("%d scheduled", n), pagedraw.Paged(t, query, "activities_page")), true, nil
	}
	t, err := s.approvals(ctx, c)
	if err != nil {
		return nil, true, err
	}
	return drawer("Waiting on your approval", "Each opens the page where it is decided", pagedraw.Block(t)), true, nil
}

// drawerWork is the team's work this year that meets a condition: the first
// of it, and how much there is.
func (s *Service) drawerWork(ctx context.Context, c *leadCtx, where string, args ...any) (*screensv1.PageTable, int, error) {
	where = `a.fy = $1 AND a.deleted_at IS NULL AND ` + ownedBy("$2") + ` AND ` + where
	args = append([]any{c.fy, c.teamIDs, drawerActivities}, args...)
	list, err := s.db.Query(ctx, `SELECT a.activity_type, COALESCE(s.school_id, ''), COALESCE(s.name, ''),
  COALESCE(NULLIF(a.responsible_staff_id, ''), a.monitored_by_staff_id, ''), COALESCE(a.status, ''), count(*) OVER ()
FROM activity a LEFT JOIN school s ON s.id = a.school_id WHERE `+where+` ORDER BY a.planned_date DESC NULLS LAST, a.id LIMIT $3`, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("dashboard: the team's work: %w", err)
	}
	defer list.Close()
	owners := c.owners()
	t := pagedraw.Table("", "Nothing here.", "Activity", "School ID", "School", "Owner", "Status")
	total := 0
	for list.Next() {
		var kind, code, school, who, status string
		if err := list.Scan(&kind, &code, &school, &who, &status, &total); err != nil {
			return nil, 0, fmt.Errorf("dashboard: the team's work: %w", err)
		}
		at := &screensv1.PageCell{Text: "—"}
		if code != "" {
			at = &screensv1.PageCell{Text: school, Href: "/schools/" + code}
		} else {
			code = "—"
		}
		name := "—"
		if id := owners[who]; id != "" {
			name = c.nameOf(id)
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: myplan.TypeLabel(kind)}, {Text: code}, at, {Text: name},
			{Text: titled(status)}}})
	}
	return t, total, list.Err()
}

func titled(status string) string {
	parts := strings.Fields(strings.ReplaceAll(status, "_", " "))
	for i, w := range parts {
		parts[i] = sentence(w)
	}
	return strings.Join(parts, " ")
}

// approvals is approval_queue: the officers' weekly fund requests, then
// their completed work to confirm.
func (s *Service) approvals(ctx context.Context, c *leadCtx) (*screensv1.PageTable, error) {
	owners := c.owners()
	t := pagedraw.Table("", "Nothing is waiting on your approval.", "Officer", "Waiting", "Amount", "Open")
	add := func(who, what, amount, label, href string) {
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: who, Strong: true}, {Text: what}, {Text: amount}, {Text: label, Href: href}}})
	}
	list, err := s.db.Query(ctx, `SELECT responsible_user, week_start_date, COALESCE(total_amount, 0)::bigint FROM weekly_fund_request
WHERE status = 'submitted_to_pl' AND responsible_user = ANY($1) ORDER BY week_start_date LIMIT $2`, c.teamUserIDs, approvalsShown)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the officers' fund requests: %w", err)
	}
	defer list.Close()
	for list.Next() {
		var who string
		var week time.Time
		var amount int64
		if err := list.Scan(&who, &week, &amount); err != nil {
			return nil, fmt.Errorf("dashboard: an officer's fund request: %w", err)
		}
		money := "—"
		if amount != 0 {
			money = homecountry.Currency + " " + comma(int(amount))
		}
		add(c.nameOf(owners[who]), "Week of "+shortDay(&week), money, "Open Fund Approvals", "/fund-approvals")
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the officers' fund requests: %w", err)
	}
	waiting, err := plreview.NewService(s.db, func() time.Time { return c.now }).WaitingOwners(ctx, c.p)
	if err != nil {
		return nil, err
	}
	byOwner := map[string]int{}
	var order []string
	for _, id := range waiting {
		if byOwner[id] == 0 {
			order = append(order, id)
		}
		byOwner[id]++
	}
	for _, id := range order[:min(len(order), approvalsShown)] {
		n := byOwner[id]
		add(c.nameOf(owners[id]), fmt.Sprintf("%d completed %s", n, words(n, "activity", "activities")), "—", "Open Completion Reviews", "/pl/review-queue")
	}
	return t, nil
}

// Drawer is one supervised officer's performance and the schools in their
// portfolio carrying a problem, worst first.
func (d CCEODrawer) Drawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, bool, error) {
	s := d.s
	if strings.TrimSpace(query.Get("drill")) != "cceo" {
		return nil, false, nil
	}
	c, err := s.forLead(ctx, p, query)
	if err != nil {
		return nil, true, err
	}
	people, err := s.officerFigures(ctx, c)
	if err != nil {
		return nil, true, err
	}
	i := slices.IndexFunc(people, func(r officerFigures) bool { return r.staffID == strings.TrimSpace(query.Get("id")) })
	if i < 0 {
		return nil, true, pagegate.ErrNotAvailable
	}
	r := people[i]
	average := "—"
	if r.avgSSA != nil {
		average = strconv.FormatFloat(*r.avgSSA, 'f', 1, 64) + "/10"
	}
	atRisk, err := s.riskList(ctx, c, r)
	if err != nil {
		return nil, true, err
	}
	return drawer(r.name+" — Performance", "Supervised CCEO detail", pagedraw.Card("", "", pagedraw.Facts("Completed", fmt.Sprint(r.completed),
		"Schools", fmt.Sprint(len(r.schools)), "Avg SSA", average, "Backlog", fmt.Sprint(r.backlog))), pagedraw.Paged(atRisk, query, "rows_page")), true, nil
}

// riskList is PLAnalyticsService.risk_list over one officer's schools: no
// SSA, a low one, no visit or no training this year. A school somebody was
// already asked to act on is theirs, and left out.
func (s *Service) riskList(ctx context.Context, c *leadCtx, r officerFigures) (*screensv1.PageTable, error) {
	t := pagedraw.Table("At-risk schools in this CCEO's portfolio", "No at-risk schools in this view.", "School ID", "School", "District", "Issue", "Next Action")
	trained, err := programmerollout.NewService(s.db, s.now).TrainedSchools(ctx, r.schools, c.fy)
	if err != nil {
		return nil, err
	}
	latest, err := s.latestSSAYear(ctx, c)
	if err != nil {
		return nil, err
	}
	list, err := s.db.Query(ctx, `SELECT s.id, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(d.name, '—'), COALESCE(s.current_fy_ssa_status, ''),
  COALESCE(s.school_type, ''), x.average_score, COALESCE((SELECT w.intervention FROM ssa_score w WHERE w.ssa_record_id = x.id ORDER BY w.score, w.intervention LIMIT 1), ''),
  EXISTS (SELECT 1 FROM activity a WHERE a.school_id = s.id AND a.fy = $2 AND a.deleted_at IS NULL AND a.status = ANY($4) AND a.activity_type = ANY($5))
FROM school s LEFT JOIN district d ON d.id = s.district_id
LEFT JOIN LATERAL (SELECT r.id, r.average_score FROM ssa_record r WHERE r.school_id = s.id AND r.deleted_at IS NULL AND r.verification_status = 'confirmed'
  AND r.fy = $3 ORDER BY r.date_of_ssa DESC, r.created_at DESC LIMIT 1) x ON true
WHERE s.id = ANY($1) AND NOT EXISTS (SELECT 1 FROM team_action t WHERE t.school_id = s.id AND t.fy = $2 AND t.state = ANY($6))
ORDER BY s.name, s.id`, r.schools, c.fy, latest, rules.Lead.CompletedStatuses, rules.Lead.VisitTypes, rules.Lead.ActiveActionStates)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the officer's schools at risk: %w", err)
	}
	defer list.Close()
	type risk struct {
		severity int
		row      *screensv1.PageRow
	}
	var found []risk
	for list.Next() {
		var id, code, name, district, status, kind, weakest string
		var average *float64
		var visited bool
		if err := list.Scan(&id, &code, &name, &district, &status, &kind, &average, &weakest, &visited); err != nil {
			return nil, fmt.Errorf("dashboard: a school at risk: %w", err)
		}
		focus := schooldirectory.InterventionLabel(weakest)
		var issues []string
		next, severity := "", 0
		add := func(issue, action string, weight int) {
			issues = append(issues, issue)
			severity += weight
			if next == "" {
				next = action
			}
		}
		if status != "done" {
			add("No SSA", "Complete SSA", 2)
		}
		if average != nil && *average < 5 {
			action := "Schedule Coaching Visit"
			if focus != "" {
				action = "Schedule " + focus + " Coaching Visit"
			}
			add("Low SSA", action, 2)
		}
		if !visited {
			add("Not Visited", "Schedule School Visit", 1)
		}
		if schooldirectory.TakesTraining(kind) && !trained[id] {
			action := "Schedule School Improvement Training"
			if focus != "" {
				action = "Schedule " + focus + " Training"
			}
			add("Not Trained", action, 1)
		}
		if len(issues) == 0 {
			continue
		}
		found = append(found, risk{severity, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: code}, {Text: name, Href: "/schools/" + code}, {Text: district},
			{Text: strings.Join(issues[:min(len(issues), 2)], " + "), Badge: true, Tone: "warning"}, {Text: next}}}})
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the officer's schools at risk: %w", err)
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].severity > found[j].severity })
	for _, x := range found[:min(len(found), riskShown)] {
		t.Rows = append(t.Rows, x.row)
	}
	return t, nil
}
