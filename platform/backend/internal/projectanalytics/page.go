package projectanalytics

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectplanning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/tablepager"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workbook"
)

// PagePath is the page's path.
const PagePath = "/projects/analytics"

// pageSize is {% paginate %}'s own.
const pageSize = 50

// Service builds the page and its files.
type Service struct {
	db  schooldirectory.Querier
	now func() time.Time
}

// NewService returns the page's builder.
func NewService(db schooldirectory.Querier, now func() time.Time) *Service {
	return &Service{db: db, now: now}
}

// load is the reader's projects and, where there are any, their figures.
func (s *Service) load(ctx context.Context, p auth.Principal, query url.Values) (*data, *figures, error) {
	now := s.now()
	sc, err := schooldirectory.ResolveScope(ctx, s.db, p, now)
	if err != nil {
		return nil, nil, fmt.Errorf("projectanalytics: resolving the reader's scope: %w", err)
	}
	list, err := projectplanning.ScopedProjects(ctx, s.db, p, sc)
	if err != nil {
		return nil, nil, err
	}
	d, err := read(ctx, s.db, list, query, now)
	if err != nil {
		return nil, nil, err
	}
	return d, d.figures(), nil
}

// Build answers /projects/analytics.
func (s *Service) Build(ctx context.Context, p auth.Principal, path string, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	if strings.TrimSuffix(path, "/") != PagePath {
		return nil, false, nil
	}
	role, ok := rules.Roles[p.ActiveRole]
	if !ok || !role.Page {
		return nil, true, pagegate.ErrNotAvailable
	}
	d, f, err := s.load(ctx, p, query)
	if err != nil {
		return nil, true, err
	}
	header := &screensv1.PageHeader{Eyebrow: "Verified Impact Intelligence", Title: "Special Project Analytics",
		Description: "Track delivery, intervention-level SSA movement, partner effectiveness, adoption signals, and cost efficiency across special projects."}
	if role.CanExport {
		header.Actions = []*screensv1.PageAction{
			{Key: "export", Label: "Export", Enabled: true, Download: true, Href: d.f.href("csv")},
			{Key: "snapshot", Label: "Download Snapshot", Enabled: true, Download: true, Href: d.f.href("snapshot")},
		}
	}
	blocks := []*screensv1.PageBlock{}
	if role.Strip != nil {
		blocks = append(blocks, linkTabs(role.Strip))
	}
	blocks = append(blocks, d.body(f, query)...)
	return &screensv1.GetPageResponse{Header: header, Blocks: blocks, WebPath: PagePath}, true, nil
}

// pairs is the query get_analytics carries on: the filters that hold a value.
func (f filters) pairs() [][2]string {
	out := [][2]string{}
	for _, kv := range [][2]string{{"fy", f.fy}, {"region", f.region}, {"district", f.district}, {"project", f.project},
		{"partner", f.partner}, {"intervention", f.intervention}, {"impact_status", f.status}, {"q", f.search}} {
		if kv[1] != "" {
			out = append(out, kv)
		}
	}
	return out
}

func (f filters) href(export string) string {
	parts := []string{}
	for _, kv := range append(f.pairs(), [2]string{"export", export}) {
		parts = append(parts, kv[0]+"="+url.QueryEscape(kv[1]))
	}
	return PagePath + "?" + strings.Join(parts, "&")
}

func linkTabs(s *strip) *screensv1.PageBlock {
	t := &screensv1.PageLinkTabs{Label: s.Label, Scrolls: s.Scrolls}
	for _, tab := range s.Tabs {
		t.Tabs = append(t.Tabs, &screensv1.PageLinkTab{Label: tab.Label, Href: tab.Href, Active: tab.Active})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: t}}
}

func text(t string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: t}}
}

func link(t, href string) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
		Links: []*screensv1.PageLink{{Text: t, Href: href}}}}}
}

func panel(title, subtitle string, items ...*screensv1.PagePanelItem) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: subtitle, Items: items}}}
}

func dataRows(rows ...*screensv1.PageDataRow) *screensv1.PagePanelItem {
	return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Rows{Rows: &screensv1.PageDataRows{Rows: rows}}}
}

func table(t *screensv1.PageTable) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}}
}

func grouped(name string, blocks ...*screensv1.PageBlock) []*screensv1.PageBlock {
	for _, b := range blocks {
		b.Group = name
	}
	return blocks
}

