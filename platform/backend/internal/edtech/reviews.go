package edtech

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A country's review happens once a month: the Regional EdTech Lead, the
// Country Director, the Project Coordinator and the Program Leads read the
// same page, agree what to do, and each action becomes a task. The figures
// are kept as they stood that day.

func reviewForms() []act {
	return slices.Concat([]act{
		{"/reviews/new", reviewForm, saveReview},
		{"/reviews/" + ref + "/task", reviewTask, saveReviewTask},
		{"/reviews/" + ref + "/hold", holdForm, saveHold},
		{"/tasks/new", taskForm, saveTask},
	}, storyForms())
}

// convenes is who plans and closes a country's review.
func (r *reader) convenes(country string) bool {
	return r.leadsIn(country) || r.is(country, roleCD) || r.plans(country)
}

type review struct {
	ID, Region, Country string
	Month, On           time.Time
	Status              string
	Figures             []byte
	Attended, Decisions string
	Maker, Holder       string
	Held                *time.Time
}

const reviewSQL = `SELECT r.id::text, r.region_id::text, r.country_id::text, r.month, r.meeting_on, r.status, r.figures, r.attended, r.decisions, r.created_by, COALESCE(u.name, ''), r.held_at FROM edtech.review r LEFT JOIN "user" u ON u.id = r.held_by WHERE `

