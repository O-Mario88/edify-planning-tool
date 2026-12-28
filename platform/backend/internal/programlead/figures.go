package programlead

import (
	"context"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The shares under which the region's pages already flag a team: under fair
// it needs attention, under low it is at risk.
const fair, low = 80.0, 50.0

func toneOf(v *float64) string {
	switch {
	case v == nil:
		return "neutral"
	case *v < low:
		return "danger"
	case *v < fair:
		return "warning"
	}
	return "success"
}

func shareCell(v *float64) *screensv1.PageCell {
	c := regional.Cell(regional.Percent(v))
	if v != nil && *v < fair {
		c.Tone = toneOf(v)
	}
	return c
}

// read is the page's figures: the reader's countries' records, looked at
// through the choices made.
func (v *view) read() (*tables, error) {
	if v.country != "" {
		v.sieve.Country = v.countries[0].ID
	}
	t, err := v.s.facts(v.ctx, idsOf(v.allowed), v.fy)
	if err != nil {
		return nil, err
	}
	if v.away == nil { // Else the page only names them.
		if v.away, err = v.s.others(v.ctx, v.countries, v.fy); err != nil {
			return nil, err
		}
	}
	return t, v.link()
}

// link reads which activities count toward the priority chosen, and who
// works in the department chosen.
func (v *view) link() error {
	set := func(what, sql, of string) (map[string]bool, error) {
		list, err := pairs(v.ctx, v.s.db, what, sql, of)
		out := map[string]bool{}
		for _, x := range list {
			out[x[0]] = true
		}
		return out, err
	}
	var err error
	if v.sieve.Priority != "" && v.sieve.linked == nil {
		if v.sieve.linked, err = set("reading a priority's activities", `SELECT DISTINCT l.activity_id, '' FROM hr_activity_priority_link l JOIN hr_milestone_allocation a ON a.id = l.allocation_id JOIN hr_priority_milestone m ON m.id = a.milestone_id WHERE m.priority_id = $1`, v.sieve.Priority); err != nil {
			return err
		}
	}
	if v.sieve.Department != "" && v.sieve.staff == nil {
		v.sieve.staff, err = set("reading a department's staff", `SELECT id, '' FROM staff_profile WHERE department = $1`, v.sieve.Department)
	}
	return err
}

// kpi is one of the six figures the dashboard leads with.
type kpi struct {
	key, label, about string
	value             func(*tally) *float64
	parts             func(*tally) (int, int)
}

var kpis = []kpi{
	{"priorities", "Priority achievement", "Verified achievement against approved targets", nil, nil},
	{"planning", "Planning coverage", "School visits planned against those the schools are due this year", (*tally).coverage, func(t *tally) (int, int) { return t.Covered, t.Demand }},
	{"execution", "Execution completion", "Activities done of those due by today", (*tally).completion, func(t *tally) (int, int) { return t.DueDone, t.Due }},
	{"core", "Core school coverage", "Core schools whose package is as far along as the year", func(t *tally) *float64 { return regional.ShareOf(t.OnPace, t.Core) }, func(t *tally) (int, int) { return t.OnPace, t.Core }},
	{"ssa", "SSA improvement", "Schools that improved, of those whose two years compare", func(t *tally) *float64 { return regional.ShareOf(t.Improved, t.Compared) }, func(t *tally) (int, int) { return t.Improved, t.Compared }},
	{"attention", "Schools requiring attention", "Schools with a declining or low SSA, no visit planned, late work or an incomplete package", nil, func(t *tally) (int, int) { return t.Attention, t.Schools }},
}

const figuresPage = Root + "/figures"

// achieved is a country's approved priorities and how far they are.
type achieved struct {
	allocations.Contract
	Holder string
}

// priorities are the countries' approved contracts: the Country Director's
// own, never worked out again here.
func (v *view) priorities() (map[string]achieved, error) {
	out := map[string]achieved{}
	for _, p := range v.countries {
		for _, a := range v.holdersOf(p.Region.ID, p.ID, orgstructure.CD) {
			c, err := v.s.region.ContractOf(v.ctx, a, v.fy)
			if err != nil {
				return nil, err
			}
			if len(c.Rows) > 0 {
				out[p.ID] = achieved{c, a.Name}
			}
			break
		}
	}
	for _, x := range v.away {
		if x.tally != nil && x.goals != nil {
			out[x.at.ID] = achieved{Contract: allocations.Contract{Pct: x.goals}}
		}
	}
	return out, nil
}

func (v *view) strip(all tally, goals map[string]achieved) *screensv1.PageBlock {
	list := []*regional.Metric{}
	for _, k := range kpis {
		m := regional.MetricOf(k.label, "", "", v.at(figuresPage+"/"+k.key))
		m.Note = k.about
		switch k.key {
		case "priorities":
			m.Value, m.Helper = regional.None, "No approved targets yet"
			if len(v.countries) == 1 {
				if c, ok := goals[v.countries[0].ID]; ok {
					m.Value, m.Helper, m.Tone = regional.Percent(c.Pct), "Verified against approved targets", toneOf(c.Pct)
				}
			} else if len(goals) > 0 {
				// Countries differ too much to average: how many are on track.
				n := 0
				for _, c := range goals {
					if c.Pct != nil && *c.Pct >= fair {
						n++
					}
				}
				m.Value, m.Helper = regional.Of(n, len(goals)), "countries at 80% or more of their targets"
			}
		case "attention":
			m.Value, m.Helper = regional.Count(all.Attention), "of "+regional.Plural(all.Schools, "school", "schools")
			if all.Attention > 0 {
				m.Tone = "warning"
			}
		default:
			share := k.value(&all)
			m.Value, m.Tone = regional.Percent(share), toneOf(share)
			n, of := k.parts(&all)
			m.Helper = regional.Of(n, of)
			switch k.key {
			case "planning":
				m.Helper += " visits due"
				if all.Demand == 0 {
					m.Helper = "No planning rule is set"
				} else if all.Unruled > 0 {
					m.Helper += "; a country without a rule is left out"
				}
			case "execution":
				m.Helper += " due"
			case "core":
				m.Helper += " core schools"
			case "ssa":
				m.Helper += " schools, average " + signed(all.change())
			}
			if share == nil {
				m.Tone = ""
			}
		}
		list = append(list, m)
	}
	return regional.Strip("", list...)
}

// status is a country's or a team's state, and why: at risk when a share is
// under half, attention when one is under 80% or its SSA fell.
func status(t *tally, goals *float64) (text, tone string, why []string) {
	worst := 0
	for _, x := range []struct {
		what  string
		value *float64
	}{{"Execution", t.completion()}, {"Planning", t.coverage()}, {"Priorities", goals}, {"Core package", regional.ShareOf(t.OnPace, t.Core)}} {
		if x.value == nil || *x.value >= fair {
			continue
		}
		why = append(why, x.what+" "+regional.Percent(x.value))
		if *x.value < low {
			worst = 2
		} else {
			worst = max(worst, 1)
		}
	}
	if c := t.change(); c != nil && *c < 0 {
		why = append(why, "SSA "+signed(c))
		worst = max(worst, 1)
	}
	if t.Expected == 0 && t.Assessed == 0 {
		return "No records yet", "neutral", nil
	}
	return [3]string{"On track", "Attention", "At risk"}[worst], [3]string{"success", "warning", "danger"}[worst], why
}

// lines are the two ways down from a country.
var lines = map[string]string{"country": "lead", "lead": "owner", "owner": "partner", "partner": "school", "sub_region": "district", "district": "cluster", "cluster": "school"}

func (v *view) countryTable(t *tables, goals map[string]achieved) *screensv1.PageBlock {
	_, rows := v.nations(t)
	of := map[string]*tally{}
	for _, x := range rows {
		of[x.Key] = x
	}
	out := []*screensv1.PageRow{}
	for _, p := range v.countries {
		x := of[p.ID]
		kept, apart := v.awayAt(p.ID)
		if apart && x == nil {
			out = append(out, v.gone(kept, 8))
			continue
		}
		if x == nil {
			x = &tally{Key: p.ID}
		}
		var pct *float64
		if g, ok := goals[p.ID]; ok {
			pct = g.Pct
		}
		state, tone, why := status(x, pct)
		row := regional.RowOf(regional.Link(p.Name, regional.Root+"/countries/"+strings.ToLower(p.Code)), regional.Cell(regional.Count(x.Schools)), shareCell(x.coverage()), shareCell(x.completion()), shareCell(pct),
			shareCell(regional.ShareOf(x.CoreComplete, x.CoreSet)), changeCell(x.change()), regional.Badge(state, tone))
		// A country's own row opens both ways down.
		row.Details = factsOf("Why", strings.Join(why, ", "), "Visits planned of those due", regional.Of(x.Covered, x.Demand), "Done of what fell due", regional.Of(x.DueDone, x.Due), "Core packages complete", regional.Of(x.CoreComplete, x.CoreSet), "Schools needing attention", regional.Count(x.Attention)).Facts
		if apart {
			// Its lists are in its own copy: here it has its totals.
			row.Details = append(row.Details, factsOf("Figures", kept.state(v.now)).Facts...)
			out = append(out, row)
			continue
		}
		link := func(text, by string) *screensv1.PagePanelItem {
			return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: text, Href: v.at(figuresPage+"/execution", "country", p.Code, "by", by)}}}}}
		}
		row.DetailBlocks = []*screensv1.PageBlock{panel("", "", link("By Program Lead, CCEO, partner and school", "lead"), link("By sub-region, district, cluster and school", "sub_region"))}
		if v.leads(p.ID) && tone != "success" && tone != "neutral" {
			desk.Act(row, v.raise("Follow up", subject{Kind: "country", ID: p.ID}, worstOf(x)))
		} else if v.leads(p.ID) {
			desk.Act(row, &screensv1.PageAction{Key: "button", Label: "Review", Enabled: true, Href: v.at(figuresPage+"/execution", "country", p.Code, "by", "lead")})
		}
		out = append(out, row)
	}
	b := regional.Table("Countries", "No country is in your region yet.", []*screensv1.PageColumn{regional.Col("Country"), regional.Num("Schools"), regional.Num("Planning"), regional.Num("Execution"), regional.Num("Priorities"), regional.Num("Core package"), regional.Num("SSA change"), regional.Col("Status")}, out)
	b.GetTable().Footnote = "At risk: a share under 50%. Attention: one under 80%, or a falling SSA. Figures as of " + t.at.In(zone).Format("15:04") + "."
	return b
}

