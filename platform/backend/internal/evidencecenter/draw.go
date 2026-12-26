package evidencecenter

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// kampala is the day a record was last updated on (TIME_ZONE).
var kampala = func() *time.Location {
	if loc, err := time.LoadLocation(homecountry.ZoneName); err == nil {
		return loc
	}
	return homecountry.Zone()
}()

// href is a state's link as the template writes it: the state, the page,
// then the search (Django's urlencode: quote with "/" kept).
func href(tab, search string, page int) string {
	out := "?tab=" + urlencode(tab)
	if page > 0 {
		out += "&page=" + strconv.Itoa(page)
	}
	if search != "" {
		out += "&q=" + urlencode(search)
	}
	return out
}

// urlencode is Django's urlencode filter: every byte but letters, digits,
// "_.-~" and "/" escaped, a space as %20.
func urlencode(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(value), "+", "%20"), "%2F", "/")
}

// labelOr is a choice's label, or the stored value where it has none
// (get_FOO_display).
func labelOr(labels map[string]string, value string) string {
	if l, ok := labels[value]; ok {
		return l
	}
	return value
}

// draw is the page: its header, the IA strip where the reader has one, the
// states with their counts, the active state's cards or its empty words,
// and the pager past one page.
func draw(p auth.Principal, v view, counts map[string]int, recs []record, total, page int, linksSchools bool) *screensv1.GetPageResponse {
	blocks := []*screensv1.PageBlock{}
	if st, ok := rules.Strips[p.ActiveRole]; ok {
		tabs := &screensv1.PageLinkTabs{Label: st.Label, Scrolls: st.Scrolls}
		for _, t := range st.Tabs {
			tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: t.Label, Href: t.Href, Active: t.Active})
		}
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}})
	}
	states := &screensv1.PageLinkTabs{Label: "Evidence workflow states"}
	for _, t := range rules.Tabs {
		states.Tabs = append(states.Tabs, &screensv1.PageLinkTab{Label: fmt.Sprintf("%s %d", t[1], counts[t[0]]),
			Href: href(t[0], v.search, 0), Active: t[0] == v.tab})
	}
	if v.search != "" {
		states.Beside = &screensv1.PageAction{Key: "clear", Label: "Clear", Enabled: true, Href: href(v.tab, "", 0)}
	}
	blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: states}})
	if len(recs) == 0 {
		said := emptySaid
		if v.search != "" {
			said = emptyFind
		}
		blocks = append(blocks, panelBlock(&screensv1.PagePanel{Title: emptyHead,
			Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{Text: said}}}}))
	}
	for _, r := range recs {
		blocks = append(blocks, panelBlock(card(v.tab, r, linksSchools)))
	}
	if pages := max(1, (total+pageSize-1)/pageSize); pages > 1 {
		pager := &screensv1.PagePager{Summary: fmt.Sprintf("Page %d of %d · %d records", page, pages, total)}
		if page > 1 {
			pager.Pages = append(pager.Pages, &screensv1.PagePagerPage{Label: "Prev", Href: href(v.tab, v.search, page-1)})
		}
		if page < pages {
			pager.Pages = append(pager.Pages, &screensv1.PagePagerPage{Label: "Next", Href: href(v.tab, v.search, page+1)})
		}
		blocks = append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Pager{Pager: pager}})
	}
	return &screensv1.GetPageResponse{
		Header: &screensv1.PageHeader{Eyebrow: "Quality & Insights", Title: "Evidence Review",
			Description: "Review, audit, and track proof packets across the activities in your authorized scope."},
		Blocks: blocks, WebPath: Path + "/",
	}
}

func panelBlock(panel *screensv1.PagePanel) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: panel}}
}

// action is the record's one action for the state (the view's `action`).
func action(tab string, r record) *screensv1.PageLink {
	switch {
	case tab == "pending" && r.delivery == "partner":
		return &screensv1.PageLink{Text: "Upload evidence", Href: "/activities/" + r.id + "/evidence", Drawer: true}
	case tab == "sf_missing":
		return &screensv1.PageLink{Text: "Enter SF ID", Href: "/activities/" + r.id + "/salesforce-id", Drawer: true}
	case tab == "verified":
		return &screensv1.PageLink{Text: "View evidence packet", Href: "/activities/" + r.id + "/evidence/detail"}
	}
	return &screensv1.PageLink{Text: "View details", Href: "/my-plan/" + r.id}
}

// card is one record: its kind and status, its place (the school linked to
// its profile for a reader who opens profiles: school_link), the School ID
// and district, the action, the evidence, verification, owner and day
// updated, and the Salesforce ID it holds.
func card(tab string, r record, linksSchools bool) *screensv1.PagePanel {
	place := &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: r.place}}
	if r.place == "" {
		place = &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: noPlace}}
	} else if r.code != "" && linksSchools {
		place.TextLinks = []*screensv1.PageLink{{Text: r.place, Href: "/schools/" + url.PathEscape(r.code)}}
	}
	district := r.district
	if district == "" {
		district = noDistict
	}
	where := district
	if r.code != "" {
		where = r.code + " · " + district
	}
	owner := r.owner
	if owner == "" {
		owner = noOwner
	}
	items := []*screensv1.PagePanelItem{place,
		{Kind: &screensv1.PagePanelItem_Text{Text: where}},
		{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{action(tab, r)}}}},
		{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: []*screensv1.PageFact{
			{Label: "Evidence", Value: labelOr(rules.EvidenceLabels, r.evidence)},
			{Label: "Verification", Value: labelOr(rules.VerificationLabels, r.verification)},
			{Label: "Owner", Value: owner},
			{Label: "Updated", Value: r.updated.In(kampala).Format("02 Jan 2006")},
		}}}},
	}
	if r.salesforce != "" {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: "Salesforce ID " + r.salesforce}})
	}
	return &screensv1.PagePanel{Title: labelOr(rules.ActivityTypeLabels, r.kind),
		Badges: []*screensv1.PageBadge{{Text: labelOr(rules.StatusLabels, r.status), Tone: "plain"}}, Items: items}
}
