package edtech

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// One form follows something up, whichever list it is opened from. It carries
// the schools and what is wrong with them, so that nobody types them again, it
// says when somebody was asked already, and the page behind it compares how
// many schools had the problem with how many still have it.

const asksPage = Root + "/followups"

func askForms() []act {
	at := "/followups/" + key
	return []act{
		{"/followups/new", askForm, saveAsk},
		{at + "/accept", askMove("Accept", "The answer settles it.", "", asked), saveAskMove("verify", "Accepted.")},
		{at + "/return", askMove("Return for more work", "", "What still has to be done", asked), saveAskMove("return", "Returned.")},
		{at + "/cancel", askMove("Cancel the follow-up", "", "Reason", asked), saveAskMove("cancel", "Cancelled.")},
		{at + "/remind", askMove("Send a reminder", "", "", asked), saveReminder},
	}
}

// followed is one follow-up: an EdTech task and the schools it names.
type followed struct {
	ID, Title, Country, To, From, Assigner, Reviewer, Assignee, What, Status, Outcome, Key string
	Due, Sent                                                                              time.Time
	Reminded                                                                               *time.Time
	Schools                                                                                []string
}

const followedSQL = `SELECT x.id, x.title, t.country_id::text, COALESCE(a.name, ''), COALESCE(b.name, ''), x.assigner_id, x.reviewer_id, x.assignee_id, x.instruction, x.status, x.outcome, t.suggestion_key, x.due_date::timestamptz, x.created_at, t.reminded_at,
 ARRAY(SELECT k.school_id::text FROM org_structure.school_ask k WHERE k.task_id = x.id AND k.about = 'edtech' ORDER BY k.school_id)
 FROM edtech.task t JOIN hr_extra_assignment x ON x.id = t.assignment_id LEFT JOIN "user" a ON a.id = x.assignee_id LEFT JOIN "user" b ON b.id = x.assigner_id WHERE `

func readFollowed(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]followed, error) {
	return rowsOf[followed](ctx, q, "reading the follow-ups", followedSQL+where, args...)
}

// issue is what the follow-up is about, when it was raised from a list.
func (f followed) issue() (issue, bool) {
	parts := strings.Split(f.Key, ":")
	if len(parts) < 2 || parts[0] != "issue" {
		return issue{}, false
	}
	return issueOf(parts[1])
}

func issueKey(x issue, country string, n int) string {
	return fmt.Sprintf("issue:%s:%s:%d", x.Code, country, n)
}

func (f followed) open() bool { return f.Status != "verified" && f.Status != "cancelled" }

func (f followed) state(today time.Time) (string, string) {
	if f.open() && f.Status != "submitted" && f.Due.Before(today) {
		return "Overdue", "danger"
	}
	if s, ok := taskStates[f.Status]; ok {
		return s[0], s[1]
	}
	return upperFirst(f.Status), "neutral"
}

func asked(c *call, f followed) bool {
	return f.Assigner == c.Person.UserID || f.Reviewer == c.Person.UserID
}

// ── The form ────────────────────────────────────────────────────────────────

// asking is a follow-up about to be sent.
type asking struct {
	issue   issue
	place   place
	schools []regional.Journey
	people  desk.Choices
	again   []followed
}

func issueChoices() desk.Choices {
	out := desk.Choices{}
	for _, x := range issues {
		out = append(out, [2]string{x.Code, x.Title})
	}
	return out
}