func filter1(name, label string, value string, options [][2]string) *screensv1.PageFilter {
	f := &screensv1.PageFilter{Name: name, Label: label, Value: value}
	for _, o := range options {
		f.Options = append(f.Options, &screensv1.PageFilterOption{Value: o[0], Label: o[1]})
	}
	return f
}

func withAll(all string, list []option) [][2]string {
	out := [][2]string{{"", all}}
	for _, o := range list {
		out = append(out, [2]string{o.id, o.name})
	}
	return out
}

func (d *data) filterBlock() *screensv1.PageBlock {
	years, projects := [][2]string{}, []option{}
	for _, y := range d.fyOptions {
		years = append(years, [2]string{y, "FY " + y})
	}
	for _, p := range d.projects {
		projects = append(projects, option{p.ID, p.Name})
	}
	interventions := [][2]string{{"", "All interventions"}}
	for _, i := range rules.Interventions {
		interventions = append(interventions, [2]string{i[0], i[1]})
	}
	hidden := map[string]string{}
	if d.f.region != "" {
		hidden["region"] = d.f.region
	}
	if d.f.search != "" {
		hidden["q"] = d.f.search
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Filters{Filters: &screensv1.PageFilters{Hidden: hidden, Filters: []*screensv1.PageFilter{
		filter1("fy", "Fiscal Year", d.f.fy, years),
		filter1("district", "District", d.f.district, withAll("All districts", d.districts)),
		filter1("project", "Project", d.f.project, withAll("All projects", projects)),
		filter1("partner", "Partner", d.f.partner, withAll("All partners", d.partners)),
		filter1("intervention", "Associated Intervention", d.f.intervention, interventions),
		filter1("impact_status", "Impact Status", d.f.status, append([][2]string{{"", "All impact statuses"}}, statusOptions...)),
	}}}}
}

// workspaceNav is partials/projects/workspace_nav.html, for the project
// filtered to.
func (d *data) workspaceNav() *screensv1.PageBlock {
	for _, p := range d.projects {
		if p.ID != d.f.project {
			continue
		}
		id := url.QueryEscape(p.ID)
		s := &strip{Label: p.Name, Scrolls: true}
		for _, t := range [][2]string{
			{"Overview", "/projects/" + id}, {"Schools", "/projects/" + id + "#participating-schools"},
			{"Plan", "/projects/planning?project=" + id}, {"Activities", "/projects/my-plan?project=" + id},
			{"Partners", "/projects/planning?project=" + id + "&partner_type=partner"}, {"Budget", "/projects/" + id + "#budget-execution"},
			{"Impact", PagePath + "?project=" + id}, {"Issues", "/projects/my-plan?project=" + id + "#project-attention"},
		} {
			s.Tabs = append(s.Tabs, tab{Label: t[0], Href: t[1], Active: t[0] == "Impact"})
		}
		return linkTabs(s)
	}
	return nil
}

func (d *data) body(f *figures, query url.Values) []*screensv1.PageBlock {
	if len(d.projects) == 0 {
		return []*screensv1.PageBlock{panel("No special projects are assigned to your role",
			"Impact intelligence starts with schools assigned from the School Directory and project-stamped delivery.",
			link("Open Project Planning", "/projects/planning"))}
	}
	out := []*screensv1.PageBlock{}
	if nav := d.workspaceNav(); nav != nil {
		out = append(out, nav)
	}
	out = append(out, d.filterBlock())
	if len(f.rows) == 0 {
		return append(out, panel("No verified project impact matches these filters",
			"Try a wider filter or complete the project planning, delivery, evidence, IA review, and annual SSA follow-up workflow.",
			link("Clear Filters", PagePath)))
	}
	out = append(out, f.strip(d.f.fy), f.insights())
	out = append(out, grouped("project-impact-overview", f.overview(), f.classification(), f.ssaPerformance())...)
	out = append(out, f.partnerTable(query))
	out = append(out, grouped("project-impact-lists",
		shortList("Best Performing Projects", f.best(), "No proven positive-impact project yet."),
		shortList("Projects Under Review", f.review(), "No project currently needs a data or redesign review."),
		shortList("Negative Impact Watchlist", f.watch(), "No project shows verified negative movement."))...)
	out = append(out, f.matrix(query), f.adoptionTable(query), f.budgetPanel())
	out = append(out, grouped("project-impact-reach", f.reach(), f.quality())...)
	return append(out, grouped("project-impact-reading", f.partnerVerdicts(), guardrails(), about())...)
}

