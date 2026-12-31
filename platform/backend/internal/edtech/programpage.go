package edtech

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The EdTech Programs page. Those who watch a country read all of it; a CCEO
// or Program Lead reads their own schools and the ones they put forward.

const everyTab, incomingTab, limitsTab = "every", "incoming", "limits"

func programTabs() [][2]string {
	out := [][2]string{{everyTab, "All Programs"}, {incomingTab, "Incoming"}}
	for _, k := range programs {
		out = append(out, [2]string{k.Code, k.Short})
	}
	return append(out, [2]string{followTab, "Follow-up"}, [2]string{limitsTab, "Partners and Limits"})
}

func (r *reader) follows(country string) bool { return r.watches(country) || r.adds(country) }

// joins is whether the menu offers the page: a CCEO sees it once their
// country has a program.
func (r *reader) joins(ctx context.Context) (bool, error) {
	if r.anywhere(r.watches) {
		return true, nil
	}
	if !r.adds(r.home.ID) {
		return false, nil
	}
	list, err := readPrograms(ctx, r.q, []string{r.home.ID})
	return len(list) > 0, err
}

func (v *view) programsPage(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) > 0 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("EdTech Programs", "Which schools are put forward for each training program, and how far they have come.")
	list, err := readPrograms(v.ctx, v.s.db, v.ids())
	if err != nil {
		return nil, err
	}
	home, open := v.home.ID, slices.ContainsFunc(list, func(p running) bool { return p.Country == v.home.ID && p.Open })
	runs := v.plans(home) && slices.Contains(v.ids(), home)
	if open && v.adds(home) {
		h.Actions = append(h.Actions, desk.Button("Add schools", programsPage+"/add", true))
	}
	if v.is(home, roleCoordinator) && slices.Contains(v.ids(), home) && slices.ContainsFunc(programs, func(k kind) bool {
		return !slices.ContainsFunc(list, func(p running) bool { return p.Country == home && p.Code == k.Code && p.Open })
	}) {
		h.Actions = append(h.Actions, desk.Button("Set up a program", programsPage+"/new", !open))
	}
	var blocks []*screensv1.PageBlock
	var selection *screensv1.PageSelection
	switch v.tab {
	case everyTab:
		nations, err := v.nations()
		if err != nil {
			return nil, err
		}
		blocks = append([]*screensv1.PageBlock{v.filters()}, v.programTable(nations)...)
	case incomingTab:
		if blocks, err = v.incoming(list, runs); err != nil {
			return nil, err
		}
		blocks = append([]*screensv1.PageBlock{v.filters()}, blocks...)
		if runs {
			selection = &screensv1.PageSelection{Noun: "schools selected", Actions: []*screensv1.PageSelectionAction{{Label: "Accept", Href: programsPage + "/accept", Param: "ids", Joined: true}, {Label: "Return", Href: programsPage + "/return", Param: "ids", Joined: true}, {Label: "Move", Href: programsPage + "/move", Param: "ids", Joined: true}}}
		}
	case followTab:
		standing, kind := v.filter("look", "Standing", "Every standing", lookStandings), v.filter("type", "Schools", "Core and client", schoolTypes)
		if len(list) == 0 {
			blocks = []*screensv1.PageBlock{panel("No EdTech program is set up yet", "", words("Follow-ups start after the first verified training."))}
		} else if blocks, err = v.followUps(list, standing.Value, kind.Value); err != nil {
			return nil, err
		}
		blocks = append([]*screensv1.PageBlock{v.filters(standing, kind)}, blocks...)
	case limitsTab:
		if runs && open {
			h.Actions = append(h.Actions, desk.Button("Limit a partner", programsPage+"/partners/limit", false), desk.Button("Give places", programsPage+"/limits/set", false))
		} else if open && !v.plans(home) && v.adds(home) {
			h.Actions = append(h.Actions, desk.Button("Ask for more places", programsPage+"/limits/ask", false))
		}
		if blocks, err = v.limits(list, runs); err != nil {
			return nil, err
		}
		blocks = append([]*screensv1.PageBlock{v.filters()}, blocks...)
	default:
		if v.tab == "olp" && runs && slices.ContainsFunc(list, func(p running) bool { return p.Country == home && p.Code == "olp" && p.Open }) {
			h.Actions = append(h.Actions, desk.Button("Enter last month", programsPage+"/online/month", false))
		}
		if v.tab == "eic" && runs && slices.ContainsFunc(list, func(p running) bool { return p.Country == home && p.Code == "eic" && p.Open }) {
			h.Actions = append(h.Actions, desk.Button("Register a student project", innovationsPage+"/new", false), desk.Button("Plan an exhibition", Root+"/events/exhibition", false))
		}
		steps := desk.Choices{}
		for i, n := range memberSteps[1:] {
			steps = append(steps, [2]string{strconv.Itoa(i + 1), n})
		}
		step, kind := v.filter("step", "Step", "Every step", steps), v.filter("type", "Schools", "Core and client", schoolTypes)
		if blocks, err = v.programTab(kindOf(v.tab), list, step.Value, kind.Value); err != nil {
			return nil, err
		}
		blocks = append([]*screensv1.PageBlock{v.filters(step, kind)}, blocks...)
		if runs {
			selection = &screensv1.PageSelection{Noun: "schools selected", Actions: []*screensv1.PageSelectionAction{{Label: "Assign to partner", Href: assignPath, Param: "assignments", Joined: true}}}
		}
	}
	h.Actions = append(h.Actions, v.download("programs"))
	out := answer(h, blocks...)
	out.Selection = selection
	return out, nil
}

