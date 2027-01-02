package dashboard

import (
	"context"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// The Programme Lead dashboard's Priorities, Team and Coaching views
// (pl_dashboard_service.priorities_view, team_view, coaching_view). Every
// figure is the lead's own team's.

const (
	prioritiesPath = "/priorities/master"
	guidancePath   = "/priorities/guidance"
	coachingPath   = "/team/coaching"
	leadDrillPath  = "/dashboard/pl-drilldown"
	cceoDrillPath  = "/analytics/program-lead/drilldown"

	contractShown = 12
	latestShown   = 5
)

func words(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func shortDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2 Jan")
}

func rows(items ...*screensv1.PageDataRow) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: items}}}
}

func share(part, whole int) int {
	if whole == 0 {
		return 0
	}
	return int(roundTo(float64(part)*100/float64(whole), 0))
}

func shareTone(pct int) string {
	switch {
	case pct >= 80:
		return "success"
	case pct >= 50:
		return "warning"
	}
	return "danger"
}

// pill is a figure drawn as a pill when there is any.
func pill(n int, tone string) *screensv1.PageCell {
	if n == 0 {
		return &screensv1.PageCell{Text: "0"}
	}
	return &screensv1.PageCell{Text: fmt.Sprint(n), Badge: true, Tone: tone}
}

func button(label, href string, drawer bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: label, Href: href, Drawer: drawer, Enabled: true}
}

func actions(list ...*screensv1.PageAction) *screensv1.PageCell {
	return &screensv1.PageCell{Actions: list}
}

func link(text, href string, drawer bool) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{
		{Text: text, Href: href, Drawer: drawer}}}}}
}

// ── Priorities ──────────────────────────────────────────────────────────────

func (s *Service) leadPriorities(ctx context.Context, c *leadCtx, _ pulse, query url.Values) ([]*screensv1.PageBlock, error) {
	contract, err := allocations.Read(ctx, s.db, c.p, c.fy, c.now, c.today)
	if err != nil {
		return nil, err
	}
	subtitle := "Your team's approved allocations · completed and planned work against each target, FY " + c.fy
	if contract.Pct != nil {
		subtitle += fmt.Sprintf(" · %s%% verified overall", allocations.FloatFormatFloat(*contract.Pct, 0))
	}
	var items []*screensv1.PagePanelItem
	for i, r := range contract.Rows {
		if i == contractShown {
			items = append(items, pagedraw.Text(fmt.Sprintf("Showing %d of %d milestones. Priorities lists every one.", contractShown, len(contract.Rows)), ""))
			break
		}
		m := &screensv1.PageMeter{Label: r.Title, Value: allocations.MeterValue(r.Progress)}
		if r.Progress != nil && r.Progress.Pct != nil {
			m.Fraction = min(max(*r.Progress.Pct/100, 0), 1)
		}
		line := r.Priority
		if r.Target != nil && r.Target.Sign() != 0 {
			line += " · team target " + allocations.FloatFormat(r.Target, -2) + " " + r.Unit
		}
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: m}}, pagedraw.Text(line, ""))
	}
	if len(contract.Rows) == 0 {
		items = append(items, pagedraw.Text("No team allocation is approved for this year yet. Your team's priorities appear here once "+
			"Impact Assessment approves the distribution to your team.", ""))
	}
	items = append(items, pagedraw.Links("Priorities", prioritiesPath))

	distribution, err := s.distribution(ctx, c, query)
	if err != nil {
		return nil, err
	}
	guidance, err := s.guidance(ctx, c)
	if err != nil {
		return nil, err
	}
	informed, err := s.informedPlans(ctx, c, query)
	if err != nil {
		return nil, err
	}
	return []*screensv1.PageBlock{pagedraw.Card("Team priorities", subtitle, items...), distribution, guidance, informed}, nil
}

