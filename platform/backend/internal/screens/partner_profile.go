package screens

// A Partner's page's drawers and saves (/partners/<id>/…) and the partner
// engagement log's (/partner-engagements/…), through partnerprofile.

import (
	"context"
	"errors"
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerprofile"
)

// WithPartnerProfile makes a partner's page's drawers and saves Go's.
func (s *Service) WithPartnerProfile(profile *partnerprofile.Service) *Service {
	s.partnerProfile = profile
	return s
}

func (s *Service) partnerProfileDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	parsed, err := url.Parse(rawPath)
	if err != nil || s.partnerProfile == nil || !s.nativeForms() {
		return nil, false, nil
	}
	d, served, err := s.partnerProfile.Drawer(ctx, p, parsed.Path, parsed.Query())
	if !served {
		return nil, false, nil
	}
	if p.InActingAppointment {
		return &screensv1.GetDrawerResponse{Refusal: actingFormRefusal}, true, nil
	}
	var refused *partnerprofile.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.GetDrawerResponse{Refusal: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

func (s *Service) partnerProfileSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	parsed, err := url.Parse(message.GetPath())
	if !ok || err != nil || s.partnerProfile == nil || !s.nativeForms() {
		return nil, false, nil
	}
	if p.InActingAppointment {
		if partnerprofile.Saves(parsed.Path) {
			return &screensv1.SaveDrawerResponse{Error: actingFormRefusal}, true, nil
		}
		return nil, false, nil
	}
	said, served, err := s.partnerProfile.Save(ctx, p, parsed.Path, parsed.Query(), message.GetForm(), message.GetValues(), o)
	if !served {
		return nil, false, nil
	}
	var refused *partnerprofile.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: said}, true, nil
}