func changeCell(v *float64) *screensv1.PageCell {
	c := regional.Cell(signed(v))
	if v != nil && *v < 0 {
		c.Tone = "danger"
	}
	return c
}

// worstOf is the gap to raise first for a country or a team.
func worstOf(t *tally) string {
	issue, least := "attention", fair
	for _, x := range []struct {
		key   string
		value *float64
	}{{"planning", t.coverage()}, {"execution", t.completion()}, {"package", regional.ShareOf(t.OnPace, t.Core)}} {
		if x.value != nil && *x.value < least {
			issue, least = x.key, *x.value
		}
	}
	if issue == "attention" && t.change() != nil && *t.change() < 0 {
		return "ssa"
	}
	return issue
}

// raise is the button that starts a follow-up from what the page shows.
func (v *view) raise(label string, x subject, issue string, more ...string) *screensv1.PageAction {
	q := url.Values{"about": {x.ref()}, "issue": {issue}, "from": {v.at(v.path, "by", v.query.Get("by"), "tab", v.tab)}, "fy": {v.fy}}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	return desk.Button(label, followPage+"/new?"+q.Encode(), false)
}

// aboutOf is the record a row of a grouping is about.
func aboutOf(by, key, country string) (subject, bool) {
	kind := map[string]string{"country": "country", "lead": "staff", "owner": "staff", "cluster": "cluster", "district": "district", "school": "school", "partner": "partner"}[by]
	if kind == "partner" {
		key += "@" + country
	}
	return subject{Kind: kind, ID: key}, kind != "" && key != ""
}

