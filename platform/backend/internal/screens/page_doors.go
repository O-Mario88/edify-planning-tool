package screens

import (
	"net/url"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// pageDoor is a link the existing application draws on a page to another one,
// which the page's own builder does not draw. Without it some roles have a
// page they may open and no way to it: the menu does not name it for them.
type pageDoor struct {
	label, href string
	// roles are the only roles it is drawn for; nil is everyone the target
	// opens for (reachable drops it for the rest).
	roles []string
	// carries are the page's query keys the link keeps.
	carries  []string
	download bool
}

var pageDoors = map[string][]pageDoor{
	"/budget": {
		{label: "Weekly Advance Request", href: "/fund-requests/weekly"},
		{label: "Work Plan", href: "/work-plan", roles: []string{rolePC}},
	},
	"/disbursements":                    {{label: "View reconciliation queue", href: "/accounts/accountability"}},
	"/budgets/overview":                 {{label: "Review Requests", href: "/fund-requests/weekly"}},
	"/my-targets":                       {{label: "Open distributed priorities", href: "/priorities", carries: []string{"fy"}}},
	"/coverage":                         {{label: "Open Country Profile", href: "/country-profile"}, {label: "Open Project Analytics", href: "/projects/analytics", roles: []string{rolePC}}},
	"/strategic-priorities":             {{label: "Team Guidance", href: "/priorities/guidance"}, {label: "My Team", href: "/target-distribution/team"}},
	"/ia/impact-reports":                {{label: "Publishing", href: "/analytics/publishing"}, {label: "Decision Log", href: "/decision-log"}},
	"/ia/learning":                      {{label: "Lending Evidence", href: "/ia/lending-evidence"}},
	"/ia/samples":                       {{label: "Evidence Review", href: "/evidence"}, {label: "SSA Verification", href: "/ssa/verification"}},
	"/ia/school-evidence":               {{label: "Class results template", href: "/ia/school-evidence/learning/template.csv", download: true}},
	"/cost-intelligence":                {{label: "Cost Settings", href: "/cost-settings"}},
	"/planning/visit-requests":          {{label: "Open Planning", href: "/planning"}},
	"/debriefs/submit":                  {{label: "Report a Sensitive Issue", href: "/debriefs?restricted=1"}},
	"/core-schools/champion-candidates": {{label: "Core Schools", href: "/core-schools"}},
	"/ssa/manual":                       {{label: "Open Upload Center", href: "/uploads"}},
}

// offerDoors adds a page's doors to its header, leaving out one the page
// already leads to.
func offerDoors(p auth.Principal, path string, query url.Values, page *screensv1.GetPageResponse) {
	doors := pageDoors[strings.TrimSuffix(path, "/")]
	if len(doors) == 0 || page.GetHeader() == nil {
		return
	}
	drawn := map[string]bool{}
	forward(page.ProtoReflect(), func(href string) string {
		at, _, _ := strings.Cut(href, "?")
		drawn[strings.TrimSuffix(at, "/")] = true
		return href
	})
	for _, door := range doors {
		at, _, _ := strings.Cut(door.href, "?")
		if drawn[at] || (door.roles != nil && !slices.Contains(door.roles, p.RoleKey())) {
			continue
		}
		kept := url.Values{}
		for _, key := range door.carries {
			if v := query.Get(key); v != "" {
				kept.Set(key, v)
			}
		}
		href := door.href
		if len(kept) > 0 {
			href += "?" + kept.Encode()
		}
		page.Header.Actions = append(page.Header.Actions, &screensv1.PageAction{Key: strings.ToLower(strings.ReplaceAll(door.label, " ", "_")),
			Label: door.label, Enabled: true, Href: href, Download: door.download})
	}
}
