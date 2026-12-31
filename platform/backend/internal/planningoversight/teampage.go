package planningoversight

import (
	"net/url"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageheader"
)

// The words below are the templates' (pages/oversight/team_planning.html,
// partials/oversight/pl_workspace.html, period_filter_bar.html,
// _officer_panel_body.html, flagged_schools.html); the vocabularies that
// live in Python come from rules.json.
const (
	pageTitle       = "Planning Oversight"
	teamDescription = "Your team’s plans, delivery and unresolved risks."
	exportLabel     = "Export"
	exportDrawer    = "/team-planning-oversight/export-drawer"
	stripTitle      = "Team planning context"
	chartTitle      = "Planning and delivery progress by person"
	chartSubtitle   = "You and each officer you supervise · "
	schoolOversight = "School Oversight"
	evidenceGaps    = "Evidence gaps"
	evidenceHref    = "/evidence/?tab=pending"
	noRegionNote    = "No countries are assigned to your account yet, so this page reads every country on the platform. An administrator narrows it to your region on your staff record, under geography."
	flaggedTitle    = "Flagged schools"
	flaggedSubtitle = "Planned this period, carrying an unresolved problem. Read-only — ask the person who owns the school."
	flaggedNone     = "No school planned this period is carrying an unresolved problem."
)

// sections are the four tables of _officer_panel_body.html: heading,
// caption, and the line each draws with no rows.
var sections = [][3]string{
	{"1. Client School Visits", "Standard support, coaching, follow-ups", "No client school visits scheduled for this officer in the selected period."},
	{"2. Core School Visits", "Core package visit slots (4/year targeted)", "No core school visits scheduled for this officer in the selected period."},
	{"3. Cluster Meetings", "Cluster leader convening and SSA reviews", "No cluster meetings scheduled for this officer in the selected period."},
	{"4. Schools with Planned Training", "In-school and group/cluster training sessions", "No schools with planned training for this officer in the selected period."},
}

var chartCategories = []string{"Planned", "Scheduled", "Completed", "Awaiting verification"}

var periodOptions = [][2]string{{"week", "Week"}, {"month", "Month"}, {"quarter", "Quarter"}, {"fy", "Financial year"}}

var quarterOptions = [][2]string{{"Q1", "Q1 · Oct–Dec"}, {"Q2", "Q2 · Jan–Mar"}, {"Q3", "Q3 · Apr–Jun"}, {"Q4", "Q4 · Jul–Sep"}}

func teamPage(w teamPlan) *screensv1.GetPageResponse {
	blocks := lensTabs(w.reader)
	if w.country {
		if w.unassigned {
			blocks = append(blocks, panel("", "", text(noRegionNote)))
		}
		blocks = append(blocks, teamFilters(w), kpiStrip(w.summary, w.kpiLabels(), w.lensTitle+" overview"))
		blocks = append(blocks, w.countryMiddle()...)
	} else {
		blocks = append(blocks,
			teamFilters(w),
			kpiStrip(w.summary, w.kpiLabels(), stripTitle),
			w.ownerTabs(), w.activityTabs(),
			&screensv1.PageBlock{Kind: &screensv1.PageBlock_Section{Section: tabLabel(w.tabs, w.owner)}},
			fieldPlan(w.panelName, w.panelID, w.panelName+" Field Plan "+w.periodLabel, w.panelSummary, w.streams),
		)
		for t := range sections {
			blocks = append(blocks, streamBlocks(t, w.streams[t], w.panelName, w.query, w.reader, panelPageParam)...)
		}
	}
	blocks = append(blocks, chart(w))
	var oversight []*screensv1.PagePanelItem
	if w.reader.EvidenceLink {
		oversight = append(oversight, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: evidenceGaps, Href: evidenceHref}},
		}}})
	}
	blocks = append(blocks, panel(schoolOversight, "", oversight...))
	blocks = append(blocks, flaggedBlocks(w.flagged, w.reader, w.query)...)
	description := teamDescription
	if w.country {
		description = countryDescription
		if w.region {
			description = regionDescription
		}
	}
	return &screensv1.GetPageResponse{
		Header: &screensv1.PageHeader{
			Title:       pageTitle,
			Description: description,
			Actions:     []*screensv1.PageAction{pageheader.Drawer(exportLabel, exportHref(w), false)},
		},
		Blocks:  blocks,
		WebPath: rules.Pages[teamKey].Path,
	}
}

