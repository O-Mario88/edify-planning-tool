package planningoversight

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageheader"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
)

// The Country Plan lens of Country Planning Oversight
// (country_planning_oversight_view with view=plan, cd_workspace.html): every
// activity the country has planned, Partner work and hand-overs included,
// folded per Programme Lead; and the open Lead's team
// (country_planning_team_view), which is the staff's own work.

const (
	countryTitle          = "Country Planning Oversight"
	countryPlanWords      = "Review the complete country plan, team distribution, Partner delivery, budget readiness, execution progress and operational risks."
	countryStripTitle     = "Country planning context"
	countryExportDrawer   = "/country-planning-oversight/export-drawer"
	countryProfile        = "/country-profile"
	countryNoPlan         = "No planned work in this period"
	countryNoPlanWords    = "When teams plan work for this financial year it appears here, grouped by Program Lead."
	countryMapPortfolio   = "/country-map/"
	countryPortfolioPlace = "#country-portfolio"
)

// TeamAskPath is "Send" on a Lead's team (country_planning_send_action_view).
const TeamAskPath = "/country-planning-oversight/send"

// movedCountryLens is where the page sends a lens another page holds now.
func movedCountryLens(query url.Values) string {
	switch lastValue(query, "view") {
	case "clusters":
		return withoutView("/cluster-oversight/", query)
	case "portfolio":
		return withoutView(countryMapPortfolio, query) + countryPortfolioPlace
	}
	return ""
}

// monitorRedirect is _to_planning_monitor for role: the Planning Monitor,
// or the same tab of Planning Oversight for a reader who holds it there.
func monitorRedirect(role string, query url.Values) string {
	if rules.TeamPlan.Readers[role].Lenses["monitors"] {
		out := url.Values{}
		for key, values := range query {
			out[key] = values
		}
		out.Set("view", "monitor")
		return rules.Pages[teamKey].Path + "?" + out.Encode()
	}
	return toPlanningMonitor(query, "monitor")
}

// countryItems is build_items for a country reader, or one with Lead asked
// for alone: every activity and undated hand-over in the period.
func (s *Service) countryItems(ctx context.Context, regions []string, w teamPlan, lead string) ([]*item, error) {
	items, err := s.buildItemsKeeping(ctx, nil, regions, w.years, w.read, w.today, true)
	if err != nil {
		return nil, err
	}
	handovers, err := s.handoverItems(ctx, nil, regions, w.years, w.read)
	if err != nil {
		return nil, err
	}
	held := map[string]bool{}
	for _, it := range handovers {
		it.risky = len(it.riskKeys(w.today)) > 0
		if it.linked != "" {
			held[it.linked] = true
		}
	}
	// A hand-over with an activity of its own is one piece of work.
	items = slices.DeleteFunc(items, func(it *item) bool { return !it.planned() && held[it.a.id] })
	items = append(items, handovers...)
	if err := s.stampLeads(ctx, items); err != nil {
		return nil, err
	}
	if lead == "" {
		return items, nil
	}
	ids, err := partneroversight.BothIDSpaces(ctx, s.db, []string{lead})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(items, func(it *item) bool { return it.lead == "" || !slices.Contains(ids, it.lead) }), nil
}

// countryLens is what the Country Plan and its ask read first.
func (s *Service) countryLens(ctx context.Context, p auth.Principal, query url.Values) (teamPlan, []string, bool, error) {
	now := s.now()
	reader := rules.TeamPlan.Readers[p.ActiveRole]
	per, ok := readPagePeriod(query, now)
	if !ok {
		return teamPlan{}, nil, false, nil
	}
	w, served, err := s.lensBase(ctx, p, reader, query, per, now)
	if !served || err != nil {
		return w, nil, served, err
	}
	w.country, w.lensTitle = true, "Country"
	var regions []string
	if reader.Scope == "region" {
		if regions, err = s.regionalReach(ctx, p, now); err != nil {
			return w, nil, true, err
		}
	}
	return w, regions, true, nil
}

