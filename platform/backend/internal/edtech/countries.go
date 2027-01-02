package edtech

import (
	"cmp"
	"slices"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The countries side by side, each with the figures it holds or sent. What
// schools have reached is counted stage by stage and not as a chain: a school
// may have devices and no training, or training and no devices.

const (
	countriesPage = Root + "/countries"
	schoolsPage   = Root + "/schools"
	schedulePage  = regional.Root + "/meetings/plan"
)

func big(n int64) string { return regional.Big(n) }

func share(n, total int64) string { return regional.Of(int(n), int(total)) }

func (v *view) countriesPage(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Countries", "What each country's schools have reached in technology, and what holds them back.")
	list, err := v.nations()
	if err != nil {
		return nil, err
	}
	all := together(list)
	blocks := []*screensv1.PageBlock{v.filters(), v.six(all), v.stageTable(list, all), v.gapTable(list)}
	if s := absent(list); s != "" {
		blocks = append(blocks, panel("", "", words(s)))
	}
	h.Actions = append(h.Actions, v.download("countries"))
	return answer(h, blocks...), nil
}

// six are the figures the Home and the Countries page open with.
func (v *view) six(x *frontdoor.EdTech) *screensv1.PageBlock {
	return regional.Strip("", sixOf(x, v.fy, v.at)...)
}

func sixOf(x *frontdoor.EdTech, fy string, at func(path string, more ...string) string) []*regional.Metric {
	checked := "None checked in six months"
	if x.UnitsChecked > 0 {
		checked = "Of " + regional.Plural(int(x.UnitsChecked), "device", "devices") + " checked in six months"
	}
	if x.Units > x.UnitsChecked {
		checked += ". " + big(x.Units-x.UnitsChecked) + " not checked"
	}
	// The four in view each fit one line under their name, so the tiles are one
	// height; what a figure counts is in its note.
	core := regional.MetricOf("Core fully supported", share(x.CoreFull, x.CoreAssigned), "Of those assigned", at(schoolsPage, "tab", "core"))
	core.Note = "Core schools assessed, trained, observed and with a maintenance plan"
	use := regional.MetricOf("Schools using technology", share(x.Using, x.Equipped), "Of those with devices", at(schoolsPage, "tab", "training"))
	use.Note = strconv.Itoa(regional.InUseHours) + " hours a week or more"
	return []*regional.Metric{
		regional.MetricOf("Assigned schools reached", share(x.AssignedReached, x.Assigned), "In FY"+fy, at(schoolsPage)),
		core,
		regional.MetricOf("Training attendances", big(x.Attendances), "At "+regional.Plural(int(x.Trained), "school", "schools")+", FY"+fy, at(schoolsPage, "tab", "training")),
		use,
		regional.MetricOf("Devices working", big(x.UnitsWorking), checked, at(schoolsPage, "tab", "kit")),
		regional.MetricOf("Learners who could benefit", big(x.UsingLearners), "Enrolled at the schools using technology", at(schoolsPage, "tab", "training")),
	}
}

func (v *view) stageTable(list []nation, all *frontdoor.EdTech) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	line := func(name *screensv1.PageCell, x *frontdoor.EdTech, behindOn, standing string) {
		cells := []*screensv1.PageCell{name}
		if x == nil {
			for range 10 {
				cells = append(cells, regional.Cell(regional.None))
			}
		} else {
			for _, s := range []string{big(x.Open), big(x.Assigned), big(x.Assessed), big(x.Equipped), big(x.EverTrained), big(x.Seen), big(x.Using), big(x.Sustained), share(x.CoreFull, x.CoreAssigned), share(x.CoreUsing, x.CoreAssigned)} {
				cells = append(cells, regional.Cell(s))
			}
		}
		rows = append(rows, regional.RowOf(append(cells, regional.Cell(behindOn), regional.Cell(standing))...))
	}
	for _, n := range list {
		behindOn := regional.None
		if n.Figures != nil {
			behindOn = cmp.Or(join(behind(n.Figures)), "Nothing")
		}
		line(regional.Link(n.Name, v.at(schoolsPage, "country", n.Code)), n.Figures, behindOn, n.Standing)
	}
	if len(list) > 1 {
		line(&screensv1.PageCell{Text: "All countries", Strong: true}, all, regional.None, regional.None)
	}
	t := regional.Table("What schools have reached", "No country to show.", cols("Country", "#Open schools", "#Assigned", "#Assessed", "#With devices", "#Trained", "#Observed", "#Using it", "#Sustained", "#Core with the full minimum", "#Core using it", "Behind on", "Figures"), rows)
	t.GetTable().Footnote = "Every column after Assigned counts only the schools CCEOs and Program Leads assigned for EdTech. Each stage is counted by itself: a school can have devices and no training. Using it means at least " + strconv.Itoa(regional.InUseHours) + " hours a week at the last confirmed check or visit of six months. Behind on names a priority with less than 80% done of what is due by today."
	return t
}

