package screens

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

// A page of figures (a partner's or a district's profile, a dashboard's map)
// names records its reader may count but not open: a colleague's school, its
// cluster, the work done there. Their names stay and the link goes.

// recordPage is a page of one record by its address.
var recordPage = regexp.MustCompile(`^/(schools|clusters|activities|my-plan|staff)/([0-9A-Za-z_-]{3,40})(?:/profile)?/?$`)

// recordsOpen is which records' pages p may open, of those page links to.
func (s *Service) recordsOpen(ctx context.Context, p auth.Principal, page *screensv1.GetPageResponse) (func(link string) bool, error) {
	all := func(string) bool { return true }
	if s.db == nil || strings.HasPrefix(page.GetWebPath(), "/my-plan") { // One's own plan names one's own work.
		return all, nil
	}
	named := map[string][]string{}
	links(page.ProtoReflect(), func(href string) {
		if kind, id := recordOf(href); id != "" && !slices.Contains(named[kind], id) {
			named[kind] = append(named[kind], id)
		}
	})
	if len(named) == 0 {
		return all, nil
	}
	now := s.now()
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, err
	}
	if scope.CountryScope || scope.RegionScope || scope.SummaryOnly {
		return all, nil // Reads places whole: nothing on its pages is another's.
	}
	open := map[string]map[string]bool{}
	if ids := named["schools"]; len(ids) > 0 {
		if open["schools"], err = schoolprofile.OpenableOf(ctx, s.db, p, scope, ids); err != nil {
			return nil, err
		}
	}
	if ids := named["clusters"]; len(ids) > 0 {
		if open["clusters"], err = clusterpage.ReadableOf(ctx, s.db, scope, ids); err != nil {
			return nil, err
		}
	}
	if ids := named["activities"]; len(ids) > 0 && !partners[p.ActiveRole] {
		if open["activities"], err = myplan.VisibleOf(ctx, s.db, p, scope, ids, now); err != nil {
			return nil, err
		}
	}
	if ids := named["staff"]; len(ids) > 0 {
		for _, pages := range s.pages {
			if people, ok := pages.(interface {
				StaffOpenableOf(context.Context, auth.Principal, []string) (map[string]bool, error)
			}); ok {
				if open["staff"], err = people.StaffOpenableOf(ctx, p, ids); err != nil {
					return nil, err
				}
			}
		}
	}
	return func(link string) bool {
		kind, id := recordOf(link)
		return id == "" || open[kind] == nil || open[kind][id]
	}, nil
}

// recordOf is the record a link opens, "" for a link to anything else.
func recordOf(link string) (kind, id string) {
	u, err := url.Parse(link)
	if err != nil || u.Host != "" || u.Scheme != "" {
		return "", ""
	}
	m := recordPage.FindStringSubmatch(u.Path)
	if m == nil || !strings.ContainsAny(m[2], "0123456789") { // "create-drawer", "upload": a page, not a record.
		return "", ""
	}
	if m[1] == "my-plan" { // The drawer of the same record.
		return "activities", m[2]
	}
	return m[1], m[2]
}

// links tells of every link in m.
func links(m protoreflect.Message, found func(string)) {
	forward(m, func(href string) string {
		if href != "" {
			found(href)
		}
		return href
	})
}
