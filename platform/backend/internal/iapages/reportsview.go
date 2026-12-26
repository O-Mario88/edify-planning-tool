package iapages

import (
	"context"
	"net/url"
	"slices"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// annexKey is the live evidence annex's download (ia_impact_report_download).
const annexKey = "/ia/impact-report/download"

// reportsView is the dashboard's Impact reports view
// (partials/ia/reports_view.html over dashboard_reports_context): the
// project cohort filter, the register's tiles, the eight latest reports in
// the reader's reach and the live evidence annex.
func (s *Service) reportsView(ctx context.Context, p auth.Principal, scope schooldirectory.Scope, query url.Values, now time.Time) ([]*screensv1.PageBlock, error) {
	args := []any{}
	reach, err := s.reportReach(ctx, p, &args)
	if err != nil {
		return nil, err
	}
	latest, err := s.latestReports(ctx, p, reach, args)
	if err != nil {
		return nil, err
	}
	project := query.Get("project")
	w, err := s.scopeWorkspace(ctx, scope, project, now)
	if err != nil {
		return nil, err
	}
	fy := schooldirectory.OperationalFY(now)
	tiles, err := s.reportTiles(ctx, reach, args, fy)
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{}
	if len(w.projects) > 0 {
		filters := outcomeFilters(fy, nil, w)
		pf := filters[0].GetFilters()
		pf.Filters = pf.Filters[1:]
		pf.Hidden = map[string]string{"view": "reports"}
		blocks = append(blocks, filters[0])
	}
	links := []*screensv1.PageLink{}
	if p.ActiveRole == roleIA {
		links = append(links, &screensv1.PageLink{Text: "Start report", Href: ReportsPath + "new?project=" + url.QueryEscape(project), Drawer: true})
	}
	links = append(links, &screensv1.PageLink{Text: "Open Impact Reports", Href: ReportsPath})
	head := panelOf("Latest impact reports", linksItem(links...))
	head.GetPanel().Subtitle = "Draft → review by a second reader → released to leadership, schools and donors"
	blocks = append(blocks,
		&screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{Title: "Impact reports", Metrics: tiles}}},
		head, tableBlock(latest))
	const annexTitle = "Live evidence annex (draft)"
	const annexText = "Today's project cohort evidence for a period — measured and missing evidence, assessment references and mapping versions — " +
		"with who generated it and a hash of its rows. It is not a report: a submitted report freezes its own annex."
	if !slices.Contains(rules.ExportRoles, p.ActiveRole) {
		return append(blocks, panelOf(annexTitle, textItem(annexText), textItem("The annex download requires export permission."))), nil
	}
	years := &screensv1.DrawerField{Name: "fy", Kind: "select", Value: fy, Options: []*screensv1.DrawerOption{{Value: "", Label: "All recorded enrolments"}}}
	for _, y := range schooldirectory.FYOptions(now) {
		years.Options = append(years.Options, &screensv1.DrawerOption{Value: y, Label: "FY" + y})
	}
	field := func(f *screensv1.DrawerField) *screensv1.PageFormItem {
		return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
	}
	return append(blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{
		Title: annexTitle,
		Text:  annexText,
		Items: []*screensv1.PageFormItem{field(&screensv1.DrawerField{Name: "project", Kind: "hidden", Value: w.project}),
			field(years), field(&screensv1.DrawerField{Name: "period_start", Kind: "date"}),
			field(&screensv1.DrawerField{Name: "period_end", Kind: "date"})},
		SubmitLabel: "Download annex (CSV)",
		Key:         annexKey,
		Download:    true,
	}}}), nil
}
