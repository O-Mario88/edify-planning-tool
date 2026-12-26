package closedschools

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// What a page drawn like the archive (internal/programmeschools) shares with
// it: the feed's reading of text, the "Clear search" button, and the shared
// table pager ({% paginate %} and components/table_pager.html) as the feed
// reads it under a card with no heading.

// SchoolCode is what the web writes for a {% school_code %} tag after a page
// renders (apps/core/school_identity_middleware.py, which the feed now runs
// too): the school's School ID, or "ID unavailable" for a school without one
// or a reference that matches no school.
func SchoolCode(code string) string {
	if code == "" {
		return "ID unavailable"
	}
	return code
}

// Collapse is the feed's reading of a text: its whitespace run together.
func Collapse(text string) string { return collapse(text) }

// StripSpace is Python's str.strip().
func StripSpace(text string) string { return strip(text) }

// Comma is |intcomma for a whole number.
func Comma(n int64) string { return comma(n) }

// LikeContains is Django's icontains pattern: the value escaped and wrapped.
func LikeContains(value string) string { return likeContains(value) }

// ClearSearch is the header's "Clear search" button while a search is on:
// the search cut to 24 characters as |truncatechars cuts it, between
// quotation marks, and a link back to the page without it.
func ClearSearch(q, href string) *screensv1.PageAction {
	label := collapse("Clear search“" + truncateChars(q, 24) + "”")
	return &screensv1.PageAction{Key: slug(label), Label: label, Enabled: true, Href: href}
}

// PageOf is {% paginate %} and paginate_rows: the page asked for (anything
// that is not a number is the first), held within the pages there are.
func PageOf(requested string, total, size int) (number, pages int) {
	pages = max(1, (total+size-1)/size)
	number = 1
	if requested != "" {
		if n, ok := pyInt(requested); ok {
			number = max(1, n)
		}
	}
	return min(number, pages), pages
}

// carriedQuery is {% pager_query %}: every other value of the page's query,
// as the feed passes it on (in key order, the keys it never passes left
// out).
func carriedQuery(param string, query url.Values, notPassed []string) string {
	keys := []string{}
	for key := range query {
		if key != param && !in(notPassed, key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	parts := []string{}
	for _, key := range keys {
		for _, value := range query[key] {
			if value != "" {
				parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(value))
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "&") + "&"
}

// PagerPanel is the pager under a table that stands on its own: the count
// line, Prev, the pages with their gaps, and Next. param is the table's page
// parameter and size its page size. (The feed read it as a plain panel, one
// link to a line; both apps draw a pager block as the pager it is.)
func PagerPanel(param string, number, pages, total, size int, query url.Values, notPassed []string) *screensv1.PageBlock {
	base := "?" + carriedQuery(param, query, notPassed) + param + "="
	pager := &screensv1.PagePager{Summary: fmt.Sprintf("Showing %d–%d of %d", (number-1)*size+1, min(number*size, total), total)}
	link := func(label string, page int) {
		pager.Pages = append(pager.Pages, &screensv1.PagePagerPage{Label: label, Href: base + strconv.Itoa(page)})
	}
	if number > 1 {
		link("Prev", number-1)
	}
	for _, n := range window(number, pages) {
		switch {
		case n == 0:
			pager.Pages = append(pager.Pages, &screensv1.PagePagerPage{Label: "…"})
		case n == number:
			pager.Pages = append(pager.Pages, &screensv1.PagePagerPage{Label: strconv.Itoa(n), Current: true})
		default:
			link(strconv.Itoa(n), n)
		}
	}
	if number < pages {
		link("Next", number+1)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Pager{Pager: pager}}
}