// distribution is distribution_status: how far each team target has been
// shared across the lead and their officers.
func (s *Service) distribution(ctx context.Context, c *leadCtx, query url.Values) (*screensv1.PageBlock, error) {
	t := pagedraw.Table("Target distribution", "No team target has reached you this year. Impact Assessment distributes the country targets to "+
		"Programme Leads; you then share yours across the team.", "Milestone", "Team target", "Distributed", "Officers", "Spreads to approve", "State")
	waiting := 0
	if c.p.StaffProfileID != "" {
		list, err := s.db.Query(ctx, `SELECT m.title, t.allocated_target::text,
  COALESCE(sum(k.allocated_target), 0)::text, count(k.id), count(k.id) FILTER (WHERE k.status = 'approved'),
  count(k.id) FILTER (WHERE k.status = 'approved' AND k.quarter_status IS DISTINCT FROM 'approved')
FROM hr_milestone_allocation t JOIN hr_priority_milestone m ON m.id = t.milestone_id JOIN hr_strategic_priority sp ON sp.id = m.priority_id
LEFT JOIN hr_milestone_allocation k ON k.parent_id = t.id AND k.allocated_to_type = 'employee'
  AND k.status NOT IN ('rejected', 'superseded', 'withdrawn')
WHERE t.allocated_to_type = 'team' AND t.team_id = $1 AND t.status = 'approved' AND sp.fy = $2 AND m.active
GROUP BY t.id, m.title, t.allocated_target ORDER BY m.title, t.id`, c.p.StaffProfileID, c.fy)
		if err != nil {
			return nil, fmt.Errorf("dashboard: the targets' distribution: %w", err)
		}
		defer list.Close()
		for list.Next() {
			var title, shared string
			var target *string
			var officers, approved, spreads int
			if err := list.Scan(&title, &target, &shared, &officers, &approved, &spreads); err != nil {
				return nil, fmt.Errorf("dashboard: a target's distribution: %w", err)
			}
			waiting += spreads
			given, _ := new(big.Rat).SetString(shared)
			var whole *big.Rat
			wholeText := "—"
			if target != nil {
				whole, _ = new(big.Rat).SetString(*target)
				wholeText = allocations.FloatFormat(whole, -2)
			}
			state, tone := "Distributed", "success"
			switch {
			case officers == 0:
				state, tone = "Not distributed", "danger"
			case approved < officers:
				state, tone = "Distribution awaiting approval", "warning"
			case whole != nil && given.Cmp(whole) != 0:
				state, tone = "Out of balance", "warning"
			case spreads > 0:
				state, tone = "Quarterly spreads to approve", "warning"
			}
			t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: title, Strong: true}, {Text: wholeText},
				{Text: allocations.FloatFormat(given, -2)}, {Text: fmt.Sprint(officers)}, pill(spreads, "warning"),
				{Text: state, Badge: true, Tone: tone}}})
		}
		if err := list.Err(); err != nil {
			return nil, fmt.Errorf("dashboard: the targets' distribution: %w", err)
		}
	}
	t.Subtitle = "Each team target shared across you and your officers"
	if waiting > 0 {
		t.Subtitle += fmt.Sprintf(" · %d quarterly %s waiting on you", waiting, words(waiting, "spread", "spreads"))
	}
	return pagedraw.Paged(t, query, "distribution_rows_page"), nil
}

