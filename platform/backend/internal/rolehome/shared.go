// Package rolehome is the dashboard of the roles whose day starts on their
// own page: the Regional Programme Lead's, the Project Coordinator's and the
// Regional HR Director's (dashboard_views.dashboard_view). Each reads: every
// action on it opens the page, or the form, where the work is done.
package rolehome

import (
	"context"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Path is the dashboard's address, whatever the role.
const Path = "/dashboard"

// Builder draws one role's dashboard.
type Builder func(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error)

// zone is the application's TIME_ZONE.
var zone = homecountry.Zone()

func dayOf(now time.Time) time.Time {
	local := now.In(zone)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
}

// yearOf is the year asked for, else the operating year, with the years the
// page offers.
func yearOf(query url.Values, now time.Time) (string, []string) {
	options := schooldirectory.FYOptions(now)
	fy := strings.TrimSpace(query.Get("fy"))
	if !slices.Contains(options, fy) {
		fy = schooldirectory.OperationalFY(now)
	}
	return fy, options
}

func yearFilter(fy string, options []string) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: fy}
	for _, y := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: y, Label: "FY " + y})
	}
	return f
}

func choiceFilter(name, label, every, value string, options []string) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: name, Label: label, Value: value, Options: []*screensv1.PageFilterOption{{Label: every}}}
	for _, o := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: o, Label: o})
	}
	return f
}

func filterBar(view string, filters ...*screensv1.PageFilter) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Filters: filters,
		Hidden: map[string]string{"view": view}}}}
}

// viewOf is the view asked for, else the first offered.
func viewOf(query url.Values, views [][2]string) string {
	asked := strings.ToLower(strings.TrimSpace(query.Get("view")))
	for _, v := range views {
		if v[0] == asked {
			return asked
		}
	}
	return views[0][0]
}

// viewTabs are the dashboard's views, each a real address carrying the
// dashboard's own filters; the last are pages folded into it.
func viewTabs(active string, views [][2]string, keep url.Values, pages ...[2]string) *screensv1.PageBlock {
	tabs := &screensv1.PageLinkTabs{Scrolls: true, Label: "Dashboard views"}
	for _, v := range views {
		q := url.Values{"view": {v[0]}}
		for k, vs := range keep {
			if len(vs) > 0 && vs[0] != "" {
				q[k] = vs
			}
		}
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: v[1], Href: Path + "?" + q.Encode(), Active: v[0] == active})
	}
	for _, page := range pages {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: page[1], Href: page[0]})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}
}

// concern is one thing that needs the reader, with where to act on it.
type concern struct{ tone, title, body, action, href string }

func concerns(title string, list []concern) *screensv1.PageBlock {
	out := &screensv1.PageList{Title: title, Count: strconv.Itoa(len(list))}
	for _, c := range list {
		tone := "caution"
		if c.tone == "danger" {
			tone = "alert"
		}
		out.Items = append(out.Items, &screensv1.PageListItem{Title: c.title, Lines: []string{c.body}, Tone: tone,
			Actions: []*screensv1.PageAction{{Key: "button", Label: c.action, Enabled: true, Href: c.href}}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: out}}
}

func dataRows(rows []*screensv1.PageDataRow) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: rows}}}
}

// meter is a labelled bar: how much of whole is done.
func meter(label, value string, done, whole int) *screensv1.PagePanelItem {
	m := &screensv1.PageMeter{Label: label, Value: value}
	if whole > 0 {
		m.Fraction = min(float64(done)/float64(whole), 1)
	}
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Meter{Meter: m}}
}

func open(label, href string, primary bool) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: label, Enabled: true, Primary: primary, Href: href}
}

// share is a whole-number percentage, rounded as Python rounds; 0 of nothing.
func share(n, of int) int {
	if of == 0 {
		return 0
	}
	return int(math.RoundToEven(float64(n) * 100 / float64(of)))
}

// shareOf is share as a figure: N/A where there is nothing to be a share of.
func shareOf(n, of int) string {
	if of == 0 {
		return "N/A"
	}
	return strconv.Itoa(share(n, of)) + "%"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return strconv.Itoa(n) + " " + one
	}
	return commas(int64(n)) + " " + many
}

func commas(n int64) string {
	s := strconv.FormatInt(n, 10)
	sign := ""
	if n < 0 {
		sign, s = "-", s[1:]
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return sign + s
}

func count(n int) string { return commas(int64(n)) }

func cell(text, tone string) *screensv1.PageCell { return &screensv1.PageCell{Text: text, Tone: tone} }

func badge(text, tone string) *screensv1.PageCell {
	return &screensv1.PageCell{Text: text, Tone: tone, Badge: true}
}

func linked(text, href string) *screensv1.PageCell {
	return &screensv1.PageCell{Text: text, Href: href}
}