// figures is the table behind one of the six figures, read by any grouping,
// each row leading to the next one down.
func (v *view) figures(args []string) (*screensv1.GetPageResponse, error) {
	i := slices.IndexFunc(kpis, func(k kpi) bool { return len(args) == 1 && k.key == args[0] })
	if i < 0 {
		return nil, pagegate.ErrNotAvailable
	}
	k := kpis[i]
	t, err := v.read()
	if err != nil {
		return nil, err
	}
	h := v.header(k.label, k.about+".")
	h.BackLabel, h.BackHref = "Dashboard", v.at("/dashboard")
	h.Actions = append(h.Actions, v.export("by", v.query.Get("by")))
	if k.key == "priorities" {
		goals, err := v.priorities()
		if err != nil {
			return nil, err
		}
		return answer(h, append([]*screensv1.PageBlock{v.filters()}, append(v.goalTables(goals), v.goalsAway())...)...), nil
	}
	filters, err := v.allFilters(t)
	if err != nil {
		return nil, err
	}
	by := groupingOf(v.query.Get("by"))
	if len(v.allowed) == 1 && v.query.Get("by") == "" {
		by = groupingOf("lead")
	}
	if k.key == "attention" && v.query.Get("by") == "" {
		by = groupingOf("school")
	}
	all, rows := v.nations(t)
	if by.key != "country" {
		if all, rows = t.tallies(v.sieve, by); len(v.s.here(v.countries)) == 0 {
			return v.keptAway(), nil
		}
	}
	tabs := &screensv1.PageLinkTabs{Label: "Read by", Scrolls: true}
	for _, g := range groupings {
		if g.key == "partner" && k.key != "execution" {
			continue
		}
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: g.label, Href: v.at(v.path, "by", g.key), Active: g.key == by.key})
	}
	return answer(h, filters, &screensv1.PageBlock{Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}, v.figureTable(t, k.key, by, rows, all), v.apart(by.key == "country")), nil
}

