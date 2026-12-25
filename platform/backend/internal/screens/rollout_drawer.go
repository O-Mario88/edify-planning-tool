package screens

import (
	"context"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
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

// WithListDrawers makes the two drawers Go's with Django absent.
func (s *Service) WithListDrawers(rollout, trainings ListDrawer) *Service {
	s.lists = map[string]ListDrawer{programmerollout.DrawerPath: rollout, trainingsummary.DrawerPath: trainings}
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
	if !served || err != nil {
		return nil, served, err
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}
