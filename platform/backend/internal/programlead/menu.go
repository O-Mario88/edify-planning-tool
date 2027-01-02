package programlead

import (
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Layout is the Regional Program Lead's menu: six kinds of work, in the order
// the role meets them. Every other page is a tab of one of them, so nothing is
// lost and every old address still opens (the owner, 2026-12-28).
var Layout = []navigation.Entry{
	{Label: "Home", URL: "/dashboard", Icon: "dashboard", Bottom: true, Also: []string{"/home", issuesPage, advicePage, regional.Root + "/workspace"}},
	{Label: "My Work", URL: "/planning", Icon: "my_plan", Bottom: true, Pages: []navigation.Page{
		{URL: "/planning", Label: "Plan"}, {URL: "/calendar"}, {URL: "/my-plan"}, {URL: regional.Root + "/meetings", Label: "Meetings"}, {URL: "/completed-activities", Label: "Done"},
		{URL: "/todos"}, {URL: "/actions/mine"}, {URL: "/extra-work"}}},
	{Label: "Countries", URL: countriesPage, Icon: "country_map", Bottom: true, Also: []string{figuresPage, "/country-planning-oversight", regional.Root + "/countries", performancePage}, Pages: []navigation.Page{
		{URL: countriesPage, Label: "Overview"}, {URL: figuresPage + "/planning", Label: "Planning", Always: true}, {URL: "/team-planning-oversight", Label: "Team Plans"}, {URL: "/team-performance"}, {URL: regional.Root + "/priorities", Label: "Priorities"},
		{URL: "/priorities/master", Label: "Targets"}, {URL: regional.Root + "/work-plan", Label: "Work Plan"}, {URL: "/country-map", Label: "Map"}}},
	{Label: "Schools and Programs", URL: Root + "/oversight", Icon: "core_schools_oversight", Also: []string{Root + "/gaps", Root + "/records"}, Pages: []navigation.Page{
		{URL: Root + "/oversight", Label: "Programs"}, {URL: "/core-schools-oversight", Label: "Core Schools"}, {URL: "/cluster-oversight", Label: "Clusters"}, {URL: "/partner-oversight", Label: "Partners"},
		{URL: regional.Root + "/programs", Label: "Program Totals"}, {URL: regional.Root + "/business-transformation"}, {URL: "/edtech/oversight"}, {URL: "/edtech/workspace"}, {URL: "/edtech/strategy"}, {URL: "/edtech/programs"}, {URL: "/edtech/partners"}, {URL: "/edtech/reviews"}}},
	{Label: "Support", URL: followPage, Icon: "team_coaching", Bottom: true, Pages: []navigation.Page{
		{URL: followPage}, {URL: reviewPage, Label: "Country Reviews"}, {URL: peoplePage, Label: "Coaching"}, {URL: qualityPage, Label: "Quality"}, {URL: practicePage},
		{URL: "/actions/sent"}, {URL: regional.Root + "/tasks"}, {URL: "/cce-leadership/engagements"}, {URL: "/decision-log"}}},
	{Label: "Reports", URL: reportPage, Icon: "reports", Pages: []navigation.Page{
		{URL: reportPage, Label: "Monthly Report"}, {URL: regional.Root + "/reports", Label: "Downloads"}, {URL: pastReports, Label: "Past CCE Reports"}}},
}

// Personal are the pages about the Regional Program Lead themself. The
// account menu opens them.
var Personal = []navigation.Page{{URL: "/my-performance"}, {URL: "/fund-requests/weekly", Label: "Expenses and Advances"}, {URL: "/budget", Label: "My Budget"}, {URL: "/work-plan", Label: "My Cost Plan"}, {URL: "/personal-time-off"}, {URL: "/my-professional-development"}}

// Folded are pages another of these holds: Home is the workspace, Countries
// the regional table of countries, Planning the one country's planning page, and the budget page opens the region's.
var Folded = []string{regional.Root + "/workspace", regional.Root + "/countries", regional.Root + "/budget", "/country-planning-oversight"}