func (v *view) nameIn(by keyed, x *tally) string {
	if by.key == "country" && x.Key != "" {
		return v.nameOf(x.Key)
	}
	return x.Name
}

// down is where a row leads: the same figure, one step further.
func (v *view) down(path string, by keyed, x *tally) string {
	next, ok := lines[by.key]
	if !ok || x.Key == "" {
		return ""
	}
	if _, apart := v.awayAt(x.Key); apart {
		return ""
	}
	more := []string{by.key, x.Key, "by", next}
	if by.key == "country" {
		at, _ := v.placeOf(x.Key)
		more[1] = at.Code
	}
	return v.at(path, append(more, "tab", v.tab)...)
}

func (v *view) figureTable(t *tables, key string, by keyed, rows []*tally, all tally) *screensv1.PageBlock {
	if key == "attention" {
		rows = slices.DeleteFunc(rows, func(x *tally) bool { return x.Attention == 0 })
		slices.SortStableFunc(rows, func(a, b *tally) int { return b.Attention - a.Attention })
	}
	columns := []*screensv1.PageColumn{regional.Col(by.label)}
	if by.key == "school" {
		columns = append(columns, regional.Col("School ID"), regional.Col("Country"), regional.Col("CCEO"))
	}
	type column struct {
		head string
		of   func(*tally) *screensv1.PageCell
	}
	n := func(head string, of func(*tally) int) column {
		return column{head, func(x *tally) *screensv1.PageCell { return regional.Cell(regional.Count(of(x))) }}
	}
	p := func(head string, of func(*tally) *float64) column {
		return column{head, func(x *tally) *screensv1.PageCell { return shareCell(of(x)) }}
	}
	d := func(head string, of func(*tally) *float64) column {
		return column{head, func(x *tally) *screensv1.PageCell { return regional.Cell(regional.Decimal(of(x))) }}
	}
	schools := n("Schools", func(x *tally) int { return x.Schools })
	lists := map[string][]column{
		"planning": {schools, n("Visits due", func(x *tally) int { return x.Demand }), n("Planned", func(x *tally) int { return x.Covered }), n("Without a visit", func(x *tally) int { return x.Schools - x.WithVisit }), p("Coverage", (*tally).coverage)},
		"execution": {n("Expected", func(x *tally) int { return x.Expected }), n("Scheduled", func(x *tally) int { return x.Scheduled }), n("Due", func(x *tally) int { return x.Due }), n("Completed", func(x *tally) int { return x.DueDone }), n("Verified", func(x *tally) int { return x.Verified }),
			n("Overdue", func(x *tally) int { return x.Overdue }), p("On time", (*tally).punctual), p("Completion", (*tally).completion)},
		"core": {n("Core schools", func(x *tally) int { return x.Core }), n("Package set", func(x *tally) int { return x.CoreSet }), n("On pace", func(x *tally) int { return x.OnPace }), n("Complete", func(x *tally) int { return x.CoreComplete }), p("Coverage", func(x *tally) *float64 { return regional.ShareOf(x.OnPace, x.Core) })},
		"ssa": {n("Eligible", func(x *tally) int { return x.Schools }), n("Assessed", func(x *tally) int { return x.Assessed }), n("Compared", func(x *tally) int { return x.Compared }), d("Previous", (*tally).earlier), d("Current", (*tally).later), {"Change", func(x *tally) *screensv1.PageCell { return changeCell(x.change()) }},
			n("Improving", func(x *tally) int { return x.Improved }), n("Declining", func(x *tally) int { return x.Declined })},
		"attention": {schools, n("Need attention", func(x *tally) int { return x.Attention }), n("Overdue", func(x *tally) int { return x.Overdue })},
	}
	list := lists[key]
	for _, c := range list {
		columns = append(columns, regional.Num(c.head))
	}
	if by.key == "school" && key == "attention" {
		columns = append(columns, regional.Col("Why"))
	}
	out := []*screensv1.PageRow{}
	issue := map[string]string{"planning": "planning", "execution": "execution", "core": "package", "ssa": "ssa", "attention": "attention"}[key]
	draw := func(i int) *screensv1.PageRow {
		if i >= len(rows) {
			return out[i-len(rows)]
		}
		x := rows[i]
		s := t.byID[x.Key]
		name := regional.Cell(regional.OrNone(v.nameIn(by, x)))
		if by.key == "school" && s != nil {
			name = regional.Link(s.Name, recordPage("school", s.ID))
		} else if to := v.down(v.path, by, x); to != "" {
			name = regional.Link(v.nameIn(by, x), to)
		}
		row := regional.RowOf(name)
		if by.key == "school" {
			row.Cells = append(row.Cells, regional.Cell(s.Code), regional.Cell(v.nameOf(s.Country)), regional.Cell(regional.OrNone(s.OwnerName)))
		}
		for _, c := range list {
			row.Cells = append(row.Cells, c.of(x))
		}
		if by.key == "school" && key == "attention" {
			row.Cells = append(row.Cells, regional.Cell(strings.Join(s.gaps(), ", ")))
		}
		country := v.countryOf(t, by, x)
		if about, ok := aboutOf(by.key, x.Key, country); ok && v.leads(country) {
			desk.Act(row, v.raise("Follow up", about, issue))
		}
		return row
	}
	if by.key == "country" {
		for _, x := range v.away {
			if x.tally == nil || !v.sieve.whole() {
				out = append(out, v.gone(x, len(columns)))
			}
		}
	}
	b := regional.PagedBy("By "+by.one, "Nothing here for these choices.", columns, len(rows)+len(out), draw, v.query, "figures_page")
	total := []string{}
	for _, c := range list {
		total = append(total, c.head+" "+c.of(&all).Text)
	}
	b.GetTable().Footnote = "In all: " + strings.Join(total, ", ") + "."
	return b
}

