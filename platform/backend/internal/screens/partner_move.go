package screens

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
)

// A partner login's Reschedule save on its own dated work, with Django
// absent (my_plan_views.reschedule_activity_action for the partner): work
// that is not the organisation's is refused with the view's row, and the
// move is the activities package's. A partner's team member moves work as
// its Partner Admin does; only cancelling is the Admin's.

const partnerMoveDenied = "Access Denied: You do not have permission to reschedule this activity."

// PartnerMover is the partner's move (internal/activities.Service).
type PartnerMover interface {
	MovePartnerWork(ctx context.Context, p auth.Principal, req activities.PartnerMoveRequest, origin activities.Origin) (activities.MoveAnswer, error)
	RecordMoveDenied(ctx context.Context, p auth.Principal, activityID string, origin activities.Origin) error
	RecordMoveDrawerDenied(ctx context.Context, p auth.Principal, activityID string, origin activities.Origin) error
}

// WithPartnerMove makes the partner's own move Go's with Django absent.
func (s *Service) WithPartnerMove(m PartnerMover) *Service {
	s.partnerMoves = m
	return s
}

// partnerMoveInGo answers a partner login's move; served is false for a
// reader who is not a partner, or a move Go hands on.
func (s *Service) partnerMoveInGo(ctx context.Context, p auth.Principal, activityID string, form url.Values) (*screensv1.SaveDrawerResponse, bool, error) {
	if s.partnerMoves == nil || s.existingApp != nil || p.InActingAppointment || s.db == nil {
		return nil, false, nil
	}
	partners, err := partnerassigned.PartnerIDs(ctx, s.db, p)
	if err != nil || len(partners) == 0 {
		return nil, err != nil, err
	}
	var theirs bool
	err = s.db.QueryRow(ctx, `SELECT COALESCE(assigned_partner_id = ANY($2), false) FROM activity
WHERE id = $1 AND deleted_at IS NULL`, activityID, partners).Scan(&theirs)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, true, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, partnerWorkMissing)
	case err != nil:
		return nil, true, err
	case !theirs:
		if err := s.partnerMoves.RecordMoveDenied(ctx, p, activityID, activities.Origin{}); err != nil && s.logger != nil {
			s.logger.WarnContext(ctx, "the refused move's audit row was not written", slog.String("error", err.Error()))
		}
		return &screensv1.SaveDrawerResponse{Saved: false, Error: partnerMoveDenied}, true, nil
	}
	moved, err := s.partnerMoves.MovePartnerWork(ctx, p, activities.PartnerMoveRequest{ActivityID: activityID,
		Date: strings.TrimSpace(form.Get("scheduled_date")), Reason: strings.TrimSpace(form.Get("reason")), PartnerIDs: partners},
		activities.Origin{})
	return moveOutcomeOf(ctx, s.logger, moved, err)
}

const partnerDrawerDenied = "Access Denied: You do not have permission to access this activity drawer."

// partnerRescheduleDrawerInGo is the partner's Reschedule drawer on its own
// work; served is false for a reader who is not a partner, or a drawer Go
// hands on.
func (s *Service) partnerRescheduleDrawerInGo(ctx context.Context, p auth.Principal, pathOnly string) (*screensv1.GetDrawerResponse, bool, error) {
	drawers, ok := s.planDrawers.(interface {
		PartnerRescheduleDrawer(ctx context.Context, id string) (*screensv1.PageDrawer, error)
	})
	m := rescheduleDrawer.FindStringSubmatch(strings.TrimSpace(pathOnly))
	if !ok || m == nil || s.partnerMoves == nil || s.existingApp != nil || p.InActingAppointment || s.db == nil {
		return nil, false, nil
	}
	partners, err := partnerassigned.PartnerIDs(ctx, s.db, p)
	if err != nil || len(partners) == 0 {
		return nil, err != nil, err
	}
	var theirs bool
	err = s.db.QueryRow(ctx, `SELECT COALESCE(assigned_partner_id = ANY($2), false) FROM activity
WHERE id = $1 AND deleted_at IS NULL`, m[1], partners).Scan(&theirs)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, true, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, partnerWorkMissing)
	case err != nil:
		return nil, true, err
	case !theirs:
		if err := s.partnerMoves.RecordMoveDrawerDenied(ctx, p, m[1], activities.Origin{}); err != nil && s.logger != nil {
			s.logger.WarnContext(ctx, "the refused drawer's audit row was not written", slog.String("error", err.Error()))
		}
		return &screensv1.GetDrawerResponse{Refusal: partnerDrawerDenied}, true, nil
	}
	d, err := drawers.PartnerRescheduleDrawer(ctx, m[1])
	switch {
	case errors.Is(err, myplan.ErrDetailHandOn):
		return nil, false, nil
	case err != nil:
		return nil, true, err
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}
