package regional

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// The Vice President's Home: five figures, the countries, the regional
// leaders and what needs them. Everything else is one step further.

// Matter is something that waits for the reader's own decision, from their
// To-Do.
type Matter struct {
	ID, Title, About, Short, Label, URL string
	Late                                bool
}

// matterWords say several of one kind at once, by the start of their ids.
var matterWords = []struct{ id, many, label string }{
	{"rvp-mwpb-", "monthly budgets await your approval", "Review budgets"}, {"rvp-annual-", "annual budgets await your approval", "Review annual budgets"},
	{"esc-", "escalations wait for your decision", "Decide"}, {"leave-", "leave requests wait for you", "Review leave"}, {"rfund-", "fund requests and accounts wait for you", "Review money"},
	{"radv-", "direct reports wait for your answer", "Answer"}, {"rprog-", "reports of progress wait to be accepted", "Review progress"}, {"rlearn-", "online learning reports to read", "Read"},
	{"extra-", "submitted tasks wait for your review", "Review"}, {"vacancy-", "vacancies wait for your decision", "Decide"},
}

// gathered puts matters of one kind together: nine budgets are one line.
func gathered(list []Matter) []*screensv1.PageListItem {
	out := []*screensv1.PageListItem{}
	seen := map[string]bool{}
	button := func(label string, m Matter) *screensv1.PageAction {
		return &screensv1.PageAction{Key: "open", Label: label, Primary: true, Enabled: true, Href: m.URL}
	}
	for _, m := range list {
		same := []Matter{m}
		words, label := "", ""
		for _, k := range matterWords {
			if !strings.HasPrefix(m.ID, k.id) {
				continue
			}
			if seen[k.id] {
				same = nil
				break
			}
			seen[k.id], words, label = true, k.many, k.label
			same = same[:0]
			for _, x := range list {
				if strings.HasPrefix(x.ID, k.id) {
					same = append(same, x)
				}
			}
		}
		if len(same) == 0 {
			continue
		}
		item := &screensv1.PageListItem{Tone: "caution", Title: m.Title, Lines: []string{m.About}, Actions: []*screensv1.PageAction{button(m.Label, m)}}
		if len(same) > 1 {
			about := []string{}
			for _, x := range same[:min(3, len(same))] {
				short := x.About
				if x.Short != "" && len(x.Short) < len(short) {
					short = x.Short
				}
				about = append(about, strings.TrimSuffix(short, "."))
			}
			if len(same) > 3 {
				about = append(about, "and "+count(len(same)-3)+" more")
			}
			item.Title, item.Lines = count(len(same))+" "+words, []string{strings.Join(about, ", ")}
			item.Actions = []*screensv1.PageAction{button(label, m)}
		}
		if slices.ContainsFunc(same, func(x Matter) bool { return x.Late }) {
			item.Badges, item.Tone = []*screensv1.PageBadge{{Text: "Overdue", Tone: "danger"}}, "alert"
		}
		out = append(out, item)
	}
	return out
}

// state is a country's, and why: At risk when a share is under half, or the
// scores fell while the work is behind; Attention when one is under 80% or the
// scores fell.
func state(w Pulse, priorities *float64) (text, tone string, why []string) {
	worst := 0
	for _, x := range []struct {
		what  string
		value *float64
	}{{"Planning", w.coverage()}, {"Execution", w.execution()}, {"Priorities against today's part", priorities}} {
		if x.value == nil || *x.value >= Fair {
			continue
		}
		why = append(why, x.what+" "+percent(x.value))
		worst = max(worst, map[bool]int{true: 2, false: 1}[*x.value < Low])
	}
	if moved := w.change(); moved != nil && *moved < 0 {
		why = append(why, "SSA "+signed(moved))
		worst = min(2, worst+1)
	}
	if w.Planned == 0 && w.Compared == 0 {
		return "No records yet", "neutral", nil
	}
	return [3]string{"On track", "Attention", "At risk"}[worst], [3]string{"success", "warning", "danger"}[worst], why
}

func signed(v *float64) string {
	if v == nil {
		return none
	}
	return fmt.Sprintf("%+.2f", *v)
}

// goTo is a row's link in its menu, beside the forms it opens.
func goTo(label, href string) *screensv1.PageAction {
	return &screensv1.PageAction{Key: "menu", Label: label, Enabled: true, Href: href}
}

// Home is the reader's own page when they lead a region; ok is false for
// anyone else, whose dashboard stays as it was.
func (s *Service) Home(ctx context.Context, p auth.Principal, query url.Values) (*screensv1.GetPageResponse, bool, error) {
	v, err := s.open(ctx, p, page{permission: orgstructure.Overview}, "/dashboard", query)
	if errors.Is(err, pagegate.ErrNotAvailable) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	out, err := v.home(p)
	return out, err == nil, err
}

