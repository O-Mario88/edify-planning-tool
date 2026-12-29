package edtech

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// leadMenu is the Regional EdTech Lead's menu: six kinds of work in the order
// the role meets them. Every other page is a tab of one of them, and every old
// address still opens (the owner, 2026-12-29).
var leadMenu = navigation.Plan{
	Entries: []navigation.Entry{
		{Label: "Home", URL: "/dashboard", Icon: "dashboard", Bottom: true, Also: []string{"/home", regional.Root + "/workspace", Root + "/workspace"}},
		{Label: "My Work", URL: "/todos", Icon: "my_plan", Bottom: true, Also: []string{"/actions/mine", "/extra-work", "/my-plan", "/completed-activities", regional.Root + "/tasks", Root + "/content"}, Pages: []navigation.Page{
			{URL: "/todos"}, {URL: asksPage, Label: "Follow-ups", Always: true}, {URL: "/planning", Label: "Plan"}, {URL: "/calendar"}, {URL: regional.Root + "/meetings", Label: "Meetings and Visits"}, {URL: Root + "/reviews", Label: "Country Reviews"}}},
		{Label: "Countries", URL: countriesPage, Icon: "country_map", Bottom: true, Also: []string{regional.Root + "/edtech", regional.Root + "/countries", regional.Root + "/priorities", Root + "/oversight"}, Pages: []navigation.Page{
			{URL: countriesPage, Label: "Overview", Always: true}, {URL: programsPage, Label: "Programs"}, {URL: Root + "/strategy", Label: "Strategy and Targets"}}},
		{Label: "Schools", URL: schoolsPage, Icon: "core_schools_oversight", Bottom: true, Also: []string{"/schools", loansPage, innovationsPage, Root + "/purchases"}},
		{Label: "Partners", URL: Root + "/partners", Icon: "partners", Also: []string{Root + "/vendors", Root + "/events"}},
		{Label: "Reports", URL: Root + "/reports", Icon: "reports", Also: []string{Root + "/documents", Root + "/stories"}, Pages: []navigation.Page{
			{URL: Root + "/reports", Label: "My Reports"}, {URL: Root + "/results", Label: "Results", Always: true}, {URL: Root + "/quality", Label: "Data Quality", Always: true}, {URL: regional.Root + "/reports", Label: "Downloads"}, {URL: "/decision-log"}}},
	},
	Account: []navigation.Page{{URL: "/my-performance"}, {URL: "/my-professional-development"}, {URL: "/personal-time-off"}, {URL: "/fund-requests/weekly", Label: "Expenses and Advances"}, {URL: "/budget", Label: "My Budget"}, {URL: "/work-plan", Label: "My Cost Plan"}},
	Folded:  []string{regional.Root + "/workspace", Root + "/workspace", Root + "/oversight", Root + "/content", regional.Root + "/edtech", regional.Root + "/countries", regional.Root + "/tasks", regional.Root + "/budget", "/extra-work", "/actions/mine", "/my-plan", "/completed-activities", "/schools", "/priorities"},
}

// LeadMenu orders the menu of whoever's one regional position is Regional
// EdTech Lead.
func (s *Service) LeadMenu(ctx context.Context, p auth.Principal) (*navigation.Plan, error) {
	if only, err := s.LeadsAlone(ctx, p); err != nil || !only {
		return nil, err
	}
	return &leadMenu, nil
}