// countryOf is the country a row belongs to.
func (v *view) countryOf(t *tables, by keyed, x *tally) string {
	if by.key == "country" {
		return x.Key
	}
	if s := t.byID[x.Key]; by.key == "school" && s != nil {
		return s.Country
	}
	if v.country != "" || len(v.countries) == 1 {
		return v.countries[0].ID
	}
	for _, s := range t.schools {
		if by.ofSchool != nil {
			if id, _ := by.ofSchool(t, s); id == x.Key {
				return s.Country
			}
		}
	}
	for _, a := range t.work {
		if id, _ := by.ofWork(t, a); id == x.Key {
			return a.Country
		}
	}
	return ""
}

func ratText(r *big.Rat) string {
	if r == nil {
		return regional.None
	}
	f, _ := r.Float64()
	if r.IsInt() {
		return regional.Big(int64(f))
	}
	return regional.Decimal(&f)
}

// goalTables are each country's approved priorities, a table to a country:
// their targets are never added together.
func (v *view) goalTables(goals map[string]achieved) []*screensv1.PageBlock {
	out := []*screensv1.PageBlock{}
	for _, p := range v.countries {
		if _, apart := v.awayAt(p.ID); apart {
			continue
		}
		g := goals[p.ID]
		rows := []*screensv1.PageRow{}
		for _, x := range g.Rows {
			rows = append(rows, regional.RowOf(regional.Cell(x.Priority), regional.Cell(x.Title), regional.Cell(ratText(x.Target)), regional.Cell(ratText(x.Actual)), regional.Cell(x.Unit), shareCell(x.Pct)))
		}
		b := regional.Paged(p.Name, "No approved targets for this year yet.", []*screensv1.PageColumn{regional.Col("Priority"), regional.Col("Milestone"), regional.Num("Target"), regional.Num("Achieved"), regional.Col("Unit"), regional.Num("Achievement")}, rows, v.query, "goals_"+strings.ToLower(p.Code)+"_page")
		if g.Pct != nil {
			b.GetTable().Subtitle = "Overall " + regional.Percent(g.Pct)
		}
		if v.leads(p.ID) {
			b.GetTable().HeaderLink = &screensv1.PageLink{Text: "Follow up", Href: v.raise("", subject{Kind: "country", ID: p.ID}, "priority").Href, Drawer: true}
		}
		out = append(out, b)
	}
	return out
}