func (v *view) home(p auth.Principal) (*screensv1.GetPageResponse, error) {
	pulses, err := v.s.pulses(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	purse, err := v.s.money(v.ctx, v.ids(), v.fy)
	if err != nil {
		return nil, err
	}
	result, err := v.s.regionResult(v.ctx, v.Structure, v.region.ID, v.fy, v.today)
	if err != nil {
		return nil, err
	}
	goals, err := v.goalStates()
	if err != nil {
		return nil, err
	}
	bands, err := ReadBands(v.ctx, v.s.db, v.region.ID)
	if err != nil {
		return nil, err
	}
	issues, err := v.issues()
	if err != nil {
		return nil, err
	}
	leaders, err := v.leaders(result)
	if err != nil {
		return nil, err
	}
	attention, err := v.attention(p, issues, goals)
	if err != nil {
		return nil, err
	}
	t := together(pulses, v.countries)
	_, _, used := sums(purse, v.countries)
	pct, due, on, measured := achieved(goals, bands)
	words := "No regional priority set yet"
	if len(goals) > 0 {
		words = "None can be measured yet"
	}
	if measured > 0 {
		words = fmt.Sprintf("%s due by today. %s on course", percent(due), of(on, measured))
	}
	compared := "No school has two confirmed SSAs to compare"
	if t.Compared > 0 {
		compared = plural(t.Compared, "school compared", "schools compared") + ", " + count(t.Improved) + " improved"
	}
	five := strip("", metric("Schools supported", of(t.Supported, t.Schools), percent(share(t.Supported, t.Schools))+" visited or trained this year", v.at(Root+"/programs")),
		metric("Strategic priorities achieved", percent(pct), words, v.at(Root+"/priorities")),
		metric("Implementation progress", percent(t.progress()), percent(t.expected())+" of the year's work was due by today", v.at(Root+"/work-plan")),
		metric("SSA improvement", signed(t.change()), compared, v.at(Root+"/impact")),
		metric("Budget utilization", percent(used), "Paid out of what was approved", v.at(Root+"/budget")))
	h := v.header("Home", "How the region stands today, and what needs you.")
	h.Actions = []*screensv1.PageAction{desk.Button("Follow up", v.at(Root+"/tasks/follow-up"), true)}
	more := &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "Every warning", Href: v.at(Root + "/warnings")}, {Text: "Seven fields of work", Href: v.at("/dashboard", "view", "operations")}, {Text: "Country map", Href: v.at("/dashboard", "view", "map")}, {Text: "Region's reports", Href: v.at(Root + "/briefings")}}}
	return v.answer(h, v.filters(false), five, v.countryTable(pulses, purse, result), attention, leaders,
		&screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "More", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: more}}}}}}), nil
}

// directorResult is the performance of who leads a country.
func directorResult(result RegionResult, c orgstructure.Country) (Result, bool) {
	for _, r := range result.Results {
		if r.Holder.Position.Key == orgstructure.CD && slices.Contains(r.Holder.Countries, c) {
			return r, true
		}
	}
	return Result{}, false
}