// ask reads what a follow-up is about from its address: the issue, the country
// and the schools ticked, or every school of the country that has the issue.
func (c *call) ask() (asking, error) {
	a := asking{}
	list := c.who.places(func(x string) bool { return c.who.convenes(x) || c.who.vpIn(x) })
	if len(list) == 0 {
		return a, closed()
	}
	x, known := issueOf(c.Query.Get("issue"))
	a.issue = x
	ids := slices.DeleteFunc(strings.Split(c.Query.Get("ids"), ","), func(s string) bool { return s == "" })
	if len(ids) > mostAtOnce {
		return a, desk.Refuse("Follow up at most %d schools at a time.", mostAtOnce)
	}
	code, near := c.Query.Get("country"), list
	if len(ids) > 0 {
		all, err := c.s.region.Journeys(c, idsOf(list), c.Today())
		if err != nil {
			return a, err
		}
		for _, j := range all {
			if slices.Contains(ids, j.ID) {
				a.schools = append(a.schools, j)
			}
		}
		if len(a.schools) == 0 {
			return a, closed()
		}
		if slices.ContainsFunc(a.schools, func(j regional.Journey) bool { return j.Country != a.schools[0].Country }) {
			return a, desk.Refuse("These schools are in different countries. Tick the schools of one country, because each country has its own Project Coordinator.")
		}
		code = a.schools[0].Country
	}
	if code != "" {
		near = slices.DeleteFunc(slices.Clone(list), func(p place) bool { return p.ID != code && !strings.EqualFold(p.Code, code) })
	} else if i := slices.IndexFunc(list, func(p place) bool { return c.s.region.Kept(p.Country) }); i >= 0 {
		near = list[i:]
	}
	if len(near) == 0 {
		return a, closed()
	}
	a.place = near[0]
	if !c.s.region.Kept(a.place.Country) {
		return a, desk.Refuse("%s keeps its own records, so its people cannot be given work from here. Schedule a call with them instead.", a.place.Name)
	}
	if known && len(ids) == 0 {
		all, err := c.s.withIssue(c, x, a.place, fiscal(c.Today()), c.Today())
		if err != nil {
			return a, err
		}
		if len(all) == 0 {
			return a, desk.Refuse("No school in %s has this any more.", a.place.Name)
		}
		a.schools = all
	}
	people, err := c.colleagues(a.place.ID)
	if err != nil {
		return a, err
	}
	heads, err := c.Pairs(`SELECT DISTINCT u.id, u.name || ' (Country Director, as a request)' FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country
 WHERE u.is_active AND u.deleted_at IS NULL AND u.id <> $2 AND al.country_id::text = $1 AND u.active_role = 'CountryDirector' ORDER BY 2, 1`, a.place.ID, c.Person.UserID)
	if err != nil {
		return a, err
	}
	a.people = append(people, heads...)
	if known {
		if a.again, err = readFollowed(c, c.Q, `t.country_id::text = $1 AND t.suggestion_key LIKE $2 AND x.status NOT IN ('verified', 'cancelled') ORDER BY x.due_date, x.id`, a.place.ID, "issue:"+x.Code+":%"); err != nil {
			return a, err
		}
		if len(ids) > 0 {
			// Only a follow-up that names one of these schools repeats this one.
			a.again = slices.DeleteFunc(a.again, func(f followed) bool {
				return !slices.ContainsFunc(f.Schools, func(id string) bool { return slices.Contains(ids, id) })
			})
		}
	}
	return a, nil
}

// withIssue are a country's schools that have an issue now.
func (s *Service) withIssue(ctx context.Context, x issue, p place, fy string, today time.Time) ([]regional.Journey, error) {
	list, err := s.region.Journeys(ctx, []string{p.ID}, today)
	if err != nil {
		return nil, err
	}
	helped, err := s.helped(ctx, []string{p.ID}, fy)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(list), func(j regional.Journey) bool { return !j.Assigned || !x.is(j, helped[j.ID], today) }), nil
}

// helped are the schools with confirmed EdTech support in a year.
func (s *Service) helped(ctx context.Context, countries []string, fy string) (map[string]bool, error) {
	list, err := s.region.Supported(ctx, countries, fy)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, x := range list {
		out[x.ID] = true
	}
	return out, nil
}

// namedAtMost is how many schools a form or a task names before it counts the
// rest: its own page lists them all.
const namedAtMost = 12

func namesOf(list []regional.Journey) string {
	out := []string{}
	for i, j := range list {
		if i == namedAtMost {
			out = append(out, "and "+strconv.Itoa(len(list)-i)+" more")
			break
		}
		out = append(out, j.Name)
	}
	return strings.Join(out, ", ")
}