// allFilters are the dashboard's choices. Those under More are folded away.
func (v *view) allFilters(t *tables) (*screensv1.PageBlock, error) {
	b := v.filters()
	f := b.GetFilters()
	if by := v.query.Get("by"); by != "" {
		if f.Hidden == nil {
			f.Hidden = map[string]string{}
		}
		f.Hidden["by"] = by
	}
	add := func(more bool, name, label, all string, options desk.Choices) {
		x := pick(name, label, all, v.query.Get(name), options)
		x.More = more
		f.Filters = append(f.Filters, x)
	}
	quarters, months, weeks, ends := desk.Choices{}, desk.Choices{}, desk.Choices{}, desk.Choices{}
	starts, last := regional.YearDays(v.fy)
	for i := range 4 {
		a, z := regional.QuarterDays(v.fy, i+1)
		quarters = append(quarters, [2]string{"Q" + whole(i+1), "Q" + whole(i+1) + " (" + a.Format("Jan") + " to " + z.Format("Jan") + ")"})
	}
	for d := starts; !d.After(last); d = d.AddDate(0, 1, 0) {
		months = append(months, [2]string{whole(int(d.Month())), d.Format("January 2006")})
	}
	for d := starts.AddDate(0, 0, -(int(starts.Weekday())+6)%7); !d.After(last); d = d.AddDate(0, 0, 7) {
		end := d.AddDate(0, 0, 6)
		weeks = append(weeks, [2]string{d.Format(time.DateOnly), d.Format("2 Jan 2006") + " to " + end.Format("2 Jan")})
		ends = append(ends, [2]string{end.Format(time.DateOnly), end.Format("2 Jan 2006")})
	}
	add(false, "quarter", "Quarter", "Whole year", quarters)
	add(false, "month", "Month", "Every month", months)
	// The rest are what the records hold under what is already chosen.
	seen := func(name string, of func(*school) (string, string), without func(*sieve)) desk.Choices {
		g := *v.sieve
		without(&g)
		key := name + "/" + g.key()
		t.counting.Lock()
		out, ok := t.choices[key]
		t.counting.Unlock()
		if ok {
			return out
		}
		at := map[string]bool{}
		for _, s := range t.schools {
			if id, name := of(s); id != "" && !at[id] && g.admits(s) {
				at[id] = true
				out = append(out, [2]string{id, name})
			}
		}
		slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[1], b[1]) })
		t.counting.Lock()
		defer t.counting.Unlock()
		if t.choices == nil {
			t.choices = map[string]desk.Choices{}
		}
		if len(t.choices) < most {
			t.choices[key] = out
		}
		return out
	}
	add(true, "sub_region", "Sub-region", "Every sub-region", seen("sub_region", func(s *school) (string, string) { return s.SubRegionID, s.SubRegion }, func(g *sieve) { g.SubRegion, g.District, g.Cluster = "", "", "" }))
	add(true, "district", "District", "Every district", seen("district", func(s *school) (string, string) { return s.DistrictID, s.District }, func(g *sieve) { g.District, g.Cluster = "", "" }))
	add(true, "lead", "Program Lead", "Every Program Lead", seen("lead", func(s *school) (string, string) { return s.Lead, s.LeadName }, func(g *sieve) { g.Lead, g.Owner = "", "" }))
	add(true, "owner", "CCEO", "Every CCEO", seen("owner", func(s *school) (string, string) { return s.Owner, s.OwnerName }, func(g *sieve) { g.Owner = "" }))
	add(true, "cluster", "Cluster", "Every cluster", seen("cluster", func(s *school) (string, string) { return s.Cluster, s.Group }, func(g *sieve) { g.Cluster = "" }))
	add(true, "kind", "School category", "Every category", seen("kind", func(s *school) (string, string) { return s.Kind, desk.Upper1(s.Kind) }, func(g *sieve) { g.Kind = "" }))
	add(true, "week", "Week", "Every week", weeks)
	add(true, "from", "From", "From the start", weeks)
	add(true, "to", "To", "To the end", ends)
	for _, x := range []struct{ name, label, all, sql string }{
		{"department", "Program department", "Every department", `SELECT DISTINCT department, department FROM staff_profile WHERE deleted_at IS NULL AND COALESCE(department, '') <> '' ORDER BY 1`},
		{"intervention", "Intervention", "Every intervention", `SELECT DISTINCT intervention, intervention FROM ssa_score ORDER BY 1`},
		{"priority", "Priority", "Every priority", `SELECT id, title FROM hr_strategic_priority WHERE fy = '` + v.fy + `' AND status = 'published' ORDER BY sequence, title, id`},
		{"course", "Training", "Every training", `SELECT id, display_name FROM activity_catalogue_item WHERE is_training_course ORDER BY 2, 1`},
		{"project", "Project", "Every project", `SELECT id, name FROM project WHERE deleted_at IS NULL ORDER BY 2, 1`},
		{"partner", "Partner", "Every partner", `SELECT id, name FROM partner WHERE deleted_at IS NULL ORDER BY 2, 1`},
	} {
		list, err := pairs(v.ctx, v.s.db, "reading the choices", x.sql)
		if err != nil {
			return nil, err
		}
		if x.name == "intervention" {
			for i := range list {
				list[i][1] = words1(list[i][1])
			}
		}
		add(true, x.name, x.label, x.all, list)
	}
	return b, nil
}