// countryTable is the countries beside each other, with what can be done
// about each. What is asked goes to the Country Director, never past them.
func (v *view) countryTable(pulses map[string]Pulse, purse map[string]Money, result RegionResult) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	// How a Country Director does is for whoever they answer to.
	judges := v.may(orgstructure.DirectReports)
	if !judges {
		result = RegionResult{}
	}
	for _, c := range v.countries {
		profile := Root + "/countries/" + strings.ToLower(c.Code)
		at := func(tab string) string { return v.at(profile, "tab", tab) }
		if v.s.elsewhere(c) {
			rows = append(rows, blank(link(c.Name, v.at(profile)), 8))
			continue
		}
		w := pulses[c.ID]
		cd, led := directorResult(result, c)
		text, tone, why := state(w, cd.Against())
		moved := &screensv1.PageCell{Text: signed(w.change())}
		if x := w.change(); x != nil {
			moved.Tone = map[bool]string{true: "success", false: "danger"}[*x >= 0]
		}
		r := row(link(c.Name, v.at(profile)), badge(text, tone), cell(count(w.Schools)), cell(percent(w.coverage())), cell(percent(w.execution())), moved, cell(percent(cd.Pct)), cell(percent(purse[c.ID].use())))
		r.Details = []*screensv1.PageFact{{Label: "Country Director", Value: v.directorOf(c)}, {Label: "Why", Value: orNone(strings.Join(why, ", "))},
			{Label: "Priorities due by today", Value: percent(cd.Expected)}, {Label: "Schools compared", Value: count(w.Compared)}}
		desk.Act(r, goTo("Open country profile", v.at(profile)))
		if led {
			desk.Act(r, goTo("Country Director's performance", v.at(Root+"/direct-reports/"+cd.Holder.UserID)))
		}
		desk.Act(r, goTo("Review priorities", at("priorities")), goTo("Review implementation", at("work")), goTo("Review budget", at("finance")))
		if led && cd.Holder.Working && v.may(orgstructure.TasksAssign) {
			for _, a := range asks[:3] {
				desk.Act(r, desk.Menu(a.row, Root+"/tasks/raise?"+url.Values{"country": {c.Code}, "ask": {a.key}, "region": {v.region.ID}, "person": {cd.Holder.UserID}}.Encode()))
			}
			if v.may(orgstructure.Meetings) {
				desk.Act(r, desk.Menu("Schedule meeting", "/regional/meetings/plan?country="+c.Code))
			}
		}
		rows = append(rows, r)
	}
	if !judges {
		for _, r := range rows {
			if len(r.Cells) > 7 {
				r.Cells = slices.Delete(r.Cells, 6, 7)
			}
			r.Details = slices.DeleteFunc(r.Details, func(f *screensv1.PageFact) bool { return f.Label == "Priorities due by today" })
		}
		b := table("Countries", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), col("Status"), num("Schools"), num("Planning"), num("Execution"), num("SSA change"), num("Budget used")}, rows)
		b.GetTable().Footnote = "Planning: schools with work on this year's plan. Execution: work due by today that is done. SSA change: average of schools assessed in the same areas this year and last. Under 80% is Attention and under half At risk. Open a row for why."
		return b
	}
	b := table("Countries", "No country in this region yet.", []*screensv1.PageColumn{col("Country"), col("Status"), num("Schools"), num("Planning"), num("Execution"), num("SSA change"), num("Priorities"), num("Budget used")}, rows)
	b.GetTable().Footnote = "Planning: schools with work on this year's plan. Execution: work due by today that is done. SSA change: average of schools assessed in the same areas this year and last. Priorities: the Country Director's year so far, of the whole year. Under 80% is Attention and under half At risk. Open a row for why."
	return b
}

// asks are what a follow-up can ask for.
var asks = []struct{ key, row, label string }{{"follow", "Send follow-up", "Follow up"}, {"explain", "Request explanation", "Explanation"}, {"correct", "Assign corrective action", "Corrective action"}}

// Asks are the same, for the form.
func Asks() (out desk.Choices) {
	for _, a := range asks {
		out = append(out, [2]string{a.key, a.label})
	}
	return out
}

// leaders are the regional officers. The Country Directors are the
// countries' own lines above.
func (v *view) leaders(result RegionResult) (*screensv1.PageBlock, error) {
	tasks, err := v.loads()
	if err != nil {
		return nil, err
	}
	filings, err := v.filings()
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, r := range result.Results {
		a := r.Holder
		if a.Position.Scope == orgstructure.ScopeCountry {
			continue
		}
		sent, late := v.lastReport(filings, a)
		text, tone := standing(r, tasks[a.UserID].Overdue, late)
		line := row(link(a.Position.Title, v.at(Root+"/direct-reports/"+a.UserID)), badge(text, tone), cell(a.Name), cell(percent(r.Pct)), &screensv1.PageCell{Text: count(tasks[a.UserID].Overdue), Tone: map[bool]string{true: "danger"}[tasks[a.UserID].Overdue > 0]}, sent)
		if r.Pct == nil {
			line.Details = []*screensv1.PageFact{{Label: "Progress", Value: r.Why}}
		} else {
			line.Details = []*screensv1.PageFact{{Label: "Due by today", Value: percent(r.Expected)}}
		}
		desk.Act(line, goTo("Open profile", v.at(Root+"/direct-reports/"+a.UserID)))
		if v.may(orgstructure.TasksAssign) && a.Working && a.UserID != v.Person.UserID {
			desk.Act(line, desk.Menu("Follow up", Root+"/tasks/follow-up?person="+a.UserID+"&region="+v.region.ID), desk.Menu("Assign task", Root+"/tasks/assign?person="+a.UserID+"&region="+v.region.ID))
		}
		rows = append(rows, line)
	}
	for _, x := range v.vacancies() {
		if x.Position.Scope != orgstructure.ScopeCountry {
			rows = append(rows, row(&screensv1.PageCell{Text: x.Position.Title, Strong: true}, badge("Vacant", "warning"), cell(none), cell(none), cell(none), cell(none)))
		}
	}
	b := table("Regional leaders", "Nobody reports to you yet.", []*screensv1.PageColumn{col("Position"), col("Status"), col("Name"), num("Progress"), num("Overdue"), col("Latest report")}, rows)
	b.GetTable().HeaderLink = &screensv1.PageLink{Text: "Everyone who reports to you", Href: v.at(Root + "/direct-reports")}
	return b, nil
}

