package screens

import (
	"context"
	"errors"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/dashboard"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programmerollout"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

// The schools behind a Programme Rollout figure (/programme-rollout/schools)
// and behind a training summary's (/training-summary/schools), in Go with
// Django absent.

// ListDrawer draws one of them (internal/programmerollout.Service,
// internal/trainingsummary.Service).
type ListDrawer interface {
	Drawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, bool, error)
}

// WithListDrawers makes these drawers Go's with Django absent: those two, and
// the Programme Lead dashboard's own (internal/dashboard.LeadDrawer,
// CCEODrawer).
func (s *Service) WithListDrawers(rollout, trainings, lead, cceo ListDrawer) *Service {
	s.lists = map[string]ListDrawer{programmerollout.DrawerPath: rollout, trainingsummary.DrawerPath: trainings,
		dashboard.LeadDrawerPath: lead, dashboard.CCEODrawerPath: cceo}
	return s
}

func (s *Service) listDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	if s.existingApp != nil {
		return nil, false, nil
	}
	parsed, err := url.Parse(rawPath)
	if err != nil {
		return nil, false, nil
	}
	list, ok := s.lists[strings.TrimSuffix(parsed.Path, "/")]
	if !ok {
		return nil, false, nil
	}
	d, served, err := list.Drawer(ctx, p, parsed.Query())
	if errors.Is(err, pagegate.ErrNotAvailable) {
		return &screensv1.GetDrawerResponse{Refusal: "This is for the Program Lead who supervises the team."}, true, nil
	}
	if !served || err != nil {
		return nil, served, err
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}
