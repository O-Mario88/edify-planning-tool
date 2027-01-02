package rolehome

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagedraw"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

var vpViews = [][2]string{{mapView, "Map"}, {"operations", "Operations"}}

// Measures are the country's figures shared with the Country Director's
// pages, so that both read the same numbers (internal/todos).
type Measures interface {
	CountryAchievement(ctx context.Context, p auth.Principal, country, fy string, now time.Time) (pct float64, ok bool, err error)
	BudgetUse(ctx context.Context, country, fy string) (*int, error)
}

// VicePresident is the Regional Vice President's dashboard
// (apps.analytics.rvp_dashboard_service): the country's results by region,
// the budgets waiting for approval, special projects, partners and risks.
type VicePresident struct {
	DB       schooldirectory.Querier
	Now      func() time.Time
	Measures Measures
	// Region is the overview of the region the reader leads, drawn on top;
	// ok is false for one who leads none.
	Region func(context.Context, auth.Principal, url.Values) (blocks []*screensv1.PageBlock, ok bool, err error)
	// Home is the short page a reader who leads a region opens on. The fuller
	// views stay at ?view=.
	Home func(context.Context, auth.Principal, url.Values) (page *screensv1.GetPageResponse, ok bool, err error)
}

// vpFigures is what both views read.
type vpFigures struct {
	fy, country, latest, prev string
	work                      vpWork
	regions                   []vpRegion
	projects                  []vpProject
	directors                 []string
	overall                   float64
	overallSet                bool
	budgetUse                 *int
	budgets                   vpBudgets
	learners                  int64
	cost                      []vpCost
}

// Page is the dashboard.
func (v VicePresident) Page(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, error) {
	if v.Home != nil && query.Get("view") == "" {
		if page, leads, err := v.Home(ctx, p, query); err != nil || leads {
			return page, err
		}
	}
	now := v.Now()
	fy, years := yearOf(query, now)
	view := viewOf(query, vpViews)
	d := vpFigures{fy: fy, country: p.Country.Name}
	if err := v.read(ctx, p, &d, now); err != nil {
		return nil, err
	}
	page := &screensv1.GetPageResponse{WebPath: Path, Header: &screensv1.PageHeader{Eyebrow: "Executive oversight", Title: "Regional Vice President Dashboard",
		Description: "Executive oversight of country strategy, General and Annual Budgets, special-project performance, partner growth, and regional execution.",
		Actions:     []*screensv1.PageAction{open("Export", "/reports", false), desk.Button("New strategy note", "/rvp/strategy-note", true)}}}
	if v.Region != nil {
		top, leads, err := v.Region(ctx, p, query)
		if err != nil {
			return nil, err
		}
		if leads {
			page.Blocks = top
		}
	}
	page.Blocks = append(page.Blocks, filterBar(view, yearFilter(fy, years)), d.pulse())
	if list := d.attention(); len(list) > 0 {
		page.Blocks = append(page.Blocks, concerns("Leadership attention", list))
	}
	page.Blocks = append(page.Blocks, viewTabs(view, vpViews, url.Values{"fy": {fy}}))
	var body []*screensv1.PageBlock
	var err error
	if view == mapView {
		body, err = v.mapBlocks(ctx, &d)
	} else {
		body, err = v.operations(ctx, p, &d, query, now)
	}
	if err != nil {
		return nil, err
	}
	page.Blocks = append(page.Blocks, body...)
	return page, nil
}

func (v VicePresident) mapBlocks(ctx context.Context, d *vpFigures) ([]*screensv1.PageBlock, error) {
	table, err := v.distribution(ctx, d.fy)
	if err != nil {
		return nil, err
	}
	return []*screensv1.PageBlock{table, pagedraw.Card("", "", pagedraw.Links("Open the country map", "/country-map?fy="+url.QueryEscape(d.fy))), d.ranking()}, nil
}

