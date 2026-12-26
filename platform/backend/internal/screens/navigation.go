package screens

import (
	"context"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

// Navigation builds the reader's bar and menu in Go (internal/navigation).
// served is false for a reader the existing application still answers.
type Navigation interface {
	Build(ctx context.Context, p auth.Principal) (*screensv1.GetNavigationResponse, bool, error)
}

// WithNavigation answers the navigation in Go for every reader, including
// staff working in an acting capacity (whose menu withholds the pages left
// with the substantive leader).
func (s *Service) WithNavigation(navigation Navigation) *Service {
	s.navigation = navigation
	return s
}

// GetNavigation returns the caller's bottom bar and menu.
func (s *Service) GetNavigation(
	ctx context.Context, _ *connect.Request[screensv1.GetNavigationRequest],
) (*connect.Response[screensv1.GetNavigationResponse], error) {
	if principal, ok := auth.PrincipalFrom(ctx); ok && s.navigation != nil {
		response, served, err := s.navigation.Build(ctx, principal)
		if err != nil {
			return nil, apierr.Internal(ctx, s.logger, err)
		}
		if served {
			return connect.NewResponse(response), nil
		}
	}
	return fetch[screensv1.GetNavigationResponse](ctx, s, pathNavigation)
}

// openableAsk is how many addresses one GetOpenable takes.
const openableAsk = 40

// GetOpenable is which of a page's own links the caller's role opens
// (reach.go's rule), for the pages the web app draws itself.
func (s *Service) GetOpenable(
	ctx context.Context, request *connect.Request[screensv1.GetOpenableRequest],
) (*connect.Response[screensv1.GetOpenableResponse], error) {
	asked := request.Msg.GetLinks()
	if len(asked) > openableAsk {
		return nil, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "Too many links were asked about at once.")
	}
	response := &screensv1.GetOpenableResponse{Open: asked}
	principal, ok := auth.PrincipalFrom(ctx)
	if !ok || s.existingApp != nil {
		return connect.NewResponse(response), nil // The existing application draws and refuses its own.
	}
	opens, err := s.opens(ctx, principal)
	if err != nil {
		return nil, apierr.Internal(ctx, s.logger, err)
	}
	response.Open = []string{}
	for _, link := range asked {
		if opens(link) {
			response.Open = append(response.Open, link)
		}
	}
	return connect.NewResponse(response), nil
}
