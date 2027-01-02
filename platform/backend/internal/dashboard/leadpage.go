package dashboard

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/plreview"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/staffactivity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaypage"
)

// A Programme Lead's Home (_program_lead_dashboard on This Week,
// pages/dashboards/pl.html): the header, the year, the team pulse, the
// views' rail, then This Week carrying the Planning Monitor, the team's
// week, what needs the lead now and the Staff Activity Log.

// leadServed is whether Go draws the lead's page this query asks for:
// This Week plus Priorities, Team (and alias operations), Coaching, Programmes,
// and Collaboration. Map is served natively by Next.js CountryMapView. With
// Django absent the Planning Monitor's own picks are drawn too, and a key the
// page does not read is passed over.
func leadServed(query url.Values, absent bool) bool {
	for key, values := range query {
		value := ""
		if len(values) > 0 {
			value = strings.ToLower(strings.TrimSpace(values[0]))
		}
		switch key {
		case "fy", "week", "who", "show", "plans":
		case "view":
			if alias, ok := rules.Lead.ViewAliases[value]; ok {
				if value == "today" && !absent {
					return false
				}
				value = alias
			}
			if value == "map" {
				return false
			}
		default:
			if !absent {
				return false
			}
		}
	}
	return true
}

// leadFY is the dashboard's year: the one asked for when it is offered,
// else the operational year.
func leadFY(query url.Values, now time.Time) (string, []string) {
	options := schooldirectory.FYOptions(now)
	fy := strings.TrimSpace(query.Get("fy"))
	if !slices.Contains(options, fy) {
		fy = operationalFY(now.UTC())
	}
	return fy, options
}

// leadYear is the year filter on the title line, the view kept.
func leadYear(fy string, options []string) *screensv1.PageBlock {
	filter := &screensv1.PageFilter{Name: "fy", Label: "Fiscal year", Value: fy}
	for _, y := range options {
		filter.Options = append(filter.Options, &screensv1.PageFilterOption{Value: y, Label: "FY " + y})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{
		Filters: []*screensv1.PageFilter{filter},
		Hidden:  map[string]string{"view": rules.Lead.DefaultView},
	}}}
}

// leadViews is the views' rail, This Week chosen.
func leadViews(fy string) *screensv1.PageBlock {
	tabs := &screensv1.PageLinkTabs{Scrolls: true}
	for _, v := range rules.Lead.ViewTabs {
		href := Path + "?" + url.Values{"fy": {fy}, "view": {v[0]}}.Encode()
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: v[1], Href: href, Active: v[0] == rules.Lead.DefaultView})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}
}

// monitorKeys are the Planning Monitor's own picks on the dashboard: its
// filters send them beside the dashboard's, and a link to one of its lists
// carries them in one parameter (dashboard_embed.PLANNING_MONITOR).
var monitorKeys = []string{"gap", "officer", "program_lead", "school_type", "tab", "gap_page", "list", "person", "work_page", "cceo",
	"open", "review_page"}

const carriedMonitor = "pm"

// carried is the dashboard opened by a link that carries the monitor's query:
// the same picks as the section's own filters send them, so that a filter
// changed there replaces the link's.
func carried(query url.Values) string {
	inner, _ := url.ParseQuery(query.Get(carriedMonitor))
	to := url.Values{}
	for _, key := range append([]string{"view"}, monitorKeys...) {
		if v := strings.TrimSpace(inner.Get(key)); v != "" {
			to.Set(key, v)
		}
	}
	if strings.ToLower(to.Get("view")) != "execution" {
		to.Set("view", "monitor")
	}
	for _, from := range []url.Values{query, inner} {
		if fy := strings.TrimSpace(from.Get("fy")); fy != "" {
			to.Set("fy", fy)
			break
		}
	}
	return Path + "?" + to.Encode() + "#planning-monitor"
}

// executionPicked is whether the section shows its Execution & Completion
// tab: asked for by name, or by one of the lists only that tab holds.
func executionPicked(query url.Values) bool {
	switch strings.ToLower(strings.TrimSpace(query.Get("view"))) {
	case "execution":
		return true
	case "monitor", "planning":
		return false
	}
	return query.Get("list") != "" || query.Get("cceo") != "" || query.Get("open") != ""
}

// monitorSection is the Planning Monitor section on what the Lead picked.
func (s *Service) monitorSection(ctx context.Context, p auth.Principal, fy string, query url.Values, now time.Time) ([]*screensv1.PageBlock, error) {
	monitor, err := planningmonitor.Read(ctx, s.db, p, fy, now)
	if err != nil {
		return nil, err
	}
	pick := planningmonitor.PickOf(query)
	if executionPicked(query) {
		x, err := monitor.Execution(ctx, s.db, pick, now)
		if err != nil {
			return nil, err
		}
		reviews, err := plreview.NewService(s.db, s.now).LeadRegister(ctx, p, query)
		if err != nil {
			return nil, err
		}
		return x.LeadExecutionBlocks(reviews), nil
	}
	ledger, err := monitor.Ledger(ctx, s.db)
	if err != nil {
		return nil, err
	}
	list, err := planningmonitor.GapList(ctx, s.db, p, monitor, pick, now)
	if err != nil {
		return nil, err
	}
	return planningmonitor.Blocks(monitor, ledger, pick, list), nil
}

// buildLead answers /dashboard for a Programme Lead in their own seat.
func (s *Service) buildLead(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if p.InActingAppointment {
		return nil, false, nil
	}
	absent := pagegate.DjangoAbsent(ctx)
	if absent && query.Get(carriedMonitor) != "" {
		return &screensv1.GetPageResponse{Redirect: carried(query)}, true, nil
	}
	if !leadServed(query, absent) {
		return nil, false, nil
	}
	now := s.now()
	fy, options := leadFY(query, now)
	activeView := normalizeLeadView(query.Get("view"))
	if activeView != rules.Lead.DefaultView {
		return s.buildLeadSecondaryView(ctx, p, activeView, fy, options, now, query)
	}
	week, served, err := leadWeek(ctx, s.db, p, query, fy, now)
	if err != nil || !served {
		return nil, served, err
	}
	section, err := s.monitorSection(ctx, p, fy, query, now)
	if errors.Is(err, planningmonitor.ErrNotDrawn) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	log, served, err := staffactivity.NewService(s.db, s.now).TeamEmbed(ctx, p, url.Values{})
	if err != nil || !served {
		return nil, served, err
	}
	strip, header, err := LeadPulse(ctx, s.db, p, fy, now)
	if err != nil {
		return nil, true, err
	}
	blocks := []*screensv1.PageBlock{leadYear(fy, options), strip, leadViews(fy)}
	if who := strings.TrimSpace(query.Get("who")); absent && (who == "" || who == "me") {
		// The Lead's own tab opens with their Today workbench.
		today, err := todaypage.NewService(s.db, s.now).Workbench(ctx, p)
		if err != nil {
			return nil, true, err
		}
		blocks = append(blocks, today...)
	}
	blocks = append(blocks, section...)
	blocks = append(blocks, week...)
	blocks = append(blocks, log...)
	return &screensv1.GetPageResponse{
		Header:    header,
		Blocks:    blocks,
		WebPath:   Path,
		Selection: myplan.ActivityBar(),
	}, true, nil
}
