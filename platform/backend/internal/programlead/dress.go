package programlead

import (
	"slices"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// pastReports are the monthly CCE reports from before Program Reports.
const pastReports = "/cce-leadership/reports"

// Draw settles this role's place on the pages other parts of the app draw.
func (s *Service) Draw(d *desk.Desk) {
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