// buildCountryPlanLens is the lens for p.
func (s *Service) buildCountryPlanLens(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	w, regions, served, err := s.countryLens(ctx, p, query)
	if !served || err != nil {
		return nil, served, err
	}
	asked := last(query, "program_lead")
	items, err := s.countryItems(ctx, regions, w, asked)
	if err != nil {
		return nil, true, err
	}
	every := items
	items = w.filters.apply(items, w.today)
	leads, err := partneroversight.SystemProgramLeads(ctx, s.db)
	if err != nil {
		return nil, true, err
	}
	w.tabs, w.tabItems = leadTabs(leads, items)
	w.summary = summarize(items, w.today)
	w.hidden = map[string]string{"view": "plan"}
	if asked != "" {
		w.hidden["program_lead"] = asked
	}
	blocks := []*screensv1.PageBlock{planningmonitor.CountryLensTabs("planning"), teamFilters(w),
		kpiStrip(w.summary, w.kpiLabels(), countryStripTitle), chart(w)}
	if len(w.tabs) == 0 {
		blocks = append(blocks, panel(countryNoPlan, "", text(countryNoPlanWords)))
	} else {
		if err := s.countryTeam(ctx, p, &w, every); err != nil {
			return nil, true, err
		}
		blocks = append(blocks, w.countryLeads(asked)...)
	}
	return &screensv1.GetPageResponse{
		Header: &screensv1.PageHeader{Title: countryTitle, Description: countryPlanWords, Actions: []*screensv1.PageAction{
			pageheader.Link("Country Profile", countryProfile), pageheader.Drawer(exportLabel, countryExportHref(w, asked), false)}},
		Blocks: blocks, WebPath: CountryPath,
	}, true, nil
}

// countryTeam opens the Lead the page asks for, else its first: their
// team's own planned work, which the page's filters do not narrow.
func (s *Service) countryTeam(ctx context.Context, p auth.Principal, w *teamPlan, items []*item) error {
	asked := last(w.query, "lead")
	if asked == "None" {
		asked = unassignedKey
	}
	w.owner = w.tabs[0].Key
	for _, t := range w.tabs {
		if t.Key == asked {
			w.owner = asked
		}
	}
	for i := range w.tabs {
		w.tabs[i].Active = w.tabs[i].Key == w.owner
	}
	leads, err := partneroversight.SystemProgramLeads(ctx, s.db)
	if err != nil {
		return err
	}
	_, filed := leadTabs(leads, items)
	staff := []*item{}
	for _, it := range filed[w.owner] {
		if !it.partner {
			staff = append(staff, it)
		}
	}
	served, err := s.openTeam(ctx, p, w, staff, w.query.Get("officer"))
	if err == nil && !served {
		return errHandOn
	}
	return err
}

