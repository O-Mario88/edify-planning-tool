package screens

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"regexp"
	"strings"

	"connectrpc.com/connect"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/acting"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/origin"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trace"
)

// Any page the app draws from its components, read by the existing
// application's own view (apps.mobile_feed PageFeedView). The feed names the
// pages that are reachable and applies the page's own gate; the gateway only
// refuses a path or a query that is not plain.

const pathPage = "/api/mobile/v1/page"

// pagePath is a web path of plain segments: "/todos", "/clusters/c1".
var pagePath = regexp.MustCompile(`^(/[a-z0-9][a-z0-9_-]{0,63}){1,4}/?$`)

// GetPage returns a page as the web draws it for the reader.
func (s *Service) GetPage(
	ctx context.Context, request *connect.Request[screensv1.GetPageRequest],
) (*connect.Response[screensv1.GetPageResponse], error) {
	message := request.Msg
	if !pagePath.MatchString(message.GetPath()) {
		return nil, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This page cannot be opened.")
	}
	query, err := pageQuery(ctx, message.GetQuery())
	if err != nil {
		return nil, err
	}
	if query.Has("path") {
		return nil, apierr.New(ctx, connect.CodeInvalidArgument, apierr.ReasonInvalidArgument, "This page cannot be opened.")
	}
	// When no existing application is configured (Django-absent cutover),
	// Go renders pages natively for desktop browsers too instead of handing
	// desktop readings or lazy-seed edge cases off to an absent upstream.
	ctx = pagegate.WithDesktop(ctx, message.GetDesktop() && s.existingApp != nil)
	ctx = pagegate.WithDjangoAbsent(ctx, s.existingApp == nil)
	if principal, ok := auth.PrincipalFrom(ctx); ok {
		// Someone working in an acting appointment reads the page as the acting
		// role, inside the leader's seat. The gateway's gate has already done
		// this and refused the pages it withholds; here it holds for any other
		// caller of the service.
		if principal.InActingAppointment {
			if principal.Acting == nil {
				return nil, apierr.New(ctx, connect.CodePermissionDenied, apierr.ReasonPermissionDenied,
					"This page is not available to you.")
			}
			if acting.Withheld(principal.Acting, message.GetPath()) {
				return nil, apierr.New(ctx, connect.CodePermissionDenied, apierr.ReasonPermissionDenied,
					acting.StaysWith(principal.Acting))
			}
			ctx, principal = acting.Enter(ctx, principal)
		}
		effective := principal
		// A page whose reading is itself audited records who read it from
		// where (Employee Relations).
		ctx = origin.With(ctx, origin.Read(request.Peer().Addr, request.Header(), s.trustProxy, trace.FromContext(ctx).RequestID))
		if there := s.arriving(ctx, effective, message.GetPath(), query); there != nil {
			return connect.NewResponse(there), nil
		}
		for _, ask := range s.asks(query) {
			if len(ask) < len(query) {
				s.logger.InfoContext(ctx, "screens: page opened without its query",
					slog.String("path", redactPath(message.GetPath())))
			}
			response, served, err := s.buildPage(ctx, effective, message.GetPath(), ask)
			if (served && err == nil && response.GetError() != "") || errors.Is(err, pagegate.ErrForbidden) {
				o, _ := origin.From(ctx)
				s.auditRefusedPage(ctx, effective, message.GetPath(), o)
			}
			switch {
			case errors.Is(err, pagegate.ErrNotAvailable), errors.Is(err, schoolprofile.ErrNotFound):
				return nil, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound,
					"This was not found, or it is not yours to view.")
			case errors.Is(err, pagegate.ErrForbidden):
				return nil, apierr.New(ctx, connect.CodePermissionDenied, apierr.ReasonPermissionDenied,
					"This page is not available to you.")
			case err != nil:
				return nil, apierr.Internal(ctx, s.logger, err)
			case served:
				if s.existingApp == nil {
					response.Blocks = tidyBlocks(response.GetBlocks())
				}
				offerDoors(effective, message.GetPath(), ask, response)
				if message.GetDesktop() {
					offerExports(effective, message.GetPath(), response)
				}
				if s.nativeForms() {
					if err := s.reachable(ctx, effective, response); err != nil {
						return nil, apierr.Internal(ctx, s.logger, err)
					}
				}
				if s.desk != nil && s.nativeForms() {
					if err := s.desk.Dress(ctx, effective, message.GetPath(), ask, response); err != nil {
						return nil, apierr.Internal(ctx, s.logger, err)
					}
				}
				if effective.Seat != nil {
					s.onlyDelegated(effective, message.GetPath(), response)
				}
				return connect.NewResponse(response), nil
			}
		}
	}
	// With no existing application behind it, the gateway itself says that a
	// page is not the reader's; otherwise only that it has not moved yet.
	if principal, ok := auth.PrincipalFrom(ctx); ok && s.existingApp == nil {
		opens, err := s.opens(ctx, principal)
		if err != nil {
			return nil, apierr.Internal(ctx, s.logger, err)
		}
		if !opens(message.GetPath()) {
			return nil, apierr.New(ctx, connect.CodeNotFound, apierr.ReasonNotFound,
				"This was not found, or it is not yours to view.")
		}
		// Its other spelling, with or without the closing slash, answers for
		// it, as the existing application's redirect did.
		other := strings.TrimSuffix(message.GetPath(), "/")
		if other == message.GetPath() {
			other += "/"
		}
		if ctx.Value(otherSpelling{}) == nil && other != "" {
			again := connect.NewRequest(&screensv1.GetPageRequest{Path: other, Query: message.GetQuery(), Desktop: message.GetDesktop()})
			for key, values := range request.Header() {
				again.Header()[key] = values
			}
			return s.GetPage(context.WithValue(ctx, otherSpelling{}, true), again)
		}
	}
	full := url.Values{"path": {message.GetPath()}}
	for key, values := range query {
		full[key] = values
	}
	// The feed's own parameter (apps.mobile_feed.views.DESKTOP_PARAM); no
	// page query key can be it, as they start with a letter (queryKey).
	if message.GetDesktop() {
		full.Set("_desktop", "1")
	}
	return fetch[screensv1.GetPageResponse](ctx, s, pathPage+"?"+full.Encode())
}

// otherSpelling marks a page being asked for under its other spelling.
type otherSpelling struct{}

// asks is the readings of a page's query to try in turn. With no existing
// application behind the gateway, a query no page can read (a date that is
// not one, a key it does not have) opens the page as it first opens rather
// than not at all; an export is never answered with a page.
func (s *Service) asks(query url.Values) []url.Values {
	if s.existingApp != nil || len(query) == 0 || query.Has("export") {
		return []url.Values{query}
	}
	return []url.Values{query, {}}
}

// buildPage is the first answer among the pages Go draws.
func (s *Service) buildPage(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	for _, pages := range s.pages {
		if response, served, err := pages.Build(ctx, p, path, query); served || err != nil {
			return response, served, err
		}
	}
	return nil, false, nil
}
