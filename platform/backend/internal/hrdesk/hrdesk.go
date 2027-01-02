// Package hrdesk saves Human Resources' decisions and the forms people fill
// in on their own HR pages: the performance cycle and its conversations
// (apps.hr.performance_engine), policy questions and leave.
package hrdesk

import (
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	cyclePage        = "/hr/performance-cycle"
	conversationPage = "/performance-conversation"
	humanResources   = "HumanResources"
	reviewKind       = "PerformanceReview"
)

// Service makes the saves.
type Service struct {
	// Files keeps a leave request's supporting document.
	Files desk.Files
}

// Routes are the package's saves.
func (s *Service) Routes() []desk.Route {
	governs := []string{humanResources, rbac.Admin}
	const hrOnly = "The performance console is HR-only."
	return append(append(leaveRoutes(s), ruleRoutes(s)...), []desk.Route{
		{Path: cyclePage + "/(open|activate|close)", Gate: cyclePage, Roles: governs, Denied: hrOnly, Drawer: s.cycleDrawer, Save: s.saveCycle},
		{Path: cyclePage + "/([^/]+)/(approve|return|reopen|submit_calibration|calibrate|confirm_rating|archive|recommend_pip)", Gate: cyclePage, Roles: governs, Denied: hrOnly,
			Drawer: s.agreementDrawer, Save: s.saveAgreement},
		{Path: conversationPage + "/priority/([^/]+)/(employee|manager|functional)", Gate: conversationPage, Drawer: s.priorityDrawer, Save: s.savePriority},
		{Path: conversationPage + "/value/([^/]+)/(employee|manager|functional)", Gate: conversationPage, Drawer: s.valueDrawer, Save: s.saveValue},
		{Path: conversationPage + "/([^/]+)/(sign-off|send-priorities|agree-priorities|acknowledge)", Gate: conversationPage, Drawer: s.stepDrawer, Save: s.saveStep},
	}...)
}