// watchesAll is whether the reader watches every country chosen.
func (v *view) watchesAll() bool {
	return !v.may(func(c string) bool { return !v.watches(c) })
}

// mine keeps the members a reader may see where they do not watch.
func (v *view) mine(list []member) ([]member, []string, error) {
	if v.watchesAll() {
		return list, nil, nil
	}
	own, err := v.own(v.ctx, v.now)
	if err != nil {
		return nil, nil, err
	}
	has := map[string]bool{}
	for _, id := range own {
		has[id] = true
	}
	return slices.DeleteFunc(slices.Clone(list), func(m member) bool { return !v.watches(m.Country) && !has[m.School] && !v.placed(m) }), own, nil
}

// ── Incoming ────────────────────────────────────────────────────────────────

func (v *view) incoming(list []running, runs bool) ([]*screensv1.PageBlock, error) {
	if len(list) == 0 {
		text := "The country's Project Coordinator sets the programs up. After that, CCEOs and Program Leads add their schools here."
		if v.plans(v.home.ID) {
			text = "Set up the first program to start. After that, CCEOs and Program Leads add their schools here."
		}
		return []*screensv1.PageBlock{panel("No EdTech program is set up yet", "", words(text))}, nil
	}
	reqs, err := readRequests(v.ctx, v.s.db, `g.ended_at IS NULL AND g.country_id::text = ANY($1) AND r.status IN ('waiting', 'returned', 'moved', 'accepted') AND (r.status = 'waiting' OR r.fy = $2) ORDER BY r.added_at, r.id`, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageBlock{}
	watching := v.watchesAll()
	var own []string
	if !watching {
		blocks, ids, err := v.mySchools(list)
		if err != nil {
			return nil, err
		}
		out, own = append(out, blocks...), ids
	}
	rows, back := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	answeredN, soon := 0, 0
	for _, r := range reqs {
		if !v.watches(r.Country) && r.By != v.p.UserID && r.Staff != v.p.StaffProfileID && !slices.Contains(own, r.School) {
			continue
		}
		school := regional.Link(r.Name, schoolPage(r.School))
		if r.Status == "waiting" {
			row := regional.RowOf(school, regional.Cell(r.Code), regional.Cell(upperFirst(regional.OrNone(r.Type))), regional.Cell(regional.OrNone(r.District)), regional.Cell(kindOf(r.Program).Title), regional.Cell(reasonWords(r.Reason, r.Note)), regional.Cell(r.ByName), regional.Cell(dayWords(r.At)))
			q := "?ids=" + url.QueryEscape(r.ID)
			if v.plans(r.Country) {
				row.PickId, row.PickLabel = r.ID, "Select "+r.Name
				desk.Act(row, desk.Menu("Accept", programsPage+"/accept"+q), desk.Menu("Move to another program", programsPage+"/move"+q), desk.Menu("Return", programsPage+"/return"+q))
			} else if r.By == v.p.UserID || r.Staff != "" && r.Staff == v.p.StaffProfileID {
				desk.Act(row, desk.Menu("Withdraw", programsPage+"/withdraw"+q))
			}
			rows = append(rows, row)
			continue
		}
		if r.SaidAt != nil && r.Reason != sortedIn && r.Status != "accepted" || r.Status == "accepted" && r.SaidAt != nil && !r.SaidAt.Equal(r.At) {
			answeredN++
			if r.SaidAt.Before(workday(r.At, incomingDays).AddDate(0, 0, 1)) {
				soon++
			}
		}
		if r.Status != "accepted" {
			state, tone := "Returned", "warning"
			if r.Status == "moved" {
				state, tone = "Moved", "info"
			}
			back = append(back, regional.RowOf(school, regional.Cell(r.Code), regional.Cell(kindOf(r.Program).Title), regional.Badge(state, tone), regional.Cell(r.Said), regional.Cell(regional.OrNone(r.SaidBy)), regional.Cell(r.ByName), regional.Cell(regional.When(r.SaidAt))))
		}
	}
	slices.Reverse(back)
	if watching {
		out = append(out, regional.Strip("", regional.MetricOf("Waiting for an answer", regional.Count(len(rows)), "Schools", ""), regional.MetricOf("Answered in "+strconv.Itoa(incomingDays)+" working days", regional.Of(soon, answeredN), "Schools answered this year", ""),
			regional.MetricOf("Returned or moved", regional.Count(len(back)), "This year", "")))
	}
	out = append(out, regional.Paged("Waiting for the Project Coordinator", "No school is waiting.", cols("School", "School ID", "Core or client", "District", "Program asked for", "Why", "Added by", "Waiting since"), rows, v.query, "waiting_page"))
	if len(back) > 0 {
		out = append(out, regional.Paged("Returned or moved this year", "", cols("School", "School ID", "Program asked for", "Answer", "Why", "By", "Added by", "Day"), back, v.query, "answered_page"))
	}
	if runs {
		t, err := v.older(list)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// incomingDays are the working days the Project Coordinator has to answer.
const incomingDays = 5

// older is what is still to be sorted out of the EdTech projects that came
// before the programs.
func (v *view) older(list []running) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT x.project, x.name, x.suits, count(*)::int FROM (`+unsorted+`) x GROUP BY 1, 2, 3 ORDER BY 2, 1, 3`, v.home.ID, regional.CalledOffStatuses())
	if err != nil {
		return nil, fail("reading the older EdTech projects", err)
	}
	defer rows.Close()
	out := []*screensv1.PageRow{}
	for rows.Next() {
		var project, name, suits string
		var n int
		if err := rows.Scan(&project, &name, &suits, &n); err != nil {
			return nil, err
		}
		row := regional.RowOf(regional.Cell(name), regional.Cell(kindOf(suits).Title), regional.Cell(regional.Count(n)))
		if slices.ContainsFunc(list, func(p running) bool { return p.Country == v.home.ID && p.Code == suits && p.Open }) {
			desk.Act(row, desk.Menu("Move", programsPage+"/sort?"+url.Values{"from": {project}, "suits": {suits}}.Encode()))
		} else {
			row.Cells[1] = regional.Cell(kindOf(suits).Title + " (not set up yet)")
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return nil, err
	}
	t := regional.Table("Schools still in an older EdTech project", "", cols("Project", "Program that matches their training", "#Schools"), out)
	t.GetTable().Footnote = "A school with no EdTech training planned or done is matched with " + kindOf("eft").Title + "."
	return t, nil
}

// mySchools is a CCEO's or Program Lead's own list: each school once, and
// where it stands in each program.
func (v *view) mySchools(list []running) ([]*screensv1.PageBlock, []string, error) {
	members, err := membersOf(v.ctx, v.s.db, projectsOf(list), "")
	if err != nil {
		return nil, nil, err
	}
	members, own, err := v.mine(members)
	if err != nil {
		return nil, nil, err
	}
	if err := looksOf(v.ctx, v.s.db, members, v.today); err != nil {
		return nil, nil, err
	}
	journeys, err := v.byID()
	if err != nil {
		return nil, nil, err
	}
	code := map[string]string{}
	for _, p := range list {
		code[p.Project] = p.Code
	}
	at, order := map[string]map[string]member{}, []member{}
	for _, m := range members {
		if at[m.School] == nil {
			at[m.School] = map[string]member{}
			order = append(order, m)
		}
		at[m.School][code[m.Project]] = m
	}
	rows := []*screensv1.PageRow{}
	for _, s := range order {
		row := regional.RowOf(regional.Link(s.Name, schoolPage(s.School)), regional.Cell(s.Code))
		partner, next := []string{}, ""
		for _, k := range programs {
			m, in := at[s.School][k.Code]
			if !in {
				row.Cells = append(row.Cells, regional.Cell("Not in it"))
				continue
			}
			row.Cells = append(row.Cells, m.badge())
			if m.Partner != "" && !slices.Contains(partner, m.Partner) {
				partner = append(partner, m.Partner)
			}
			if next == "" && (m.Step() < stepVerified || m.lookNext() != "") {
				next = k.Short + ": " + lower1(m.next())
			}
		}
		if next == "" {
			next = "Think about the next program"
		}
		row.Cells = append(row.Cells, regional.Cell(working(journeys[s.School])), regional.Cell(regional.OrNone(strings.Join(partner, ", "))), regional.Cell(next))
		rows = append(rows, row)
	}
	labels := []string{"School", "School ID"}
	for _, k := range programs {
		labels = append(labels, k.Short)
	}
	return []*screensv1.PageBlock{regional.Paged("My EdTech schools", "None of your schools is in a program yet.", cols(append(labels, "Working devices", "Partner", "Next action")...), rows, v.query, "mine_page")}, own, nil
}

func (v *view) byID() (map[string]regional.Journey, error) {
	list, err := v.journeys()
	out := map[string]regional.Journey{}
	for _, j := range list {
		out[j.ID] = j
	}
	return out, err
}

func (m member) badge() *screensv1.PageCell {
	tone := "neutral"
	switch m.Step() {
	case stepVerified, stepFollowed:
		tone = "success"
	case stepDelivered, stepScheduled:
		tone = "info"
	}
	if m.Online != "" {
		return regional.Badge(m.Online, map[bool]string{true: "success", false: "info"}[m.Online == onlineSteps[3]])
	}
	return regional.Badge(memberSteps[m.Step()], tone)
}

// next is what the program needs next for the school.
func (m member) next() string {
	switch m.Step() {
	case stepAccepted:
		if m.Back != "" {
			return "Assign it again. " + m.Back + " returned it: " + m.backWords()
		}
		return "Assign it to a partner, or plan it"
	case stepAssigned:
		if m.Partner != "" {
			words := m.Partner + " sets the day"
			if m.Asked {
				words = "It is asked back from " + m.Partner
			}
			return words
		}
		return "Set the day"
	case stepScheduled:
		return "Deliver it on " + regional.When(m.ScheduledOn)
	case stepDelivered:
		return "Impact Assessment verifies it"
	}
	if words := m.lookNext(); words != "" {
		return words
	}
	if m.Unsampled {
		return "Nothing more. It is not among the client schools followed up"
	}
	if m.Step() == stepFollowed {
		return "Think about the next program"
	}
	return "Follow up its use"
}

// returns are a partner's own reasons for giving a school back
// (partners.PartnerReturnReason).
var returns = desk.Choices{{"schedule_conflict", "Schedule conflict"}, {"distance", "Distance or travel"}, {"school_unavailable", "School unavailable"}, {"capacity", "Not enough capacity"}, {"out_of_scope", "Outside agreed scope"},
	{"duplicate", "Duplicate"}, {"incorrect_details", "Incorrect school or activity"}, {"safety", "Safety or access"}, {"other", "Other"}}

func (m member) backWords() string {
	words := returns.Label(m.BackCategory)
	if m.BackWhy != "" {
		words += ". " + m.BackWhy
	}
	return words
}

// ── One program ─────────────────────────────────────────────────────────────

func (v *view) programTab(k kind, all []running, step, kind string) ([]*screensv1.PageBlock, error) {
	list := slices.DeleteFunc(slices.Clone(all), func(p running) bool { return p.Code != k.Code })
	if len(list) == 0 {
		return []*screensv1.PageBlock{panel(k.Title+" is not set up yet", "", words("The country's Project Coordinator sets it up."))}, nil
	}
	members, err := membersOf(v.ctx, v.s.db, projectsOf(list), "")
	if err != nil {
		return nil, err
	}
	if members, _, err = v.mine(members); err != nil {
		return nil, err
	}
	every := slices.Clone(members)
	members = slices.DeleteFunc(members, func(m member) bool { return !m.In(v.fy) || kind != "" && m.Type != kind })
	if err := looksOf(v.ctx, v.s.db, members, v.today); err != nil {
		return nil, err
	}
	reached, learners := [stepFollowed + 1]int{}, 0
	for _, m := range members {
		for i := stepAccepted; i <= m.Step(); i++ {
			reached[i]++
		}
		if m.Step() >= stepVerified {
			learners += m.Learners
		}
	}
	waiting, target := 0, (*int)(nil)
	reqs, err := readRequests(v.ctx, v.s.db, `r.project_id = ANY($1) AND r.status = 'waiting' ORDER BY r.id`, projectsOf(list))
	if err != nil {
		return nil, err
	}
	for _, r := range reqs {
		if (v.watches(r.Country) || r.By == v.p.UserID) && (kind == "" || r.Type == kind) {
			waiting++
		}
	}
	watched := slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.watches(p.ID) })
	if len(watched) > 0 {
		targets, err := v.s.region.EdTechTargets(v.ctx, countriesOf(watched), v.fy, v.today)
		if err != nil {
			return nil, err
		}
		for _, t := range targets {
			n := t.Value
			switch kind {
			case "core":
				n = t.Core
			case "client":
				n = t.Client
			}
			if t.Priority.Code == k.Priority && n != nil {
				sum := *n
				if target != nil {
					sum += *target
				}
				target = &sum
			}
		}
	}
	strip := []*screensv1.PageMetric{}
	if len(watched) > 0 {
		if target != nil {
			strip = append(strip, regional.MetricOf("Target", regional.Count(*target), "Schools, FY"+v.fy, ""))
		} else {
			strip = append(strip, regional.MetricOf("Target", "Not set", "Set it under EdTech Strategy and Plans", ""))
		}
	}
	strip = append(strip, regional.MetricOf("Waiting", regional.Count(waiting), "For an answer", ""))
	// The page shows the first four before the rest are opened.
	for _, i := range []int{stepAccepted, stepVerified, stepAssigned, stepScheduled, stepDelivered, stepFollowed} {
		strip = append(strip, regional.MetricOf(memberSteps[i], regional.Count(reached[i]), "", ""))
		if i == stepVerified {
			strip = append(strip, regional.MetricOf("Learners reached", regional.Count(learners), "Enrollment of the verified schools", ""))
		}
	}
	if target != nil {
		strip = append(strip, regional.MetricOf("Remaining", regional.Count(max(*target-reached[stepVerified], 0)), "Target less verified", ""))
	}
	labels := []string{"School", "School ID", "Core or client", "District", "CCEO", "#Enrollment", "Partner", "Step", "First look", "Next action"}
	var journeys map[string]regional.Journey
	first := map[string]bool{}
	if k.Code == "eit" {
		labels = append(labels, "Foundations verified", "Working devices")
		if journeys, err = v.byID(); err != nil {
			return nil, err
		}
		base := slices.DeleteFunc(slices.Clone(all), func(p running) bool { return p.Code != "eft" })
		done, err := membersOf(v.ctx, v.s.db, projectsOf(base), "")
		if err != nil {
			return nil, err
		}
		for _, m := range done {
			first[m.School] = m.Verified != ""
		}
	}
	slices.SortStableFunc(members, func(a, b member) int { return a.Step() - b.Step() })
	rows := []*screensv1.PageRow{}
	for _, m := range members {
		if step != "" && strconv.Itoa(m.Step()) != step {
			continue
		}
		row := regional.RowOf(regional.Link(m.Name, schoolPage(m.School)), regional.Cell(m.Code), regional.Cell(upperFirst(regional.OrNone(m.Type))), regional.Cell(regional.OrNone(m.District)), regional.Cell(regional.OrNone(m.Officer)), regional.Cell(regional.Count(m.Learners)), regional.Cell(regional.OrNone(m.Partner)), m.badge(), m.lookCell(1), regional.Cell(m.next()))
		if k.Code == "eit" {
			yes := regional.Badge("Not yet", "warning")
			if first[m.School] || journeys[m.School].Foundations {
				yes = regional.Badge("Yes", "success")
			}
			row.Cells = append(row.Cells, yes, regional.Cell(working(journeys[m.School])))
		}
		switch {
		case m.Undated != "":
			if v.plans(m.Country) {
				desk.Act(row, desk.Menu("Take it back", programsPage+"/members/"+m.ID+"/take-back"))
			} else if v.placed(m) && !m.Asked {
				desk.Act(row, desk.Menu("Ask to take it back", programsPage+"/members/"+m.ID+"/ask-back"))
			}
		case v.plans(m.Country) && m.Step() != stepScheduled:
			label := "Assign to partner"
			if m.Step() >= stepDelivered {
				label = "Assign a follow-up or equipment visit"
			}
			row.PickId, row.PickLabel = m.ID, "Select "+m.Name
			desk.Act(row, desk.Menu(label, assignPath+"?assignments="+url.QueryEscape(m.ID)))
		}
		if k.Code == "eic" && v.plans(m.Country) && slices.ContainsFunc(list, func(p running) bool { return p.Project == m.Project && p.Open }) {
			desk.Act(row, desk.Menu("Register a student project", registerLink(m.School)))
		}
		if m.Step() == stepAccepted && (v.plans(m.Country) || v.placed(m)) {
			desk.Act(row, desk.Menu("Withdraw", programsPage+"/members/"+m.ID+"/withdraw"))
		}
		rows = append(rows, row)
	}
	title := k.Title
	if len(list) == 1 && list[0].Name != "" && list[0].Name != k.Title {
		title += " (" + list[0].Name + ")"
	}
	t := regional.Paged(title, "No school here for this year and these filters.", cols(labels...), rows, v.query, "schools_page")
	t.GetTable().Footnote = "Each step counts the schools that reached it or went further. The steps come from the plans, the partner's work and Impact Assessment's verification; nobody types them."
	out := []*screensv1.PageBlock{regional.Strip("", strip...)}
	if k.Code == "olp" {
		use, err := v.onlineTables(list, members, step)
		if err != nil {
			return nil, err
		}
		out = append(out, use...)
	}
	if k.Code == "eic" {
		projects, err := v.innovationTables(list, every, kind)
		if err != nil {
			return nil, err
		}
		out = append(out, projects...)
	}
	flags, err := v.flagged(list)
	if err != nil {
		return nil, err
	}
	if flags != nil {
		out = append(out, flags)
	}
	out = append(out, t)
	for _, p := range list {
		if v.plans(p.Country) {
			out = append(out, panel("Plan the work", "", links(&screensv1.PageLink{Text: "Plan visits and trainings", Href: "/projects/planning?project=" + url.QueryEscape(p.Project), Caption: "The schools accepted here, under this program"})))
		}
	}
	return out, nil
}

// ── Limits ──────────────────────────────────────────────────────────────────

func (v *view) limits(list []running, runs bool) ([]*screensv1.PageBlock, error) {
	places, err := quotasOf(v.ctx, v.s.db, projectsOf(list), v.fy)
	if err != nil {
		return nil, err
	}
	people, err := places.named(v.ctx, v.s.db)
	if err != nil {
		return nil, err
	}
	of := map[string]running{}
	for _, p := range list {
		of[p.Project] = p
	}
	rows, mine := []*screensv1.PageRow{}, 0
	for _, x := range people {
		p := of[x.Project]
		if !v.watches(p.Country) && x.Staff != v.p.StaffProfileID {
			continue
		}
		mine++
		limit, left := "Not given", "None"
		tone := "warning"
		if n, free := places.left(x.Project, x.Staff); free {
			limit, left, tone = "No limit", "Any", "neutral"
		} else if x.Most != nil {
			limit, left = regional.Count(*x.Most), regional.Count(n)
			if n > 0 {
				tone = "success"
			}
		}
		where := ""
		if len(v.countries) > 1 {
			where = v.nameOfCountry(p.Country)
		}
		row := regional.RowOf(regional.Cell(p.of(where)), regional.Cell(x.Name), regional.Cell(limit), regional.Cell(regional.Count(x.Waiting)), regional.Cell(regional.Count(x.Accepted)), regional.Cell(regional.Count(x.Returned)), regional.Badge(left, tone))
		if runs && p.Country == v.home.ID && p.Open {
			q := url.Values{"project": {x.Project}, "staff": {x.Staff}}
			if x.Most != nil {
				q.Set("most", strconv.Itoa(*x.Most))
			}
			desk.Act(row, desk.Menu("Change", programsPage+"/limits/set?"+q.Encode()))
		}
		rows = append(rows, row)
	}
	t := regional.Paged("Places in FY"+v.fy, "Nobody has a limit, so each CCEO and Program Lead may add any number of their own schools.", cols("Program", "Staff", "#Limit", "#Waiting", "#Accepted", "#Returned", "Places left"), rows, v.query, "limits_page")
	t.GetTable().Footnote = "A school that is returned or withdrawn frees its place. Adding schools is shown here and is not counted in anybody's targets."
	out, err := v.partnerLimits(list, runs)
	if err != nil {
		return nil, err
	}
	if runs {
		asks, err := v.asks()
		if err != nil {
			return nil, err
		}
		if len(asks) > 0 {
			rows := []*screensv1.PageRow{}
			for _, a := range asks {
				now := 0
				if x := places.of(a.Project, a.Staff); x.Most != nil {
					now = *x.Most
				}
				row := regional.RowOf(regional.Cell(a.Name), regional.Cell(kindOf(a.Code).Title), regional.Cell(regional.Count(now)), regional.Cell(regional.Count(a.More)), regional.Cell(a.Why), regional.Cell(dayWords(a.At)))
				desk.Act(row, desk.Menu("Give", programsPage+"/limits/set?"+url.Values{"project": {a.Project}, "staff": {a.Staff}, "most": {strconv.Itoa(now + a.More)}}.Encode()), desk.Menu("Decline", programsPage+"/asks/"+a.ID+"/decline"))
				rows = append(rows, row)
			}
			out = append(out, regional.Table("More places asked for", "", cols("Who", "Program", "#Limit now", "#More", "Why", "Asked"), rows))
		}
	}
	return append(out, t), nil
}

func (v *view) asks() ([]ask, error) { return openAsks(v.ctx, v.s, v.home.ID) }

// ── What waits ──────────────────────────────────────────────────────────────

// returnedDays is how long a returned school stays on the To-Do list.
const returnedDays = 14

func openAsks(ctx context.Context, s *Service, country string) ([]ask, error) {
	return rowsOf[ask](ctx, s.db, "reading the asks for places", askSQL+`g.country_id::text = $1 ORDER BY k.asked_at, k.id`, country)
}

// programsWaiting is one line for all schools to answer, one for the places
// asked for, and one for what came back.
func (s *Service) programsWaiting(ctx context.Context, r *reader) ([]Item, error) {
	home := r.home.ID
	if home == "" || !r.adds(home) {
		return nil, nil
	}
	out := []Item{}
	if r.plans(home) {
		var n int
		var oldest *time.Time
		if err := s.db.QueryRow(ctx, `SELECT count(*)::int, min(r.added_at) FROM edtech.request r JOIN edtech.program g ON g.project_id = r.project_id AND g.ended_at IS NULL WHERE g.country_id::text = $1 AND r.status = 'waiting'`, home).Scan(&n, &oldest); err != nil {
			return nil, fail("counting the schools that wait", err)
		}
		if n > 0 {
			by := workday(*oldest, incomingDays)
			out = append(out, Item{"eprg-" + home, "Answer the schools put forward", regional.Plural(n, "school", "schools") + " for an EdTech program", "Open", programsPage, &by})
		}
		asks, err := openAsks(ctx, s, home)
		if err != nil {
			return nil, err
		}
		if len(asks) > 0 {
			out = append(out, Item{"epla-" + home, "Answer who asks for more places", regional.Plural(len(asks), "ask", "asks"), "Open", limitsPage, nil})
		}
		var back int
		if err := s.db.QueryRow(ctx, `SELECT count(*)::int FROM (`+backSQL+`g.country_id::text = $1) x`, home).Scan(&back); err != nil {
			return nil, fail("counting the schools asked back", err)
		}
		if back > 0 {
			out = append(out, Item{"etbk-" + home, "Take schools back from a partner", regional.Plural(back, "school", "schools") + " asked for", "Open", limitsPage, nil})
		}
		late, err := s.plansLate(ctx, r)
		return append(out, late...), err
	}
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*)::int FROM edtech.request r WHERE r.added_by = $1 AND r.status = 'returned' AND r.decided_at >= $2::date AND NOT EXISTS (SELECT 1 FROM edtech.request l WHERE l.project_id = r.project_id AND l.school_id = r.school_id AND l.added_at > r.decided_at)
 AND NOT EXISTS (SELECT 1 FROM project_school_assignment a WHERE a.project_id = r.project_id AND a.school_id = r.school_id)`, r.p.UserID, r.today.AddDate(0, 0, -returnedDays)).Scan(&n); err != nil {
		return nil, fail("counting the returned schools", err)
	}
	if n > 0 {
		out = append(out, Item{"ebck-" + r.p.UserID, "Read why schools came back", fmt.Sprintf("%s returned from EdTech", regional.Plural(n, "school", "schools")), "Open", programsPage, nil})
	}
	return out, nil
}

// ── The school's own page ───────────────────────────────────────────────────

// schoolPrograms is every program a school joined or was put forward for.
func (v *view) schoolPrograms(s school) (*screensv1.PageBlock, error) {
	list, err := readPrograms(v.ctx, v.s.db, []string{s.Country})
	if err != nil || len(list) == 0 {
		return nil, err
	}
	members, err := membersOf(v.ctx, v.s.db, projectsOf(list), s.ID)
	if err != nil {
		return nil, err
	}
	if err := looksOf(v.ctx, v.s.db, members, v.today); err != nil {
		return nil, err
	}
	reqs, err := readRequests(v.ctx, v.s.db, `r.school_id = $1 AND g.ended_at IS NULL ORDER BY r.added_at DESC, r.id`, s.ID)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, m := range members {
		i := slices.IndexFunc(list, func(p running) bool { return p.Project == m.Project })
		rows = append(rows, regional.RowOf(regional.Cell(list[i].kind().Title), regional.Cell("FY"+m.FY), regional.Cell(regional.OrNone(m.ByName)), regional.Cell(regional.OrNone(m.Partner)), regional.Cell(regional.When(m.ScheduledOn)), regional.Cell(regional.When(m.VerifiedOn)), m.lookCell(1), m.lookCell(2), m.badge(), regional.Cell(m.next())))
	}
	for _, r := range reqs {
		state, tone := "Waiting", "warning"
		switch r.Status {
		case "accepted":
			continue // It is among the members.
		case "returned":
			state = "Returned"
		case "moved":
			state, tone = "Moved", "info"
		case "withdrawn":
			state, tone = "Withdrawn", "neutral"
		}
		rows = append(rows, regional.RowOf(regional.Cell(kindOf(r.Program).Title), regional.Cell("FY"+r.FY), regional.Cell(r.ByName), regional.Cell("None"), regional.Cell("None"), regional.Cell("None"), regional.Cell("None"), regional.Cell("None"), regional.Badge(state, tone), regional.Cell(regional.OrNone(r.Said))))
	}
	return regional.Table("EdTech programs", "Not in a program yet.", cols("Program", "Year", "Added by", "Partner", "Scheduled", "Verified", "First look", "Second look", "Step", "Next, or why"), rows), nil
}
