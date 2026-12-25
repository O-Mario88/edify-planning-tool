package screens

// The Document Library's saves (apps.documents.views): a response to a
// required policy, an offline attestation, a new version and a document's
// lifecycle, through uploadcenter.

import (
	"context"
	"errors"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/uploadcenter"
)

// WithDocuments makes the Document Library's saves Go's.
func (s *Service) WithDocuments(desk *uploadcenter.Desk) *Service {
	s.documents = desk
	return s
}

func (s *Service) documentSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || s.documents == nil || !s.nativeForms() || message.GetForm() == "" {
		return nil, false, nil
	}
	path, _, _ := strings.Cut(message.GetPath(), "?")
	said, next, served, err := s.documents.Save(ctx, p, path, message.GetForm(), message.GetValues(), o)
	if !served {
		return nil, false, nil
	}
	var refused *uploadcenter.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: said, Redirect: next}, true, nil
}
