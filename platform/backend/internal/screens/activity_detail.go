package screens

import (
	"context"
	"errors"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// An activity's detail drawer (/my-plan/<id>), the drawer every officer
// opens from Home, My Plan and the Calendar, in Go with Django absent.

// ActivityDetail draws it (internal/myplan.Service).
type ActivityDetail interface {
	DetailDrawer(ctx context.Context, p auth.Principal, id string) (*screensv1.PageDrawer, error)
}

// ActivityPage is an activity's own page as a drawer, with a refusal in
// words (internal/detailpages.Service).
type ActivityPage interface {
	ActivityDrawer(ctx context.Context, p auth.Principal, id string) (drawer *screensv1.PageDrawer, refusal string, err error)
}

// WithActivityPage answers the drawers ActivityDetail does not draw.
func (s *Service) WithActivityPage(d ActivityPage) *Service {
	s.activityPage = d
	return s
}

// WithActivityDetail makes the drawer Go's with Django absent.
func (s *Service) WithActivityDetail(d ActivityDetail) *Service {
	s.activityDetail = d
	return s
}

func (s *Service) activityDetailInGo(ctx context.Context, p auth.Principal, pathOnly string) (*screensv1.GetDrawerResponse, bool, error) {
	if s.activityDetail == nil || s.existingApp != nil {
		return nil, false, nil
	}
	id, ok := myplan.DetailID(strings.TrimSpace(pathOnly))
	if !ok {
		return nil, false, nil
	}
	d, err := s.activityDetail.DetailDrawer(pagegate.WithDjangoAbsent(ctx, true), p, id)
	switch {
	case errors.Is(err, myplan.ErrDetailHandOn):
		if s.activityPage == nil {
			return nil, false, nil
		}
		drawer, refusal, err := s.activityPage.ActivityDrawer(ctx, p, id)
		if err != nil {
			return nil, true, err
		}
		return &screensv1.GetDrawerResponse{Drawer: drawer, Refusal: refusal}, true, nil
	case err != nil:
		return nil, true, err
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}
