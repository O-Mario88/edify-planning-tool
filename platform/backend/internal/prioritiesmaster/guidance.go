package prioritiesmaster

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myteam"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// GuidancePath is the Programme Lead "Team Guidance" workspace
// (team_guidance_views.team_guidance_view): a lead's guidance to their
// officers, and every lead's read-only for an Admin.
const GuidancePath = "/priorities/guidance"

const (
	guidanceLead = "Program Lead"
	guidanceMax  = 500
	guidancePage = 50
)

// kampala is the application's own zone.
var kampala = homecountry.Zone()

// guidanceStates are the register's states and what each reads
// (cce_leadership.guidance.STATE_CHOICES).
var guidanceStates = [][2]string{
	{"draft", "Draft, not issued"}, {"awaiting", "Awaiting officers"}, {"acknowledged", "Acknowledged by every officer"},
	{"review", "Review due"}, {"withdrawn", "Withdrawn"}}

// guidance is one piece of a lead's guidance.
type guidance struct {
	id, title, author, serves   string
	issued, withdrawn, reviewOn *time.Time
	recipients, acknowledged    int
}

func (g *guidance) live() bool { return g.issued != nil && g.withdrawn == nil }

func (g *guidance) due(today time.Time) bool {
	return g.live() && g.reviewOn != nil && !g.reviewOn.After(today)
}

// state is state_of: the state's key, and its tone. A piece whose review
// day has come reads "Review due" whoever has acknowledged it.
func (g *guidance) state(today time.Time) (string, string) {
	switch {
	case g.withdrawn != nil:
		return "withdrawn", "neutral"
	case g.issued == nil:
		return "draft", "neutral"
	case g.due(today):
		return "review", "danger"
	case g.recipients > 0 && g.acknowledged >= g.recipients:
		return "acknowledged", "success"
	}
	return "awaiting", "warning"
}

func (s *Service) buildGuidance(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	role := p.RoleKey()
	if role != guidanceLead && role != "Admin" {
		return nil, true, pagegate.ErrNotAvailable
	}
	lead, author := role == guidanceLead, ""
	if lead {
		author = p.UserID
	}
	raw := strings.TrimSpace(query.Get("fy"))
	fy, err := s.year(ctx, raw)
	if err != nil {
		return nil, true, err
	}
	years, err := s.guidanceYears(ctx, fy, author)
	if err != nil {
		return nil, true, err
	}
	all, err := s.readGuidance(ctx, fy, author)
	if err != nil {
		return nil, true, err
	}
	header := &screensv1.PageHeader{Eyebrow: "Strategic direction · Communication", Title: "Team Guidance",
		Description: "Guidance Programme Leads issued to their officers on the country priorities, and each officer's acknowledgement."}
	notice := "Read only. Each Programme Lead writes and issues their own guidance; you read what they wrote and where each officer stands."
	if lead {
		header.Description = "Tell your officers what to do about the country priorities this term and the change you expect in schools. " +
			"Each officer acknowledges the guidance with what they will do; review the responses on the date you set."
		officers, err := myteam.TeamMembers(ctx, s.db, p.StaffProfileID, s.now())
		if err != nil {
			return nil, true, err
		}
		switch {
		case len(officers) == 0:
			notice = "No officers are assigned to you yet. Guidance opens for the officers HR records you as the supervisor of."
		default:
			notice = ""
			if pagegate.DjangoAbsent(ctx) {
				header.Actions = append(header.Actions, desk.Button("New guidance", GuidancePath+"/new?fy="+url.QueryEscape(fy), true))
			}
		}
	}
	today := targets.Day(s.now().In(kampala))
	state := query.Get("state")
	if !slices.ContainsFunc(guidanceStates, func(c [2]string) bool { return c[0] == state }) {
		state = ""
	}
	blocks := []*screensv1.PageBlock{}
	if notice != "" {
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{
			Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{Text: notice}, Tone: "info"}}}}})
	}
	blocks = append(blocks, guidanceStrip(all, fy, lead, today), guidanceRail(lead, raw))
	table := guidanceTable(ctx, all, fy, state, lead, today)
	tablepager.Cut(table, guidancePage, query, "guidance_page")
	blocks = append(blocks, guidanceFilters(fy, years, state), &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: table}})
	return &screensv1.GetPageResponse{Header: header, WebPath: GuidancePath, Blocks: blocks}, true, nil
}