// kpiLabels are the tiles' labels for the lens.
func (w teamPlan) kpiLabels() []string {
	if w.country {
		key := "country"
		if w.region {
			key = "region"
		}
		return rules.TeamPlan.LensKPILabels[key]
	}
	out := []string{}
	for _, k := range rules.TeamPlan.ZeroKPIs {
		out = append(out, k.Label)
	}
	return out
}

// exportHref is _export_menu.html's drawer link as the feed gives it.
func exportHref(w teamPlan) string {
	q := url.Values{}
	q.Set("period", w.period.Kind)
	q.Set("fy", w.period.FY)
	q.Set("week", w.period.Week)
	q.Set("month", strconv.Itoa(w.period.Month))
	q.Set("quarter", w.period.Quarter)
	if w.country {
		q.Set("program_lead", w.owner)
	} else {
		q.Set("owner", w.owner)
	}
	if w.activity != allActivity {
		q.Set("activity", w.activity)
	}
	for key, value := range w.filters {
		q.Set(key, value)
	}
	for _, pair := range w.period.dates() {
		q.Set(pair[0], pair[1])
	}
	return pageheader.Href(exportDrawer, q)
}

// hiddenFilters are the period bar's hidden fields: the chosen tab.
func (w teamPlan) hiddenFilters() map[string]string {
	out := map[string]string{}
	for key, value := range w.filters {
		out[key] = value
	}
	switch {
	case w.hidden != nil:
		for key, value := range w.hidden {
			out[key] = value
		}
	case w.country:
		out["program_lead"] = w.owner
	default:
		out["owner"] = w.owner
	}
	return out
}

// lensTabs is the lens strip, none for a reader with one lens.
func lensTabs(r Reader) []*screensv1.PageBlock {
	if len(r.LensTabs) == 0 {
		return nil
	}
	tabs := []*screensv1.PageLinkTab{}
	for _, t := range r.LensTabs {
		tabs = append(tabs, &screensv1.PageLinkTab{Label: t.Label, Href: t.Href, Active: t.Active})
	}
	return []*screensv1.PageBlock{{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: &screensv1.PageLinkTabs{Tabs: tabs}}}}
}

// teamFilters is period_filter_bar.html. The existing page's period select
// carries no selected option (Alpine sets it), so its feed always reads the
// first, "week"; Go shows the period in use (owner, 2026-11-13: "Can you fix
// those from the go side"; intended.json go-fix-period-select-team-plan).
func teamFilters(w teamPlan) *screensv1.PageBlock {
	years := [][2]string{}
	for _, fy := range w.fyOptions {
		years = append(years, [2]string{fy, "FY " + fy})
	}
	months := [][2]string{}
	for i, name := range monthNames {
		months = append(months, [2]string{strconv.Itoa(i + 1), name})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{
		Filters: []*screensv1.PageFilter{
			{Name: "period", Label: "Time period", Value: chosen(periodOptions, w.period.Kind), Options: options(periodOptions), Caption: "View"},
			{Name: "fy", Label: "Financial year", Value: chosen(years, w.period.FY), Options: options(years), Caption: "FY"},
			{Name: "month", Label: "Month", Value: chosen(months, strconv.Itoa(w.period.Month)), Options: options(months)},
			{Name: "quarter", Label: "Financial quarter", Value: chosen(quarterOptions, w.period.Quarter), Options: options(quarterOptions), Caption: "Quarter"},
		},
		Hidden: w.hiddenFilters(),
	}}}
}

func options(pairs [][2]string) []*screensv1.PageFilterOption {
	out := make([]*screensv1.PageFilterOption, len(pairs))
	for i, p := range pairs {
		out[i] = &screensv1.PageFilterOption{Value: p[0], Label: p[1]}
	}
	return out
}

// chosen is the option a select reads: the one marked, else the first.
func chosen(pairs [][2]string, value string) string {
	for _, p := range pairs {
		if p[0] == value {
			return value
		}
	}
	if len(pairs) == 0 {
		return ""
	}
	return pairs[0][0]
}

