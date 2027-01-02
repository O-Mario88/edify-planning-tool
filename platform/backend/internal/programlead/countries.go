package programlead

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

const countriesPage = Root + "/countries"

// countryTabs are what one country's page is read by. A page of the table of
// all of them has none.
var countryTabs = [][2]string{{"planning", "Planning"}, {"delivery", "Delivery"}, {"priorities", "Priorities"}, {"team", "Team"}}

// countryPages are the table of countries, and one page for each.
func (v *view) countryPages(args []string) (*screensv1.GetPageResponse, error) {
	switch len(args) {
	case 0:
		t, err := v.read()
		if err != nil {
			return nil, err
		}
		goals, err := v.priorities()
		if err != nil {
			return nil, err
		}
		h := v.header("Countries", "The region in total, then each country. Open one for its planning, delivery, priorities and team.")
		all, _ := v.nations(t)
		h.Actions = append(h.Actions, opens("Compare over the year", "/dashboard?view=analysis"))
		return answer(h, v.filters(), v.strip(all, goals), v.regionTable(t), v.countryTable(t, goals), v.apart(true)), nil
	case 1:
		i := slices.IndexFunc(v.allowed, func(p place) bool { return strings.EqualFold(p.Code, args[0]) })
		if i < 0 {
			return nil, pagegate.ErrNotAvailable
		}
		if to := v.query.Get("country"); to != "" {
			// Another country chosen on this one's page, or all of them.
			switch {
			case to == everyCountry:
				return &screensv1.GetPageResponse{Redirect: v.at(countriesPage, "country", "")}, nil
			case !strings.EqualFold(to, args[0]):
				return &screensv1.GetPageResponse{Redirect: v.at(countriesPage+"/"+strings.ToLower(to), "country", "", "tab", v.query.Get("tab"))}, nil
			}
		}
		v.country, v.countries = v.allowed[i].Code, v.allowed[i:i+1]
		v.sieve.Country = v.allowed[i].ID
		return v.oneCountry(v.allowed[i])
	}
	return nil, pagegate.ErrNotAvailable
}

// regionTable is the region's countries side by side, and their total. A
// country that sent nothing is named without figures and is in no total.
func (v *view) regionTable(t *tables) *screensv1.PageBlock {
	all, rows := v.nations(t)
	columns := []*screensv1.PageColumn{regional.Col("Country")}
	figures := []struct {
		head string
		of   func(*tally) int
	}{
		{"Schools", func(x *tally) int { return x.Schools }}, {"Core Schools", func(x *tally) int { return x.Core }},
		{"Visits Due", func(x *tally) int { return x.Demand }}, {"Visits Planned", func(x *tally) int { return x.Covered }}, {"Schools Without a Visit", func(x *tally) int { return x.NoVisit }},
		{"Work Due", func(x *tally) int { return x.Due }}, {"Work Done", func(x *tally) int { return x.DueDone }}, {"Late", func(x *tally) int { return x.Overdue }},
		{"Schools Assessed", func(x *tally) int { return x.Assessed }}, {"SSA Improved", func(x *tally) int { return x.Improved }},
	}
	for _, f := range figures {
		columns = append(columns, regional.Num(f.head))
	}
	line := func(first *screensv1.PageCell, x *tally) *screensv1.PageRow {
		row := regional.RowOf(first)
		for _, f := range figures {
			row.Cells = append(row.Cells, regional.Cell(regional.Count(f.of(x))))
		}
		return row
	}
	out, counted := []*screensv1.PageRow{}, 0
	for _, p := range v.countries {
		at := regional.Link(p.Name, v.at(countriesPage+"/"+strings.ToLower(p.Code), "country", ""))
		i := slices.IndexFunc(rows, func(x *tally) bool { return x.Key == p.ID })
		if _, apart := v.awayAt(p.ID); i < 0 && apart {
			row := regional.RowOf(at)
			for range figures {
				row.Cells = append(row.Cells, regional.Cell(regional.None))
			}
			out = append(out, row)
			continue
		}
		counted++
		x := &tally{Key: p.ID}
		if i >= 0 {
			x = rows[i]
		}
		out = append(out, line(at, x))
	}
	if len(v.countries) > 1 {
		name := "All countries"
		if counted < len(v.countries) {
			name = regional.Of(counted, len(v.countries)) + " countries"
		}
		total := line(regional.Cell(name), &all)
		for _, c := range total.Cells {
			c.Strong = true
		}
		out = append(out, total)
	}
	b := regional.Table("The region in numbers", "", columns, out)
	b.GetTable().Subtitle = "FY" + v.fy
	return b
}

