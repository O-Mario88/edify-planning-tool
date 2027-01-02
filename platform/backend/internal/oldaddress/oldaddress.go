// Package oldaddress sends the addresses the application no longer draws a
// page at to the page that holds their reading now: a bookmark, an emailed
// link or a printed one still lands somewhere useful. Each keeps the
// permission its page had, so it answers only a reader that page admitted.
//
// The answers are the existing application's own redirects
// (testdata/redirects.json, written from it by export_old_addresses).
package oldaddress

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	dashboard     = "/dashboard"
	leadDashboard = "/dashboard/pl"
	countryReader = "country_planning_oversight"
	createPartner = "partnerOrganisation.create"
)

// ask is one request for an old address.
type ask struct {
	p     auth.Principal
	path  string
	query url.Values
	now   time.Time
}

// may is whether the reader's role holds a page.
func (a ask) may(page string) bool { return pageaccess.Holds(a.p.RoleKey(), page) }

// to is an address with some of the asked ones' values carried on.
func (a ask) to(target string, carried ...string) string {
	kept := url.Values{}
	for _, name := range carried {
		if value := strings.TrimSpace(a.query.Get(name)); value != "" {
			kept.Set(name, value)
		}
	}
	return join(target, kept)
}

// whole is an address with everything that was asked carried on.
func (a ask) whole(target string) string { return join(target, a.query) }

func join(target string, query url.Values) string {
	if len(query) == 0 {
		return target
	}
	if strings.Contains(target, "?") {
		return target + "&" + query.Encode()
	}
	return target + "?" + query.Encode()
}

// profile is the reader's own profile page
// (analytics_retired._profile): the country's for whoever reads it, a
// Programme Lead's team's; empty for anyone else.
func (a ask) profile(query string) string {
	if query != "" {
		query = "?" + query
	}
	if a.may(countryReader) {
		return "/country-profile" + query
	}
	if a.p.ActiveRole == "Program Lead" {
		return "/staff/" + a.p.UserID + query
	}
	return ""
}

// home is where a retired Analytics section's reader works
// (analytics_retired._fallback).
func (a ask) home() string {
	switch a.p.ActiveRole {
	case "CCEO":
		return "/cluster-oversight/"
	case "ProjectCoordinator":
		return "/projects/analytics"
	case "Accountant":
		return "/budget"
	}
	return dashboard
}

func (a ask) scores(profile string) string {
	if to := a.profile(profile); to != "" {
		return to
	}
	if a.may("cluster_oversight") {
		return "/cluster-oversight/ssa"
	}
	return a.home()
}

// answer names where an old address leads; empty when it is still a page.
type answer func(ask) string

func at(target string) answer { return func(ask) string { return target } }

func overview(a ask) string {
	if to := a.profile(""); to != "" {
		return to
	}
	return a.home()
}

// addresses are the old ones by their path without a closing slash.
var addresses = map[string]answer{
	// The Analytics entry (owner, 2026-10-19): each section opens the
	// closest profile or oversight page.
	"/analytics":                      overview,
	"/analytics/program-lead":         overview,
	"/analytics/country-director":     overview,
	"/analytics/visit-effectiveness":  overview,
	"/decisions":                      overview,
	"/analytics/people":               at("/hr-analytics"),
	"/analytics/verification-quality": at("/ia/dashboard/"),
	"/analytics/school-closures":      at("/schools/closed"),
	"/core-school-health":             at("/core-schools-oversight/"),
	"/ssa":                            func(a ask) string { return a.scores("tab=ssa") },
	"/declining-schools":              func(a ask) string { return a.scores("tab=schools&show=declined") },
	"/impact": func(a ask) string {
		if a.may("cluster_oversight") {
			return "/cluster-oversight/impact"
		}
		return overview(a)
	},

	// Pages that moved.
	"/budgets/monthly": func(a ask) string {
		query := url.Values{}
		for key, values := range a.query {
			query[key] = values
		}
		if !query.Has("period") {
			query.Set("period", "month")
		}
		return join("/budget", query)
	},
	"/accounts/reimbursements":         at("/disbursements?queue=reimbursements"),
	"/cluster-management":              func(a ask) string { return a.whole("/cluster-oversight/") },
	"/cluster-oversight/export":        at("/team-planning-oversight/"),
	"/dashboard/whos-online":           at("/staff-activity"),
	"/evidence/returned":               at("/evidence/?tab=returned"),
	"/fund-requests":                   at("/fund-requests/weekly"),
	"/ia/attribution":                  func(a ask) string { return a.to("/ia/learning/?view=training", "fy") },
	"/lander":                          at("/"),
	"/mfi-portal":                      func(a ask) string { return a.whole("/mfi-portal/dashboard") },
	"/leave-requests":                  at("/personal-time-off/"),
	"/notifications/settings":          at("/notifications/#delivery-settings"),
	"/partner/my-plan":                 at("/my-plan"),
	"/partner/today":                   at("/partner/assigned-schools"),
	"/rvp/approvals":                   func(a ask) string { return a.to("/budget", "fy") },
	"/priority-dashboard":              func(a ask) string { return a.whole("/priorities") },
	"/projects/filter":                 func(a ask) string { return a.whole("/projects") },
	"/cluster-oversight/export-drawer": at("/team-planning-oversight/"),
	"/today": func(a ask) string {
		if slices.Contains([]string{"CCEO", "Program Lead", "ProjectCoordinator"}, a.p.ActiveRole) {
			return "/dashboard?view=today"
		}
		if a.p.ActiveRole == "ImpactAssessment" {
			return "/ia/dashboard/?view=today"
		}
		return ""
	},
	"/trainings": func(a ask) string {
		switch a.p.ActiveRole {
		case "Program Lead":
			return "/programme-rollout?view=trainings"
		case "CCEO":
			return "/my-plan"
		}
		return ""
	},

	// A form's own address, opened by itself, goes to the page its button
	// is on.
	"/clusters/create":                at("/clusters"),
	"/clusters/schedule-activity":     at("/clusters"),
	"/cost-settings/add":              at("/cost-settings"),
	"/cost-settings/carry-forward":    at("/cost-settings"),
	"/fund-requests/generate-request": at("/fund-requests/weekly"),
	"/fund-requests/receipt-confirm":  at("/fund-requests/weekly"),
	"/ia/samples/draw":                at("/ia/samples/"),
	"/my-targets/mscs":                at("/my-targets"),
	"/schools/add-school":             at("/schools"),
	"/schools/bulk-assign-cluster":    at("/schools"),
	"/schools/bulk-assign-project":    at("/schools"),
	"/schools/bulk-match-staff":       at("/schools"),
	"/schools/bulk-transfer-owner":    at("/schools"),
	"/cost-settings/initialize-default": func(a ask) string {
		return "/cost-settings?fy=" + schooldirectory.OperationalFY(a.now)
	},
	"/partners/create": func(a ask) string {
		// Whoever may add a partner still opens the form.
		if rbac.Grants(a.p.RoleKey(), createPartner) {
			return ""
		}
		return "/partners"
	},
	"/priorities/guidance/new": at("/priorities/guidance?open=new"),
	"/team/coaching/new": func(a ask) string {
		return a.to("/team/coaching?open=new", "cceo", "kind", "debrief", "activity")
	},
}

