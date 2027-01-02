package regional

import (
	"context"
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// field is one entry of the Vice President's menu: its tabs, and the pages
// opened less often, which its first page links at the end.
type field struct {
	navigation.Entry
	more []navigation.Page
}

// layout is the Vice President's menu: eight questions, in the order they
// are asked. No page is lost: each is a tab, a link at the end of its entry's
// first page, or in the account menu.
var layout = []field{
	{Entry: navigation.Entry{Label: "Home", URL: "/dashboard", Icon: "dashboard", Bottom: true, Also: []string{"/home", Root + "/workspace"}, Pages: []navigation.Page{
		{URL: "/dashboard", Label: "Dashboard"}, {URL: Root + "/warnings", Label: "Early Warnings"}, {URL: "/todos"}, {URL: "/calendar"}}}},
	{Entry: navigation.Entry{Label: "Countries", URL: Root + "/countries", Icon: "country_planning_oversight", Bottom: true, Pages: []navigation.Page{
		{URL: Root + "/countries", Label: "Compare"}, {URL: "/country-map", Label: "Map"}, {URL: Root + "/program/countries", Label: "Programs by Country"}, {URL: "/country-planning-oversight", Label: "Country Planning"}, {URL: "/team-planning-oversight", Label: "Team Plans"}}}},
	{Entry: navigation.Entry{Label: "My Team", URL: Root + "/direct-reports", Icon: "staff", Bottom: true, Pages: []navigation.Page{
		{URL: Root + "/direct-reports", Label: "Direct Reports"}, {URL: Root + "/performance", Label: "Performance"}, {URL: "/leave/approvals", Label: "Leave"}, {URL: Root + "/structure", Label: "Organization Structure"}, {URL: "/staff", Label: "People"}}},
		more: []navigation.Page{{URL: "/team-performance", Label: "Team Performance"}, {URL: Root + "/program/people", Label: "Coaching"}, {URL: "/cpd-learning", Label: "Courses and Learning"}, {URL: "/hr-today", Label: "HR Today"}, {URL: "/workforce-planning", Label: "Workforce Planning"},
			{URL: "/recruitment", Label: "Recruitment"}, {URL: "/policy-compliance", Label: "Policy Compliance"}}},
	{Entry: navigation.Entry{Label: "Strategy and Planning", URL: Root + "/priorities", Icon: "priorities_master", Pages: []navigation.Page{
		{URL: Root + "/priorities", Label: "Regional Priorities"}, {URL: Root + "/work-plan", Label: "Work Plans"}, {URL: "/priorities", Label: "Strategic Priorities"}, {URL: "/work-plan", Label: "Annual Work Plan"}}}},
	{Entry: navigation.Entry{Label: "Program Oversight", URL: Root + "/programs", Icon: "core_schools_oversight", Pages: []navigation.Page{
		{URL: Root + "/programs", Label: "Programs"}, {URL: Root + "/hr", Label: "HR"}, {URL: Root + "/business-transformation", Label: "Business Transformation"}, {URL: Root + "/edtech", Label: "EdTech", Always: true}, {URL: "/teacher-learning/dashboard", Label: "Online Learning"}, {URL: "/partner-oversight", Label: "Partners"}}},
		more: []navigation.Page{{URL: "/core-schools-oversight", Label: "Core Schools"}, {URL: "/cluster-oversight", Label: "Clusters"}, {URL: Root + "/program/oversight", Label: "Program Work by Kind"}, {URL: Root + "/program/reviews", Label: "Country Reviews"}, {URL: Root + "/program/quality", Label: "Quality Assurance"},
			{URL: Root + "/program/practices", Label: "Good Practices"}, {URL: "/loans", Label: "Loans"}, {URL: "/edtech/workspace", Label: "EdTech Workspace"}, {URL: "/edtech/strategy", Label: "EdTech Strategy and Plans"}, {URL: "/edtech/programs", Label: "EdTech Programs"},
			{URL: "/edtech/oversight", Label: "EdTech by Country"}, {URL: "/edtech/partners", Label: "EdTech Partners"}, {URL: "/edtech/reviews", Label: "EdTech Reviews and Tasks"}}},
	{Entry: navigation.Entry{Label: "Finance and Approvals", URL: Root + "/budget", Icon: "monthly_budget", Also: []string{"/country-budget"}, Pages: []navigation.Page{
		{URL: Root + "/budget", Label: "Finance"}, {URL: "/budget", Label: "Approve Budgets"}, {URL: "/cost-intelligence", Label: "Costs"}}}},
	{Entry: navigation.Entry{Label: "Impact and Reports", URL: Root + "/impact", Icon: "reports", Pages: []navigation.Page{
		{URL: Root + "/impact", Label: "Impact", Always: true}, {URL: Root + "/numbers", Label: "Regional Numbers", Always: true}, {URL: Root + "/briefings", Label: "Reports", Always: true}, {URL: Root + "/reports", Label: "Downloads"}, {URL: "/ia/impact-reports", Label: "Impact Reports"}, {URL: "/reports", Label: "Analytics"}}},
		more: []navigation.Page{{URL: Root + "/program/reports", Label: "Program Reports"}, {URL: "/edtech/reports", Label: "EdTech Reports"}, {URL: "/cce-leadership/reports", Label: "Past CCE Reports"}, {URL: "/teacher-learning/reports", Label: "Online Learning Reports"}}},
	{Entry: navigation.Entry{Label: "Follow-ups", URL: Root + "/tasks", Icon: "my_actions", Bottom: true, Pages: []navigation.Page{
		{URL: Root + "/tasks", Label: "Follow-ups"}, {URL: "/escalations", Label: "Escalations"}, {URL: Root + "/meetings", Label: "Meetings"}, {URL: "/decision-log", Label: "Decisions"}, {URL: Root + "/program/follow-ups", Label: "Program Follow-ups"}}},
		more: []navigation.Page{{URL: "/actions/sent", Label: "Actions Sent"}, {URL: "/actions/mine", Label: "My Actions"}, {URL: "/debriefs", Label: "Field Debriefs"}, {URL: "/extra-work", Label: "Extra Work"}}},
}

// personal are the pages about the reader themself.
var personal = []navigation.Page{{URL: "/my-performance"}, {URL: "/my-professional-development"}, {URL: "/personal-time-off"}, {URL: "/uploads", Label: "Documents"}}

// Plan orders the menu of whoever leads a region.
func (s *Service) Plan(ctx context.Context, p auth.Principal) (*navigation.Plan, error) {
	if p.InActingAppointment || p.RoleKey() != "RegionalVicePresident" {
		return nil, nil
	}
	access, err := orgstructure.Resolve(ctx, s.db, p, s.today())
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(access.Held, func(a orgstructure.Appointment) bool { return a.Position.Key == orgstructure.RVP }) {
		return nil, nil
	}
	out := &navigation.Plan{Account: personal}
	for _, f := range layout {
		e := f.Entry
		e.Also = slices.Clone(e.Also)
		for _, m := range f.more {
			e.Also, out.Folded = append(e.Also, m.URL), append(out.Folded, m.URL)
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

// further is the end of an entry's first page: its pages that have no tab.
func (v *view) further() *screensv1.PageBlock {
	for _, f := range layout {
		if f.URL != v.path || len(f.more) == 0 || !v.leads() {
			continue
		}
		out := &screensv1.PageLinks{}
		for _, m := range f.more {
			out.Links = append(out.Links, &screensv1.PageLink{Text: m.Label, Href: m.URL})
		}
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "More in " + f.Label, Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: out}}}}}}
	}
	return nil
}
