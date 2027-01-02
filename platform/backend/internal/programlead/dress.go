package programlead

import (
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// pastReports are the monthly CCE reports from before Program Reports.
const pastReports = "/cce-leadership/reports"

// oneCountryPages are the shared pages that show the one country this copy
// keeps, and where every country of the region is read instead.
var oneCountryPages = map[string]string{
	"/country-planning-oversight": figuresPage + "/planning",
	"/team-planning-oversight":    figuresPage + "/planning",
	"/team-performance":           figuresPage + "/execution",
	"/core-schools-oversight":     figuresPage + "/core",
	"/cluster-oversight":          countriesPage,
	"/partner-oversight":          countriesPage,
	"/country-map":                countriesPage,
	"/priorities/master":          regional.Root + "/priorities",
}

// everyCountry is the choice of the whole region on such a page.
const everyCountry = "every"

// offerCountries puts the region's countries among such a page's filters. The
// page itself is this copy's country; another choice opens what the region
// has of that country, or of all of them. A page that is itself the region's
// is given as its own region page, and stays on every country.
func (s *Service) offerCountries(page, region string) func(*desk.Call, *screensv1.GetPageResponse) error {
	whole := page == region
	return func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if page.GetHeader() == nil || page.GetRedirect() != "" {
			return nil
		}
		r, err := s.open(c, c.Q, c.Person)
		if err != nil {
			return err
		}
		wide := *r
		wide.elsewhere = nil
		offered := wide.places(wide.watches)
		at := slices.IndexFunc(offered, func(p place) bool { return !s.elsewhere(p) })
		if at < 0 {
			return nil
		}
		value := offered[at].Code
		switch code := strings.ToUpper(c.Query.Get("country")); {
		case whole:
			value = everyCountry
			if slices.ContainsFunc(offered, func(p place) bool { return p.Code == code }) {
				page.Redirect = countriesPage + "/" + strings.ToLower(code) + "?tab=priorities"
				return nil
			}
		case strings.EqualFold(code, everyCountry):
			page.Redirect = region
			return nil
		case code != "" && code != value && slices.ContainsFunc(offered, func(p place) bool { return p.Code == code }):
			page.Redirect = countriesPage + "/" + strings.ToLower(code)
			return nil
		}
		pick := &screensv1.PageFilter{Name: "country", Label: "Country", Value: value, Options: []*screensv1.PageFilterOption{{Value: everyCountry, Label: "Every country"}}}
		for _, x := range codesOf(offered) {
			pick.Options = append(pick.Options, &screensv1.PageFilterOption{Value: x[0], Label: x[1]})
		}
		for _, b := range page.Blocks {
			if f := b.GetFilters(); f != nil {
				f.Filters = append([]*screensv1.PageFilter{pick}, f.Filters...)
				return nil
			}
		}
		page.Blocks = append([]*screensv1.PageBlock{{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Filters: []*screensv1.PageFilter{pick}}}}}, page.Blocks...)
		return nil
	}
}

// Draw settles this role's place on the pages other parts of the app draw.
func (s *Service) Draw(d *desk.Desk) {
	for path, region := range oneCountryPages {
		d.Draw(path, s.offerCountries(path, region))
	}
	// The region's own priorities are the whole region's: a country chosen
	// there opens that country's.
	d.Draw(regional.Root+"/priorities", s.offerCountries(regional.Root+"/priorities", regional.Root+"/priorities"))
	// One monthly report goes to the Regional Vice President, and it is
	// written in Program Reports. The older register stays to be read, and
	// to finish a report already begun there.
	d.Draw(pastReports, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if page.GetHeader() == nil {
			return nil
		}
		a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
		if err != nil || !slices.ContainsFunc(a.Held, func(h orgstructure.Appointment) bool { return h.Position.Key == orgstructure.RPL }) {
			return err
		}
		page.Header.Title = "Past CCE Reports"
		page.Header.Description = "Reports written before the monthly report moved to Reports. This month's is written there."
		page.Header.Actions = []*screensv1.PageAction{{Key: "reports", Label: "Open this month's report", Primary: true, Enabled: true, Href: Root + "/reports"}}
		// The register's own notice asks for a report here.
		page.Blocks = slices.DeleteFunc(page.Blocks, func(b *screensv1.PageBlock) bool { return b.GetPanel() != nil && b.GetPanel().Title == "" })
		return nil
	})
}