// distribution is each sub-region's schools, clusters and work, planned and
// achieved (subregion_analytics.subregion_performance). A school's work
// counts in its district; a cluster session counts in its cluster's.
func (v VicePresident) distribution(ctx context.Context, fy string) (*screensv1.PageBlock, error) {
	rows, err := v.DB.Query(ctx, `
WITH live AS (SELECT COALESCE(s.district_id, c.district_id) AS district, a.activity_type AS kind, a.status = ANY($2) AS done, a.delivery_type = 'partner' AS partner
  FROM activity a LEFT JOIN school s ON s.id = a.school_id AND s.deleted_at IS NULL AND s.operational_status = ANY($4)
  LEFT JOIN cluster c ON c.id = a.cluster_id AND a.school_id IS NULL
  WHERE a.fy = $1 AND a.deleted_at IS NULL AND a.status = ANY($3) AND `+workcount.Dated("a")+`),
work AS (SELECT district, count(*) FILTER (WHERE kind = ANY($5)) AS v, count(*) FILTER (WHERE kind = ANY($5) AND done) AS vd,
  count(*) FILTER (WHERE kind = ANY($6)) AS m, count(*) FILTER (WHERE kind = ANY($6) AND done) AS md,
  count(*) FILTER (WHERE kind = ANY($7)) AS t, count(*) FILTER (WHERE kind = ANY($7) AND done) AS td, count(*) FILTER (WHERE partner) AS p FROM live GROUP BY 1),
schools AS (SELECT district_id, count(*) AS n FROM school WHERE deleted_at IS NULL AND operational_status = ANY($4) GROUP BY 1),
clusters AS (SELECT district_id, count(*) AS n FROM cluster WHERE deleted_at IS NULL GROUP BY 1),
ssa AS (SELECT s.district_id, SUM(r.average_score) AS total, count(*) AS n FROM ssa_record r JOIN school s ON s.id = r.school_id
  WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.average_score IS NOT NULL AND r.fy = $1 GROUP BY 1)
SELECT sr.name, count(*), COALESCE(SUM(x.n), 0)::int, COALESCE(SUM(k.n), 0)::int, COALESCE(SUM(w.v), 0)::int, COALESCE(SUM(w.vd), 0)::int, COALESCE(SUM(w.m), 0)::int,
  COALESCE(SUM(w.md), 0)::int, COALESCE(SUM(w.t), 0)::int, COALESCE(SUM(w.td), 0)::int, COALESCE(SUM(w.p), 0)::int, SUM(ssa.total) / NULLIF(SUM(ssa.n), 0)
 FROM district d JOIN sub_region sr ON sr.id = d.sub_region_id LEFT JOIN work w ON w.district = d.id LEFT JOIN schools x ON x.district_id = d.id
 LEFT JOIN clusters k ON k.district_id = d.id LEFT JOIN ssa ON ssa.district_id = d.id GROUP BY sr.name ORDER BY sr.name`,
		fy, completedWork, workcount.Rules.Planned, operatingState, visitKinds, meetingKinds, clusterTrainings)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	table := pagedraw.Table("Distribution by Sub-Region", "No district is filed under a sub-region yet.", "Sub-region", "Schools", "Clusters", "Visits planned", "Visits achieved",
		"Meetings planned", "Meetings achieved", "Trainings planned", "Trainings achieved", "Partner", "SSA")
	for _, c := range table.Columns[1:] {
		c.Numeric = true
	}
	districts, schools := 0, 0
	for rows.Next() {
		var name string
		var held int
		var n [9]int
		var ssa *float64
		if err := rows.Scan(&name, &held, &n[0], &n[1], &n[2], &n[3], &n[4], &n[5], &n[6], &n[7], &n[8], &ssa); err != nil {
			return nil, err
		}
		districts, schools = districts+held, schools+n[0]
		cells := []string{name}
		for _, f := range n {
			cells = append(cells, count(f))
		}
		mean := "—"
		if ssa != nil {
			mean = strconv.FormatFloat(roundAt(*ssa, 1), 'f', 1, 64)
		}
		table.Rows = append(table.Rows, pagedraw.Row(append(cells, mean)...))
	}
	table.Subtitle = fmt.Sprintf("%s districts · %d sub-regions · %s schools", count(districts), len(table.Rows), count(schools))
	table.Footnote = "Planned counts every school visit, cluster meeting or cluster training planned for the year, including the ones already delivered. Partner counts activities handed to a partner."
	return pagedraw.Block(table), rows.Err()
}