// gapTable is what holds schools back, by country, with what to do about it.
func (v *view) gapTable(list []nation) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, x := range issues {
		for _, n := range list {
			if n.Figures == nil || n.Figures.Issues[x.Code] == 0 {
				continue
			}
			row := regional.RowOf(&screensv1.PageCell{Text: x.Title, Strong: true}, regional.Cell(n.Name), regional.Cell(big(n.Figures.Issues[x.Code])), regional.Cell("Project Coordinator"))
			if v.s.region.Kept(n.Country) {
				row.Cells[2].Href = v.at(schoolsPage, "country", n.Code, "issue", x.Code)
			}
			desk.Act(row, v.follow(x, n)...)
			rows = append(rows, row)
		}
	}
	return regional.Paged("What holds schools back", "Nothing is missing in the countries shown.", cols("What", "Country", "#Schools", "Who acts"), rows, v.query, "gaps_page")
}

// follow is what the reader can do about an issue in a country: ask for it to
// be put right or, where the country keeps its own records, talk to it.
func (v *view) follow(x issue, n nation) []*screensv1.PageAction {
	if !v.convenes(n.ID) {
		return nil
	}
	if !v.s.region.Kept(n.Country) {
		return []*screensv1.PageAction{desk.Button("Schedule a call", callPath(n.place, x.Title), false)}
	}
	return []*screensv1.PageAction{desk.Button("Follow up", asksPage+"/new?issue="+x.Code+"&country="+n.Code, false)}
}

// programTable is the four training programs in one table: what the year asks
// for, and how many schools came to each step.
func (v *view) programTable(list []nation) []*screensv1.PageBlock {
	labels := []string{"#Target", "#Submitted", "#Accepted", "#Assigned", "#Scheduled", "#Completed", "#Followed up", "#Using it"}
	cells := func(x *frontdoor.EdTech, k kind) []*screensv1.PageCell {
		target := "Not set"
		if n, ok := numberOf(x, k.Priority); ok {
			target = big(n.Target)
		}
		p, runs := program(x, k.Code)
		out := []*screensv1.PageCell{regional.Cell(target)}
		for _, n := range []int64{p.Submitted, p.Accepted, p.Assigned, p.Scheduled, p.Completed, p.Followed, p.Using} {
			s := big(n)
			if !runs {
				s = regional.None
			}
			out = append(out, regional.Cell(s))
		}
		return out
	}
	all, rows := together(list), []*screensv1.PageRow{}
	for _, k := range programs {
		rows = append(rows, regional.RowOf(append([]*screensv1.PageCell{regional.Link(k.Title, v.at(programsPage, "tab", k.Code))}, cells(all, k)...)...))
	}
	t := regional.Table("Training programs", "", cols(append([]string{"Program"}, labels...)...), rows)
	t.GetTable().Footnote = "The number of schools at each step in FY" + v.fy + ". A school that is further on also counts at the steps before. A line means the program is not set up."
	out := []*screensv1.PageBlock{t}
	if len(list) > 1 {
		rows = nil
		for _, n := range list {
			if n.Figures == nil {
				continue
			}
			for _, k := range programs {
				rows = append(rows, regional.RowOf(append([]*screensv1.PageCell{regional.Cell(n.Name), regional.Cell(k.Title)}, cells(n.Figures, k)...)...))
			}
		}
		out = append(out, regional.Paged("By country", "No country has sent figures yet.", cols(append([]string{"Country", "Program"}, labels...)...), rows, v.query, "by_country_page"))
	}
	if s := absent(list); s != "" {
		out = append(out, panel("", "", words(s)))
	}
	return out
}

// apart says which of the countries chosen keep their own school list.
func (v *view) apart() *screensv1.PageBlock {
	names := []string{}
	for _, p := range v.countries {
		if !v.s.region.Kept(p.Country) {
			names = append(names, p.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	keeps := " keep their own school lists. Their totals are on Countries."
	if len(names) == 1 {
		keeps = " keeps its own school list. Its totals are on Countries."
	}
	slices.Sort(names)
	return panel("", "", words(join(names)+keeps), links(&screensv1.PageLink{Text: "Open Countries", Href: v.at(countriesPage)}))
}