// guidance is guidance_summary: what the lead has issued to their officers.
func (s *Service) guidance(ctx context.Context, c *leadCtx) (*screensv1.PageBlock, error) {
	list, err := s.db.Query(ctx, `SELECT g.title, g.issued_at, count(r.id), count(r.id) FILTER (WHERE r.acknowledged_at IS NOT NULL)
FROM cce_team_guidance g LEFT JOIN cce_team_guidance_receipt r ON r.guidance_id = g.id
WHERE g.author_id = $1 AND g.withdrawn_at IS NULL GROUP BY g.id ORDER BY g.created_at DESC`, c.p.UserID)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the lead's guidance: %w", err)
	}
	defer list.Close()
	issued, open, awaiting := 0, 0, 0
	var latest []*screensv1.PageDataRow
	for list.Next() {
		var title string
		var when *time.Time
		var sent, read int
		if err := list.Scan(&title, &when, &sent, &read); err != nil {
			return nil, fmt.Errorf("dashboard: a piece of guidance: %w", err)
		}
		day := "Draft"
		if when != nil {
			issued++
			awaiting += sent - read
			if read < sent {
				open++
			}
			local := when.In(kampala)
			day = shortDay(&local)
		}
		if len(latest) < latestShown {
			latest = append(latest, &screensv1.PageDataRow{Label: title, Meta: fmt.Sprintf("%d of %d acknowledged", read, sent), Value: day})
		}
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the lead's guidance: %w", err)
	}
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Issued", fmt.Sprint(issued), "Open", fmt.Sprint(open), "Awaiting acknowledgement", fmt.Sprint(awaiting))}
	if len(latest) > 0 {
		items = append(items, rows(latest...))
	} else {
		items = append(items, pagedraw.Text("No guidance issued yet. Issue guidance on a priority to your officers from Team Guidance; each one acknowledges it.", ""))
	}
	return pagedraw.Card("Team guidance", "How you have communicated the priorities to your officers",
		append(items, pagedraw.Links("Team Guidance", guidancePath))...), nil
}

// informedPlans is ssa_informed_plans: the share of each officer's judged
// plans the verified SSA informed.
func (s *Service) informedPlans(ctx context.Context, c *leadCtx, query url.Values) (*screensv1.PageBlock, error) {
	judged, informed := map[string]int{}, map[string]int{}
	list, err := s.db.Query(ctx, `SELECT a.responsible_staff_id, a.monitored_by_staff_id, count(*), count(*) FILTER (WHERE a.ssa_alignment = ANY($4))
FROM activity a WHERE a.fy = $1 AND a.deleted_at IS NULL AND `+ownedBy("$2")+` AND COALESCE(a.ssa_alignment, '') <> ''
AND NOT COALESCE(a.status = ANY($3), false) GROUP BY 1, 2`, c.fy, c.teamIDs, workcount.Rules.Planned, rules.Lead.InformedAlignments)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the plans the SSA informed: %w", err)
	}
	defer list.Close()
	owners := c.owners()
	for list.Next() {
		var who, monitor *string
		var n, yes int
		if err := list.Scan(&who, &monitor, &n, &yes); err != nil {
			return nil, fmt.Errorf("dashboard: the plans the SSA informed: %w", err)
		}
		if id := owner(owners, who, monitor); id != "" {
			judged[id] += n
			informed[id] += yes
		}
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the plans the SSA informed: %w", err)
	}
	t := pagedraw.Table("SSA-informed plans", "No officers are on your team yet.", "CCEO", "Judged plans", "SSA-informed")
	t.Subtitle = "Share of each officer's judged plans the verified SSA informed"
	all, yes := 0, 0
	for _, o := range c.team {
		n := judged[o.staffID]
		all, yes = all+n, yes+informed[o.staffID]
		figure := &screensv1.PageCell{Text: "No judged plans"}
		if n > 0 {
			pct := share(informed[o.staffID], n)
			figure = &screensv1.PageCell{Text: fmt.Sprintf("%d%%", pct), Badge: true, Tone: shareTone(pct)}
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: o.name, Strong: true}, {Text: fmt.Sprint(n)}, figure}})
	}
	if all > 0 {
		t.Subtitle += fmt.Sprintf(" · team %d%%", share(yes, all))
	}
	return pagedraw.Paged(t, query, "ssa_informed_rows_page"), nil
}

// ownedBy is team_owned over activity a: filed under one of these ids, or
// monitored by one of them when nobody is responsible.
func ownedBy(ids string) string {
	return "(a.responsible_staff_id = ANY(" + ids + ") OR (a.responsible_staff_id IS NULL AND a.monitored_by_staff_id = ANY(" + ids + ")))"
}

// ── Team ────────────────────────────────────────────────────────────────────

