// Package pageaccess is apps.core.permissions.can_open_url: whether a role
// may open a link, by the page gate on the view the link resolves to. The
// existing URL patterns, in resolution order with each view's page gates and
// whether it is export-gated, are exported to routes.json; each role's answer
// for every page, and whether it holds the export permission, to pages.json,
// an acting appointment's under its policy key.
// Unknown or ungated routes count as openable, as they do there.
package pageaccess

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

//go:embed routes.json
var routesJSON []byte

//go:embed pages.json
var pagesJSON []byte

type route struct {
	start  string
	match  *regexp.Regexp
	pages  []string
	export bool
	view   string
}

type roleAnswer struct {
	Pages  []string `json:"pages"`
	Export bool     `json:"export"`
}

var (
	routes         []route
	roles          map[string]roleAnswer
	memberWithheld []string
)

func init() {
	var raw []struct {
		Regex  string   `json:"regex"`
		Pages  []string `json:"pages"`
		Export bool     `json:"export"`
		View   string   `json:"view"`
	}
	if err := json.Unmarshal(routesJSON, &raw); err != nil {
		panic("pageaccess: routes.json is unreadable: " + err.Error())
	}
	for _, r := range raw {
		// Python's \Z is RE2's \z: the very end of the path.
		routes = append(routes, route{start: plainStart(r.Regex), match: regexp.MustCompile(strings.ReplaceAll(r.Regex, `\Z`, `\z`)), pages: r.Pages,
			export: r.Export, view: r.View})
	}
	var p struct {
		Roles          map[string]roleAnswer `json:"roles"`
		MemberWithheld []string              `json:"member_withheld"`
	}
	if err := json.Unmarshal(pagesJSON, &p); err != nil || len(p.Roles) == 0 {
		panic("pageaccess: pages.json is unreadable")
	}
	roles, memberWithheld = p.Roles, p.MemberWithheld
	for page, more := range onlyHere {
		for _, role := range more {
			answer := roles[role]
			if !slices.Contains(answer.Pages, page) {
				answer.Pages = append(slices.Clone(answer.Pages), page)
				roles[role] = answer
			}
		}
	}
}

// onlyHere are the pages this application opens to more people than the
// existing one did. A school's own officer and lead act on its finances and
// papers, the Country Director follows them, and Impact Assessment confirms
// what was seen. They come from a To-Do, a notice or the school's page: none
// of it is a menu entry.
var onlyHere = map[string][]string{
	"business_transformation_finance":    {"CCEO", "Program Lead", "CountryDirector"},
	"business_transformation_government": {"CCEO", "Program Lead", "CountryDirector", "ImpactAssessment"},
}

// plainStart is the plain text every match of an anchored pattern begins
// with: a page asks about hundreds of links, and comparing it first spares
// most patterns.
func plainStart(pattern string) string {
	rest, anchored := strings.CutPrefix(pattern, "^")
	if !anchored || strings.Contains(pattern, "|") {
		return ""
	}
	end := strings.IndexAny(rest, `\.+*?()[]{}$`)
	if end < 0 {
		return rest
	}
	// A letter before ?, * or { may be left out.
	if end > 0 && strings.ContainsRune("?*{", rune(rest[end])) {
		end--
	}
	return rest[:end]
}

// resolve is resolve(path).func's gates: the first pattern the path (less
// its leading slash) matches.
func resolve(path string) (route, bool) {
	rest := strings.TrimPrefix(path, "/")
	for _, r := range routes {
		if strings.HasPrefix(rest, r.start) && r.match.MatchString(rest) {
			return r, true
		}
	}
	return route{}, false
}

// Spellings are a web path as asked and with or without its closing slash:
// one of them is the existing application's, and both answer in Go.
func Spellings(path string) [2]string {
	if other := strings.TrimSuffix(path, "/"); other != path && other != "" {
		return [2]string{path, other}
	}
	return [2]string{path, path + "/"}
}

// View is the existing view a web path resolves to, in either spelling, and
// the pages it is gated on: what an acting appointment's policy names its
// actions by. known is false for a path only Go has.
func View(link string) (name string, pages []string, known bool) {
	path, _, _ := strings.Cut(link, "?")
	for _, p := range Spellings(path) {
		u, err := url.Parse(p)
		if err != nil {
			return "", nil, false
		}
		if r, ok := resolve(u.EscapedPath()); ok {
			return r.view, slices.Clone(r.pages), true
		}
	}
	return "", nil, false
}

// Known is whether the existing application has the path.
func Known(link string) bool {
	_, _, known := View(link)
	return known
}

// isExport is _is_export_request for an export-gated view.
func isExport(u *url.URL) bool {
	q := u.Query()
	if v := q["export"]; len(v) > 0 && slices.ContainsFunc(v, func(s string) bool { return s != "" }) {
		return true
	}
	if f := q["format"]; len(f) == 1 && f[0] == "csv" {
		return true
	}
	return strings.Contains(u.EscapedPath(), "export")
}

// CanOpen is can_open_url for an account working in activeRole;
// teamMember is a partner login that is a partner's team member
// (member_scope.is_team_member), whose withheld pages it may not open.
func CanOpen(activeRole string, teamMember bool, link string) bool {
	if link == "" {
		return false
	}
	u, err := url.Parse(link)
	// The existing resolver reads the path as written, still percent-encoded.
	path := u.EscapedPath()
	if err != nil || !strings.HasPrefix(path, "/") {
		return true // resolves to no view: nothing gates it
	}
	r, ok := resolve(path)
	if !ok {
		return true
	}
	answer := roles[activeRole]
	if r.export && isExport(u) && !answer.Export {
		return false
	}
	if len(r.pages) == 0 {
		return true
	}
	for _, page := range r.pages {
		if !slices.Contains(answer.Pages, page) {
			continue
		}
		if teamMember && slices.Contains(memberWithheld, page) {
			continue
		}
		return true
	}
	return false
}

// RefusedPages is the page gate's refusal of path for an account working in
// activeRole: the pages the view is gated on, in its decorator's order, when
// the role may open none of them (require_page_permission and
// require_any_page_permission refuse, and audit, exactly then); nil when the
// gate lets the role in or the path resolves to no gated view. An export
// refusal is not the page gate's.
func RefusedPages(activeRole string, teamMember bool, path string) []string {
	path, _, _ = strings.Cut(path, "?")
	if !strings.HasPrefix(path, "/") {
		return nil
	}
	u, err := url.Parse(path)
	if err != nil {
		return nil
	}
	r, ok := resolve(u.EscapedPath())
	if !ok || len(r.pages) == 0 {
		return nil
	}
	answer := roles[activeRole]
	for _, page := range r.pages {
		if slices.Contains(answer.Pages, page) && !(teamMember && slices.Contains(memberWithheld, page)) {
			return nil
		}
	}
	return slices.Clone(r.pages)
}

// Holds is can_view_page: whether a role holds a page, by the page's key.
func Holds(activeRole, page string) bool { return slices.Contains(roles[activeRole].Pages, page) }
