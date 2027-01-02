package screens

// Team Targets' drawers (staff_views.team_targets_*_view), drawn by
// internal/teamtargets, and My Targets' own (internal/mytargets). They only read; one Go cannot draw yet is handed on.

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/mytargets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teamtargets"
)

var teamTargetsDrawers = map[string]func(context.Context, schooldirectory.Querier, auth.Principal, map[string]string, time.Time) (*screensv1.PageDrawer, error){
	"/team-targets/sfid-backlog":       teamtargets.SFIDBacklog,
	"/team-targets/validation-backlog": teamtargets.ValidationBacklog,
	"/team-targets/matrix":             teamtargets.MatrixDrawer,
	"/team-targets/staff-drawer":       teamtargets.StaffDrawer,
	"/team-targets/day":                teamtargets.DayDrawer,
	mytargets.AreaDrawerPath: func(ctx context.Context, db schooldirectory.Querier, p auth.Principal, q map[string]string, now time.Time) (*screensv1.PageDrawer, error) {
		d, refusal, err := mytargets.AreaDrawer(ctx, db, p, q, now)
		if refusal != "" {
			return nil, &teamtargets.RefusedError{Message: refusal}
		}
		return d, err
	},
	// The view reads the page as it opens, whatever the query.
	"/team-targets/recovery": func(ctx context.Context, db schooldirectory.Querier, p auth.Principal, _ map[string]string, now time.Time) (*screensv1.PageDrawer, error) {
		return teamtargets.Recovery(ctx, db, p, now)
	},
}

func (s *Service) teamTargetsDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(rawPath, "?")
	draw, ok := teamTargetsDrawers[strings.TrimSuffix(path, "/")]
	if !ok || s.db == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	d, err := draw(ctx, s.db, p, teamtargets.Query(query), s.clock())
	var refused *teamtargets.RefusedError
	switch {
	case errors.Is(err, teamtargets.ErrHandOn), errors.Is(err, targets.ErrHandOn):
		s.handedOn(ctx, err)
		return nil, false, nil
	case errors.As(err, &refused):
		return &screensv1.GetDrawerResponse{Refusal: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}
