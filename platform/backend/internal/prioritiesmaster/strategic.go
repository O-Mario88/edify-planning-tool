package prioritiesmaster

import (
	"context"
	"errors"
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
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
	"github.com/jackc/pgx/v5"
)

// StrategicPath is the Strategic Priorities configuration/overview page
// (apps.frontend.views.priority_views.priority_configuration_page).
const StrategicPath = "/strategic-priorities"

// strategicRoles are the authoritative roles allowed by can_open_url("/strategic-priorities").
var strategicRoles = map[string]bool{
	"Program Lead":          true,
	"CountryDirector":       true,
	"RegionalVicePresident": true,
	"RegionalProgramLead":   true,
	"ImpactAssessment":      true,
	"HumanResources":        true,
	"Admin":                 true,
}

// buildStrategic is Priority Setting: the year's cycle as it was sourced,
// each milestone's definition, approval, allocations and progress from the
// plan, and the actions the reader's rights give them.
func (s *Service) buildStrategic(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if !strategicRoles[p.ActiveRole] {
		return nil, true, pagegate.ErrNotAvailable
	}
	raw := strings.TrimSpace(query.Get("fy"))
	fy, err := s.year(ctx, raw)
	if errors.Is(err, errPassOn) {
		fy, raw = schooldirectory.OperationalFY(s.now()), ""
	} else if err != nil {
		return nil, true, err
	}
	c, err := s.readSetting(ctx, p, fy)
	if err != nil {
		return nil, true, err
	}
	acts := &controls{role: p.RoleKey()}
	if pagegate.DjangoAbsent(ctx) {
		if acts, err = readControls(ctx, s.db, p.RoleKey(), fy); err != nil {
			return nil, true, err
		}
	}
	header := c.header(p, acts)
	blocks := []*screensv1.PageBlock{yearFilter(fy, c.years)}
	tabs := strategicTabs(p.ActiveRole, rules.Roles[p.ActiveRole])
	if len(tabs) >= 2 {
		blocks = append(blocks, strategicRail(tabs, raw))
	}
	if c.id == "" {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Empty{Empty: "No governed priority cycle for FY" + fy +
			". Choose an available financial year above. Draft source priorities are never invented or copied across years automatically."}})
	} else {
		if pagegate.DjangoAbsent(ctx) {
			agreed, err := targets.ReadAgreement(ctx, s.db, fy)
			if err != nil {
				return nil, true, err
			}
			header.Actions = append(header.Actions, answers(agreed, p.ActiveRole, fy)...)
			blocks = append(blocks, agreement(agreed)...)
		}
		blocks = append(blocks, c.blocks(acts, query)...)
	}
	return pagedraw.Page(StrategicPath, header, blocks...), true, nil
}

// setting is one year's cycle.
type setting struct {
	fy, id, status string
	years          []string
	groups         []settingGroup
	milestones     []settingMilestone
	undefined      int
	approved       int
	allocations    int
}

type settingGroup struct {
	id, title string
	count     int
}

type settingMilestone struct {
	id, title, group, metric, source, kind, measure, unit, status string
	order, roles, allocations                                     int
	target                                                        *string
	created                                                       time.Time
	undefined                                                     bool
	progress                                                      *allocations.Progress
}