func askForm(c *call) (*sheet, error) {
	a, err := c.ask()
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Follow up", sub: a.place.Name, submit: "Send", about: a}
	days := 14
	what := in{name: "what", label: "What you ask for", kind: "textarea", must: true, long: 2000}
	if a.issue.Code != "" {
		f.title, days, what.value = a.issue.Title, a.issue.Days, a.issue.Ask
	} else {
		title := in{name: "title", label: "What it is about", must: true, long: 160}
		if c.Query.Get("about") == "partner" {
			title.value, what.value = "Partner work not done", "Speak to the partner, agree a day for each school or take it back, and say here what was agreed."
		}
		f.in = append(f.in, title)
	}
	if n := len(a.schools); n > 0 {
		f.above = append(f.above, desk.Facts(regional.Plural(n, "school", "schools"), namesOf(a.schools)))
	}
	f.in = append(f.in, what)
	// The Project Coordinator is who most of this is for.
	who := ""
	if ids, err := c.who.holders(c, office{officeCoordinator, a.place.ID}, a.place.Region.ID); err != nil {
		return nil, err
	} else if len(ids) > 0 && a.people.Has(ids[0]) {
		who = ids[0]
	}
	f.in = append(f.in, in{name: "person", label: "Who acts", kind: "select", value: who, must: true, pick: a.people, blank: "Choose a person"},
		in{name: "due", label: "Answer by", kind: "date", value: workday(c.Today().AddDate(0, 0, days), 1).Format(time.DateOnly), must: true, ahead: true})
	if len(a.again) > 0 {
		x := a.again[0]
		f.above = append(f.above, desk.Note(x.To+" was asked about this on "+dayWords(x.Sent)+", and answers by "+dayWords(x.Due)+".", "warning"), desk.Link("Open that follow-up", asksPage+"/"+x.ID))
		f.in = append(f.in, in{name: "again", label: "Send another one", kind: "checkbox", must: true})
	}
	return f, nil
}

func saveAsk(c *call, f *sheet) (desk.Answer, error) {
	a := f.about.(asking)
	n := len(a.schools)
	title, key := c.text("title"), ""
	if a.issue.Code != "" {
		title, key = a.issue.Title+", "+a.place.Name, issueKey(a.issue, a.place.ID, n)
		if n > 0 {
			title = a.issue.Title + ": " + regional.Plural(n, "school", "schools") + ", " + a.place.Name
		}
		if n == 1 {
			title = a.issue.Title + ": " + a.schools[0].Name
		}
	}
	what := c.text("what")
	if n > 0 {
		what += "\n\nSchools: " + namesOf(a.schools) + "."
	}
	id, err := c.assign(assignment{title: title, what: what, to: c.text("person"), country: a.place.ID, due: *c.day("due"), key: key})
	if err != nil {
		return desk.Answer{}, err
	}
	for _, j := range a.schools {
		if _, err := c.Exec(`INSERT INTO org_structure.school_ask (task_id, school_id, about, requirement_id, created_at) VALUES ($1, $2, 'edtech', $3, $4)`, id, j.ID, a.issue.Code, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Sent to "+a.people.Label(c.text("person"))+".", asksPage+"/"+id), nil
}

// ── What is done with one ───────────────────────────────────────────────────

func (c *call) theFollowed(may func(*call, followed) bool) (followed, error) {
	list, err := readFollowed(c, c.Q, `x.id = $1`+c.lock("x"), c.Args[0])
	if err != nil {
		return followed{}, err
	}
	if len(list) == 0 || !may(c, list[0]) {
		return followed{}, closed()
	}
	return list[0], nil
}

func askMove(title, line, reason string, may func(*call, followed) bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		x, err := c.theFollowed(may)
		if err != nil {
			return nil, err
		}
		f := &sheet{title: title, sub: x.Title, submit: strings.Fields(title)[0], about: x}
		if line != "" {
			f.above = append(f.above, desk.Line(line))
		}
		if x.Outcome != "" {
			f.above = append(f.above, desk.Facts("Answer", x.Outcome))
		}
		if reason != "" {
			f.in = append(f.in, in{name: "reason", label: reason, kind: "textarea", must: true, long: 1000})
		} else {
			f.in = append(f.in, in{name: "reason", label: "Note", kind: "textarea", long: 1000})
		}
		return f, nil
	}
}

func saveAskMove(action, message string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(followed)
		err := (&extrawork.Service{}).Move(c, c.Tx(), c.Person.UserID, x.ID, action, map[string]string{"reason": c.text("reason"), "note": c.text("reason")}, c.Now)
		var refused *extrawork.Refusal
		if errors.As(err, &refused) {
			return desk.Answer{}, desk.Refuse("%s", refused.Message)
		}
		if err != nil {
			return desk.Answer{}, err
		}
		c.says("tasks", "", map[string]string{"verify": "Your answer was accepted", "return": "Follow-up returned", "cancel": "Follow-up cancelled"}[action], strings.TrimSpace(x.Title+". "+c.text("reason")), "normal", x.Assignee)
		return done(message, asksPage+"/"+x.ID), c.Audit("edtech.task_"+action, "ExtraAssignment", x.ID, map[string]any{"note": c.text("reason")})
	}
}

