package screens

import (
	"context"
	"log/slog"
	"net/url"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/oldaddress"
)

// arriving is where a To-Do's or a notification's link leads: its page with
// the record's drawer open on top ("#drawer=", which the apps' drawer hosts
// read). Nil when the address asks for no drawer, or for one the reader may
// not open: they get the page alone, as the existing application does.
func (s *Service) arriving(ctx context.Context, p auth.Principal, path string, query url.Values) *screensv1.GetPageResponse {
	if !s.nativeForms() || s.db == nil {
		return nil
	}
	page, drawer, err := oldaddress.Arrival(ctx, s.db, p, path, query)
	if err != nil {
		s.logger.ErrorContext(ctx, "screens: reading the record a link names", slog.String("error", err.Error()))
		return nil
	}
	if drawer == "" {
		return nil
	}
	answer, served, err := s.getPageDrawerInGo(ctx, p, drawer)
	if err != nil || !served || answer.GetDrawer() == nil || answer.GetRefusal() != "" {
		return nil
	}
	return &screensv1.GetPageResponse{Redirect: page + "#drawer=" + url.QueryEscape(drawer)}
}