func metric(i int, value, helper, tone string) *screensv1.PageMetric {
	return &screensv1.PageMetric{Label: rules.MetricLabels[i], Value: value, Helper: helper, Tone: tone}
}

// metrics is get_analytics' kpis.
func (f *figures) metrics(fy string) []*screensv1.PageMetric {
	delta := "—"
	if f.averageDelta != nil {
		delta = fmt.Sprintf("%+.2f", *f.averageDelta)
	}
	return []*screensv1.PageMetric{
		metric(0, strconv.Itoa(len(f.rows)), "FY "+fy, "blue"),
		metric(1, strconv.Itoa(f.assigned), fmt.Sprintf("%d received verified support", f.supported), "teal"),
		metric(2, strconv.Itoa(f.classes[greatImpact]), "ready to scale", "green"),
		metric(3, strconv.Itoa(f.classes[negativeImpact]), "pause and review", "red"),
		metric(4, strconv.Itoa(f.teachers), "verified attendance", "purple"),
		metric(5, strconv.Itoa(f.leaders), "verified attendance", "orange"),
		metric(6, strconv.Itoa(f.students), "enrolment at supported schools", "purple"),
		metric(7, delta, "associated interventions", "green"),
		metric(8, strconv.Itoa(f.adoptionRate)+"%", "assigned schools receiving verified support", "blue"),
		metric(9, strconv.Itoa(f.evidenceRate)+"%", "accepted evidence on delivered work", "teal"),
	}
}

func (f *figures) strip(fy string) *screensv1.PageBlock {
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Strip{Strip: &screensv1.PageStrip{
		Title: "Special project impact summary", Metrics: f.metrics(fy)}}}
}

func score(x *float64, places int) string {
	if x == nil {
		return "—"
	}
	return allocations.FloatFormatFloat(*x, places)
}

func names(rows []projectRow) string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.name
	}
	return strings.Join(out, ", ")
}

type insight struct{ title, detail, url, tone string }

// insightList is get_analytics' insights.
func (f *figures) insightList() []insight {
	out := []insight{}
	if n := f.classes[greatImpact]; n > 0 {
		out = append(out, insight{fmt.Sprintf("%d project(s) are ready to scale.", n), names(f.best()), "#impact-matrix", "success"})
	}
	if n := f.verdicts["Under Review"] + f.verdicts["Drop / Do Not Renew"]; n > 0 {
		out = append(out, insight{fmt.Sprintf("%d partner-project relationship(s) need review.", n),
			"Review delivery, evidence, IA verification and SSA movement together.", "#partner-performance", "warning"})
	}
	if n := f.classes[negativeImpact]; n > 0 {
		out = append(out, insight{fmt.Sprintf("%d project(s) show negative associated intervention movement.", n), names(f.watch()), "#impact-matrix", "danger"})
	}
	if n := f.classes[notMeasurable] + f.classes[insufficient]; n > 0 {
		out = append(out, insight{fmt.Sprintf("%d project(s) cannot yet support an impact decision.", n),
			"Finish project delivery, accepted evidence, and confirmed before/after SSA on associated interventions.", "/projects/planning", "info"})
	}
	if len(out) == 0 {
		out = append(out, insight{"No verified impact signal is available for this filter.",
			"The dashboard will update as the special-project workflow reaches verified delivery and annual SSA follow-up.", "/projects/planning", "info"})
	}
	return out
}

func (f *figures) insights() *screensv1.PageBlock {
	list := &screensv1.PageList{Title: "Recent Insights & Recommended Actions", Subtitle: "Decision Support"}
	tones := map[string]string{"success": "good", "warning": "caution", "danger": "alert", "info": "info"}
	for _, i := range f.insightList() {
		item := &screensv1.PageListItem{Title: i.title, Lines: []string{i.detail}, Tone: tones[i.tone]}
		// The page's own sections are further down it: only a link that
		// leaves the page is a link here.
		if !strings.HasPrefix(i.url, "#") {
			item.Actions = []*screensv1.PageAction{{Key: "button", Label: "View details", Enabled: true, Href: i.url}}
		}
		list.Items = append(list.Items, item)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}
}

