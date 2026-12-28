package programlead

import (
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Layout is the Regional Program Lead's menu, in the order the role works:
// what waits, their own oversight work, the people and quality they answer
// for, then what they watch and report (the owner, 2026-12-28).
var Layout = []navigation.Group{
	{Label: "OVERVIEW", URLs: []string{"/dashboard", "/todos"}},
	{Label: "MY WORK", URLs: []string{"/planning", "/my-plan", "/calendar", "/completed-activities", regional.Root + "/meetings"}},
	{Label: "COACHING AND QUALITY", URLs: []string{peoplePage, Root + "/quality", Root + "/reviews", Root + "/follow-ups", Root + "/practices"}},
	{Label: "OVERSIGHT", URLs: []string{Root + "/oversight", "/team-planning-oversight", regional.Root + "/countries", "/team-performance"}},
	{Label: "PRIORITIES AND REPORTS", URLs: []string{regional.Root + "/priorities", regional.Root + "/work-plan", Root + "/reports"}},
	{Label: "PERSONAL", URLs: []string{"/fund-requests/weekly", "/my-performance", "/my-professional-development", "/personal-time-off"}},
}

// Folded are the pages the Regional Program Lead's menu leaves out because
// one of these pages, or a tab of the dashboard, opens them: the menu stays
// short and nothing is out of reach.
var Folded = []string{
	regional.Root + "/workspace", regional.Root + "/programs", regional.Root + "/business-transformation", regional.Root + "/budget",
	regional.Root + "/reports", regional.Root + "/tasks", "/edtech/oversight", "/edtech/workspace", "/edtech/strategy", "/edtech/programs", "/edtech/partners", "/edtech/reviews",
	"/priorities/master", "/country-planning-oversight", "/country-map", "/decision-log", "/core-schools-oversight", "/cluster-oversight", "/partner-oversight", "/budget", "/work-plan",
	"/actions/mine", "/actions/sent", "/extra-work", "/cce-leadership/engagements", "/cce-leadership/reports",
}
