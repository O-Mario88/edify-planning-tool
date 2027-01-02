package detailpages

import (
	"context"
	"errors"
	"net/url"
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/navigation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// workspace is a regional officer's own page (internal/regional).
const workspace = "/regional/workspace"

// Where /dashboard takes a role whose day starts on another page
// (dashboard_views.dashboard_view).
var homes = map[string]string{
	"Accountant": "/disbursements", "ImpactAssessment": "/ia/dashboard/", "CountryDirector": "/country-planning-oversight/",
	"PartnerAdmin": "/partner/assigned-schools", "PartnerFieldOfficer": "/partner/assigned-schools", "AssociateCountryDirector": workspace,
	"BusinessTransformationOfficer": "/business-transformation/overview", "MfiPartnerAdmin": "/mfi-portal/dashboard", "MfiLoanOfficer": "/mfi-portal/dashboard",
}

// WithMenu tells which regional pages a reader's appointment opens.
func (s *Service) WithMenu(menu func(context.Context, auth.Principal) ([]navigation.Extra, error)) *Service {
	s.menu = menu
	return s
}

// unappointed is the dashboard of a regional officer nobody has appointed to
// a region yet: their role alone gives them none.
func unappointed() *screensv1.GetPageResponse {
	return &screensv1.GetPageResponse{WebPath: "/dashboard",
		Header: &screensv1.PageHeader{Eyebrow: "Dashboard", Title: "Dashboard"},
		Blocks: []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "You have not been appointed to a region yet",
			Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{
				Text: "Your workspace opens once an administrator appoints you to your region or countries. Ask your administrator to add your appointment."}}}}}}}}
}

// RoleHome draws one role's own dashboard (internal/rolehome).
type RoleHome = func(context.Context, auth.Principal, url.Values) (*screensv1.GetPageResponse, error)

// WithRoleHomes adds the dashboards of the roles that have their own.
func (s *Service) WithRoleHomes(homes map[string]RoleHome) *Service {
	s.roleHomes = homes
	return s
}

func (s *Service) home(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if to := homes[p.ActiveRole]; to != "" {
		if to == workspace && s.menu != nil {
			opened, err := s.menu(ctx, p)
			if err != nil {
				return nil, true, err
			}
			if len(opened) == 0 {
				return unappointed(), true, nil
			}
		}
		return &screensv1.GetPageResponse{Redirect: to}, true, nil
	}
	if draw := s.roleHomes[p.ActiveRole]; draw != nil {
		page, err := draw(ctx, p, query)
		if slices.Contains([]string{"OnlineTrainingCoordinator", "RegionalEducationTechnologyLead"}, p.ActiveRole) && errors.Is(err, pagegate.ErrNotAvailable) && len(query) == 0 {
			return unappointed(), true, nil
		}
		return page, true, err
	}
	return nil, true, pagegate.ErrNotAvailable
}
