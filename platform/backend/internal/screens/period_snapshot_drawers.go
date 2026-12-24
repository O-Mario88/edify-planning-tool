package screens

// Country Execution's Period Snapshots (country_execution_views
// .snapshots_view and snapshot_view): the country's locked periods, one of
// them, and a revision recorded beside it, through planningmonitor.

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
)

var periodSnapshotPath = regexp.MustCompile(`^/country-planning-oversight/execution/snapshots(?:/([A-Za-z0-9_-]{1,40}))?/?$`)

func (s *Service) snapshotFailure(ctx context.Context, err error) error {
	if errors.Is(err, planningmonitor.ErrNoSuchSnapshot) {
		return apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, "This was not found, or it is not yours to view.")
	}
	return apierr.Internal(ctx, s.logger, err)
}

func (s *Service) periodSnapshotDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	path, rawQuery, _ := strings.Cut(rawPath, "?")
	m := periodSnapshotPath.FindStringSubmatch(path)
	if m == nil || s.db == nil {
		return nil, false, nil
	}
	if !slices.Contains(exportPages["country_planning_oversight"], p.ActiveRole) {
		return &screensv1.GetDrawerResponse{Refusal: executionDrawerDenied}, true, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	var d *screensv1.PageDrawer
	if m[1] == "" {
		d, err = planningmonitor.PeriodSnapshotsDrawer(ctx, s.db, p, query, s.clock())
	} else {
		d, err = planningmonitor.PeriodSnapshotDrawer(ctx, s.db, p, m[1], query, s.clock())
	}
	if err != nil {
		return nil, true, s.snapshotFailure(ctx, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

func (s *Service) periodSnapshotSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest,
	o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	path, _, _ := strings.Cut(message.GetPath(), "?")
	p, ok := auth.PrincipalFrom(ctx)
	m := periodSnapshotPath.FindStringSubmatch(path)
	if !ok || m == nil || m[1] == "" || !s.nativeForms() {
		return nil, false, nil
	}
	if !slices.Contains(exportPages["country_planning_oversight"], p.ActiveRole) {
		return &screensv1.SaveDrawerResponse{Error: executionDrawerDenied}, true, nil
	}
	said, err := planningmonitor.RevisePeriodSnapshot(ctx, s.db, p, m[1], message.GetValues()["reason"], o, s.clock())
	var refused *planningmonitor.CEXFollowUpError
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, s.snapshotFailure(ctx, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: said}, true, nil
}