func (v *view) lastReport(filings map[string]filed, a orgstructure.Appointment) (*screensv1.PageCell, bool) {
	f, writes := filings[a.Position.Key]
	switch {
	case !writes:
		return cell(none), false
	case f.Late != "":
		return &screensv1.PageCell{Text: "Late: " + strings.TrimSuffix(f.Late, " report"), Tone: "danger"}, true
	case f.Sent == nil:
		return cell("None yet"), false
	}
	return cell("Sent " + when(f.Sent)), false
}

// standing is one direct report's state: their priorities against today's
// part of the year, then what they owe.
func standing(r Result, overdue int, late bool) (string, string) {
	x := r.Against()
	switch {
	case x != nil && *x < Low:
		return "At risk", "danger"
	case x != nil && *x < Fair, overdue > 0, late:
		return "Attention", "warning"
	case x == nil && r.Why == countryTargets:
		return r.Why, "neutral"
	case x == nil:
		return "No priorities", "neutral"
	}
	return "On track", "success"
}

// How many decisions and how many problems Home shows before it says how many
// more there are.
const decisions, problems = 4, 4

// attention is what needs the reader: first what only they can decide, then
// the problems nobody was asked about yet.
func (v *view) attention(p auth.Principal, issues []Issue, goals []GoalState) (*screensv1.PageBlock, error) {
	list := &screensv1.PageList{Title: "Requires my attention", Empty: "Nothing needs you now. No decision waits, and no figure raises a warning."}
	if v.s.Waiting != nil {
		waiting, err := v.s.Waiting(v.ctx, p)
		if err != nil {
			return nil, err
		}
		mine := gathered(waiting)
		if rest := len(mine) - decisions; rest > 0 {
			mine = append(mine[:decisions], &screensv1.PageListItem{Tone: "info", Title: plural(rest, "more thing waits for you", "more things wait for you"), Actions: []*screensv1.PageAction{{Key: "open", Label: "Open To-Do", Enabled: true, Href: "/todos"}}})
		}
		list.Items = append(list.Items, mine...)
	}
	missed, oldest, err := v.missed()
	if err != nil {
		return nil, err
	}
	if missed > 0 {
		list.Items = append(list.Items, &screensv1.PageListItem{Tone: "alert", Title: plural(missed, "strategic milestone is overdue", "strategic milestones are overdue"), Lines: []string{oldest},
			Actions: []*screensv1.PageAction{{Key: "open", Label: "Review milestones", Primary: true, Enabled: true, Href: v.at(Root + "/priorities")}}})
	}
	left, shown := 0, 0
	for _, x := range issues {
		if x.Asked != nil {
			continue
		}
		if shown == problems {
			left++
			continue
		}
		shown++
		item := &screensv1.PageListItem{Tone: map[bool]string{true: "alert", false: "caution"}[x.Grave], Title: x.What, Lines: []string{x.Data, "Answers for it: " + answersFor(x)}}
		if x.Grave {
			item.Badges = []*screensv1.PageBadge{{Text: "Serious", Tone: "danger"}}
		}
		if x.Owner.UserID != "" && v.may(orgstructure.TasksAssign) {
			item.Actions = append(item.Actions, desk.Button("Follow up", v.raise(x, "correct"), true))
		}
		item.Actions = append(item.Actions, &screensv1.PageAction{Key: "open", Label: "See figures", Enabled: true, Href: x.Page})
		list.Items = append(list.Items, item)
	}
	if left > 0 {
		list.Items = append(list.Items, &screensv1.PageListItem{Tone: "info", Title: plural(left, "more warning", "more warnings"), Actions: []*screensv1.PageAction{{Key: "open", Label: "Open warnings", Enabled: true, Href: v.at(Root + "/warnings")}}})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}, nil
}

// missed are the milestones of the region's priorities whose day passed.
func (v *view) missed() (n int, oldest string, err error) {
	var title *string
	var due *time.Time
	err = v.s.db.QueryRow(v.ctx, `SELECT count(*)::int, (array_agg(m.title ORDER BY m.due_on, m.id))[1], min(m.due_on) FROM org_structure.goal_milestone m JOIN org_structure.goal g ON g.id = m.goal_id AND g.status = 'active'
 WHERE g.region_id::text = $1 AND g.fy = $2 AND m.done_at IS NULL AND m.due_on < $3::date`, v.region.ID, v.fy, v.today).Scan(&n, &title, &due)
	if err != nil {
		return 0, "", fmt.Errorf("regional: reading the overdue milestones: %w", err)
	}
	if title != nil && due != nil {
		oldest = "Oldest: " + *title + ", due " + due.Format("2 January 2006")
	}
	return n, oldest, nil
}