func (f *figures) overview() *screensv1.PageBlock {
	c := &screensv1.PageChart{Title: "Annual Project Impact Overview", Subtitle: "Schools with positive movement on the interventions their project supports. Confirmed annual SSA.",
		Series: []*screensv1.PageSeries{{Name: "Schools improved"}}, AxisTitle: "Schools improved"}
	for _, t := range f.trend {
		c.Categories = append(c.Categories, fmt.Sprintf("FY%s · %d measurable projects · SSA Δ %s", t.fy, t.projects, score(t.delta, 2)))
		c.Series[0].Values = append(c.Series[0].Values, float64(t.improved))
		c.Max = max(c.Max, float64(t.improved))
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Chart{Chart: c}}
}

func (f *figures) classification() *screensv1.PageBlock {
	rows := []*screensv1.PageDataRow{}
	for _, label := range classLabels {
		n := f.classes[label]
		rows = append(rows, &screensv1.PageDataRow{Label: label, Value: strconv.Itoa(n),
			Meta: strconv.Itoa(whole(ratio(n, len(f.rows))*100)) + "%", Tone: rules.ClassTones[label]})
	}
	return panel("Impact Classification", fmt.Sprintf("%d projects", len(f.rows)), dataRows(rows...))
}

func (f *figures) ssaPerformance() *screensv1.PageBlock {
	if len(f.interventions) == 0 {
		return panel("Annual SSA Performance", "Associated Interventions", text("No associated intervention has a confirmed annual before/after pair yet."))
	}
	rows := []*screensv1.PageDataRow{}
	for _, i := range f.interventions {
		row := &screensv1.PageDataRow{Label: interventionAbbr(i.code) + " · " + interventionLabel(i.code), Meta: "Not measurable", Value: score(i.delta, 2)}
		if i.baseline != nil {
			row.Meta = score(i.baseline, 1) + " → " + score(i.latest, 1)
		}
		rows = append(rows, row)
	}
	return panel("Annual SSA Performance", "Associated Interventions", dataRows(rows...))
}

func columns(numericFrom, numericTo int, labels ...string) []*screensv1.PageColumn {
	out := make([]*screensv1.PageColumn, len(labels))
	for i, l := range labels {
		out[i] = &screensv1.PageColumn{Label: l, Numeric: i >= numericFrom && i <= numericTo}
	}
	return out
}

func cell(t string) *screensv1.PageCell { return &screensv1.PageCell{Text: t} }

func num(n int) *screensv1.PageCell { return cell(strconv.Itoa(n)) }

func pct(n int) *screensv1.PageCell { return cell(strconv.Itoa(n) + "%") }

func badge(t, tone string) *screensv1.PageCell {
	return &screensv1.PageCell{Text: t, Tone: tone, Badge: true}
}

var verdictTones = map[string]string{"Scale Up": "success", "Keep Active": "success", "Under Review": "warning",
	"Drop / Do Not Renew": "danger", insufficient: "info"}

func (f *figures) partnerTable(query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(f.partners), pageSize, query, "analytics_workspace_partners_page")
	t := &screensv1.PageTable{Title: "Partner Performance by Project", Subtitle: "Scored only after enough verified delivery and SSA evidence", Pager: page.Pager,
		Columns:      columns(2, 8, "Partner", "Project", "Schools", "Delivery", "Evidence", "SSA Δ", "IA", "Cost / Improved", "Score", "Recommendation"),
		EmptyMessage: "Partner scores appear after project-stamped partner delivery reaches verified evidence and annual SSA follow-up."}
	for _, r := range f.partners[page.Start:page.End] {
		value := "—"
		if r.score != nil {
			value = strconv.Itoa(*r.score)
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: r.name, Strong: true}, {Text: r.project, Href: "/projects/" + r.projectID}, num(r.schools), pct(r.rate), pct(r.evidence),
			cell(score(r.delta, 2)), pct(r.ia), cell(ugxOrDash(r.perImproved)), {Text: value, Strong: r.score != nil},
			badge(r.recommendation, verdictTones[r.recommendation])}})
	}
	return table(t)
}

