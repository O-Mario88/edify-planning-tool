package targetdistribution

import (
	"context"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// TeamPath is a Programme Lead's own distribution of their approved team
// targets among themselves and their officers
// (target_distribution_views.team_distribution_page over
// target_distribution.team_distribution_workspace), read-only for an Admin.
const TeamPath = "/target-distribution/team"

const (
	leadRole  = "Program Lead"
	adminRole = "Admin"
)

// teamTarget is one approved team target and what the team did with it.
type teamTarget struct {
	id, team, quarters      string
	allocated, core, client *big.Rat
	priority                string
	milestone               *row
	state                   *reconciliation
	members                 []*memberShare
	locked                  bool
}

// memberShare is one person's part of a team target.
type memberShare struct {
	allocation
	name                       string
	planned, verified, missing *big.Rat
}

func (m *memberShare) pending() bool { return m.status == "approved" && m.quarterStatus != "approved" }

// label is the target's status, its tone and what its button says.
func (t *teamTarget) label() (status, tone, action, line string) {
	switch {
	case t.locked:
		return "Distributed & locked", "success", "Review allocation", "Locked team targets"
	case t.state.balanced:
		return "Ready to approve", "info", "Review & approve", "Zero balance · ready"
	case len(t.state.rows) > 0:
		left := "None"
		if t.state.unallocated != nil {
			left = figure(t.state.unallocated)
		}
		return "Balance open", "warning", "Continue distribution", left + " remaining"
	}
	return "Not distributed", "neutral", "Distribute within team", "PL + specific CCEO owners"
}

// teamWorkspace is team_distribution_workspace(fy).
type teamWorkspace struct {
	fy                                               string
	targets                                          []*teamTarget
	updated                                          *time.Time
	unbalanced, pending, locked, holders, supervised int
	total, assigned                                  *big.Rat
}

func (ws *teamWorkspace) complete() bool {
	return len(ws.targets) > 0 && ws.locked == len(ws.targets)
}

func (s *Service) buildTeam(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	role := p.RoleKey()
	if role != leadRole && role != adminRole {
		return nil, true, pagegate.ErrNotAvailable
	}
	raw := strings.TrimSpace(query.Get("fy"))
	fy, err := s.year(ctx, raw)
	if err != nil {
		return nil, true, err
	}
	years, err := s.cycleYears(ctx)
	if err != nil {
		return nil, true, err
	}
	if !slices.Contains(years, fy) {
		years = append(years, fy)
	}
	leads := p.SupervisorIDs()
	if role == adminRole {
		leads = nil
	}
	ws, err := s.readTeam(ctx, fy, leads)
	if err != nil {
		return nil, true, err
	}
	allocates := pagegate.DjangoAbsent(ctx) && rbac.Grants(role, "milestones.allocate")
	header := &screensv1.PageHeader{Eyebrow: "Platform oversight · Team Target Distribution", Title: "Team Priority Distribution",
		Description: "Inspect approved team targets and delivery. Only the responsible Program Lead can allocate targets or approve quarterly spreads."}
	view := "Read-only oversight"
	if allocates {
		header.Eyebrow = "Program Lead · Team Target Distribution"
		header.Description = "Every figure below is exactly what Impact Assessment approved for your team. Allocate it across yourself " +
			"and your supervised CCEOs, then monitor quarterly spread and delivery without changing the received target."
		view = "PL governed view"
	}
	state := view
	if ws.updated != nil {
		state = "Updated " + ws.updated.In(homecountry.Zone()).Format("2 Jan · 15:04") + " · " + view
	}
	blocks := []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_ScopeLine{ScopeLine: state}}, yearFilter(fy, years), teamRail(role, raw)}
	if len(ws.targets) == 0 {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Empty{
			Empty: "No approved team priorities for FY" + fy + ". Your priorities appear here after Impact Assessment distributes and approves the " +
				homecountry.Name + " annual allocations. Nothing is invented in the meantime."}})
	} else {
		if pagegate.DjangoAbsent(ctx) {
			waiting, err := s.waitingChanges(ctx, p, fy, leads, TeamPath, allocates)
			if err != nil {
				return nil, true, err
			}
			blocks = append(blocks, waiting...)
		}
		blocks = append(blocks, ws.blocks(allocates)...)
	}
	return &screensv1.GetPageResponse{Header: header, WebPath: TeamPath, Blocks: blocks}, true, nil
}