// pulse is the strip of ten figures.
func (d *vpFigures) pulse() *screensv1.PageBlock {
	metric := func(label, value, helper, tone string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: value, Helper: helper, Tone: tone}
	}
	warnIf := func(bad bool, tone string) string {
		if bad {
			return tone
		}
		return "success"
	}
	reached := "No Target Set"
	if d.overallSet {
		reached = percent(d.overall)
	}
	b := d.budgets
	waiting := "0"
	if b.waitingTotal != 0 {
		waiting = compact(b.waitingTotal)
	}
	onTrack := 0
	if _, tone := d.directorRisk(); tone == "success" {
		onTrack = len(d.directors)
	}
	good := 0
	for _, p := range d.projects {
		if p.helped() && p.done() >= 60 {
			good++
		}
	}
	return pagedraw.Strip("Regional pulse",
		metric("Regional Target Achievement", reached, "approved country allocations · verified delivery", "info"),
		metric("Regions Overseen", count(len(d.regions)), "with active schools", "info"),
		metric("Country Directors On Track", fmt.Sprintf("%d / %d", onTrack, len(d.directors)), "verified country delivery", warnIf(onTrack != len(d.directors) || onTrack == 0, "warning")),
		metric("General Budget Pending Approval", waiting, fmt.Sprintf("%d budget(s) awaiting you", b.waiting), warnIf(b.waiting > 0, "warning")),
		metric("Annual Budget Status", fmt.Sprintf("%d / %d", b.annual["approved_by_rvp"], b.annuals()),
			fmt.Sprintf("%d submitted · %d returned", b.annual["submitted_to_rvp"], b.annual["returned_by_rvp"]), "info"),
		metric("Special Projects On Track", fmt.Sprintf("%d / %d", good, len(d.projects)), "execution + verified annual impact", "info"),
		metric("Budget Utilization", budgetText(d.budgetUse), "disbursed vs approved, or requested while none is approved", "info"),
		metric("Schools Impacted", count(d.work.reached), "verified activity", "info"),
		metric("Teachers Trained", commas(d.work.teachers), "verified attendance", "success"),
		metric("High-Risk Regions", count(len(d.highRisk())), "high risk or critical", warnIf(len(d.highRisk()) > 0, "danger")))
}

func (d *vpFigures) highRisk() []string {
	var out []string
	for _, r := range d.regions {
		if r.tone == "danger" {
			out = append(out, r.name)
		}
	}
	return out
}

func (d *vpFigures) toReview() int {
	n := 0
	for _, p := range d.projects {
		if slices.Contains([]string{"Request Redesign", "Put Under Review", "Close Project"}, p.advice()) {
			n++
		}
	}
	return n
}

// attention is at most three things that need the reader's decision.
func (d *vpFigures) attention() []concern {
	there := Path + "?" + url.Values{"view": {"operations"}, "fy": {d.fy}}.Encode()
	var out []concern
	if b := d.budgets; b.waiting > 0 {
		body := fmt.Sprintf("%s across %d General Budget period(s) awaiting your approval", compact(b.waitingTotal), b.waiting)
		if b.oldest > 0 {
			body += fmt.Sprintf(" · oldest %dd", b.oldest)
		}
		out = append(out, concern{"warning", "General Budget Pending Approval", body, "Review General Budget", there})
	}
	if risky := d.highRisk(); len(risky) > 0 {
		out = append(out, concern{"danger", "High-Risk Regional Performance", fmt.Sprintf("%d region(s) below the risk threshold: %s",
			len(risky), strings.Join(risky[:min(3, len(risky))], ", ")), "Inspect High-Risk Regions", there})
	}
	if n := d.toReview(); n > 0 {
		out = append(out, concern{"warning", "Special Project Under Review", fmt.Sprintf("%d project(s) need your review and decision.", n), "Review Special Projects", there})
	}
	if d.budgets.annuals() == 0 {
		out = append(out, concern{"info", "Annual Budget Not Submitted", "No FY " + d.fy + " Country Annual Budget has been prepared yet.", "Review Annual Budgets", there})
	}
	return out[:min(3, len(out))]
}

