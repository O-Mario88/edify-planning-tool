package screens

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/origin"
)

// savedWithin marks a save another save makes, and carries where the person
// who asked is.
type savedWithin struct{}

// SaveAt makes the save at a web path as the person in ctx, exactly as the
// path's own drawer does (a decision taken from Today). A refusal is a
// *desk.Refused in that save's words.
func (s *Service) SaveAt(ctx context.Context, path string, values map[string]string, from activities.Origin) (string, error) {
	ctx = context.WithValue(ctx, savedWithin{}, origin.Origin{IP: from.IP, UserAgent: from.UserAgent, CorrelationID: from.CorrelationID})
	answer, err := s.SaveDrawer(ctx, connect.NewRequest(&screensv1.SaveDrawerRequest{Path: path, Values: values}))
	if err != nil {
		var said *connect.Error
		if errors.As(err, &said) && (said.Code() == connect.CodeNotFound || said.Code() == connect.CodePermissionDenied ||
			said.Code() == connect.CodeInvalidArgument) {
			return "", desk.Refuse("%s", said.Message())
		}
		return "", err
	}
	if !answer.Msg.GetSaved() {
		return "", desk.Refuse("%s", answer.Msg.GetError())
	}
	return answer.Msg.GetMessage(), nil
}
