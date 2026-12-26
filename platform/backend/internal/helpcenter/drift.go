package helpcenter

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// driftJSON is every page address with the guide that owns it, and every
// status a record can hold, exported beside the rules.
//
//go:embed drift.json
var driftJSON []byte

// pageRoute is one page address, as the existing application writes it
// ("my-plan/<str:activity_id>"), and the article that explains it.
type pageRoute struct {
	Pattern, Article string
	match            *regexp.Regexp
}

var known = func() (k struct {
	Routes   []pageRoute
	Statuses []string
	Interval time.Duration
}) {
	var raw struct {
		Routes   [][3]string `json:"routes"`
		Statuses []string    `json:"statuses"`
		Days     int         `json:"review_interval_days"`
	}
	if err := json.Unmarshal(driftJSON, &raw); err != nil || len(raw.Routes) == 0 || len(raw.Statuses) == 0 || raw.Days <= 0 {
		panic(fmt.Sprintf("helpcenter: the embedded page addresses are unreadable: %v", err))
	}
	k.Statuses, k.Interval = raw.Statuses, time.Duration(raw.Days)*24*time.Hour
	for _, r := range raw.Routes {
		k.Routes = append(k.Routes, pageRoute{Pattern: r[0], Article: r[2], match: matcher(r[0])})
	}
	return k
}()

var converter = regexp.MustCompile(`<(?:[a-z]+:)?[a-z_A-Z0-9]+>`)

// matcher reads a route pattern as Django's path() does: a part in angle
// brackets is anything but a slash.
func matcher(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	at := 0
	for _, m := range converter.FindAllStringIndex(pattern, -1) {
		b.WriteString(regexp.QuoteMeta(pattern[at:m[0]]) + "[^/]+")
		at = m[1]
	}
	b.WriteString(regexp.QuoteMeta(strings.TrimSuffix(pattern[at:], "/")) + "/?$")
	return regexp.MustCompile(b.String())
}

// ReviewInterval is how long a published article stands before its review.
func ReviewInterval() time.Duration { return known.Interval }

// RouteOf is the page address a path is, and the guide that owns it: the
// first that matches, as the existing application resolves it.
func RouteOf(path string) (pattern, article string) {
	path, _, _ = strings.Cut(path, "?")
	path = strings.TrimPrefix(path, "/")
	for _, r := range known.Routes {
		if r.match.MatchString(path) {
			return r.Pattern, r.Article
		}
	}
	return strings.Trim(path, "/"), ""
}
