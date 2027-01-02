package lending

import (
	"context"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
)

// lenderMenu is a lender's: four entries, and the pages about the person in
// the account menu.
var lenderMenu = navigation.Plan{
	Entries: []navigation.Entry{
		{Label: "Home", URL: PartnerHome, Icon: "home", Bottom: true, Also: []string{"/home", PartnersPath}},
		{Label: "My Loans", URL: LoansPath, Icon: "loans", Bottom: true},
		{Label: "To-Do", URL: "/todos", Icon: "todos", Bottom: true, Pages: []navigation.Page{{URL: "/todos", Label: "To-Do"}, {URL: "/actions/mine"}, {URL: "/calendar"}, {URL: "/mfi-portal/data-issues"}, {URL: "/decision-log"}}},
		{Label: "Reports", URL: ReportsPath, Icon: "business_transformation_reports", Bottom: true, Also: []string{"/mfi-portal/monthly-return"}},
	},
	Account: []navigation.Page{{URL: "/personal-time-off"}},
	// The figures come from the payments: no monthly form is asked for. Its
	// address still opens for the months already sent.
	Folded: []string{"/home", "/mfi-portal/loans", "/mfi-portal/monthly-return"},
}

// officerMenu is the Business Transformation Officer's.
var officerMenu = navigation.Plan{
	Entries: []navigation.Entry{
		{Label: "Home", URL: OfficerHome, Icon: "home", Bottom: true, Also: []string{"/home"}},
		{Label: "Loans", URL: LoansPath, Icon: "loans", Bottom: true},
		{Label: "Partners", URL: PartnersPath, Icon: "partners", Bottom: true},
		{Label: "My Work", URL: "/todos", Icon: "todos", Bottom: true, Pages: []navigation.Page{{URL: "/todos", Label: "To-Do"}, {URL: "/calendar"}, {URL: meetings.Root, Label: "Meetings"}, {URL: "/actions/mine"}, {URL: "/regional/tasks"}, {URL: "/extra-work"}, {URL: "/decision-log"}, {URL: "/regional/workspace"}}},
		{Label: "School Support", URL: btpages.WorkspacePath, Icon: "schools", Pages: []navigation.Page{{URL: btpages.WorkspacePath, Label: "Support Cases", Always: true}, {URL: btpages.FinancePath, Label: "School Finances"}, {URL: btpages.GovernmentPath}, {URL: "/edtech/workspace"}, {URL: "/edtech/partners"}}},
		{Label: "Reports", URL: QuarterPath, Icon: "business_transformation_reports", Pages: []navigation.Page{{URL: QuarterPath, Label: "Quarterly Report", Always: true}, {URL: btpages.ImpactPath, Label: "Impact"}, {URL: "/regional/business-transformation", Label: "All Countries"}, {URL: "/regional/reports", Label: "Downloads"}}},
	},
	Account: []navigation.Page{{URL: "/my-performance"}, {URL: "/my-professional-development"}, {URL: "/personal-time-off"}},
	Folded:  []string{"/home"},
}

// Menu orders the menus of the people whose work is loans.
func Menu(_ context.Context, p auth.Principal) (*navigation.Plan, error) {
	switch p.ActiveRole {
	case roleLender, roleOfficer:
		return &lenderMenu, nil
	case roleBTO:
		return &officerMenu, nil
	}
	return nil, nil
}
