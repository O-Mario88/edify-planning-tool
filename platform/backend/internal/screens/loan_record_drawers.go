package screens

// The Loans page's drawers and saves (apps.frontend's loan views): a loan
// with the decision its reader owes it, an application's follow-up, and a
// lending partner's loan and repayment forms, through loanrecords.

import (
	"context"
	"errors"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/loanrecords"
)

// WithLoanRecords makes the Loans page's drawers and saves Go's.
func (s *Service) WithLoanRecords(desk loanrecords.Desk) *Service {
	s.loanRecords = &desk
	return s
}

func (s *Service) loanDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	if s.loanRecords == nil {
		return nil, false, nil
	}
	path, _, _ := strings.Cut(rawPath, "?")
	d, served, err := s.loanRecords.Drawer(ctx, p, path)
	if !served {
		return nil, false, nil
	}
	var refused *loanrecords.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.GetDrawerResponse{Refusal: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

func (s *Service) loanSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || s.loanRecords == nil || !s.nativeForms() {
		return nil, false, nil
	}
	path, _, _ := strings.Cut(message.GetPath(), "?")
	said, served, err := s.loanRecords.Save(ctx, p, path, message.GetForm(), message.GetValues(), o)
	if !served {
		return nil, false, nil
	}
	var refused *loanrecords.Refused
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: said}, true, nil
}