func (v *view) readReviews(where string, args ...any) ([]review, error) {
	rows, err := v.s.db.Query(v.ctx, reviewSQL+where, args...)
	if err != nil {
		return nil, fail("reading the country reviews", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[review])
	if err != nil {
		return nil, fail("reading the country reviews", err)
	}
	return list, nil
}

func (r review) state(today time.Time) (string, string) {
	switch {
	case r.Status == "held":
		return "Held", "success"
	case r.On.Before(today):
		return "Overdue", "danger"
	}
	return "Planned", "info"
}

func (v *view) reviews(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.review(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Reviews and Tasks", "The monthly review of each country, the actions agreed there and the stories told with consent.")
	var blocks []*screensv1.PageBlock
	var err error
	switch v.tab {
	case "tasks":
		if v.anywhere(v.convenes) {
			h.Actions = append(h.Actions, desk.Button("Assign a task", Root+"/tasks/new", true))
		}
		var t *screensv1.PageBlock
		t, err = v.taskTable("Tasks", "No task yet.", `t.country_id::text = ANY($1) ORDER BY x.status IN ('verified', 'cancelled'), x.due_date, x.id`, v.ids())
		blocks = []*screensv1.PageBlock{t}
	case "stories":
		blocks, err = v.storiesTab()
	default:
		if v.anywhere(v.convenes) {
			h.Actions = append(h.Actions, desk.Button("Plan a review", Root+"/reviews/new", true))
		}
		blocks, err = v.reviewsTab()
	}
	if err != nil {
		return nil, err
	}
	return answer(h, append([]*screensv1.PageBlock{v.filters()}, blocks...)...), nil
}

func (v *view) reviewsTab() ([]*screensv1.PageBlock, error) {
	first, last := regional.YearDays(v.fy)
	list, err := v.readReviews(`r.country_id::text = ANY($1) AND r.month BETWEEN $2 AND $3 ORDER BY r.month DESC, r.meeting_on, r.id`, v.ids(), first, last)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, r := range list {
		state, tone := r.state(v.today)
		rows = append(rows, regional.RowOf(regional.Link(v.nameOfCountry(r.Country)+", "+r.Month.Format("January 2006"), Root+"/reviews/"+r.ID), regional.Cell(dayWords(r.On)), regional.Badge(state, tone), regional.Cell(regional.OrNone(short(r.Decisions, 160)))))
	}
	return []*screensv1.PageBlock{regional.Table("Country reviews", "No review this year yet.", cols("Review", "Meeting", "State", "Decisions"), rows)}, nil
}

func (v *view) review(id string) (*screensv1.GetPageResponse, error) {
	list, err := v.readReviews(`r.id::text = $1`, orgstructure.LongID(id))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.meets(list[0].Country) {
		return nil, pagegate.ErrNotAvailable
	}
	r := list[0]
	p, ok := v.placeOf(r.Country)
	if !ok {
		return nil, pagegate.ErrNotAvailable
	}
	state, _ := r.state(v.today)
	at := Root + "/reviews/" + r.ID
	h := &screensv1.PageHeader{Eyebrow: p.Name, Title: "EdTech review, " + r.Month.Format("January 2006"), Description: state + ". Meeting on " + dayWords(r.On) + "."}
	if v.convenes(r.Country) {
		if r.Status == "planned" {
			h.Actions = append(h.Actions, desk.Button("Agree an action", at+"/task", false), desk.Button("Close the review", at+"/hold", true))
		} else {
			h.Actions = append(h.Actions, desk.Button("Agree an action", at+"/task", false))
		}
	}
	blocks := []*screensv1.PageBlock{}
	if r.Status == "held" {
		blocks = append(blocks, panel("What was decided", "", facts("Who attended", r.Attended, "Closed by", r.Holder+", "+regional.When(r.Held)), words(r.Decisions)))
	}
	before, err := v.taskTable("Actions since the last review", "None were agreed.", `t.review_id = (SELECT b.id FROM edtech.review b WHERE b.country_id = $1::uuid AND b.month < $2 ORDER BY b.month DESC LIMIT 1) ORDER BY x.due_date, x.id`, r.Country, r.Month)
	if err != nil {
		return nil, err
	}
	raw := r.Figures
	if r.Status != "held" {
		f, err := v.s.picture(v.ctx, []place{p}, fiscal(r.Month), v.today)
		if err != nil {
			return nil, err
		}
		if raw, err = json.Marshal(f); err != nil {
			return nil, err
		}
	}
	figures, err := thaw(raw)
	if err != nil {
		return nil, err
	}
	now, err := v.taskTable("Actions agreed in this review", "None yet.", `t.review_id = $1::uuid ORDER BY x.due_date, x.id`, r.ID)
	if err != nil {
		return nil, err
	}
	return answer(h, append(append(append(blocks, before), figures...), now)...), nil
}

// picture is a country's or a region's figures on a day, to be kept.
func (s *Service) picture(ctx context.Context, countries []place, fy string, today time.Time) (frozen, error) {
	f := frozen{Day: dayWords(today)}
	m, err := s.region.EdTech(ctx, countriesOf(countries), fy, today)
	if err != nil {
		return f, err
	}
	for _, x := range m.Metrics(func(string, ...string) string { return "" }) {
		f.Metrics = append(f.Metrics, [3]string{x.Label, x.Value, x.Helper})
	}
	f.Metrics = append(f.Metrics, [3]string{"Checks due", regional.Count(m.CheckDue), "Schools with equipment not checked in six months"}, [3]string{"Open faults", regional.Count(m.Faults), ""})
	names := map[string]string{}
	for _, p := range countries {
		names[p.ID] = p.Name
	}
	targets, err := s.region.EdTechTargets(ctx, countriesOf(countries), fy, today)
	if err != nil {
		return f, err
	}
	t := kept{Title: "Priorities", Columns: []string{"Priority", "Year's number", "Done", "Due by the day"}, Rows: [][]string{}}
	for _, x := range targets {
		if x.Value == nil {
			continue
		}
		title := x.Priority.Title
		if len(countries) > 1 {
			title = names[x.Country] + ": " + title
		}
		t.Rows = append(t.Rows, []string{title, regional.Count(*x.Value), regional.Count(x.Done), regional.Decimal(&x.ToDate)})
	}
	f.Tables = append(f.Tables, t)
	plans := kept{Title: "Approved country plans", Columns: []string{"Country", "Lines of work", "Done", "Behind"}, Rows: [][]string{}}
	for _, p := range countries {
		docs, err := readDocuments(ctx, s.db, `d.kind = 'plan' AND d.status = 'approved' AND d.fy = $1 AND d.country_id::text = $2`, fy, p.ID)
		if err != nil {
			return f, err
		}
		if len(docs) == 0 {
			plans.Rows = append(plans.Rows, []string{p.Name, "No approved plan", regional.None, regional.None})
			continue
		}
		lines, err := readLines(ctx, s.db, docs[0].ID)
		if err != nil {
			return f, err
		}
		if err := s.progress(ctx, docs[0], lines, today); err != nil {
			return f, err
		}
		n := map[string]int{}
		for _, l := range lines {
			state, _ := l.standing(fy, today)
			n[state]++
		}
		plans.Rows = append(plans.Rows, []string{p.Name, strconv.Itoa(len(lines)), strconv.Itoa(n["Done"]), strconv.Itoa(n["Behind"])})
	}
	f.Tables = append(f.Tables, plans)
	schools, err := s.region.Journeys(ctx, idsOf(countries), today)
	if err != nil {
		return f, err
	}
	core := []regional.Journey{}
	for _, j := range regional.AssignedOnly(schools) {
		if j.Type == "core" && j.Step() < regional.InUse {
			core = append(core, j)
		}
	}
	slices.SortStableFunc(core, func(a, b regional.Journey) int { return a.Step() - b.Step() })
	gaps := kept{Title: fmt.Sprintf("Core schools furthest from the goal, of %d not using technology yet", len(core)), Columns: []string{"School", "School ID", "Step", "Needs next"}, Rows: [][]string{}}
	for _, j := range core[:min(10, len(core))] {
		gaps.Rows = append(gaps.Rows, []string{j.Name, j.Code, regional.StepNames[j.Step()], j.Need()})
	}
	f.Tables = append(f.Tables, gaps)
	return f, nil
}

// Forms.

func reviewForm(c *call) (*sheet, error) {
	list := c.who.places(c.who.convenes)
	if len(list) == 0 {
		return nil, closed()
	}
	return &sheet{title: "Plan a review", submit: "Plan", about: list, above: []*desk.Item{desk.Line("One a month for each country. The Country Director, the Project Coordinator and the Program Leads are told.")}, in: []in{
		{name: "country", label: "Country", kind: "select", value: list[0].ID, must: true, pick: countryChoices(list)}, {name: "on", label: "Meeting day", kind: "date", must: true, ahead: true}}}, nil
}

func saveReview(c *call, f *sheet) (desk.Answer, error) {
	p, ok := c.who.placeOf(c.text("country"))
	if !ok {
		return desk.Answer{}, closed()
	}
	on := *c.day("on")
	month := time.Date(on.Year(), on.Month(), 1, 0, 0, 0, 0, time.UTC)
	var id string
	made, err := c.One(`INSERT INTO edtech.review (region_id, country_id, month, meeting_on, created_by, created_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6) ON CONFLICT (country_id, month) DO NOTHING RETURNING id::text`, []any{p.Region.ID, p.ID, month, on, c.Person.UserID, c.Now}, &id)
	if err != nil {
		return desk.Answer{}, err
	}
	if !made {
		return desk.Answer{}, desk.Refuse("%s already has a review in %s.", p.Name, on.Format("January"))
	}
	for _, o := range []office{{officeLead, ""}, {officeCoordinator, p.ID}, {roleCD, p.ID}, {rolePL, p.ID}} {
		if err := c.tell(o, p.Region.ID, "reviews", id, "EdTech review planned", p.Name+", "+dayWords(on)+". The page already shows the figures.", "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Planned.", Root+"/reviews/"+id), c.Audit("edtech.review_planned", "EdTechReview", id, map[string]any{"country": p.ID, "on": iso(&on)})
}

type meeting struct {
	review
	people desk.Choices
}

func (c *call) theReview(open bool) (review, error) {
	list, err := desk.Rows[review](c.Call, reviewSQL+`r.id::text = $1`+c.lock("r"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return review{}, err
	}
	if len(list) == 0 || !c.who.convenes(list[0].Country) {
		return review{}, closed()
	}
	if open && list[0].Status == "held" {
		return review{}, desk.Refuse("This review is closed and its figures are kept.")
	}
	return list[0], nil
}

func reviewTask(c *call) (*sheet, error) {
	r, err := c.theReview(false)
	if err != nil {
		return nil, err
	}
	people, err := c.colleagues(r.Country)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Agree an action", sub: r.Month.Format("January 2006"), submit: "Assign", about: meeting{r, people}, above: []*desk.Item{desk.Line("Work for a CCEO goes through their Program Lead.")}, in: taskFields(people)}, nil
}

func taskFields(people desk.Choices) []in {
	return []in{{name: "title", label: "What will be done", must: true, long: 200}, {name: "what", label: "Details", kind: "textarea", must: true, long: 4000}, {name: "person", label: "Who does it", kind: "select", must: true, pick: people, blank: "Choose a person"}, {name: "due", label: "Due", kind: "date", must: true, ahead: true}}
}

func saveReviewTask(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(meeting)
	_, err := c.assign(assignment{title: c.text("title"), what: c.text("what"), to: c.text("person"), country: r.Country, review: r.ID, due: *c.day("due")})
	return done("Assigned to "+r.people.Label(c.text("person"))+".", Root+"/reviews/"+r.ID), err
}

func holdForm(c *call) (*sheet, error) {
	r, err := c.theReview(true)
	if err != nil {
		return nil, err
	}
	if r.On.After(c.Today()) {
		return nil, desk.Refuse("The meeting is on %s. Close the review once it has been held.", dayWords(r.On))
	}
	return &sheet{title: "Close the review", sub: r.Month.Format("January 2006"), submit: "Close", about: r, above: []*desk.Item{desk.Line("The figures are kept as they stand now and no longer change.")}, in: []in{
		{name: "attended", label: "Who attended", kind: "textarea", must: true, long: 2000}, {name: "decisions", label: "What was decided", kind: "textarea", must: true, long: 6000}}}, nil
}

func saveHold(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(review)
	p, ok := c.who.placeOf(r.Country)
	if !ok {
		return desk.Answer{}, closed()
	}
	shown, err := c.s.picture(c, []place{p}, fiscal(r.Month), c.Today())
	if err != nil {
		return desk.Answer{}, err
	}
	raw, err := json.Marshal(shown)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.review SET status = 'held', figures = $2, attended = $3, decisions = $4, held_by = $5, held_at = $6 WHERE id = $1::uuid`, r.ID, raw, c.text("attended"), c.text("decisions"), c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Closed. The figures are kept.", Root+"/reviews/"+r.ID), c.Audit("edtech.review_held", "EdTechReview", r.ID, map[string]any{"country": r.Country})
}

func taskForm(c *call) (*sheet, error) {
	list := c.who.places(c.who.convenes)
	if len(list) == 0 {
		return nil, closed()
	}
	i := slices.IndexFunc(list, func(p place) bool { return p.ID == c.Query.Get("country") })
	if i < 0 {
		i = 0
	}
	people, err := c.colleagues(list[i].ID)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Assign a task", sub: list[i].Name, submit: "Assign", about: meeting{review{Country: list[i].ID}, people}, in: taskFields(people)}, nil
}

func saveTask(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(meeting)
	_, err := c.assign(assignment{title: c.text("title"), what: c.text("what"), to: c.text("person"), country: r.Country, due: *c.day("due")})
	return done("Assigned to "+r.people.Label(c.text("person"))+".", Root+"/reviews?tab=tasks"), err
}

var taskStates = map[string][2]string{"assigned": {"Assigned", "info"}, "acknowledged": {"Acknowledged", "info"}, "in_progress": {"In progress", "info"}, "submitted": {"Submitted", "warning"}, "returned": {"Returned", "danger"}, "verified": {"Accepted", "success"}, "cancelled": {"Cancelled", "neutral"}}

func (v *view) taskTable(title, none, where string, args ...any) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT x.id, x.title, t.country_id::text, COALESCE(a.name, ''), COALESCE(b.name, ''), x.assignee_id, x.reviewer_id, x.due_date, x.status, x.outcome FROM edtech.task t JOIN hr_extra_assignment x ON x.id = t.assignment_id LEFT JOIN "user" a ON a.id = x.assignee_id LEFT JOIN "user" b ON b.id = x.assigner_id WHERE `+where, args...)
	if err != nil {
		return nil, fail("reading the tasks", err)
	}
	var id, what, country, to, from, assignee, reviewer, status, outcome string
	var due time.Time
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&id, &what, &country, &to, &from, &assignee, &reviewer, &due, &status, &outcome}, func() error {
		state, ok := taskStates[status]
		if !ok {
			state = [2]string{upperFirst(status), "neutral"}
		}
		if due.Before(v.today) && !slices.Contains([]string{"submitted", "verified", "cancelled"}, status) {
			state = [2]string{"Overdue", "danger"}
		}
		name := &screensv1.PageCell{Text: what, Strong: true}
		// The task itself is worked where every extra assignment is.
		if assignee == v.p.UserID || reviewer == v.p.UserID {
			name.Href = "/extra-work"
		}
		out = append(out, regional.RowOf(name, regional.Cell(v.nameOfCountry(country)), regional.Cell(to), regional.Cell(from), regional.Cell(dayWords(due)), regional.Badge(state[0], state[1]), regional.Cell(regional.OrNone(outcome))))
		return nil
	}); err != nil {
		return nil, fail("reading the tasks", err)
	}
	return regional.Paged(title, none, cols("Task", "Country", "For", "From", "Due", "State", "Outcome"), out, v.query, "tasks_page"), nil
}
