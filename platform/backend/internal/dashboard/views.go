package dashboard

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
)

// Native Go builders for the remaining Programme Lead dashboard views
// (Priorities, Team, Coaching, Programmes, Collaboration).

func normalizeLeadView(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if alias, ok := rules.Lead.ViewAliases[v]; ok {
		v = alias
	}
	if slices.Contains(rules.Lead.Views, v) {
		return v
	}
	return rules.Lead.DefaultView
}

// leadYearFor builds the fiscal-year selector while preserving the active view.
func leadYearFor(fy string, options []string, activeView string) *screensv1.PageBlock {
	filter := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: fy}
	for _, y := range options {
		filter.Options = append(filter.Options, &screensv1.PageFilterOption{Value: y, Label: "FY " + y})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{
		Filters: []*screensv1.PageFilter{filter},
		Hidden:  map[string]string{"view": activeView},
	}}}
}

// leadViewsFor renders the Programme Lead view tabs with activeView highlighted.
func leadViewsFor(fy, activeView string) *screensv1.PageBlock {
	tabs := &screensv1.PageLinkTabs{Scrolls: true}
	for _, v := range rules.Lead.ViewTabs {
		href := Path + "?" + url.Values{"fy": {fy}, "view": {v[0]}}.Encode()
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{
			Label:  v[1],
			Href:   href,
			Active: v[0] == activeView,
		})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}
}

func (s *Service) buildLeadSecondaryView(
	ctx context.Context, p auth.Principal, view, fy string, options []string, now time.Time, query url.Values,
) (*screensv1.GetPageResponse, bool, error) {
	c, err := s.leadContext(ctx, p, fy, now)
	if err != nil {
		return nil, true, err
	}
	figures, err := s.readPulse(ctx, c)
	if err != nil {
		return nil, true, err
	}
	cards, err := s.attention(ctx, c, pulseEscalations{figures.escalations.ToDecide, figures.escalations.Overdue})
	if err != nil {
		return nil, true, err
	}
	build := map[string]func(context.Context, *leadCtx, pulse, url.Values) ([]*screensv1.PageBlock, error){
		"priorities":    s.leadPriorities,
		"team":          s.leadTeamView,
		"coaching":      s.leadCoaching,
		"programmes":    s.leadProgrammes,
		"collaboration": s.leadCollaboration,
	}[view]
	if build == nil {
		return nil, false, nil
	}
	blocks, err := build(ctx, c, figures, query)
	if err != nil {
		return nil, true, err
	}
	resp := &screensv1.GetPageResponse{
		Header:    leadHeader(cards, fy),
		Blocks:    append([]*screensv1.PageBlock{leadYearFor(fy, options, view), figures.strip(fy), leadViewsFor(fy, view)}, blocks...),
		WebPath:   Path,
		Selection: myplan.ActivityBar(),
	}
	return resp, true, nil
}

// leadContext reads who the lead's team is for a view or a drawer.
func (s *Service) leadContext(ctx context.Context, p auth.Principal, fy string, now time.Time) (*leadCtx, error) {
	local := now.In(kampala)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	supervised, onTeam, _, err := leadTeam(ctx, s.db, p, now)
	if err != nil {
		return nil, err
	}
	return readLeadCtx(ctx, s.db, p, fy, now, today, supervised, onTeam)
}