// Overview is the Regional Program Lead's part of their dashboard; ok is
// false for a reader who holds no such position, whose dashboard stays as it
// is.
func (s *Service) Overview(ctx context.Context, p auth.Principal, query url.Values) (blocks []*screensv1.PageBlock, ok bool, err error) {
	v, err := s.view(ctx, p, page{reads: (*reader).leads, totals: true}, "/dashboard", query)
	if err == pagegate.ErrNotAvailable {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	t, err := v.read()
	if err != nil {
		return nil, false, err
	}
	filters, err := v.allFilters(t)
	if err != nil {
		return nil, false, err
	}
	goals, err := v.priorities()
	if err != nil {
		return nil, false, err
	}
	if view := query.Get("view"); view != "" {
		if filters.GetFilters().Hidden == nil {
			filters.GetFilters().Hidden = map[string]string{}
		}
		filters.GetFilters().Hidden["view"] = view
	}
	if query.Get("view") == "analysis" {
		blocks, err = v.analysis(t, goals)
		return append([]*screensv1.PageBlock{filters}, blocks...), true, err
	}
	all, _ := v.nations(t)
	today, err := v.waiting(t)
	if err != nil {
		return nil, false, err
	}
	advice, err := v.adviceNow()
	if err != nil {
		return nil, false, err
	}
	return []*screensv1.PageBlock{filters, v.strip(all, goals), today, v.countryTable(t, goals), v.apart(true), advice}, true, nil
}

// waiting is what stands before the reader for the reader now, worst first.
func (v *view) waiting(t *tables) (*screensv1.PageBlock, error) {
	list, err := v.follows(v.ctx, `f.root_id IS NULL AND f.country_id::text = ANY($1) AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.status = 'submitted' DESC, x.due_date, x.id LIMIT 200`, idsOf(v.countries))
	if err != nil {
		return nil, err
	}
	out := &screensv1.PageList{Title: "Needs your attention today"}
	add := func(tone, title, line, action, href string) {
		out.Items = append(out.Items, &screensv1.PageListItem{Title: title, Lines: []string{line}, Tone: tone, Actions: []*screensv1.PageAction{{Key: "button", Label: action, Enabled: true, Href: href}}})
	}
	var answered, late int
	for _, f := range list {
		if f.Status == "submitted" {
			answered++
		} else if f.late() {
			late++
		}
	}
	if answered > 0 {
		add("alert", regional.Plural(answered, "response waits", "responses wait")+" for your decision", "Close it, return it or escalate it.", "Open", v.at(followPage, "state", "submitted"))
	}
	if late > 0 {
		add("alert", regional.Plural(late, "follow-up is", "follow-ups are")+" overdue", "The country has not answered by the due date.", "Open", v.at(followPage, "state", "overdue"))
	}
	_, rows := v.nations(t)
	for _, x := range rows {
		if n := x.Schools - x.WithVisit; n > 0 && x.Key != "" {
			at, _ := v.placeOf(x.Key)
			if _, apart := v.awayAt(x.Key); apart {
				add("caution", regional.Plural(n, "school has", "schools have")+" no visit planned in "+at.Name, "Of "+regional.Count(x.Schools)+" schools.", "See the totals", v.at(figuresPage+"/planning", "country", at.Code, "by", "country"))
				continue
			}
			add("caution", regional.Plural(n, "school has", "schools have")+" no visit planned in "+at.Name, "Of "+regional.Count(x.Schools)+" schools.", "See the schools", v.at(figuresPage+"/planning", "country", at.Code, "by", "lead"))
		}
	}
	out.Count = whole(len(out.Items))
	if len(out.Items) == 0 {
		return nil, nil
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: out}}, nil
}

// export is the button that saves the page's tables as a workbook.
func (v *view) export(more ...string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "button", Label: "Export to Excel", Enabled: true, Download: true, Href: v.at(v.path+"/export", more...)}
}
