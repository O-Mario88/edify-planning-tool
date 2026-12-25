package screens

// The actions the desks answer (internal/desk): a drawer a page opens and
// the save its form sends.

import (
	"context"
	"errors"
	"net/url"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

// WithDesk makes a desk's drawers and saves Go's.
func (s *Service) WithDesk(d *desk.Desk) *Service {
	s.desk = d
	return s
}

func (s *Service) deskDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	parsed, err := url.Parse(rawPath)
	if err != nil || s.desk == nil || !s.nativeForms() {
		return nil, false, nil
	}
	drawn, served, err := s.desk.Drawer(ctx, p, parsed.Path, parsed.Query())
	if !served {
		return nil, false, nil
	}
	var refused *desk.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.GetDrawerResponse{Refusal: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: drawn}, true, nil
}

func (s *Service) deskSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	parsed, err := url.Parse(message.GetPath())
	if !ok || err != nil || s.desk == nil || !s.nativeForms() {
		return nil, false, nil
	}
	answer, served, err := s.desk.Save(ctx, p, parsed.Path, parsed.Query(), message.GetForm(), message.GetValues(), o)
	if !served {
		return nil, false, nil
	}
	var refused *desk.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message, Drawer: refused.Drawer}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer.Message, Redirect: answer.Redirect}, true, nil
}

// deskOptionsInGo are the choices a desk form's field reloads.
func (s *Service) deskOptionsInGo(ctx context.Context, source, value string) (*screensv1.GetDrawerOptionsResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || s.desk == nil || !s.nativeForms() {
		return nil, false, nil
	}
	list, served, err := s.desk.Options(ctx, p, source, value)
	if !served {
		return nil, false, nil
	}
	var refused *desk.Refused
	switch {
	case errors.As(err, &refused):
		return nil, true, apierr.New(ctx, connect.CodePermissionDenied, apierr.ReasonPermissionDenied, refused.Message)
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerOptionsResponse{Options: list.Options("")}, true, nil
}

// deskSchoolPath is the web path a school's drawer kind stands for.
func deskSchoolPath(schoolID, kind string) string {
	return map[string]string{"edit": "/schools/" + schoolID + "/edit-drawer", "close": "/schools/" + schoolID + "/close-drawer",
		"ssa-entry": "/schools/" + schoolID + "/ssa-entry"}[kind]
}

func (s *Service) deskSchoolDrawerInGo(ctx context.Context, p auth.Principal, schoolID, kind string) (*screensv1.GetSchoolDrawerResponse, bool, error) {
	drawn, served, err := s.deskDrawerInGo(ctx, p, deskSchoolPath(schoolID, kind))
	if !served || err != nil {
		return nil, served, err
	}
	if drawn.GetRefusal() != "" {
		return nil, true, apierr.New(ctx, connect.CodePermissionDenied, apierr.ReasonPermissionDenied, drawn.GetRefusal())
	}
	return &screensv1.GetSchoolDrawerResponse{Drawer: drawn.GetDrawer()}, true, nil
}

func (s *Service) deskSchoolSaveInGo(ctx context.Context, req *screensv1.SaveSchoolDrawerRequest, o activities.Origin) (*screensv1.SaveSchoolDrawerResponse, bool, error) {
	said, served, err := s.deskSaveInGo(ctx, &screensv1.SaveDrawerRequest{Path: deskSchoolPath(req.GetSchoolId(), req.GetKind()), Values: req.GetValues()}, o)
	if !served || err != nil {
		return nil, served, err
	}
	return &screensv1.SaveSchoolDrawerResponse{Saved: said.GetSaved(), Message: said.GetMessage(), Redirect: said.GetRedirect(), Error: said.GetError(), Drawer: said.GetDrawer()}, true, nil
}
