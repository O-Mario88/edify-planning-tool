package screens

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
)

// WithGapAsks makes "Send to <CCEO>" on the Planning Monitor's school lists
// Go's: the drawer that shows the ask, and its send.
func (s *Service) WithGapAsks(asks actionsweep.GapAsks) *Service {
	s.gapAsks = &asks
	return s
}

// gapAsk is the ask a path names; false for any other drawer.
func (s *Service) gapAsk(ctx context.Context, rawPath string) (url.Values, bool, error) {
	path, rawQuery, _ := strings.Cut(rawPath, "?")
	if strings.TrimSuffix(path, "/") != planningmonitor.SendPath || s.gapAsks == nil {
		return nil, false, nil
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, true, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This link is not valid.")
	}
	return query, true, nil
}

const gapAskRefused = "You cannot open the Planning Monitor."

func (s *Service) gapAskDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	query, served, err := s.gapAsk(ctx, rawPath)
	if !served || err != nil {
		return nil, served, err
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, planningmonitor.PagePath) {
		return &screensv1.GetDrawerResponse{Refusal: gapAskRefused}, true, nil
	}
	d, refusal, err := s.gapAsks.Drawer(ctx, p, query.Get("gap"), query.Get("school_id"), query.Get("fy"))
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d, Refusal: refusal}, true, nil
}

func (s *Service) gapAskSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest, o activities.Origin) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || !s.nativeForms() {
		return nil, false, nil
	}
	query, served, err := s.gapAsk(ctx, message.GetPath())
	if !served || err != nil {
		return nil, served, err
	}
	if !pageaccess.CanOpen(p.ActiveRole, false, planningmonitor.PagePath) {
		return &screensv1.SaveDrawerResponse{Error: gapAskRefused}, true, nil
	}
	answer, err := s.gapAsks.Send(ctx, p, query.Get("gap"), query.Get("school_id"), query.Get("fy"), message.GetValues()["note"], o)
	var refused *actionsweep.SendError
	switch {
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer}, true, nil
}