func shortList(title string, rows []projectRow, empty string) *screensv1.PageBlock {
	list := &screensv1.PageList{Title: title, Empty: empty}
	for _, r := range rows {
		value := "—"
		if r.score != nil {
			value = strconv.Itoa(*r.score)
		}
		list.Items = append(list.Items, &screensv1.PageListItem{Title: r.name, Href: "/projects/" + r.id,
			Lines: []string{r.interventions() + " · " + r.classification, "Impact score " + value}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}
}

func (f *figures) matrix(query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(f.rows), pageSize, query, "matrix_page")
	t := &screensv1.PageTable{Title: "Project Impact Matrix", Subtitle: "Observed association, not proof of cause", Pager: page.Pager,
		Columns: columns(2, 9, "Project", "Associated Interventions", "Assigned", "Supported", "Delivery", "Measurable", "Initial SSA Score",
			"Latest SSA Score", "Annual Δ", "Budget", "Impact Status", "Recommended Decision")}
	for _, r := range f.rows[page.Start:page.End] {
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			{Text: r.name, Href: "/projects/" + r.id, Strong: true}, cell(r.interventions()), num(r.assigned), num(len(r.supported)), pct(r.rate),
			num(r.m.schools), cell(score(r.m.baseline, 2)), cell(score(r.m.latest, 2)), cell(score(r.m.delta, 2)), cell(ugx(r.budget)),
			badge(r.classification, rules.ClassTones[r.classification]), cell(rules.Recommendations[r.classification])}})
	}
	return table(t)
}

func (f *figures) adoptionTable(query url.Values) *screensv1.PageBlock {
	page := tablepager.Paginate(len(f.adoption), pageSize, query, "adoption_rows_page")
	t := &screensv1.PageTable{Title: "School Delivery & Evidence Adoption", Pager: page.Pager,
		Columns:      columns(6, 6, "School ID", "School", "Project", "Adoption", "Evidence", "Latest Delivery", "SSA Δ"),
		EmptyMessage: "No verified school delivery exists for an adoption proxy yet.",
		Footnote:     "High means repeated verified delivery, complete evidence and SSA moving the right way."}
	tones := map[string]string{"High": "success", "Moderate": "warning", "Low": "danger"}
	for _, r := range f.adoption[page.Start:page.End] {
		latest := "—"
		if r.latest != nil {
			latest = r.latest.Format("02 Jan 2006")
		}
		t.Rows = append(t.Rows, &screensv1.PageRow{Cells: []*screensv1.PageCell{
			cell(r.schoolCode), {Text: r.school, Href: "/schools/" + r.schoolID, Strong: true}, cell(r.project),
			badge(r.status, tones[r.status]), cell(r.evidence), cell(latest), cell(score(r.delta, 2))}})
	}
	return table(t)
}

func (f *figures) budgetPanel() *screensv1.PageBlock {
	rows := []*screensv1.PageDataRow{}
	for _, r := range f.rows {
		rows = append(rows, &screensv1.PageDataRow{Label: r.name, Meta: ugx(r.budget) + " allocated", Value: ugxOrDash(r.perImproved)})
	}
	return panel("Budget per Improved School", "Allocated budget divided by schools with measured improvement; this is not actual expenditure.", dataRows(rows...))
}

func (f *figures) reach() *screensv1.PageBlock {
	row := func(label string, n int) *screensv1.PageDataRow {
		return &screensv1.PageDataRow{Label: label, Value: strconv.Itoa(n)}
	}
	return panel("Verified Reach", "Reporting Snapshot", dataRows(row("Teachers", f.teachers), row("School leaders", f.leaders),
		row("Students reached", f.students), row("Schools supported", f.supported), row("Districts covered", f.districts)))
}

func (f *figures) quality() *screensv1.PageBlock {
	row := func(label, v string) *screensv1.PageDataRow { return &screensv1.PageDataRow{Label: label, Value: v} }
	return panel("Impact Verification Readiness", "Data Quality", dataRows(row("Verified activities", strconv.Itoa(f.verifiedActivities)),
		row("Confirmed SSA records", strconv.Itoa(f.verifiedSSA)), row("Evidence completion", strconv.Itoa(f.evidenceRate)+"%"),
		row("Impact-ready projects", strconv.Itoa(f.impactReady)), row("Costed workflow", ugx(f.budget))))
}