// records are the old addresses that name a record.
var records = []struct {
	path *regexp.Regexp
	to   func(a ask, m []string) string
}{
	{regexp.MustCompile(`^/cluster-management/([a-z0-9_-]+)$`), func(a ask, m []string) string { return a.whole("/cluster-oversight/" + m[1]) }},
	{regexp.MustCompile(`^/team/coaching/([a-z0-9_-]+)(?:/(share|follow-up))?$`), func(_ ask, m []string) string {
		if m[2] != "" {
			return "/team/coaching?open=" + m[1] + "&step=" + m[2]
		}
		return "/team/coaching?open=" + m[1]
	}},
	{regexp.MustCompile(`^/my-coaching/([a-z0-9_-]+)$`), func(_ ask, m []string) string { return "/my-coaching?open=" + m[1] }},
	{regexp.MustCompile(`^/ia/verification/[a-z0-9_-]+/(?:verify|return)$`), record("/ia/verification/")},
	{regexp.MustCompile(`^/ia/duplicates/[a-z0-9_-]+/action$`), record("/ia/duplicates/")},
	{regexp.MustCompile(`^/my-plan/[a-z0-9_-]+/request-amendment$`), record("/my-plan")},
	{regexp.MustCompile(`^/accounts/(?:transport-payments|partner-invoices|partner-payments)/[a-z0-9_-]+/pay$`), record("/accounts/partner-payments/")},
	{regexp.MustCompile(`^/accounts/budget-amendments/[a-z0-9_-]+/action$`), record("/accounts/budget-amendments")},
	{regexp.MustCompile(`^/accounts/reimbursements/[a-z0-9_-]+/pay$`), record("/disbursements?queue=reimbursements")},
	{regexp.MustCompile(`^/accounts/activities/[a-z0-9_-]+/(?:disburse|netsuite-id)$`), record("/disbursements")},
}

func record(target string) func(ask, []string) string {
	return func(ask, []string) string { return target }
}

// To is where an old address leads p; empty when the path is not one, or is
// still a page for them.
func To(p auth.Principal, path string, query url.Values, now time.Time) string {
	a := ask{p: p, path: strings.TrimSuffix(path, "/"), query: query, now: now}
	if to, ok := addresses[a.path]; ok {
		return to(a)
	}
	for _, r := range records {
		if m := r.path.FindStringSubmatch(a.path); m != nil {
			return r.to(a, m)
		}
	}
	return ""
}

// Pages answers the old addresses among the gateway's pages.
type Pages struct{ now func() time.Time }

// NewPages is the old addresses, with the clock their dates are read by.
func NewPages(now func() time.Time) *Pages { return &Pages{now: now} }

// Build sends an old address on, for a reader its page admitted.
func (s *Pages) Build(_ context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	to := To(p, path, query, s.now())
	if strings.TrimSuffix(path, "/") == leadDashboard {
		// The existing application draws the dashboard at this address too;
		// here there is one address for it.
		if p.ActiveRole != "Program Lead" && p.ActiveRole != "Admin" {
			return nil, true, pagegate.ErrForbidden
		}
		to = join(dashboard, query)
	}
	if to == "" {
		return nil, false, nil
	}
	for _, spelling := range pageaccess.Spellings(path) {
		if len(pageaccess.RefusedPages(p.RoleKey(), false, spelling)) > 0 {
			return nil, true, pagegate.ErrForbidden
		}
	}
	return &screensv1.GetPageResponse{Redirect: to}, true, nil
}