func (d *vpFigures) ranking() *screensv1.PageBlock {
	table := pagedraw.Table("Region Performance Ranking", "No regions with active schools in scope.",
		"Rank", "Region", "Score", "Status", "Schools", "Executed", "Verified", "SSA", "Salesforce ID")
	table.Footnote = "Composite score: execution 35% · verification 20% · verified annual SSA 25% · Activity SF ID compliance 20%, never target % alone."
	for i, r := range d.regions {
		ssa := "—"
		if r.ssa != nil {
			ssa = strconv.FormatFloat(*r.ssa, 'f', 1, 64) + "/10"
		}
		row := pagedraw.Row(strconv.Itoa(i+1), r.name, strconv.Itoa(r.score), r.status, count(r.schools), shareOf(r.done, r.planned),
			shareOf(r.ver, r.done), ssa, shareOf(r.sfID, r.done))
		row.Cells[3] = badge(r.status, r.tone)
		table.Rows = append(table.Rows, row)
	}
	return pagedraw.Block(table)
}

// directorRisk is how the country, and so its Country Director, stands.
func (d *vpFigures) directorRisk() (label, tone string) {
	switch {
	case !d.overallSet:
		return "Not configured", "neutral"
	case d.overall >= 75:
		return "Strong", "success"
	case d.overall >= 60:
		return "On Track", "success"
	case d.overall >= 45:
		return "Watch", "warning"
	}
	return "High Risk", "danger"
}

func (v VicePresident) operations(ctx context.Context, p auth.Principal, d *vpFigures, query url.Values, now time.Time) ([]*screensv1.PageBlock, error) {
	charts, err := v.overview(ctx, p, d, now)
	if err != nil {
		return nil, err
	}
	waiting, err := v.budgetsWaiting(ctx, d.fy)
	if err != nil {
		return nil, err
	}
	annual, err := v.annualBudgets(ctx, d.fy)
	if err != nil {
		return nil, err
	}
	decisions, err := v.decisionHistory(ctx)
	if err != nil {
		return nil, err
	}
	notes, openNotes, err := v.strategyNotes(ctx)
	if err != nil {
		return nil, err
	}
	partners, err := v.partnerTable(ctx, d, query)
	if err != nil {
		return nil, err
	}
	risks, err := v.risks(ctx, d)
	if err != nil {
		return nil, err
	}
	directors, err := v.directorTable(ctx, d, query)
	if err != nil {
		return nil, err
	}
	field, err := v.fieldSignals(ctx, p, now)
	if err != nil {
		return nil, err
	}
	blocks := append([]*screensv1.PageBlock{waiting, annual, d.nextActions(openNotes)}, charts...)
	blocks = append(blocks, d.ranking(), directors, d.budgetSnapshot(), decisions, d.projectTable(query), d.impact(), partners)
	return append(blocks, append(d.allocation(), risks, quickActions(d.fy), field, notes)...), nil
}