// withDelivery adds each officer's planned, verified and SF-pending work, and
// the district most of their schools are in.
func (s *Service) withDelivery(ctx context.Context, c *leadCtx, list []officerFigures) error {
	at := map[string]*officerFigures{}
	for i := range list {
		at[list[i].staffID] = &list[i]
	}
	owners := c.owners()
	work, err := s.db.Query(ctx, `SELECT a.responsible_staff_id, a.monitored_by_staff_id, count(*), count(*) FILTER (WHERE a.status = ANY($4)),
  count(*) FILTER (WHERE a.status = ANY($5) AND a.activity_type = ANY($6) AND COALESCE(a.salesforce_activity_id, '') = '')
FROM activity a WHERE a.fy = $1 AND a.deleted_at IS NULL AND `+ownedBy("$2")+` AND a.status = ANY($3) AND `+workcount.Dated("a")+` GROUP BY 1, 2`,
		c.fy, c.teamIDs, workcount.Rules.Planned, rules.Lead.VerifiedStatuses, rules.Lead.CompletedStatuses,
		slices.Concat(rules.Lead.VisitTypes, rules.Lead.TrainingTypes))
	if err != nil {
		return fmt.Errorf("dashboard: the officers' delivery: %w", err)
	}
	defer work.Close()
	for work.Next() {
		var who, monitor *string
		var planned, verified, pending int
		if err := work.Scan(&who, &monitor, &planned, &verified, &pending); err != nil {
			return fmt.Errorf("dashboard: the officers' delivery: %w", err)
		}
		if r := at[owner(owners, who, monitor)]; r != nil {
			r.planned, r.verified, r.sfPending = r.planned+planned, r.verified+verified, r.sfPending+pending
		}
	}
	if err := work.Err(); err != nil {
		return fmt.Errorf("dashboard: the officers' delivery: %w", err)
	}
	places, err := s.db.Query(ctx, `SELECT DISTINCT ON (x.staff_id) x.staff_id, d.name FROM (
  SELECT a.staff_id, s.district_id, count(DISTINCT s.id) n FROM staff_school_assignment a JOIN school s ON s.id = a.school_id
  WHERE a.staff_id = ANY($1) AND s.deleted_at IS NULL AND s.operational_status = ANY($2) AND s.district_id IS NOT NULL GROUP BY 1, 2) x
JOIN district d ON d.id = x.district_id ORDER BY x.staff_id, x.n DESC, d.name`, c.teamStaff, rules.Lead.OperatingStatuses)
	if err != nil {
		return fmt.Errorf("dashboard: the officers' districts: %w", err)
	}
	defer places.Close()
	for places.Next() {
		var staff, district string
		if err := places.Scan(&staff, &district); err != nil {
			return fmt.Errorf("dashboard: the officers' districts: %w", err)
		}
		if r := at[staff]; r != nil {
			r.district = district
		}
	}
	return places.Err()
}

func riskTone(risk string) string {
	switch risk {
	case "Critical":
		return "danger"
	case "High":
		return "warning"
	case "Moderate":
		return "info"
	}
	return "success"
}