func saveReminder(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(followed)
	if !x.open() || x.Status == "submitted" {
		return desk.Answer{}, desk.Refuse("Nothing is owed on this follow-up now.")
	}
	if x.Reminded != nil && c.Now.Sub(*x.Reminded) < 12*time.Hour {
		return desk.Answer{}, desk.Refuse("A reminder went out less than 12 hours ago.")
	}
	if _, err := c.Exec(`UPDATE edtech.task SET reminded_at = $2 WHERE assignment_id = $1`, x.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	c.says("tasks", "", "Reminder: "+x.Title, strings.TrimSpace("Due "+dayWords(x.Due)+". "+c.text("reason")), "high", x.Assignee)
	return done("Reminder sent.", asksPage+"/"+x.ID), c.Audit("edtech.task_reminded", "ExtraAssignment", x.ID, nil)
}

func (v *view) askActions(f followed, control func(label, path string) *screensv1.PageAction) []*screensv1.PageAction {
	if !f.open() || f.Assigner != v.p.UserID && f.Reviewer != v.p.UserID {
		return nil
	}
	at := asksPage + "/" + f.ID
	if f.Status == "submitted" {
		return []*screensv1.PageAction{control("Accept", at+"/accept"), control("Return", at+"/return")}
	}
	return []*screensv1.PageAction{control("Remind", at+"/remind"), control("Cancel", at+"/cancel")}
}

// ── The pages ───────────────────────────────────────────────────────────────

var followStates = desk.Choices{{"open", "Open"}, {"answered", "Answered"}, {"late", "Overdue"}, {"all", "All"}}

// remaining is how many of a follow-up's schools still have its issue, and
// whether that can be told.
func (v *view) remaining(f followed, now map[string]regional.Journey, helped map[string]bool) (left []string, ok bool) {
	x, known := f.issue()
	if !known || len(f.Schools) == 0 {
		return nil, false
	}
	for _, id := range f.Schools {
		if j, here := now[id]; here && x.is(j, helped[id], v.today) {
			left = append(left, id)
		}
	}
	return left, true
}

func (v *view) standing(countries []string) (map[string]regional.Journey, map[string]bool, error) {
	list, err := v.s.region.Journeys(v.ctx, countries, v.today)
	if err != nil {
		return nil, nil, err
	}
	helped, err := v.s.helped(v.ctx, countries, fiscal(v.today))
	if err != nil {
		return nil, nil, err
	}
	now := map[string]regional.Journey{}
	for _, j := range list {
		now[j.ID] = j
	}
	return now, helped, nil
}

func (v *view) followups(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.followup(args[0])
	}
	// Who was asked opens their own; the list is for those who watch.
	if len(args) > 1 || len(v.allowed) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Follow-ups", "What was asked of the countries, and whether it changed anything.")
	if v.anywhere(v.convenes) {
		h.Actions = append(h.Actions, desk.Button("New follow-up", v.at(asksPage+"/new"), true))
	}
	state := v.filter("state", "State", "Open", followStates[1:])
	list, err := readFollowed(v.ctx, v.s.db, `t.country_id::text = ANY($1) ORDER BY x.status IN ('verified', 'cancelled'), x.status <> 'submitted', x.due_date, x.id`, v.ids())
	if err != nil {
		return nil, err
	}
	now, helped, err := v.standing(v.ids())
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, f := range list {
		words, tone := f.state(v.today)
		if state.Value != "all" && !f.open() || state.Value == "answered" && f.Status != "submitted" || state.Value == "late" && words != "Overdue" {
			continue
		}
		before, still := regional.None, regional.None
		if left, ok := v.remaining(f, now, helped); ok {
			before, still = regional.Count(len(f.Schools)), regional.Count(len(left))
		}
		row := regional.RowOf(regional.Link(f.Title, asksPage+"/"+f.ID), regional.Cell(v.nameOfCountry(f.Country)), regional.Cell(f.To), regional.Cell(dayWords(f.Due)), regional.Cell(before), regional.Cell(still), regional.Badge(words, tone))
		desk.Act(row, v.askActions(f, desk.Menu)...)
		rows = append(rows, row)
	}
	t := regional.Paged("Follow-ups", "Nothing is waiting for an answer.", cols("Follow-up", "Country", "With", "Answer by", "#Schools then", "#Still so now", "State"), rows, v.query, "followups_page")
	if len(rows) > 0 {
		t.GetTable().Footnote = "Schools then is how many schools the follow-up named. Still so now is how many of them have the same problem today."
	}
	return answer(h, v.filters(state), t), nil
}