// overview is the year's work by month and the share of the country's
// approved allocations each month reached.
func (v VicePresident) overview(ctx context.Context, p auth.Principal, d *vpFigures, now time.Time) ([]*screensv1.PageBlock, error) {
	planned, completed, verified := make([]float64, 12), make([]float64, 12), make([]float64, 12)
	rows, err := v.DB.Query(ctx, acts+` SELECT EXTRACT(MONTH FROM planned_date)::int, count(*), count(*) FILTER (WHERE status = ANY($4)), count(*) FILTER (WHERE status = ANY($5))
 FROM acts WHERE planned_date >= $6 AND planned_date < $6::date + interval '1 year' GROUP BY 1`, d.args(completedWork, verifiedWork, allocations.Year(d.fy).Start)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var month, a, b, c int
		if err := rows.Scan(&month, &a, &b, &c); err != nil {
			return nil, err
		}
		i := (month + 2) % 12 // October is the first month of the year.
		planned[i], completed[i], verified[i] = float64(a), float64(b), float64(c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	reached, any := make([]float64, 12), false
	labels := make([]string, 12)
	for i := range 12 {
		start := allocations.Year(d.fy).Start.AddDate(0, i, 0)
		labels[i] = start.Format("Jan")
		contract, err := allocations.ReadWindow(ctx, v.DB, p, d.fy, allocations.Window{Start: start, End: start.AddDate(0, 1, -1), Part: true}, now)
		if err != nil {
			return nil, err
		}
		if contract.Pct != nil {
			reached[i], any = *contract.Pct, true
		}
	}
	chart := func(c *screensv1.PageChart) *screensv1.PageBlock {
		return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Chart{Chart: c}}
	}
	out := []*screensv1.PageBlock{chart(&screensv1.PageChart{Title: "Regional Performance Overview", Subtitle: "FY " + d.fy + ", activities by the month they were planned for",
		Categories: labels, AxisTitle: "Activities", Series: []*screensv1.PageSeries{{Name: "Planned", Values: planned}, {Name: "Completed", Values: completed}, {Name: "Verified", Values: verified}}})}
	if any {
		out = append(out, chart(&screensv1.PageChart{Title: "Monthly Verified Achievement %", Subtitle: "FY " + d.fy + ", share of the approved country allocations",
			Categories: labels, Max: 100, AxisTitle: "%", Series: []*screensv1.PageSeries{{Name: "Verified achievement %", Values: reached}}}))
	}
	return out, nil
}

func (v VicePresident) directorTable(ctx context.Context, d *vpFigures, query url.Values) (*screensv1.PageBlock, error) {
	var requests int
	if err := v.DB.QueryRow(ctx, `SELECT count(*) FROM weekly_fund_request WHERE status = 'submitted_to_cd'`).Scan(&requests); err != nil {
		return nil, err
	}
	table := pagedraw.Table("Country Directors Performance", "No active Country Directors.", "Country Director", "Country", "Target Ach.", "Completed",
		"Verified Rate", "SF ID", "Backlog", "Budget Util.", "Risk")
	reached := "Not configured"
	if d.overallSet {
		reached = percent(d.overall)
	}
	w := d.work
	risk, tone := d.directorRisk()
	for _, name := range d.directors {
		row := pagedraw.Row(name, d.country, reached, count(w.done), shareOf(w.verified, w.done), shareOf(w.recorded, w.done),
			count(w.done-w.recorded+w.awaitingIA+requests), budgetText(d.budgetUse), risk)
		row.Cells[8] = badge(risk, tone)
		table.Rows = append(table.Rows, row)
	}
	return pagedraw.Paged(table, query, "cds_page"), nil
}

func (d *vpFigures) budgetSnapshot() *screensv1.PageBlock {
	b := d.budgets
	metric := func(label, value, helper string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: value, Helper: helper}
	}
	return pagedraw.Strip("General Budget & Approval Snapshot",
		metric("Monthly Pending", compact(b.waitingTotal), fmt.Sprintf("%d budget(s)", b.waiting)),
		metric("Annual Pending", compact(b.annualTotal["submitted_to_rvp"]), fmt.Sprintf("%d submission(s)", b.annual["submitted_to_rvp"])),
		metric("Approved This FY", compact(b.approvedTotal), fmt.Sprintf("%d General Budget period(s)", b.approved)),
		metric("Total Regional Budget", compact(b.approvedTotal+b.annualTotal["approved_by_rvp"]), fmt.Sprintf("%d returned", b.returned)),
		metric("Annual budgets approved", count(b.annual["approved_by_rvp"]), fmt.Sprintf("%d pending · %d returned · %d not submitted or draft",
			b.annual["submitted_to_rvp"], b.annual["returned_by_rvp"], b.annual["draft"])))
}