// ownerTabs are the people, each with their count, keeping the activity.
func (w teamPlan) ownerTabs() *screensv1.PageBlock {
	out := &screensv1.PageLinkTabs{Label: "Staff"}
	for _, t := range w.tabs {
		out.Tabs = append(out.Tabs, &screensv1.PageLinkTab{Label: t.Label + " " + strconv.Itoa(len(w.tabItems[t.Key])), Active: t.Key == w.owner,
			Href: "?owner=" + t.Key + "&activity=" + w.activity + w.period.query() + w.filters.query()})
	}
	return linkTabs(out)
}

// activityTabs are the kinds of activity, each with its count, keeping the
// person.
func (w teamPlan) activityTabs() *screensv1.PageBlock {
	out := &screensv1.PageLinkTabs{Label: "Activity"}
	for _, t := range rules.TeamPlan.ActivityTabs {
		out.Tabs = append(out.Tabs, &screensv1.PageLinkTab{Label: t.Label + " " + strconv.Itoa(len(inFamily(w.tabItems[w.owner], t.Key))), Active: t.Key == w.activity,
			Href: "?owner=" + w.owner + "&activity=" + t.Key + w.period.query() + w.filters.query()})
	}
	return linkTabs(out)
}

func linkTabs(t *screensv1.PageLinkTabs) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: t}}
}

// sessionsIn is how many trainings the rows are: a group training has one row
// for each school it invited, and is still one training.
func sessionsIn(rows []*item) int {
	seen, n := map[string]bool{}, 0
	for _, it := range rows {
		if it.a != nil && it.a.id != "" {
			if seen[it.a.id] {
				continue
			}
			seen[it.a.id] = true
		}
		n++
	}
	return n
}

// fieldPlan is one panel's header summary (the officer's name, the Field
// Plan heading, the counts of its four tables and its money).
func fieldPlan(name, id, title string, f fold, streams [4][]*item) *screensv1.PageBlock {
	count := func(label string, n int) *screensv1.PageFact {
		return &screensv1.PageFact{Label: label, Value: intcomma(int64(n))}
	}
	facts := []*screensv1.PageFact{
		count("Planned activities", f.total), {Label: "Budget", Value: homecountry.Currency + " " + intcomma(f.budget)},
		count("Client visits", len(streams[clientVisits])), count("Core visits", len(streams[coreVisits])),
		count("Meetings", len(streams[clusterMeetings])), count("Trainings", sessionsIn(streams[plannedTrainings])),
	}
	if f.atRisk > 0 {
		risk := count("At risk", f.atRisk)
		risk.Tone = "danger"
		facts = append(facts, risk)
	}
	items := []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Fields{Fields: &screensv1.PageFacts{Facts: facts}}}}
	if id != "" {
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
			Links: []*screensv1.PageLink{{Text: "Open " + name + "'s profile", Href: "/staff/" + id}}}}})
	}
	return panel(title, "", items...)
}

// initials is {{ name|slice:":2"|upper }}.
func initials(name string) string {
	r := []rune(name)
	if len(r) > 2 {
		r = r[:2]
	}
	return strings.ToUpper(string(r))
}

// chart is the team_chart tag over _team_progress_rows: the reader first,
// then each officer, each folded from their work in the activity family.
func chart(w teamPlan) *screensv1.PageBlock {
	series := []*screensv1.PageSeries{}
	for _, t := range w.tabs {
		if t.Key == wholeTeamKey {
			continue
		}
		name := t.Label
		if t.Key == myWorkKey {
			name = w.ownLabel
		}
		f := summarize(inFamily(w.tabItems[t.Key], w.activity), w.today)
		values := []float64{float64(f.total), float64(f.total), float64(f.completed), float64(f.awaiting)}
		series = append(series, &screensv1.PageSeries{Name: name, Values: values})
	}
	title, subtitle := chartTitle, chartSubtitle
	if w.country {
		title, subtitle = leadChartTitle, leadChartSubtitle
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Chart{Chart: &screensv1.PageChart{
		Title:      title,
		Subtitle:   subtitle + w.periodLabel,
		Categories: chartCategories,
		Series:     series,
	}}}
}

func panel(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items}}}
}

func text(s string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: s}}
}

func heading(s string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: s}}
}