// teamRail is the Priorities page's rail with My Team open.
func teamRail(role, raw string) *screensv1.PageBlock {
	distribution := "/priorities/master"
	if role == adminRole {
		distribution = Path
	}
	b := rail([][2]string{{"Priority Setting", "/strategic-priorities"}, {"Target Distribution", distribution},
		{"My Team", TeamPath}, {"Team Guidance", "/priorities/guidance"}}, raw)
	for _, t := range b.GetLinkTabs().GetTabs() {
		t.Active = t.Label == "My Team"
	}
	return b
}

// readTeam reads the year's approved team targets (the leads' own; every
// team's when leads is nil), who holds them, and each holder's delivery.
func (s *Service) readTeam(ctx context.Context, fy string, leads []string) (*teamWorkspace, error) {
	ws := &teamWorkspace{fy: fy, total: zero(), assigned: zero()}
	rows, err := s.db.Query(ctx, `
SELECT a.id, coalesce(a.team_id, ''), coalesce(a.quarter_status, ''), a.allocated_target::text, a.core_target::text, a.client_target::text,
       a.updated_at, m.id, coalesce(m.title, ''), coalesce(m.target_unit, ''), coalesce(m.measurement_type, ''), sp.title
FROM hr_milestone_allocation a
JOIN hr_priority_milestone m ON m.id = a.milestone_id
JOIN hr_strategic_priority sp ON sp.id = m.priority_id
WHERE sp.fy = $1 AND a.allocated_to_type = 'team' AND a.status = 'approved' AND ($2::text[] IS NULL OR a.team_id = ANY($2))
ORDER BY sp.sequence, m.source_order, a.id`, fy, leads)
	if err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the team targets: %w", err)
	}
	ids, milestones, teams := []string{}, []string{}, []string{}
	for rows.Next() {
		t := &teamTarget{milestone: &row{}}
		var allocated, core, client *string
		var updated time.Time
		if err := rows.Scan(&t.id, &t.team, &t.quarters, &allocated, &core, &client, &updated, &t.milestone.id, &t.milestone.title,
			&t.milestone.unit, &t.milestone.measurement, &t.priority); err != nil {
			rows.Close()
			return nil, fmt.Errorf("targetdistribution: reading a team target: %w", err)
		}
		t.allocated, t.core, t.client = ratOf(allocated), ratOf(core), ratOf(client)
		if ws.updated == nil || updated.After(*ws.updated) {
			ws.updated = &updated
		}
		ws.targets = append(ws.targets, t)
		ids, milestones, teams = append(ids, t.id), append(milestones, t.milestone.id), append(teams, t.team)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the team targets: %w", err)
	}
	if len(ws.targets) == 0 {
		return ws, nil
	}
	components, err := readComponents(ctx, s.db, milestones)
	if err != nil {
		return nil, err
	}
	shares, err := s.memberShares(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, t := range ws.targets {
		t.members = shares[t.id]
		held := []allocation{}
		for _, m := range t.members {
			held = append(held, m.allocation)
		}
		// The team's own figure is what its members' shares must add up to.
		t.state = reconcile(&row{measurement: t.milestone.measurement, target: t.allocated, core: t.core, client: t.client}, held, components[t.milestone.id])
		if !t.state.balanced {
			ws.unbalanced++
		}
		t.locked = t.state.balanced && !slices.ContainsFunc(held, func(a allocation) bool { return a.status != "approved" })
		if t.locked {
			ws.locked++
		}
		if t.state.summable {
			ws.total = add(ws.total, cents(t.allocated))
			ws.assigned = add(ws.assigned, t.state.allocated)
		}
		for _, m := range t.members {
			if m.pending() {
				ws.pending++
			}
			if err := s.deliver(ctx, fy, t, m); err != nil {
				return nil, err
			}
		}
	}
	return ws, s.countHolders(ctx, ws, teams)
}

// memberShares are the live shares under each team target, in the order
// they were made, with each person's name.
func (s *Service) memberShares(ctx context.Context, parents []string) (map[string][]*memberShare, error) {
	rows, err := s.db.Query(ctx, `
SELECT a.parent_id, a.id, coalesce(a.allocated_to_type, ''), coalesce(a.status, ''), coalesce(a.quarter_status, ''), coalesce(a.employee_id, ''),
       coalesce(u.name, ''), a.allocated_target::text, a.core_target::text, a.client_target::text, coalesce(a.component_split::text, '')
FROM hr_milestone_allocation a LEFT JOIN staff_profile sp ON sp.id = a.employee_id LEFT JOIN "user" u ON u.id = sp.user_id
WHERE a.parent_id = ANY($1) AND a.status NOT IN ('rejected', 'superseded')
ORDER BY u.name, a.created_at, a.id`, parents)
	if err != nil {
		return nil, fmt.Errorf("targetdistribution: reading the members' shares: %w", err)
	}
	defer rows.Close()
	out := map[string][]*memberShare{}
	for rows.Next() {
		m := &memberShare{}
		var parent, split string
		var allocated, core, client *string
		if err := rows.Scan(&parent, &m.id, &m.kind, &m.status, &m.quarterStatus, &m.employee, &m.name, &allocated, &core, &client, &split); err != nil {
			return nil, fmt.Errorf("targetdistribution: reading a member's share: %w", err)
		}
		m.allocated, m.core, m.client = ratOf(allocated), ratOf(core), ratOf(client)
		if m.split, err = splitOf(split); err != nil {
			return nil, err
		}
		out[parent] = append(out[parent], m)
	}
	return out, rows.Err()
}