func (d *vpFigures) projectTable(query url.Values) *screensv1.PageBlock {
	table := pagedraw.Table("Special Projects Performance", "No special projects in scope this financial year.", "Project", "Goal", "Intervention", "Budget",
		"Target Ach.", "Verified", "Impact (Annual)", "Recommendation")
	table.Subtitle = "Impact is measured on verified annual SSA only"
	for _, p := range d.projects {
		impact, tone := p.impact()
		if p.movement != nil {
			impact += fmt.Sprintf(" (%s pts)", strconv.FormatFloat(*p.movement, 'f', 1, 64))
		}
		row := pagedraw.Row(p.name+" · "+cmp.Or(p.code, "—"), p.goal(), cmp.Or(p.intervention, "—"), compact(p.budget), fmt.Sprintf("%d%%", p.done()), count(p.verified), impact, p.advice())
		row.Cells[0].Href = "/projects/" + url.PathEscape(p.id)
		row.Cells[6] = badge(impact, tone)
		desk.Act(row, desk.Button("Record decision", "/rvp/project/"+url.PathEscape(p.id)+"/decision", false))
		table.Rows = append(table.Rows, row)
	}
	return pagedraw.Paged(table, query, "projects_page")
}

func (d *vpFigures) impact() *screensv1.PageBlock {
	counts := map[string]int{}
	for _, p := range d.projects {
		label, _ := p.impact()
		counts[label]++
	}
	var pairs []string
	for _, label := range []string{greatImpact, positiveImpact, noImpact, negativeImpact, unmeasured} {
		if counts[label] > 0 {
			pairs = append(pairs, label, count(counts[label]))
		}
	}
	items := []*screensv1.PagePanelItem{pagedraw.Text("No project impact measurable yet: verified initial and follow-up annual SSA scores are required.", "")}
	if len(pairs) > 0 {
		items = []*screensv1.PagePanelItem{pagedraw.Facts(pairs...)}
	}
	return pagedraw.Card("Special Project Impact", "Official impact requires verified initial and follow-up annual SSA scores. No monthly SSA claims.", items...)
}

func (v VicePresident) partnerTable(ctx context.Context, d *vpFigures, query url.Values) (*screensv1.PageBlock, error) {
	list, err := partneroversight.PerformanceOf(ctx, v.DB, d.country, d.fy)
	if err != nil {
		return nil, err
	}
	table := pagedraw.Table("Partner & Stakeholder Growth", "No partner activity in scope.", "Organization", "Type", "Schools", "Verified", "Annual SSA change",
		"Strategic Value", "Recommendation")
	for _, p := range list {
		kind, value, moved := "Strategic Partner", "Watch", "—"
		if p.Schools > 0 {
			kind = "Implementing Partner"
		}
		if p.Movement != nil {
			moved = strconv.FormatFloat(*p.Movement, 'f', 1, 64) + " pts"
			switch {
			case *p.Movement > 0.5:
				value = "Strong"
			case *p.Movement > 0:
				value = "Moderate"
			}
		}
		table.Rows = append(table.Rows, pagedraw.Row(p.Name, kind, count(p.Schools), count(p.Checked), moved, value, p.Recommendation))
	}
	return pagedraw.Paged(table, query, "operations_partners_page"), nil
}

