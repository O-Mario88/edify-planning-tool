// Package targetdesk saves what the year's targets rest on: training
// ceilings, fiscal-year planning, the measurement rules, the strategic
// priorities and their distribution, and Team Targets' catch-up plans.
package targetdesk

import (
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/iaframework"
)

const (
	lead     = "Program Lead"
	admin    = "Admin"
	ia       = "ImpactAssessment"
	director = "CountryDirector"
	cceo     = "CCEO"
)

// Service makes the saves.
type Service struct {
	// Reviews says who may review a measurement rule and who is asked to.
	Reviews iaframework.Framework
	// Files keeps what a form sends.
	Files desk.Files
	// Save puts recovery work into an officer's Planning.
	Save *activities.Service
}

// Routes are the actions the service saves.
func (s *Service) Routes() []desk.Route {
	return slices.Concat(ceilingRoutes(), yearRoutes(), s.ruleRoutes(), priorityRoutes(), amendRoutes(), distributionRoutes(), []desk.Route{agreementRoute()}, s.importRoutes(), guidanceRoutes(), s.catchUpRoutes(), countryTargetRoutes())
}

// clip keeps the first n characters.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func plural(n int64, one string) string {
	if n == 1 {
		return desk.Thousands(n) + " " + one
	}
	return desk.Thousands(n) + " " + one + "s"
}

// asked is a value of the form, else of the link.
func asked(c *desk.Call, name, link string) string {
	if v := c.Values.Text(name); v != "" {
		return v
	}
	if v := strings.TrimSpace(c.Query.Get(name)); v != "" {
		return v
	}
	return strings.TrimSpace(c.Query.Get(link))
}
