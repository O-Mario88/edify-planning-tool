package screens

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programroom"
)

// A Partner's first date for work handed to it (partner_views.
// partner_schedule_assignment_action), saved in Go with Django absent.

var partnerSchedulePath = regexp.MustCompile(`^/partner/assignments/([A-Za-z0-9_-]{1,40})/schedule-drawer$`)

// PartnerDater makes the save (internal/activities.Service).
type PartnerDater interface {
	DatePartnerHandOver(ctx context.Context, p auth.Principal, req activities.PartnerDateRequest, onTeam activities.OnTeam,
		origin activities.Origin) (activities.Answer, error)
}

// PartnerDatingDrawerReader reads the hand-over the drawer dates
// (internal/activities.Service).
type PartnerDatingDrawerReader interface {
	PartnerDatingDrawer(ctx context.Context, p auth.Principal, assignmentID string, partners, schools []string) (*activities.DatingDrawer, error)
}

// partnerSchedulePageRefusal is the drawer's page refusal
// (@require_page_permission("partner_schools")).
const partnerSchedulePageRefusal = "Access Denied: Your active role does not have permission to view Partner Schools."

// partnerDatingDrawerInGo is partner_schedule_assignment_drawer for the
// hand-overs Go dates: a team member's read at their schools only, and
// shown no payment (member_scope.sees_money).
func (s *Service) partnerDatingDrawerInGo(ctx context.Context, p auth.Principal, path string) (*screensv1.GetDrawerResponse, bool, error) {
	m := partnerSchedulePath.FindStringSubmatch(strings.TrimSuffix(path, "/"))
	reader, isReader := s.partnerMoves.(PartnerDatingDrawerReader)
	if m == nil || !isReader || s.existingApp != nil || p.InActingAppointment || p.Acting != nil || s.db == nil {
		return nil, false, nil
	}
	schools, err := partnerassigned.MemberSchools(ctx, s.db, p)
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	member := schools != nil
	if !pageaccess.CanOpen(p.ActiveRole, member, path) {
		return &screensv1.GetDrawerResponse{Refusal: partnerSchedulePageRefusal}, true, nil
	}
	partners, err := partnerassigned.PartnerIDs(ctx, s.db, p)
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	d, err := reader.PartnerDatingDrawer(ctx, p, m[1], partners, schools)
	var refusal *activities.Refusal
	switch {
	case errors.Is(err, activities.ErrHandOn):
		if s.logger != nil {
			s.logger.DebugContext(ctx, "the partner's Schedule drawer is handed on", slog.String("why", err.Error()))
		}
		return nil, false, nil
	case errors.As(err, &refusal):
		// The view's get_object_or_404.
		return nil, true, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound, refusal.Message)
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	if d.Blocked != "" {
		return &screensv1.GetDrawerResponse{Refusal: d.Blocked}, true, nil
	}
	var preview *pricing.PartnerPreview
	if !member {
		if preview, err = pricing.PreviewPartnerWork(ctx, s.db, d.WorkflowKind, d.ItemID, d.Profile); err != nil {
			return nil, true, apierr.Internal(ctx, s.logger, err)
		}
	}
	online, err := programroom.Online(ctx, s.db, m[1])
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	now := s.clock().In(kampalaZone())
	drawer, err := partnerassigned.ScheduleDrawer(ctx, s.db, p, d, preview, online, now)
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: drawer}, true, nil
}

func (s *Service) partnerDatingSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest) (*screensv1.SaveDrawerResponse, bool, error) {
	path, _, _ := strings.Cut(message.GetPath(), "?")
	m := partnerSchedulePath.FindStringSubmatch(strings.TrimSuffix(path, "/"))
	p, ok := auth.PrincipalFrom(ctx)
	dater, isDater := s.partnerMoves.(PartnerDater)
	if m == nil || !ok || !isDater || s.existingApp != nil || p.InActingAppointment || s.db == nil {
		return nil, false, nil
	}
	partners, err := partnerassigned.PartnerIDs(ctx, s.db, p)
	if err != nil || len(partners) == 0 {
		return nil, err != nil, err
	}
	// A team member dates only at the schools given to them (narrow_to_member).
	schools, err := partnerassigned.MemberSchools(ctx, s.db, p)
	if err != nil {
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	v := message.GetValues()
	answer, err := dater.DatePartnerHandOver(ctx, p, activities.PartnerDateRequest{AssignmentID: m[1],
		Date: v["scheduled_date"], Contact: v["delivery_contact_name"], PartnerIDs: partners, Schools: schools},
		func(ctx context.Context, partnerID, posted string) (string, error) {
			return partnerassigned.OnTeam(ctx, s.db, p, partnerID, posted)
		}, activities.Origin{})
	var refusal *activities.Refusal
	var team *partnerassigned.DeliveryError
	switch {
	case errors.Is(err, activities.ErrHandOn):
		if s.logger != nil {
			s.logger.DebugContext(ctx, "the partner's dating is handed on", slog.String("why", err.Error()))
		}
		return nil, false, nil
	case errors.As(err, &refusal):
		return &screensv1.SaveDrawerResponse{Error: refusal.Message}, true, nil
	case errors.As(err, &team):
		return &screensv1.SaveDrawerResponse{Error: team.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer.Message}, true, nil
}