func (v *view) oneCountry(p place) (*screensv1.GetPageResponse, error) {
	t, err := v.read()
	if err != nil {
		return nil, err
	}
	goals, err := v.priorities()
	if err != nil {
		return nil, err
	}
	pick := v.filters()
	for _, f := range pick.GetFilters().Filters {
		if f.Name == "country" {
			f.Options[0].Value = everyCountry
		}
	}
	if tab := v.query.Get("tab"); tab != "" {
		pick.GetFilters().Hidden = map[string]string{"tab": tab}
	}
	kept, apart := v.awayAt(p.ID)
	director := map[bool]string{true: "Its Country Director is in its own copy of Edify", false: "No Country Director is in post"}[apart]
	for _, a := range v.holdersOf(p.Region.ID, p.ID, orgstructure.CD) {
		director = "Country Director: " + a.Name
		break
	}
	h := v.header(p.Name, director+".")
	h.BackLabel, h.BackHref = "Countries", v.at(countriesPage, "country", "")
	var x *tally
	for _, one := range v.tallyOf(t, p.ID) {
		x = one
	}
	if v.leads(p.ID) {
		issue := "attention"
		if x != nil {
			issue = worstOf(x)
		}
		h.Actions = append(h.Actions, v.raise("Follow up", subject{Kind: "country", ID: p.ID}, issue))
	}
	if v.covers(p.ID) {
		h.Actions = append(h.Actions, v.callWith(p, x, goals[p.ID].Pct))
	}
	if apart && x == nil {
		return answer(h, pick, panel(kept.missed, "", words(p.Name+" keeps its records in its own copy of Edify. "+kept.state(v.now)+", so nothing can be said about it yet. It is not zero."))), nil
	}
	if x == nil {
		x = &tally{Key: p.ID}
	}
	state, tone, _ := status(x, goals[p.ID].Pct)
	h.Badges = append(h.Badges, &screensv1.PageBadge{Text: state, Tone: tone})
	strip := v.strip(*x, goals)
	if apart {
		return answer(h, pick, strip, v.countrySums(p, x, goals[p.ID]), panel("Where the lists are", "", words(kept.state(v.now)+". Its schools, people and activities are in its own copy of Edify: sign in there and choose "+p.Name+" to read them."))), nil
	}
	tab := v.query.Get("tab")
	if !slices.ContainsFunc(countryTabs, func(t [2]string) bool { return t[0] == tab }) {
		tab = countryTabs[0][0]
	}
	tabs := &screensv1.PageLinkTabs{Label: p.Name}
	for _, one := range countryTabs {
		tabs.Tabs = append(tabs.Tabs, &screensv1.PageLinkTab{Label: one[1], Href: v.at(v.path, "tab", one[0], "country", ""), Active: one[0] == tab})
	}
	blocks := []*screensv1.PageBlock{pick, strip, {Kind: &screensv1.PageBlock_LinkTabs{LinkTabs: tabs}}}
	lead := groupingOf("lead")
	// A row of these tables opens the full list, where it can be read on by
	// person, place and school.
	table := func(key, title string) *screensv1.PageBlock {
		was := v.path
		v.path = figuresPage + "/" + key
		defer func() { v.path = was }()
		all, rows := t.tallies(v.sieve, lead)
		b := v.figureTable(t, key, lead, rows, all)
		b.GetTable().Title = title
		return b
	}
	switch tab {
	case "planning":
		blocks = append(blocks, v.gapBlock(t, "planning"), table("planning", "Visits planned, by Program Lead"))
	case "delivery":
		blocks = append(blocks, v.gapBlock(t, "execution"), table("execution", "Work done, by Program Lead"), table("core", "Core schools, by Program Lead"), v.trend(t))
	case "priorities":
		blocks = append(blocks, v.goalTables(goals)...)
		blocks = append(blocks, v.gapBlock(t, "priorities"))
	case "team":
		team, err := v.teamTable(t, p)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, team)
	}
	return answer(h, blocks...), nil
}