// deliver reads what a member has planned and verified against their share.
// What no schedule promises yet is the unplanned gap: it widens when
// planning falls short and never lowers the target.
func (s *Service) deliver(ctx context.Context, fy string, t *teamTarget, m *memberShare) error {
	planned, err := allocations.PlannedOutput(ctx, s.db, t.milestone.id, m.employee, fy)
	if err != nil {
		return err
	}
	m.planned, m.verified = new(big.Rat).SetInt64(planned), zero()
	var start, end *time.Time
	if err := s.db.QueryRow(ctx, `SELECT min(period_start), max(period_end) FROM hr_milestone_period_target
WHERE allocation_id = $1 AND period_type = 'month'`, m.id).Scan(&start, &end); err != nil {
		return fmt.Errorf("targetdistribution: reading a share's months: %w", err)
	}
	if start != nil && end != nil {
		actual, err := allocations.HolderActual(ctx, s.db, t.milestone.id, m.employee, false, *start, *end)
		if err != nil {
			return err
		}
		m.verified = actual.Rat()
	}
	m.missing = sub(sub(cents(m.allocated), m.planned), m.verified)
	if m.missing.Sign() < 0 {
		m.missing = zero()
	}
	return nil
}

// countHolders counts who may hold a share: each team's lead and the people
// they supervise, those still active.
func (s *Service) countHolders(ctx context.Context, ws *teamWorkspace, teams []string) error {
	err := s.db.QueryRow(ctx, `
WITH supervised AS (SELECT DISTINCT supervisee_id AS id FROM staff_supervisor_assignment WHERE supervisor_id = ANY($1)),
     active AS (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.deleted_at IS NULL AND u.status = 'active')
SELECT (SELECT count(*) FROM active WHERE id = ANY($1) OR id IN (SELECT id FROM supervised)),
       (SELECT count(*) FROM active WHERE id IN (SELECT id FROM supervised))`, teams).Scan(&ws.holders, &ws.supervised)
	if err != nil {
		return fmt.Errorf("targetdistribution: counting the team: %w", err)
	}
	return nil
}

func (ws *teamWorkspace) blocks(allocates bool) []*screensv1.PageBlock {
	n := len(ws.targets)
	blocks := []*screensv1.PageBlock{ws.command(allocates), strip(metric("Unassigned from your IA allocation", figure(sub(ws.total, ws.assigned)),
		figure(ws.assigned)+" assigned within the team")), ws.workflow(),
		strip(
			metric("Received from IA", strconv.Itoa(n), "approved annual priorities · your combined additive target "+figure(ws.total)),
			metric("Assigned within team", figure(ws.assigned),
				fmt.Sprintf("of your %s received target · %d priorities still actionable", figure(ws.total), n-ws.locked)),
			metric("Eligible team", strconv.Itoa(ws.holders),
				fmt.Sprintf("1 Program Lead + %d %s · %d quarterly spreads pending", ws.supervised, plural(ws.supervised, "CCEO", "s"), ws.pending))),
		{Kind: &screensv1.PageBlock_Section{Section: "Assigned priorities"}},
		panel("", text("FY"+ws.fy+" · Your approved IA allocation only"),
			text("Open a priority to allocate its complete annual target across yourself and specific CCEOs."),
			text(fmt.Sprintf("%d priorities", n)))}
	for _, t := range ws.targets {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Record{Record: t.record(allocates)}})
	}
	return blocks
}