func (s *Service) leadTeamView(ctx context.Context, c *leadCtx, figures pulse, query url.Values) ([]*screensv1.PageBlock, error) {
	people, err := s.officerFigures(ctx, c)
	if err != nil {
		return nil, err
	}
	if err := s.withDelivery(ctx, c, people); err != nil {
		return nil, err
	}
	roster := pagedraw.Table("Your officers", "No supervised CCEOs.", "CCEO and region", "Schools", "Delivery", "Exceptions", "Waiting on you", "Risk", "Action")
	roster.Subtitle = "Delivery, handoffs waiting on you and risk, highest risk first · FY " + c.fy
	roster.HeaderLink = &screensv1.PageLink{Text: "My Team", Href: "/my-team"}
	for _, r := range people {
		region := r.district
		if region == "" {
			region = "—"
		}
		delivery := "— No planned activity"
		if r.planned > 0 {
			delivery = fmt.Sprintf("%d of %d · %d%% verified", r.verified, r.planned, share(r.verified, r.planned))
		}
		waits := "Nothing"
		if n := figures.handoffs.byStaff[r.staffID]; n > 0 {
			waits = fmt.Sprintf("%d to decide", n)
		}
		roster.Rows = append(roster.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: r.name + " · " + region, Strong: true},
			{Text: fmt.Sprintf("%d managed", len(r.schools))}, {Text: delivery},
			{Text: fmt.Sprintf("%d SF pending · %d backlog", r.sfPending, r.backlog)}, {Text: waits},
			{Text: r.risk, Badge: true, Tone: riskTone(r.risk)},
			actions(button("View", cceoDrillPath+"?"+url.Values{"drill": {"cceo"}, "id": {r.staffID}, "fy": {c.fy}}.Encode(), true))}})
	}

	waits := pagedraw.Table("Waiting on you", "", "Handoff", "Waiting", "Open")
	waits.Subtitle = fmt.Sprintf("%d team %s to decide, each on the page where it is decided", figures.handoffs.total,
		words(figures.handoffs.total, "handoff", "handoffs"))
	waits.HeaderLink = &screensv1.PageLink{Text: "Approvals by officer", Href: leadDrillPath + "?drill=approvals&fy=" + c.fy, Drawer: true}
	for _, h := range figures.handoffs.groups {
		n := pill(h.count, "warning")
		if h.overdue > 0 {
			n.Text, n.Tone = fmt.Sprintf("%d · %d overdue", h.count, h.overdue), "danger"
		}
		waits.Rows = append(waits.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: h.title + " · " + h.hint}, n, {Text: h.action, Href: h.url}}})
	}

	risks, err := s.weekRisks(ctx, c)
	if err != nil {
		return nil, err
	}
	sent, err := s.followUps(ctx, c)
	if err != nil {
		return nil, err
	}
	return []*screensv1.PageBlock{pagedraw.Paged(roster, query, "cceo_performance_rows_page"), pagedraw.Block(waits), risks, sent}, nil
}

// weekRisks is where leave or load puts the team's week at risk.
func (s *Service) weekRisks(ctx context.Context, c *leadCtx) (*screensv1.PageBlock, error) {
	conflicts, err := s.leaveConflicts(ctx, c)
	if err != nil {
		return nil, err
	}
	heavy, err := s.overloaded(ctx, c)
	if err != nil {
		return nil, err
	}
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Leave conflicts, next 7 days", fmt.Sprint(len(conflicts)),
		"Overloaded, above healthy capacity", fmt.Sprint(len(heavy)))}
	var list []*screensv1.PageDataRow
	for i, x := range conflicts {
		if i < rules.Lead.ListRows {
			list = append(list, &screensv1.PageDataRow{Label: x.name, Value: "Leave conflict", Tone: "danger",
				Meta: fmt.Sprintf("%s–%s (%s) overlaps %d scheduled %s", shortDay(&x.start), shortDay(&x.end), x.status, x.activities,
					words(x.activities, "activity", "activities"))})
		}
	}
	for i, x := range heavy {
		if i < rules.Lead.ListRows {
			list = append(list, &screensv1.PageDataRow{Label: x.name, Value: "Overloaded", Tone: "danger",
				Meta: fmt.Sprintf("%d schools · %d activities this week", x.schools, x.week)})
		}
	}
	if len(list) > 0 {
		items = append(items, rows(list...))
	} else {
		items = append(items, pagedraw.Text("No leave or load risk for your team this week.", ""))
	}
	return pagedraw.Card("Risks to this week", "Where leave or load puts your team's week at risk", append(items,
		pagedraw.Links("Team Availability", rules.Lead.CardURLs["team_availability"],
			"See where each officer is working this week", Path+"?view=week&fy="+c.fy))...), nil
}