func (v *view) followup(id string) (*screensv1.GetPageResponse, error) {
	list, err := readFollowed(v.ctx, v.s.db, `x.id = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.meets(list[0].Country) && list[0].Assignee != v.p.UserID {
		return nil, pagegate.ErrNotAvailable
	}
	f := list[0]
	standing, _ := f.state(v.today)
	h := &screensv1.PageHeader{Eyebrow: "Follow-up", Title: f.Title}
	for i, a := range v.askActions(f, func(label, path string) *screensv1.PageAction { return desk.Button(label, path, false) }) {
		if i == 0 && f.Status == "submitted" {
			a = desk.Button(a.Label, a.Href, true)
		}
		h.Actions = append(h.Actions, a)
	}
	if f.Assignee == v.p.UserID && f.open() {
		h.Actions = append(h.Actions, &screensv1.PageAction{Key: "button", Label: "Answer it", Enabled: true, Primary: true, Href: "/extra-work"})
	}
	lines := []string{"State", standing, "With", f.To, "Asked by", f.From, "Sent", dayWords(f.Sent), "Answer by", dayWords(f.Due)}
	now, helped, err := v.standing([]string{f.Country})
	if err != nil {
		return nil, err
	}
	left, compared := v.remaining(f, now, helped)
	if compared {
		lines = append(lines, "Schools then", regional.Count(len(f.Schools)), "Still so now", regional.Count(len(left)))
	}
	ask, _, _ := strings.Cut(f.What, "\n\nSchools: ")
	blocks := []*screensv1.PageBlock{panel("", "", facts(lines...), heading("What was asked"), words(ask), heading("Answer"), words(regional.OrNone(f.Outcome)))}
	if len(f.Schools) > 0 {
		rows := []*screensv1.PageRow{}
		for _, id := range f.Schools {
			j, here := now[id]
			if !here {
				continue
			}
			cell := regional.Badge("Put right", "success")
			if slices.Contains(left, id) {
				cell = regional.Badge("Still so", "warning")
			} else if !compared {
				cell = regional.Cell(regional.None)
			}
			rows = append(rows, regional.RowOf(regional.Link(j.Name, schoolPage(id)), regional.Cell(regional.OrNone(j.District)), regional.Cell(regional.OrNone(j.Officer)), regional.Cell(j.Need()), cell))
		}
		blocks = append(blocks, regional.Paged("Schools", "These schools are closed or moved.", cols("School", "District", "CCEO", "Needs next", "Now"), rows, v.query, "schools_page"))
	}
	return answer(h, blocks...), nil
}