func (f *figures) partnerVerdicts() *screensv1.PageBlock {
	rows := []*screensv1.PageDataRow{}
	for _, v := range partnerVerdicts {
		rows = append(rows, &screensv1.PageDataRow{Label: v, Value: strconv.Itoa(f.verdicts[v]), Tone: verdictTones[v]})
	}
	return panel("Recommendations", "Partners", dataRows(rows...))
}

func guardrails() *screensv1.PageBlock {
	return panel("Decision Guardrails", "Interpretation",
		text("Scale projects only when delivery and associated intervention movement agree."),
		text("Do not judge projects without enough confirmed annual SSA pairs."),
		text("Review partner performance per project, not as a single global score."),
		text("Read the adoption table as delivery and evidence, not as a survey of schools."))
}

func about() *screensv1.PageBlock {
	return panel("About these figures", "", text("Impact uses the schools assigned to each project in the School Directory, the project activities delivered and accepted with their evidence, and the annual SSA before and after each school's project work, as Impact Assessment confirmed it. It shows where schools moved alongside project work, not proof that the work caused the movement."))
}

// ugx is _fmt_ugx: "UGX 2.48B", "UGX 1.2M", "UGX 50K", "UGX 900".
func ugx(a int64) string {
	fixed := func(unit float64, places int) string { return strconv.FormatFloat(float64(a)/unit, 'f', places, 64) }
	switch {
	case a >= 1_000_000_000:
		return homecountry.Currency + " " + fixed(1_000_000_000, 2) + "B"
	case a >= 1_000_000:
		return homecountry.Currency + " " + fixed(1_000_000, 1) + "M"
	case a >= 1_000:
		return homecountry.Currency + " " + fixed(1_000, 0) + "K"
	}
	return homecountry.Currency + " " + strconv.FormatInt(a, 10)
}

// Export writes the page's two files: the impact matrix (export=csv) and the
// snapshot of its figures (export=snapshot).
func (s *Service) Export(ctx context.Context, p auth.Principal, query url.Values) (string, []byte, bool, error) {
	kind := query.Get("export")
	if !slices.Contains([]string{"csv", "snapshot"}, kind) {
		return "", nil, false, nil
	}
	role, ok := rules.Roles[p.ActiveRole]
	if !ok || !role.Page {
		return "", nil, true, pagegate.ErrNotAvailable
	}
	if !role.CanExport {
		return "", nil, true, workbook.Refusal("Your role does not include data export.")
	}
	d, f, err := s.load(ctx, p, query)
	if err != nil {
		return "", nil, true, err
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.UseCRLF = true
	put := func(values ...any) {
		record := make([]string, len(values))
		for i, v := range values {
			record[i] = csvText(v)
		}
		_ = w.Write(record) // a bytes.Buffer does not fail
	}
	number := func(x *float64) any {
		if x == nil {
			return nil
		}
		return *x
	}
	name := "special-project-impact-matrix.csv"
	if kind == "snapshot" {
		name = "special-project-impact-snapshot.csv"
		put("Special Project Impact Snapshot", "FY "+d.f.fy)
		put()
		put("Metric", "Value", "Definition")
		for _, m := range f.metrics(d.f.fy) {
			put(m.GetLabel(), m.GetValue(), m.GetHelper())
		}
		put()
		put("Data provenance", "IA-confirmed annual SSA and project-stamped verified activity workflow")
	} else {
		put("Project", "Associated Interventions", "Schools Assigned", "Schools Supported", "Verified Delivery Rate", "Measurable Schools",
			"Initial SSA Score", "Latest Average", "Annual SSA Delta", "Impact Classification", "Recommendation", "Budget Used", "Cost per Improved School")
		for _, r := range f.rows {
			put(r.name, r.interventions(), r.assigned, len(r.supported), strconv.Itoa(r.rate)+"%", r.m.schools, number(r.m.baseline),
				number(r.m.latest), number(r.m.delta), r.classification, rules.Recommendations[r.classification], ugx(r.budget), ugxOrDash(r.perImproved))
		}
	}
	w.Flush()
	return name, buf.Bytes(), true, w.Error()
}

// csvText is a file's cell: a number as Python writes it, and text a
// spreadsheet would run as a formula kept as text.
func csvText(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case int:
		return strconv.Itoa(x)
	case float64:
		return allocations.Repr(x)
	}
	return workbook.SpreadsheetText(fmt.Sprint(v))
}