// followUps is follow_ups: the school actions the lead sent their officers.
func (s *Service) followUps(ctx context.Context, c *leadCtx) (*screensv1.PageBlock, error) {
	var resolved int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM team_action WHERE sender_id = $1 AND state = 'resolved' AND fy = $2`,
		c.p.UserID, c.fy).Scan(&resolved); err != nil {
		return nil, fmt.Errorf("dashboard: the follow-ups settled: %w", err)
	}
	list, err := s.db.Query(ctx, `SELECT COALESCE(NULLIF(u.name, ''), 'Unknown recipient'), COALESCE(NULLIF(t.requested_action, ''), t.issue_type, ''),
  t.due_date, t.state FROM team_action t LEFT JOIN "user" u ON u.id = t.recipient_id
WHERE t.sender_id = $1 AND t.state = ANY($2) ORDER BY t.due_date NULLS LAST, t.detected_at DESC LIMIT 200`, c.p.UserID, rules.Lead.ActiveActionStates)
	if err != nil {
		return nil, fmt.Errorf("dashboard: the follow-ups sent: %w", err)
	}
	defer list.Close()
	open, late := 0, 0
	var shown []*screensv1.PageDataRow
	for list.Next() {
		var who, what, state string
		var due *time.Time
		if err := list.Scan(&who, &what, &due, &state); err != nil {
			return nil, fmt.Errorf("dashboard: a follow-up sent: %w", err)
		}
		open++
		overdue := state == "overdue" || (due != nil && due.Before(c.today))
		if overdue {
			late++
		}
		if len(shown) == latestShown {
			continue
		}
		if !strings.Contains(what, " ") {
			what = sentence(strings.ReplaceAll(what, "_", " "))
		}
		r := &screensv1.PageDataRow{Label: who, Value: "No due date", Meta: what + " · " + rules.Lead.ActionStates[state]}
		if due != nil {
			r.Value = "Due " + shortDay(due)
		}
		if overdue {
			r.Tone = "danger"
		}
		shown = append(shown, r)
	}
	if err := list.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: the follow-ups sent: %w", err)
	}
	items := []*screensv1.PagePanelItem{pagedraw.Facts("Open", fmt.Sprint(open), "Past due", fmt.Sprint(late), "Resolved this year", fmt.Sprint(resolved))}
	if len(shown) > 0 {
		items = append(items, rows(shown...))
	} else {
		items = append(items, pagedraw.Text("No follow-ups are open. Send one from Schools Needing Urgent Attention on the Programmes view.", ""))
	}
	return pagedraw.Card("Follow-ups you sent", "School actions you delegated to your officers",
		append(items, pagedraw.Links("Team Assignments", "/actions/sent"))...), nil
}

func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// ── Coaching ────────────────────────────────────────────────────────────────

// coachRow is where one officer's review, plans and coaching stand.
type coachRow struct {
	stage, recovery      string
	catchUp, development int
	held                 *time.Time
	kind                 string
	followUp             bool
	returned, pending    int
}

func (s *Service) leadCoaching(ctx context.Context, c *leadCtx, _ pulse, query url.Values) ([]*screensv1.PageBlock, error) {
	at := map[string]*coachRow{}
	userOf := map[string]string{}
	for _, o := range c.team {
		at[o.staffID] = &coachRow{}
		userOf[o.userID] = o.staffID
	}
	// Each read fills one part of an officer's row.
	read := func(what, sql string, args []any, scan func(func(...any) error) error) error {
		list, err := s.db.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("dashboard: the officers' %s: %w", what, err)
		}
		defer list.Close()
		for list.Next() {
			if err := scan(list.Scan); err != nil {
				return fmt.Errorf("dashboard: the officers' %s: %w", what, err)
			}
		}
		if err := list.Err(); err != nil {
			return fmt.Errorf("dashboard: the officers' %s: %w", what, err)
		}
		return nil
	}
	var staff, a, b string
	var n int
	if err := read("reviews", `SELECT DISTINCT ON (staff_id) staff_id, stage FROM hr_performance_review WHERE staff_id = ANY($1) AND fy = $2
ORDER BY staff_id, due_date DESC, created_at DESC`, []any{c.teamStaff, c.fy}, func(scan func(...any) error) error {
		if err := scan(&staff, &a); err != nil {
			return err
		}
		at[staff].stage = a
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read("recovery plans", `SELECT DISTINCT ON (staff_id) staff_id, plan_type, status FROM hr_pip_plan WHERE staff_id = ANY($1)
AND status = ANY($2) ORDER BY staff_id, start_date DESC`, []any{c.teamStaff, rules.Lead.OpenRecoveryStatuses}, func(scan func(...any) error) error {
		if err := scan(&staff, &a, &b); err != nil {
			return err
		}
		at[staff].recovery = rules.Lead.RecoveryTypes[a] + " · " + rules.Lead.RecoveryStatuses[b]
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read("catch-up plans", `SELECT staff_user_id, count(*) FROM target_catchup_plan WHERE pl_user_id = $1 AND status = 'submitted'
AND staff_user_id = ANY($2) GROUP BY 1`, []any{c.p.UserID, c.teamUserIDs}, func(scan func(...any) error) error {
		if err := scan(&a, &n); err != nil {
			return err
		}
		at[userOf[a]].catchUp = n
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read("development requests", `SELECT staff_id, count(*) FROM pd_request WHERE staff_id = ANY($1) AND status = 'submitted_to_supervisor'
GROUP BY 1`, []any{c.teamStaff}, func(scan func(...any) error) error {
		if err := scan(&staff, &n); err != nil {
			return err
		}
		at[staff].development = n
		return nil
	}); err != nil {
		return nil, err
	}
	if err := read("last coaching", `SELECT DISTINCT ON (cceo_staff_id) cceo_staff_id, held_on, kind,
  bool_or(follow_up_due IS NOT NULL AND follow_up_done_at IS NULL) OVER (PARTITION BY cceo_staff_id)
FROM cce_cceo_coaching WHERE author_id = $1 AND cceo_staff_id = ANY($2) ORDER BY cceo_staff_id, held_on DESC, created_at DESC`,
		[]any{c.p.UserID, c.teamStaff}, func(scan func(...any) error) error {
			var held time.Time
			var open bool
			if err := scan(&staff, &held, &a, &open); err != nil {
				return err
			}
			r := at[staff]
			r.held, r.kind, r.followUp = &held, rules.Lead.CoachingKinds[a], open
			return nil
		}); err != nil {
		return nil, err
	}
	owners := c.owners()
	if err := read("evidence", `SELECT a.responsible_staff_id, a.monitored_by_staff_id, count(*) FILTER (WHERE a.status IN ('returned_by_pl', 'returned_by_ia')),
  count(*) FILTER (WHERE a.status = ANY($3) AND a.activity_type = ANY($4) AND COALESCE(a.salesforce_activity_id, '') = '')
FROM activity a WHERE a.fy = $1 AND a.deleted_at IS NULL AND `+ownedBy("$2")+` GROUP BY 1, 2`, []any{c.fy, c.teamIDs, rules.Lead.CompletedStatuses,
		slices.Concat(rules.Lead.VisitTypes, rules.Lead.TrainingTypes)}, func(scan func(...any) error) error {
		var who, monitor *string
		var back, pending int
		if err := scan(&who, &monitor, &back, &pending); err != nil {
			return err
		}
		if r := at[owner(owners, who, monitor)]; r != nil {
			r.returned, r.pending = r.returned+back, r.pending+pending
		}
		return nil
	}); err != nil {
		return nil, err
	}

	month, err := s.coachingMonth(ctx, c)
	if err != nil {
		return nil, err
	}
	reviews, catchUp, development, returned, pending := 0, 0, 0, 0, 0
	t := pagedraw.Table("Performance and coaching by officer", "No officers are on your team yet. Officers appear here once they are assigned to you as their supervisor.",
		"CCEO", "Review", "Recovery plan", "Catch-up plans", "PD to review", "Last coaching", "Returned", "SF IDs pending", "Open")
	linked := func(n int, words, href string) *screensv1.PageCell {
		if n == 0 {
			return &screensv1.PageCell{Text: "0"}
		}
		return &screensv1.PageCell{Text: fmt.Sprintf("%d %s", n, words), Href: href}
	}
	for _, o := range c.team {
		r := at[o.staffID]
		review := &screensv1.PageCell{Text: "No review this year"}
		if r.stage != "" {
			review.Text = rules.Lead.ReviewStages[r.stage]
			if slices.Contains(rules.Lead.ManagerReviewStages, r.stage) {
				reviews++
				review.Text, review.Badge, review.Tone = review.Text+" · waiting on you", true, "warning"
			}
		}
		recovery := &screensv1.PageCell{Text: "None"}
		if r.recovery != "" {
			recovery = &screensv1.PageCell{Text: r.recovery, Badge: true, Tone: "warning"}
		}
		last := &screensv1.PageCell{Text: "Not coached yet"}
		if r.held != nil {
			last.Text = shortDay(r.held) + " · " + r.kind
			if r.followUp {
				last.Text, last.Tone = last.Text+" · follow-up open", "warning"
			}
		}
		catchUp, development, returned, pending = catchUp+r.catchUp, development+r.development, returned+r.returned, pending+r.pending
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: o.name, Strong: true}, review, recovery,
			linked(r.catchUp, "to approve", rules.Lead.CardURLs["team_targets"]), linked(r.development, "to review", "/cpd-learning"), last,
			pill(r.returned, "danger"), pill(r.pending, "warning"),
			actions(button("Coaching", coachingPath+"?"+url.Values{"cceo": {o.staffID}}.Encode(), false),
				button("Conversation", "/performance-conversation?"+url.Values{"staff": {o.staffID}}.Encode(), false))}})
	}
	t.Subtitle = fmt.Sprintf("%d %s waiting on you · %d catch-up %s · %d development %s to review · FY %s", reviews, words(reviews, "review", "reviews"),
		catchUp, words(catchUp, "plan", "plans"), development, words(development, "request", "requests"), c.fy)
	blocks := []*screensv1.PageBlock{month, pagedraw.Paged(t, query, "coaching_rows_page")}
	if returned > 0 || pending > 0 {
		blocks = append(blocks, pagedraw.Card("", "", pagedraw.Text(fmt.Sprintf("%d returned %s and %d completed %s without an Activity SF ID.", returned,
			words(returned, "activity", "activities"), pending, words(pending, "activity", "activities")), ""),
			link("See the SF IDs pending", leadDrillPath+"?drill=sf_backlog&fy="+c.fy, true), link("Evidence Center", "/evidence/", false)))
	}
	return blocks, nil
}

// coachingMonth is coaching_summary: the officers with this month's
// one-to-one held (whoever wrote it), and what the lead's own records wait on.
func (s *Service) coachingMonth(ctx context.Context, c *leadCtx) (*screensv1.PageBlock, error) {
	start := time.Date(c.today.Year(), c.today.Month(), 1, 0, 0, 0, 0, time.UTC)
	held, err := count(ctx, s.db, `SELECT count(DISTINCT cceo_staff_id) FROM cce_cceo_coaching WHERE kind = 'one_to_one' AND cceo_staff_id = ANY($1)
AND held_on >= $2 AND held_on < $3`, c.teamStaff, start, start.AddDate(0, 1, 0))
	if err != nil {
		return nil, err
	}
	var awaiting, due, drafts int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE shared_at IS NOT NULL AND acknowledged_at IS NULL),
  count(*) FILTER (WHERE follow_up_due <= $3 AND follow_up_done_at IS NULL), count(*) FILTER (WHERE shared_at IS NULL)
FROM cce_cceo_coaching WHERE author_id = $1 AND cceo_staff_id = ANY($2)`, c.p.UserID, c.teamStaff, c.today).Scan(&awaiting, &due, &drafts); err != nil {
		return nil, fmt.Errorf("dashboard: the lead's coaching: %w", err)
	}
	metric := func(label, value, helper string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: value, Helper: helper}
	}
	strip := pagedraw.Strip("Coaching this month", metric("Coached this month", fmt.Sprintf("%d / %d", held, len(c.team)), "officers with a one-to-one"),
		metric("Awaiting acknowledgement", fmt.Sprint(awaiting), "shared notes not yet answered"),
		metric("Follow-ups due", fmt.Sprint(due), "agreed actions past their date"), metric("Drafts", fmt.Sprint(drafts), "notes not yet shared"))
	strip.GetStrip().Subtitle = "One-to-ones, notes shared with officers and agreed follow-ups"
	strip.GetStrip().Metrics[0].Href = coachingPath
	return strip, nil
}