// countryLeads is the Lead strip, the open Lead's own figures with the ask,
// and their officers' tables.
func (w teamPlan) countryLeads(asked string) []*screensv1.PageBlock {
	rest := w.period.query() + w.filters.query()
	if asked != "" {
		rest += "&program_lead=" + url.QueryEscape(asked)
	}
	leads := &screensv1.PageLinkTabs{Label: "Program Lead"}
	for _, t := range w.tabs {
		f := summarize(w.tabItems[t.Key], w.today)
		label := t.Label
		if f.atRisk > 0 {
			label += " (" + strconv.Itoa(f.atRisk) + " at risk)"
		}
		leads.Tabs = append(leads.Tabs, &screensv1.PageLinkTab{Label: label + " " + strconv.Itoa(f.total), Href: "?view=plan&lead=" + t.Key + rest, Active: t.Key == w.owner})
	}
	name, f := tabLabel(w.tabs, w.owner), summarize(w.tabItems[w.owner], w.today)
	execution := "—"
	if f.due > 0 {
		execution = strconv.Itoa(roundHalfEven(f.completedDue*100, f.due)) + "%"
	}
	row := func(label, value string) *screensv1.PageDataRow {
		return &screensv1.PageDataRow{Label: label, Value: value}
	}
	items := []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: []*screensv1.PageDataRow{
		row("Planned", strconv.Itoa(f.total)), row("Staff", strconv.Itoa(f.staff)), row("Partner", strconv.Itoa(f.partner)),
		row("Budget", homecountry.Currency+" "+intcomma(f.budget)), row("At Risk", strconv.Itoa(f.atRisk)), row("Execution", execution),
	}}}}}
	if w.owner != unassignedKey {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: "Open " + name + "’s record", Href: "/staff/" + w.owner}}}}})
	}
	if w.reader.MayDelegate && w.reader.Scope == "country" && w.owner != unassignedKey && f.atRisk > 0 {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: "Send to " + name, Drawer: true,
				Href: TeamAskPath + "?program_lead=" + url.QueryEscape(w.owner) + w.period.query()}}}}})
	}
	lead := panel(name, "Program Lead Oversight Portfolio", items...)
	return append([]*screensv1.PageBlock{
		linkTabs(leads), lead,
	}, w.officers("?view=plan&lead="+w.owner+rest)...)
}

// roundHalfEven is Python's round(n / d).
func roundHalfEven(n, d int) int {
	q, r := n/d, n%d
	if 2*r > d || (2*r == d && q%2 == 1) {
		q++
	}
	return q
}

func countryExportHref(w teamPlan, lead string) string {
	q := url.Values{}
	for _, pair := range strings.Split(strings.TrimPrefix(w.period.query()+w.filters.query(), "&"), "&") {
		key, value, _ := strings.Cut(pair, "=")
		if value, err := url.QueryUnescape(value); err == nil {
			q.Set(key, value)
		}
	}
	if lead != "" {
		q.Set("program_lead", lead)
	}
	return pageheader.Href(countryExportDrawer, q)
}

// teamAskRisk is _team_condition_holds: the risk each team ask is about.
var teamAskRisk = map[string]string{"team_partner_backlog": "partner_not_scheduled",
	"team_costing_backlog": "scheduled_without_cost", "team_execution_risk": "activity_overdue"}

// TeamAsk is a team's standing for an ask to its Programme Lead.
type TeamAsk struct {
	FY       string
	Issues   []string // the asks that are true of the team now
	SchoolID string   // the first school in its plan
	Planned  bool     // the team has planned work in the period
}

// TeamAskFor reads the team of the Programme Lead (a staff profile id) as
// the ask does, over the whole period.
func (s *Service) TeamAskFor(ctx context.Context, p auth.Principal, lead string, query url.Values) (TeamAsk, error) {
	w, regions, served, err := s.countryLens(ctx, p, query)
	if err != nil || !served {
		return TeamAsk{}, err
	}
	out := TeamAsk{FY: w.period.FY}
	if lead == "" {
		return out, nil
	}
	items, err := s.countryItems(ctx, regions, w, lead)
	if err != nil {
		return out, err
	}
	found := map[string]bool{}
	for _, it := range items {
		out.Planned = true
		if out.SchoolID == "" {
			out.SchoolID = it.schoolPK
		}
		for _, key := range it.riskKeys(w.today) {
			found[key] = true
		}
	}
	for _, issue := range []string{"team_execution_risk", "team_partner_backlog", "team_costing_backlog"} {
		if found[teamAskRisk[issue]] {
			out.Issues = append(out.Issues, issue)
		}
	}
	return out, nil
}

// MayAskLeads is may_delegate(user, country=True) for role.
func MayAskLeads(role string) bool {
	reader, ok := rules.TeamPlan.Readers[role]
	return ok && !refused(role, countryKey) && reader.MayDelegate && reader.Scope == "country"
}