// allocation is where the year's costed work goes, against where the schools
// are.
func (d *vpFigures) allocation() []*screensv1.PageBlock {
	var total int64
	schools := 0
	for _, r := range d.regions {
		schools += r.schools
	}
	for _, c := range d.cost {
		total += c.amount
	}
	var items []*screensv1.PagePanelItem
	for _, c := range d.cost {
		part := int(math.RoundToEven(float64(c.amount) / float64(max(total, 1)) * 100))
		footprint := int(math.RoundToEven(float64(c.schools) / float64(max(schools, 1)) * 100))
		value := fmt.Sprintf("%s (%d%%)", compact(c.amount), part)
		switch {
		case part-footprint >= 15:
			value += " · over-funded vs footprint"
		case footprint-part >= 15:
			value += " · under-funded vs footprint"
		}
		items = append(items, meter(c.region, value, part, 100))
	}
	if len(items) == 0 {
		items = append(items, pagedraw.Text("No costed activity yet this financial year.", ""))
	}
	per := "—" // no school reached yet, so no cost for each
	if d.work.reached > 0 {
		per = compact(int64(math.RoundToEven(float64(total) / float64(d.work.reached))))
	}
	metric := func(label, value string) *screensv1.PageMetric {
		return &screensv1.PageMetric{Label: label, Value: value}
	}
	return []*screensv1.PageBlock{pagedraw.Card("Resource Allocation & Scaling",
		"Reallocation decisions never edit approved budgets silently. They need a formal amendment: a return and a new submission.", items...),
		pagedraw.Strip("Reach", metric("Schools Reached", count(d.work.reached)), metric("New This Month", count(d.work.thisMonth)),
			metric("Learners Impacted", commas(d.learners)), metric("Cost / School Reached", per))}
}

func (d *vpFigures) nextActions(openNotes int) *screensv1.PageBlock {
	s := func(n int) string {
		if n == 1 {
			return ""
		}
		return "s"
	}
	list := &screensv1.PageList{Title: "Recommended Next Actions", Empty: "Nothing pending. The region is current."}
	add := func(n int, urgent bool, label string) {
		if n == 0 {
			return
		}
		b := &screensv1.PageBadge{Text: "Medium", Tone: "info"}
		if urgent {
			b = &screensv1.PageBadge{Text: "High", Tone: "danger"}
		}
		list.Items = append(list.Items, &screensv1.PageListItem{Title: label, Badges: []*screensv1.PageBadge{b}})
	}
	n := d.budgets.waiting
	add(n, true, fmt.Sprintf("Approve %d pending monthly budget%s", n, s(n)))
	n = d.budgets.annual["submitted_to_rvp"]
	add(n, true, fmt.Sprintf("Review %d annual budget submission(s)", n))
	n = len(d.highRisk())
	add(n, true, fmt.Sprintf("Review %d high-risk region%s", n, s(n)))
	n = d.toReview()
	add(n, false, fmt.Sprintf("Evaluate %d special project%s", n, s(n)))
	add(openNotes, false, fmt.Sprintf("Follow up %d open strategy note%s", openNotes, s(openNotes)))
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}
}

func quickActions(fy string) *screensv1.PageBlock {
	return pagedraw.Card("Quick Executive Actions", "", pagedraw.Links("Review General Budget", "/country-budget?fy="+url.QueryEscape(fy),
		"Open Regional Report", "/reports", "Open the country map", "/country-map?fy="+url.QueryEscape(fy)))
}

func (v VicePresident) fieldSignals(ctx context.Context, p auth.Principal, now time.Time) (*screensv1.PageBlock, error) {
	s, _, err := debriefs.SignalsOf(ctx, v.DB, p, now)
	if err != nil {
		return nil, err
	}
	words := "Nothing escalated to you in this window. The region does not send routine reports here, by design."
	if s.TopChallenge != "" {
		words = fmt.Sprintf("Top challenge among these: %s (%d)", s.TopChallenge, s.TopChallengeCount)
	}
	return pagedraw.Card("Regional Field Intelligence", fmt.Sprintf("Escalated and critical, last %d days", debriefs.SignalDays),
		pagedraw.Facts("Critical Risk", count(s.Critical), "Escalated", count(s.Escalated)), pagedraw.Text(words, ""),
		pagedraw.Links("Open the escalated debriefs", "/debriefs?tab=escalated")), nil
}

func percent(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "%" }

// recordedShare is the share of done work with a Salesforce ID; all of it
// when nothing is done yet.
// budgetText is the share of the budget used, N/A while there is none.
func budgetText(used *int) string {
	if used == nil {
		return "N/A"
	}
	return strconv.Itoa(*used) + "%"
}

func recordedShare(have, done int) int {
	if done == 0 {
		return 100
	}
	return share(have, done)
}
