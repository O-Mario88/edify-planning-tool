package screens

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
)

// A Partner's first date for work handed to it (partner_views.
// partner_schedule_assignment_action), saved in Go with Django absent.

var partnerSchedulePath = regexp.MustCompile(`^/partner/assignments/([A-Za-z0-9_-]{1,40})/schedule-drawer$`)

// PartnerDater makes the save (internal/activities.Service).
type PartnerDater interface {
	DatePartnerHandOver(ctx context.Context, p auth.Principal, req activities.PartnerDateRequest, onTeam activities.OnTeam,
		origin activities.Origin) (activities.Answer, error)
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
	// A team member reads only the schools given to them (narrow_to_member):
	// not ported.
	if member, err := partnerassigned.IsTeamMember(ctx, s.db, p); err != nil || member {
		return nil, err != nil, err
	}
	v := message.GetValues()
	answer, err := dater.DatePartnerHandOver(ctx, p, activities.PartnerDateRequest{AssignmentID: m[1],
		Date: v["scheduled_date"], Contact: v["delivery_contact_name"], PartnerIDs: partners},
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