// guidanceYears are the years with a priority cycle or guidance the reader
// sees, and the year shown, newest first.
func (s *Service) guidanceYears(ctx context.Context, fy, author string) ([]string, error) {
	var years []string
	if err := s.db.QueryRow(ctx, `SELECT array_agg(y ORDER BY y DESC) FROM (
  SELECT financial_year AS y FROM hr_strategic_priority_cycle UNION SELECT fy FROM cce_team_guidance WHERE $2 = '' OR author_id = $2 UNION SELECT $1) years`,
		fy, author).Scan(&years); err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading the guidance years: %w", err)
	}
	return years, nil
}

// readGuidance is the year's guidance, newest first: one lead's, or
// everyone's when no author is named.
func (s *Service) readGuidance(ctx context.Context, fy, author string) ([]*guidance, error) {
	rows, err := s.db.Query(ctx, `
SELECT g.id, g.title, COALESCE(u.name, ''), concat_ws(' · ', NULLIF(sp.title, ''), NULLIF(m.title, '')), g.issued_at, g.withdrawn_at, g.review_on,
       COALESCE(r.sent, 0), COALESCE(r.heard, 0)
FROM cce_team_guidance g
LEFT JOIN "user" u ON u.id = g.author_id
LEFT JOIN hr_strategic_priority sp ON sp.id = g.priority_id
LEFT JOIN hr_priority_milestone m ON m.id = g.milestone_id
LEFT JOIN (SELECT guidance_id, count(*) AS sent, count(acknowledged_at) AS heard FROM cce_team_guidance_receipt GROUP BY guidance_id) r ON r.guidance_id = g.id
WHERE g.fy = $1 AND ($2 = '' OR g.author_id = $2)
ORDER BY g.created_at DESC, g.id`, fy, author)
	if err != nil {
		return nil, fmt.Errorf("prioritiesmaster: reading team guidance: %w", err)
	}
	defer rows.Close()
	out := []*guidance{}
	for rows.Next() {
		g := &guidance{}
		if err := rows.Scan(&g.id, &g.title, &g.author, &g.serves, &g.issued, &g.withdrawn, &g.reviewOn, &g.recipients, &g.acknowledged); err != nil {
			return nil, fmt.Errorf("prioritiesmaster: reading a piece of guidance: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// guidanceStrip is guidance_counts: the year's counts, whatever state the
// register is narrowed to.
func guidanceStrip(all []*guidance, fy string, lead bool, today time.Time) *screensv1.PageBlock {
	var issued, drafts, due, heard, waiting int
	for _, g := range all {
		if g.issued == nil && g.withdrawn == nil {
			drafts++
		}
		if !g.live() {
			continue
		}
		issued++
		heard += g.acknowledged
		waiting += g.recipients - g.acknowledged
		if g.due(today) {
			due++
		}
	}
	tone := func(n int, name string) string {
		if n > 0 {
			return name
		}
		return "info"
	}
	note, draftTone := "drafts stay with the lead", "info"
	if lead {
		note, draftTone = "drafts only you can read", tone(drafts, "warning")
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{Title: "Team guidance at a glance", Metrics: []*screensv1.PageMetric{
		{Label: "Team Guidance Issued", Value: strconv.Itoa(issued), Helper: "issued to officers for FY" + fy + ", not withdrawn"},
		{Label: "Guidance Awaiting Officer Acknowledgement", Value: strconv.Itoa(waiting), Helper: fmt.Sprintf("%d acknowledged so far", heard), Tone: tone(waiting, "warning")},
		{Label: "Guidance Reviews Due", Value: strconv.Itoa(due), Helper: "review date reached; read the responses", Tone: tone(due, "danger")},
		{Label: "Guidance Drafts Not Issued", Value: strconv.Itoa(drafts), Helper: note, Tone: draftTone},
	}}}}
}

// guidanceRail is the Priorities rail with Team Guidance open: a lead's
// distribution tab is the master plan, an Admin's the distribution itself.
func guidanceRail(lead bool, raw string) *screensv1.PageBlock {
	tabs := slices.Clone(rules.Roles[guidanceLead].Tabs)
	if !lead {
		for i := range tabs {
			if tabs[i][1] == Path {
				tabs[i][1] = workspace
			}
		}
	}
	b := rail(tabs, raw)
	for _, t := range b.GetLinkTabs().GetTabs() {
		t.Active = t.Label == "Team Guidance"
	}
	return b
}

func guidanceFilters(fy string, years []string, state string) *screensv1.PageBlock {
	b := yearFilter(fy, years)
	states := &screensv1.PageFilter{Name: "state", Label: "State", Value: state, Options: []*screensv1.PageFilterOption{{Label: "Every state"}}}
	for _, c := range guidanceStates {
		states.Options = append(states.Options, &screensv1.PageFilterOption{Value: c[0], Label: c[1]})
	}
	b.GetFilters().Filters = append(b.GetFilters().Filters, states)
	return b
}

func guidanceTable(ctx context.Context, all []*guidance, fy, state string, lead bool, today time.Time) *screensv1.PageTable {
	table := &screensv1.PageTable{Title: "Guidance issued · FY" + fy,
		EmptyMessage: "No guidance in this year. Guidance appears here once a Programme Lead writes it."}
	if lead {
		table.EmptyMessage = "No guidance for this year yet. Issue guidance on a priority to every officer or to the ones it concerns; it stays a draft until you issue it."
	}
	labels := []string{"Guidance", "Priority served", "Issued", "Acknowledged", "Review on", "State"}
	if !lead {
		labels = slices.Insert(labels, 1, "Programme Lead")
	}
	for _, l := range labels {
		table.Columns = append(table.Columns, &screensv1.PageColumn{Label: l})
	}
	names := map[string]string{}
	for _, c := range guidanceStates {
		names[c[0]] = c[1]
	}
	for _, g := range all {
		key, tone := g.state(today)
		if state != "" && key != state {
			continue
		}
		if len(table.Rows) == guidanceMax {
			break
		}
		heard := &screensv1.PageCell{Text: fmt.Sprintf("%d of %d", g.acknowledged, g.recipients)}
		if g.live() && g.acknowledged < g.recipients {
			heard.Tone = "warning"
		}
		cells := []*screensv1.PageCell{{Text: g.title, Strong: true}}
		if !lead {
			cells = append(cells, &screensv1.PageCell{Text: g.author})
		}
		cells = append(cells, &screensv1.PageCell{Text: g.serves}, &screensv1.PageCell{Text: localDay(g.issued)}, heard,
			&screensv1.PageCell{Text: dayText(g.reviewOn)}, &screensv1.PageCell{Text: names[key], Tone: tone})
		row := &screensv1.PageRow{Cells: cells}
		if pagegate.DjangoAbsent(ctx) {
			desk.Act(row, guidanceActions(g.id, lead && g.withdrawn == nil, g.issued != nil, g.due(today))...)
		}
		table.Rows = append(table.Rows, row)
	}
	table.Count = fmt.Sprintf("%d records", len(table.Rows))
	if len(table.Rows) == 1 {
		table.Count = "1 record"
	}
	return table
}

func dayText(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2 Jan 2006")
}

func localDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.In(kampala).Format("2 Jan 2006")
}

// guidanceActions are a piece of guidance's buttons, as its state allows.
func guidanceActions(id string, lead, issued, due bool) []*screensv1.PageAction {
	base := GuidancePath + "/" + url.PathEscape(id)
	switch {
	case !lead:
		return []*screensv1.PageAction{desk.Button("Open", base, false)}
	case !issued:
		return []*screensv1.PageAction{desk.Button("Issue", base+"/issue", true), desk.Menu("Edit", base+"/edit"), desk.Menu("Withdraw", base+"/withdraw")}
	}
	out := []*screensv1.PageAction{desk.Button("Open", base, false)}
	if due {
		out = append(out, desk.Button("Review", base+"/review", true))
	}
	return append(out, desk.Menu("Withdraw", base+"/withdraw"))
}