// tallyOf is a country's own tally, when it has one.
func (v *view) tallyOf(t *tables, id string) []*tally {
	_, rows := v.nations(t)
	return slices.DeleteFunc(slices.Clone(rows), func(x *tally) bool { return x.Key != id })
}

// countrySums are the totals a country kept elsewhere sent, in words a
// reader can check against its own pages.
func (v *view) countrySums(p place, x *tally, g achieved) *screensv1.PageBlock {
	return factBlock("Schools", regional.Count(x.Schools), "Core schools", regional.Count(x.Core), "Visits planned of those due", regional.Of(x.Covered, x.Demand), "Schools with no visit planned", regional.Count(x.NoVisit), "Activities done of those due", regional.Of(x.DueDone, x.Due), "Activities past their day", regional.Count(x.Overdue),
		"Core schools on pace", regional.Of(x.OnPace, x.Core), "Schools assessed this year", regional.Count(x.Assessed), "Schools whose SSA improved", regional.Of(x.Improved, x.Compared), "Priorities", map[bool]string{true: "No targets sent", false: regional.Percent(g.Pct)}[g.Pct == nil])
}

// teamTable is a country's Program Leads: how their teams stand and when each
// was last coached, those who need it most first.
func (v *view) teamTable(t *tables, p place) (*screensv1.PageBlock, error) {
	staff, err := v.people(v.ctx, p.ID, roleLead)
	if err != nil {
		return nil, err
	}
	type session struct {
		User string
		Last *time.Time
		Next *time.Time
	}
	held, err := collect[session](v.ctx, v.s.db, "reading the coaching", `SELECT w.user_id, max(s.held_on), min(g.next_on) FILTER (WHERE g.status = 'active') FROM program_lead.coaching g JOIN program_lead.coaching_person w ON w.coaching_id = g.id LEFT JOIN program_lead.coaching_session s ON s.coaching_id = g.id WHERE g.coach_id = $1 AND w.country_id::text = $2 GROUP BY 1`, v.p.UserID, p.ID)
	if err != nil {
		return nil, err
	}
	_, rows := t.tallies(v.sieve, groupingOf("lead"))
	type line struct {
		x    *tally
		cell *screensv1.PageRow
	}
	list := []line{}
	for _, s := range staff {
		x := &tally{}
		if i := slices.IndexFunc(rows, func(r *tally) bool { return r.Key == s.Staff }); i >= 0 {
			x = rows[i]
		}
		last, next := "Not yet", regional.None
		if i := slices.IndexFunc(held, func(h session) bool { return h.User == s.User }); i >= 0 {
			if held[i].Last != nil {
				last = dayWords(*held[i].Last)
			}
			next = regional.When(held[i].Next)
		}
		row := regional.RowOf(regional.Link(s.Name, recordPage("staff", s.Staff)), regional.Cell(regional.Count(x.Schools)), shareCell(x.coverage()), shareCell(x.completion()), regional.Cell(regional.Count(x.Overdue)), regional.Cell(last), regional.Cell(next))
		if v.leads(p.ID) {
			desk.Act(row, desk.Button("Schedule coaching", schedulePage+"?group=leads&activity="+orgstructure.LeadershipCoaching+"&country="+p.ID+"&person="+s.User, false), v.raise("Follow up", subject{Kind: "staff", ID: s.Staff}, worstOf(x)))
		}
		list = append(list, line{x, row})
	}
	slices.SortStableFunc(list, func(a, b line) int {
		share := func(x *tally) float64 {
			if c := x.completion(); c != nil {
				return *c
			}
			return 101
		}
		return int(share(a.x)*10) - int(share(b.x)*10)
	})
	out := []*screensv1.PageRow{}
	for _, l := range list {
		out = append(out, l.cell)
	}
	b := regional.Table("Program Leads", "No Program Lead works here yet.", []*screensv1.PageColumn{regional.Col("Program Lead"), regional.Num("Schools"), regional.Num("Planning"), regional.Num("Done"), regional.Num("Overdue"), regional.Col("Last coaching"), regional.Col("Next session")}, out)
	b.GetTable().Footnote = "The team whose due work is furthest behind comes first. Program Leads coach the CCEOs."
	return b, nil
}
