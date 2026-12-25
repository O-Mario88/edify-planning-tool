package screens

// A Special Project's page's drawers and saves (/projects/<id>/…), and the
// save of Project Schools' Withdraw School, through projectprofile.

import (
	"context"
	"errors"
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectprofile"
)

const actingFormRefusal = "This form is not available while you are acting in another role."

// WithProjectProfile makes a project's page's drawers and saves Go's.
func (s *Service) WithProjectProfile(profile *projectprofile.Service) *Service {
	s.projectProfile = profile
	return s
}

func (s *Service) projectProfileDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	parsed, err := url.Parse(rawPath)
	if err != nil || s.projectProfile == nil || !s.nativeForms() {
		return nil, false, nil
	}
	d, served, err := s.projectProfile.Drawer(ctx, p, parsed.Path, parsed.Query())
	if !served {
		return nil, false, nil
	}
	if p.InActingAppointment {
		return &screensv1.GetDrawerResponse{Refusal: actingFormRefusal}, true, nil
	}
	var refused *projectprofile.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.GetDrawerResponse{Refusal: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

func (s *Service) projectProfileSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	parsed, err := url.Parse(message.GetPath())
	if !ok || err != nil || s.projectProfile == nil || !s.nativeForms() {
		return nil, false, nil
	}
	if p.InActingAppointment {
		if projectprofile.Saves(parsed.Path) {
			return &screensv1.SaveDrawerResponse{Error: actingFormRefusal}, true, nil
		}
		return nil, false, nil
	}
	said, redirect, served, err := s.projectProfile.Save(ctx, p, parsed.Path, parsed.Query(), message.GetForm(), message.GetValues(), o)
	if !served {
		return nil, false, nil
	}
	var refused *projectprofile.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: said, Redirect: redirect}, true, nil
}
