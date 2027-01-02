package screens

// What a person working in an acting appointment is offered (docs/migration
// 205): the page is the acting role's, without the actions and forms the
// appointment leaves with the leader. The gate refuses them if they are sent
// all the same; here they are not drawn.

import (
	"regexp"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/acting"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
)

var formName = (*screensv1.PageForm)(nil).ProtoReflect().Descriptor().FullName()

// sentElsewhere are the drawers Go saves at their own address where the
// existing application's form posts to another, which is the one the policy
// names.
var sentElsewhere = []struct {
	at *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`^` + partneroversight.DetailPath + `$`), "/partner-oversight/send"},
	{regexp.MustCompile(`^/staff-activity/people/[^/]+/follow-up$`), "/staff-activity/people/x/follow-up/send"},
	{plDrawerPath, "/pl/review-queue/x/confirm"},
}

// SentTo is the address on the existing application's web that a save at path
// (or the page form named) stands for: its own where that application has
// one, else the page it is made on. A save only Go has keeps its own address,
// which no appointment names. "" is a form that only asks for a file.
func (s *Service) SentTo(path, form string) string {
	at, _, _ := strings.Cut(path, "?")
	at = strings.TrimSuffix(at, "/")
	if _, export := exportFormFor(at); export {
		return ""
	}
	for _, e := range sentElsewhere {
		if e.at.MatchString(at) {
			return e.to
		}
	}
	if s.desk == nil || pageaccess.Known(at) {
		return path
	}
	if page := s.desk.PageOf(at, form); page != "" {
		return page
	}
	return path
}

// maySend is whether the reader's appointment covers a save at path.
func (s *Service) maySend(p auth.Principal, path, form string) bool {
	at := s.SentTo(path, form)
	return at == "" || acting.MaySend(p.Seat, at)
}

// onlyRead leaves a drawer the appointment does not cover as something to
// read, and says who it stays with.
func (s *Service) onlyRead(p auth.Principal, path string, drawer *screensv1.PageDrawer) {
	if drawer == nil || !drawer.GetCanSubmit() || s.maySend(p, path, "") {
		return
	}
	drawer.CanSubmit, drawer.SubmitLabel, drawer.CancelLabel = false, "", "Close"
	drawer.Items = append([]*screensv1.DrawerItem{note(acting.StaysWith(p.Seat), "info")}, drawer.Items...)
}

// onlyDelegated takes a page's changes out of it where the appointment does
// not cover them.
func (s *Service) onlyDelegated(p auth.Principal, path string, page *screensv1.GetPageResponse) {
	if s.desk != nil {
		prune(page.ProtoReflect(), func(href string) bool {
			at, _, _ := strings.Cut(href, "?")
			return at == "" || !s.desk.Changes(at, "") || s.maySend(p, at, "")
		})
	}
	withholdForms(page.ProtoReflect(), func(key string) bool { return s.maySend(p, path, key) })
}

// withholdForms leaves each form a page may not send as something to read.
func withholdForms(m protoreflect.Message, sends func(key string) bool) {
	if m.Descriptor().FullName() == formName {
		if form, ok := m.Interface().(*screensv1.PageForm); ok && !form.GetDownload() && form.GetCanSave() && !sends(form.GetKey()) {
			form.CanSave, form.SubmitLabel = false, ""
		}
		return
	}
	m.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		switch {
		case field.Kind() != protoreflect.MessageKind || field.IsMap():
		case field.IsList():
			for i := range value.List().Len() {
				withholdForms(value.List().Get(i).Message(), sends)
			}
		default:
			withholdForms(value.Message(), sends)
		}
		return true
	})
}
