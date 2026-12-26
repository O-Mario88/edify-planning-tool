package screens

import (
	"context"
	"net/url"
	"regexp"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/acting"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/catalogue"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/exports"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/policycompliance"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/ssadesk"
)

// A page never offers what its reader may not open: a link to a page their
// role does not have is drawn as plain words, and a button for one (an
// export their role does not include, another role's list) is left out. The
// existing pages asked can_open_url link by link and missed some, so a
// reader was sent to a refusal.

var ssaEntry = regexp.MustCompile(`^/schools/[^/]+/ssa-entry$`)

// opens is can_open_url for p.
func (s *Service) opens(ctx context.Context, p auth.Principal) (func(link string) bool, error) {
	p = acting.Present(p)
	member := false
	if s.db != nil {
		var err error
		if member, err = partnerassigned.IsTeamMember(ctx, s.db, p); err != nil {
			return nil, err
		}
	}
	return func(link string) bool {
		path, _, _ := strings.Cut(link, "?")
		// The page's own scope refuses a role its gate lets in.
		if p.ActiveRole == "ImpactAssessment" && path == policycompliance.Path {
			return false
		}
		if path = strings.TrimSuffix(path, "/"); path+"/" == catalogue.Path && !catalogue.MayView(p.ActiveRole) {
			return false
		}
		if ssaEntry.MatchString(path) && !ssadesk.MayEnter(p.ActiveRole) {
			return false // a Country Director's own visit waits for the scores too, and another enters them
		}
		if form, ok := exportFormFor(path); ok && !form.allowed(p) {
			return false // an Export options form that would only refuse them
		}
		if kind, ok := strings.CutPrefix(path, "/exports/"); ok && exports.Known(kind) && !exports.Allowed(kind, p.ActiveRole) {
			return false
		}
		return pageaccess.CanOpen(p.RoleKey(), member, link)
	}, nil
}

// reachable takes the links p may not open off the page.
func (s *Service) reachable(ctx context.Context, p auth.Principal, page *screensv1.GetPageResponse) error {
	opens, err := s.opens(ctx, p)
	if err != nil {
		return err
	}
	base, err := url.Parse(page.GetWebPath())
	if err != nil {
		base = &url.URL{}
	}
	forward(page.ProtoReflect(), func(href string) string {
		if m := completing.FindStringSubmatch(href); m != nil {
			if partners[p.ActiveRole] {
				return "/partner/activities/" + m[1] + "/evidence"
			}
			return "/my-plan/" + m[1] + "/complete-drawer"
		}
		if to := movedLinks[href]; to != "" {
			return to
		}
		return href
	})
	records, err := s.recordsOpen(ctx, p, page)
	if err != nil {
		return err
	}
	prune(page.ProtoReflect(), func(href string) bool { return drawable(href, base, opens) && records(href) })
	if h := page.GetHeader(); h != nil && !drawable(h.GetBackHref(), base, opens) {
		h.BackLabel, h.BackHref = "", ""
	}
	return nil
}

// drawable is whether a link read on the page at base may be offered: one
// that opens for the reader, or one that is not a page of this site.
func drawable(href string, base *url.URL, opens func(string) bool) bool {
	if href == "" || strings.HasPrefix(href, "#") {
		return true
	}
	ref, err := url.Parse(href)
	if err != nil || ref.Host != "" || ref.Scheme != "" {
		return true
	}
	return opens(base.ResolveReference(ref).String())
}

// Links the existing pages draw to an address of their own that Go answers
// at another: completing an activity from a to-do, and the list of requests
// Budget Overview names by an address no page has.
var (
	completing = regexp.MustCompile(`^/activities/([^/?]+)/complete$`)
	movedLinks = map[string]string{"/fund-requests": "/fund-requests/weekly"}
	partners   = map[string]bool{"PartnerAdmin": true, "PartnerFieldOfficer": true, "PartnerViewer": true}
)

// forward rewrites every link in m.
func forward(m protoreflect.Message, to func(string) string) {
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.IsMap():
		case field.Kind() == protoreflect.MessageKind && field.IsList():
			for i := range value.List().Len() {
				forward(value.List().Get(i).Message(), to)
			}
		case field.Kind() == protoreflect.MessageKind:
			forward(value.Message(), to)
		case field.Name() == "href" && field.Kind() == protoreflect.StringKind && !field.IsList():
			if was := value.String(); to(was) != was {
				m.Set(field, protoreflect.ValueOfString(to(was)))
				if action, ok := m.Interface().(*screensv1.PageAction); ok && completing.MatchString(was) {
					action.Drawer = true
				}
			}
		}
		return true
	})
}

// pageExports are the pages whose own list is exported whole, by kind.
var pageExports = map[string]string{
	"/debriefs": "debriefs", "/escalations": "escalations", "/personal-time-off": "leave_requests", "/decision-log": "decision_log",
}

// offerExports adds a page's three export files to its header, for a role
// that may run them.
func offerExports(p auth.Principal, path string, page *screensv1.GetPageResponse) {
	kind := pageExports[strings.TrimSuffix(path, "/")]
	if kind == "" || page.GetHeader() == nil || !exports.Allowed(kind, p.ActiveRole) {
		return
	}
	for _, f := range [][2]string{{"csv", "Export CSV"}, {"xlsx", "Excel"}, {"pdf", "PDF"}} {
		page.Header.Actions = append(page.Header.Actions, &screensv1.PageAction{Key: "export_" + f[0], Label: f[1], Enabled: true,
			Download: true, Href: "/exports/" + kind + "?format=" + f[0]})
	}
}

var actionName = (*screensv1.PageAction)(nil).ProtoReflect().Descriptor().FullName()

// prune walks m: an action whose link does not open leaves its list, and any
// other message keeps its words without the link.
func prune(m protoreflect.Message, opens func(string) bool) {
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if field.Kind() != protoreflect.MessageKind || field.IsMap() {
			return true
		}
		if !field.IsList() {
			prune(value.Message(), opens)
			return true
		}
		list := value.List()
		kept := 0
		for i := range list.Len() {
			item := list.Get(i)
			if field.Message().FullName() == actionName {
				if action, ok := item.Message().Interface().(proto.Message).(*screensv1.PageAction); ok && !opens(action.GetHref()) {
					continue
				}
			}
			prune(item.Message(), opens)
			list.Set(kept, item)
			kept++
		}
		list.Truncate(kept)
		return true
	})
	if m.Descriptor().FullName() == actionName {
		return
	}
	href := m.Descriptor().Fields().ByName("href")
	if href == nil || href.Kind() != protoreflect.StringKind || href.IsList() {
		return
	}
	if !opens(m.Get(href).String()) {
		m.Clear(href)
	}
}
