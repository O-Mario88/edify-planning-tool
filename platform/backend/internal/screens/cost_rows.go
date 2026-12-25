package screens

import (
	"context"
	"errors"
	"net/url"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/apierr"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/costsettings"
)

// A rate of the Cost Catalogue edited by the Country Director
// (/cost-settings/row/<key>), its drawer and its save, in Go with Django
// absent (internal/costsettings.Rows).

// CostRows draws and saves one rate.
type CostRows interface {
	Drawer(ctx context.Context, p auth.Principal, key string, query url.Values) (*screensv1.PageDrawer, error)
	Save(ctx context.Context, p auth.Principal, key string, values map[string]string) (string, error)
	AddDrawer(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.PageDrawer, error)
	AddSave(ctx context.Context, p auth.Principal, values map[string]string) (string, error)
}

// WithCostRows makes the rate drawer and its save Go's with Django absent.
func (s *Service) WithCostRows(r CostRows) *Service {
	s.costRows = r
	return s
}

// costRowKey is the rate key a path names, or "".
func costRowKey(path string) string {
	key, ok := strings.CutPrefix(strings.TrimSuffix(path, "/"), costsettings.RowPathPrefix)
	if !ok || key == "" || strings.Contains(key, "/") {
		return ""
	}
	return key
}

func (s *Service) costRowDrawerInGo(ctx context.Context, p auth.Principal, rawPath string) (*screensv1.GetDrawerResponse, bool, error) {
	if s.costRows == nil || s.existingApp != nil {
		return nil, false, nil
	}
	parsed, err := url.Parse(rawPath)
	if err != nil {
		return nil, false, nil
	}
	var d *screensv1.PageDrawer
	if strings.TrimSuffix(parsed.Path, "/") == costsettings.AddPath {
		d, err = s.costRows.AddDrawer(ctx, p, parsed.Query())
	} else if key := costRowKey(parsed.Path); key != "" {
		d, err = s.costRows.Drawer(ctx, p, key, parsed.Query())
	} else {
		return nil, false, nil
	}
	switch {
	case errors.Is(err, costsettings.ErrHandOn):
		s.handedOn(ctx, err)
		return nil, false, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.GetDrawerResponse{Drawer: d}, true, nil
}

func (s *Service) costRowSaveInGo(ctx context.Context, message *screensv1.SaveDrawerRequest) (*screensv1.SaveDrawerResponse, bool, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || s.costRows == nil || s.existingApp != nil || message.GetForm() != "" {
		return nil, false, nil
	}
	path, _, _ := strings.Cut(message.GetPath(), "?")
	var answer string
	var err error
	if strings.TrimSuffix(path, "/") == costsettings.AddPath {
		answer, err = s.costRows.AddSave(ctx, p, message.GetValues())
	} else if key := costRowKey(path); key != "" {
		answer, err = s.costRows.Save(ctx, p, key, message.GetValues())
	} else {
		return nil, false, nil
	}
	var refused *costsettings.Refusal
	switch {
	case errors.Is(err, costsettings.ErrHandOn):
		s.handedOn(ctx, err)
		return nil, false, nil
	case errors.As(err, &refused):
		return &screensv1.SaveDrawerResponse{Error: refused.Message}, true, nil
	case err != nil:
		return nil, true, apierr.Internal(ctx, s.logger, err)
	}
	return &screensv1.SaveDrawerResponse{Saved: true, Message: answer}, true, nil
}