// readSetting reads the year's cycle: the regional priorities and, for a
// reader held to one country, that country's own.
func (s *Service) readSetting(ctx context.Context, p auth.Principal, fy string) (*setting, error) {
	c := &setting{fy: fy}
	rows, err := s.db.Query(ctx, `SELECT DISTINCT financial_year FROM hr_strategic_priority_cycle ORDER BY 1 DESC`)
	if err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the cycles' years: %w", err)
	}
	if c.years, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the cycles' years: %w", err)
	}
	if !slices.Contains(c.years, fy) {
		c.years = append(c.years, fy)
	}
	err = s.db.QueryRow(ctx, `SELECT id, status FROM hr_strategic_priority_cycle WHERE financial_year = $1 ORDER BY id LIMIT 1`, fy).Scan(&c.id, &c.status)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the cycle: %w", err)
	}
	args, where := []any{c.id}, `p.cycle_id = $1`
	country, err := schooldirectory.PlanCountry(ctx, s.db, p, s.now())
	if err != nil {
		return nil, fmt.Errorf("prioritiesmaster: resolving the reader's country: %w", err)
	}
	if country != "" {
		args = append(args, country)
		where += ` AND (COALESCE(p.country_id, '') = '' OR p.country_id = $2)`
	}
	if rows, err = s.db.Query(ctx, `SELECT p.id, p.title, (SELECT count(*) FROM hr_priority_milestone m WHERE m.priority_id = p.id)
FROM hr_strategic_priority p WHERE `+where+` ORDER BY p.level, p.sequence, p.title`, args...); err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the priority groups: %w", err)
	}
	for rows.Next() {
		var g settingGroup
		if err := rows.Scan(&g.id, &g.title, &g.count); err != nil {
			rows.Close()
			return nil, fmt.Errorf("prioritiesmaster: reading a priority group: %w", err)
		}
		c.groups = append(c.groups, g)
	}
	if rows.Close(); rows.Err() != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the priority groups: %w", rows.Err())
	}
	if err := s.readSettingMilestones(ctx, c, where, args); err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Service) readSettingMilestones(ctx context.Context, c *setting, where string, args []any) error {
	rows, err := s.db.Query(ctx, `SELECT m.id, m.title, p.title, COALESCE(d.canonical_label, 'Metric not yet defined'), m.source_text, m.milestone_type, m.measurement_type,
  m.target_unit, m.definition_status, m.source_order, CASE jsonb_typeof(m.role_applicability) WHEN 'array' THEN jsonb_array_length(m.role_applicability) ELSE 0 END,
  (SELECT count(*) FROM hr_milestone_allocation a WHERE a.milestone_id = m.id), m.target_value::text, m.created_at, m.requires_definition
FROM hr_priority_milestone m JOIN hr_strategic_priority p ON p.id = m.priority_id LEFT JOIN hr_milestone_metric_definition d ON d.id = m.metric_definition_id
WHERE `+where+` ORDER BY p.level, p.sequence, p.title, m.source_order, m.id`, args...)
	if err != nil {
		return fmt.Errorf("prioritiesmaster: reading the milestones: %w", err)
	}
	defer rows.Close()
	ids, goals := []string{}, map[string]*big.Rat{}
	for rows.Next() {
		var m settingMilestone
		if err := rows.Scan(&m.id, &m.title, &m.group, &m.metric, &m.source, &m.kind, &m.measure, &m.unit, &m.status, &m.order, &m.roles,
			&m.allocations, &m.target, &m.created, &m.undefined); err != nil {
			return fmt.Errorf("prioritiesmaster: reading a milestone: %w", err)
		}
		if m.target != nil {
			if goal, ok := new(big.Rat).SetString(*m.target); ok {
				goals[m.id] = goal
			}
		}
		if m.undefined {
			c.undefined++
		}
		if m.status == "approved" {
			c.approved++
		}
		c.allocations += m.allocations
		ids = append(ids, m.id)
		c.milestones = append(c.milestones, m)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("prioritiesmaster: reading the milestones: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	progress, err := allocations.MasterPlanProgress(ctx, s.db, ids, c.fy, goals, s.now())
	if err != nil {
		return err
	}
	for i := range c.milestones {
		c.milestones[i].progress = progress[c.milestones[i].id]
	}
	return nil
}

func (c *setting) header(p auth.Principal, acts *controls) *screensv1.PageHeader {
	works := acts.may("milestones.define") || acts.may("strategicPriorities.approve") ||
		acts.may("milestones.allocate") && acts.may("strategicPriorities.allocate")
	h := &screensv1.PageHeader{Title: "Priority Setting Dashboard", Eyebrow: "Set by the Country Director and Impact Assessment",
		Description: "The priority groups and milestones for FY" + c.fy + " as the Country Director and Impact Assessment set them, with each milestone's progress from the plan."}
	switch {
	case p.ActiveRole == "CountryDirector":
		h.Eyebrow = "Strategy · Country decision workspace"
		h.Description = "Turn the FY" + c.fy + " regional direction into measurable, approved and allocated priorities. Source wording stays intact until an authorized owner completes the definition."
	case !works:
		h.Eyebrow += " · read-only"
		h.Description += " Your own targets come from the distribution on the other tabs."
	}
	if c.id != "" {
		h.Badges = []*screensv1.PageBadge{{Text: cycleStatusLabel(c.status), Tone: cycleStatusTone(c.status)}}
	}
	return h
}

func (c *setting) blocks(acts *controls, query url.Values) []*screensv1.PageBlock {
	figure := func(label string, n int, helper, tone string) *screensv1.PageMetric {
		m := pagedraw.Metric(label, strconv.Itoa(n), tone)
		m.Helper = helper
		return m
	}
	blocks := []*screensv1.PageBlock{
		pagedraw.Strip("Priority cycle headline",
			figure("Priority groups", len(c.groups), "Source categories in the cycle", ""),
			figure("Source milestones", len(c.milestones), "Rows restored from the RVP source", ""),
			figure("Needs definition", c.undefined, "RVP metric or target decision required", "warning"),
			figure("Allocations", c.allocations, "Approved country, team or staff targets", "success")),
		pagedraw.Card("From source direction to accountable targets", "Governed workflow", pagedraw.Facts(
			"1 · Captured", fmt.Sprintf("%d source rows", len(c.milestones)),
			"2 · Define", fmt.Sprintf("%d ready · %d open", len(c.milestones)-c.undefined, c.undefined),
			"3 · Approve", fmt.Sprintf("%d approved", c.approved),
			"4 · Allocate", fmt.Sprintf("%d allocations", c.allocations))),
	}
	if c.undefined > 0 {
		blocks = append(blocks, pagedraw.Card(fmt.Sprintf("%d milestones need an RVP definition", c.undefined), "", pagedraw.Text(
			"Values marked “??”, composite country figures and unverified acronyms remain intentionally excluded from performance scores. Use Define metric on the relevant milestone.", "warning")))
	}
	groups := pagedraw.Table("Priority groups in this cycle", "This cycle has no priority groups yet.", "Priority group", "Milestones")
	for _, g := range c.groups {
		row := pagedraw.Row(g.title, strconv.Itoa(g.count))
		desk.Act(row, acts.group(g.id)...)
		groups.Rows = append(groups.Rows, row)
	}
	table := pagedraw.Table("Priority groups and milestones", "This cycle has no milestones yet.", "No.", "Milestone Name", "Priority Group", "Metric / Indicator",
		"Target", "Progress", "Defined", "Approved", "Allocated", "Source detail", "Created Date")
	table.Subtitle = "FY" + c.fy + " portfolio"
	for _, m := range c.milestones {
		row := pagedraw.Row(m.cells()...)
		desk.Act(row, acts.milestone(m.id)...)
		table.Rows = append(table.Rows, row)
	}
	blocks = append(blocks, pagedraw.Block(groups), pagedraw.Paged(table, query, "milestones_page"))
	return append(blocks, c.approval(acts))
}

func (m settingMilestone) cells() []string {
	target := "To be set by RVP"
	if m.target != nil {
		target = strings.TrimSpace(number(*m.target, "") + " " + m.unit)
	}
	allocated := "Not allocated"
	if m.allocations > 0 {
		allocated = fmt.Sprintf("%d allocated", m.allocations)
	}
	approved := "Not approved"
	if m.status == "approved" {
		approved = "Approved"
	}
	roles := "roles"
	if m.roles == 1 {
		roles = "role"
	}
	detail := []string{sentence(m.kind), sentence(m.measure), fmt.Sprintf("%d applicable %s", m.roles, roles)}
	if m.source != m.title && m.source != "" {
		detail = slices.Insert(detail, 0, m.source)
	}
	return []string{strconv.Itoa(m.order), m.title, m.group, m.metric, target, allocations.Meter(m.progress), sentence(m.status), approved, allocated,
		strings.Join(detail, " · "), m.created.In(kampala).Format("02/01/2006, 15:04")}
}

// sentence is a stored state in words: "needs_definition" reads "Needs
// definition".
func sentence(key string) string {
	words := strings.ReplaceAll(key, "_", " ")
	if words == "" {
		return "—"
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

// approval is the page's foot: a draft cycle is approved once every
// milestone is defined and approved.
func (c *setting) approval(acts *controls) *screensv1.PageBlock {
	const terms = "Approval is available only after every source milestone has a defensible definition."
	card := pagedraw.Card("Cycle approval", terms)
	actions := acts.cycle(c.id, c.status)
	pending := len(c.milestones) - c.approved
	switch {
	case len(actions) == 0:
		card.GetPanel().Items = []*screensv1.PagePanelItem{pagedraw.Text("Cycle status: "+cycleStatusLabel(c.status), "")}
	case c.undefined > 0:
		card.GetPanel().Items = []*screensv1.PagePanelItem{pagedraw.Text(fmt.Sprintf("Resolve %d definitions first", c.undefined), "warning")}
	case pending > 0:
		card.GetPanel().Items = []*screensv1.PagePanelItem{pagedraw.Text(fmt.Sprintf("Approve %d definitions first", pending), "warning")}
	default:
		t := pagedraw.Table("Cycle approval", "", "Cycle", "Status")
		t.Subtitle = terms
		row := pagedraw.Row("FY"+c.fy, cycleStatusLabel(c.status))
		desk.Act(row, actions...)
		t.Rows = append(t.Rows, row)
		return pagedraw.Block(t)
	}
	return card
}

func strategicTabs(activeRole string, role door) [][2]string {
	if len(role.Tabs) >= 2 {
		return role.Tabs
	}
	if activeRole == "CountryDirector" || activeRole == "ImpactAssessment" || activeRole == "Admin" {
		return [][2]string{
			{"Priority Setting", StrategicPath},
			{"Target Distribution", workspace},
		}
	}
	return [][2]string{
		{"Priority Setting", StrategicPath},
		{homecountry.Name + " Priorities", Path},
	}
}

func strategicRail(tabs [][2]string, raw string) *screensv1.PageBlock {
	links := &screensv1.PageLinkTabs{Scrolls: true}
	for _, t := range tabs {
		href := t[1]
		if raw != "" {
			href += "?" + url.Values{"fy": {raw}}.Encode()
		}
		links.Tabs = append(links.Tabs, &screensv1.PageLinkTab{
			Label:  t[0],
			Href:   href,
			Active: t[1] == StrategicPath,
		})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: links}}
}

func cycleStatusLabel(status string) string {
	if status == "rvp_review" {
		return "RVP Review"
	}
	return sentence(status)
}

func cycleStatusTone(status string) string {
	switch status {
	case "approved", "active", "allocated":
		return "good"
	case "rvp_review":
		return "info"
	}
	return "caution"
}