func (ws *teamWorkspace) command(allocates bool) *screensv1.PageBlock {
	title := "Assign each received priority to yourself and the responsible CCEOs."
	copy := "Recommendations use each person’s school demand, availability and current workload. The total can never exceed the figure IA allocated to your team."
	switch {
	case ws.complete():
		title = "Every received priority is owned and locked within your team."
		copy = "Your annual cascade is complete. Quarterly spreads and monthly planning now become the active control points."
	case ws.unbalanced > 0:
		title = "Resolve only your team’s open balances and lock ownership."
	}
	items := []*screensv1.PagePanelItem{text("Team distribution command"), text(copy)}
	if allocates {
		next := ws.targets[0]
		for _, t := range ws.targets {
			if !t.locked {
				next = t
				break
			}
		}
		_, _, action, _ := next.label()
		items = append(items, linksItem(&screensv1.PageLink{Text: action, Href: next.path("distribute"), Drawer: true}),
			text("Next: "+truncate(next.milestone.title, 48)))
	}
	return panel(title, items...)
}

func (t *teamTarget) path(step string) string {
	return TeamPath + "/" + url.PathEscape(t.id) + "/" + step
}

func (ws *teamWorkspace) workflow() *screensv1.PageBlock {
	facts := &screensv1.PageFacts{}
	for _, f := range [][2]string{
		{"IA target received", fmt.Sprintf("%d approved priorities", len(ws.targets))},
		{"2 · Team ownership", fmt.Sprintf("PL + CCEOs · %d of %d locked", ws.locked, len(ws.targets))},
		{"3 · Quarterly spread", fmt.Sprintf("%d pending approval", ws.pending)},
		{"4 · Monthly delivery", "Plan vs verified actual"},
	} {
		facts.Facts = append(facts.Facts, &screensv1.PageFact{Label: f[0], Value: f[1]})
	}
	if ws.complete() {
		facts.Facts[1].Label = "Team ownership"
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: facts}}
}

// record is a team target's card: its balance, its button, and each
// holder's delivery and quarterly spread once opened.
func (t *teamTarget) record(allocates bool) *screensv1.PageRecord {
	status, tone, action, line := t.label()
	received := strings.TrimSpace("Your approved target · " + figure(t.allocated) + " " + t.milestone.unit)
	if t.core != nil || t.client != nil {
		received += " · Core " + figure(cents(t.core)) + " / Client " + figure(cents(t.client))
	}
	assigned, remaining := "Rate", "Open"
	if t.state.allocated != nil {
		assigned = figure(t.state.allocated)
	}
	switch {
	case t.state.unallocated != nil:
		remaining = figure(t.state.unallocated)
	case t.state.balanced:
		remaining = "Aligned"
	}
	r := &screensv1.PageRecord{Title: t.milestone.title, Subtitle: t.priority + " · " + received,
		Badges: []*screensv1.PageBadge{{Text: status, Tone: tone}},
		Facts:  []*screensv1.PageFact{{Label: "Assigned", Value: assigned}, {Label: "Remaining", Value: remaining}}}
	if t.quarters != "approved" {
		r.Badges = append(r.Badges, &screensv1.PageBadge{Text: "Team spread pending IA", Tone: "warning"})
	}
	if allocates {
		r.Actions = append(r.Actions, desk.Button(action, t.path("distribute"), !t.locked))
		r.Actions = append(r.Actions, desk.Button("Ask for another target", TeamPath+"/allocations/"+url.PathEscape(t.id)+"/amend", false))
		r.Facts = append(r.Facts, &screensv1.PageFact{Label: "Next step", Value: line})
	}
	if len(t.members) > 0 {
		r.Details = []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Table{Table: t.delivery(allocates)}}}
	}
	return r
}

func (t *teamTarget) delivery(allocates bool) *screensv1.PageTable {
	table := &screensv1.PageTable{Title: fmt.Sprintf("Team delivery and quarterly spread · %d %s", len(t.members), plural(len(t.members), "holder", "s"))}
	for i, c := range []string{"Holder", "Annual target", "Planned output", "Verified actual", "Unplanned gap", "Quarterly spread"} {
		table.Columns = append(table.Columns, &screensv1.PageColumn{Label: c, Numeric: i > 0 && i < 5})
	}
	for _, m := range t.members {
		spread := &screensv1.PageCell{Text: "Spread pending", Tone: "warning"}
		if m.quarterStatus == "approved" {
			spread = &screensv1.PageCell{Text: "Spread approved", Tone: "success"}
		}
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: m.name, Strong: true}, {Text: figure(m.allocated)}, {Text: figure(m.planned)},
			{Text: figure(m.verified)}, {Text: figure(m.missing)}, spread}}
		if allocates && m.pending() {
			desk.Act(row, desk.Button("Approve spread", TeamPath+"/"+url.PathEscape(m.id)+"/quarters", true))
		}
		if allocates && m.status == "approved" {
			desk.Act(row, desk.Button("Change", TeamPath+"/allocations/"+url.PathEscape(m.id)+"/amend", false))
		}
		table.Rows = append(table.Rows, row)
	}
	return table
}
