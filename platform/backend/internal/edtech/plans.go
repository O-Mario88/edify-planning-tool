package edtech

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A country's EdTech plan is a list of lines: what work, for which priority,
// in which quarter, with how many schools, towards which number and at what
// cost. Once approved it is what the year is measured against.

// kinds are the works a line can plan.
var kinds = desk.Choices{{"assess", "Readiness assessments"}, {"train", "Training"}, {"equip", "Equipping schools"}, {"check", "Equipment checks"}, {"observe", "Observing teachers"}, {"other", "Other work"}}

var schoolTypes = desk.Choices{{"core", "Core schools"}, {"client", "Client schools"}}

type line struct {
	ID, Priority, Work, What, Type string
	Quarter, Schools, Target       int
	Budget                         int64
	Currency                       string
	Done                           int
	DoneNote                       string
}

func readLines(ctx context.Context, q orgstructure.Querier, document string) ([]line, error) {
	rows, err := q.Query(ctx, `SELECT l.id::text, l.priority, l.work, l.what, l.school_type, l.quarter, l.schools, l.target, l.budget, l.currency, COALESCE(p.done, 0), COALESCE(p.note, '')
 FROM edtech.plan_line l LEFT JOIN LATERAL (SELECT done, note FROM edtech.plan_progress WHERE line_id = l.id ORDER BY at DESC, id LIMIT 1) p ON true
 WHERE l.document_id::text = $1 AND l.removed_at IS NULL ORDER BY l.quarter, l.priority, l.work, l.school_type, l.id`, document)
	if err != nil {
		return nil, fail("reading the planned work", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[line])
}

// counter is what the platform counts a line by; empty when only the
// coordinator can say how far it is.
func (l line) counter() string {
	if l.Work == "other" {
		return ""
	}
	p, _ := regional.EdTechPriorityOf(l.Priority)
	if l.Target > 0 {
		return p.Code
	}
	switch l.Work {
	case "assess":
		return "EDTECH_PIPELINE"
	case "equip":
		return "EDTECH_ACCESS"
	case "check":
		return regional.ChecksDone
	case "observe":
		return regional.ObservationsDone
	}
	if p.Course == "" {
		return ""
	}
	return p.Code
}

// goal is the number a line is measured against.
func (l line) goal() int {
	if l.Target > 0 && l.Work != "other" {
		return l.Target
	}
	return l.Schools
}

func planForms() []act {
	at := `/documents/` + ref + `/lines`
	return []act{
		{"/plans/new", newPlan, savePlan},
		{at + "/new", lineForm, saveLine},
		{at + "/" + ref + "/edit", lineForm, saveLine},
		{at + "/" + ref + "/remove", removeLine, saveRemoval},
		{at + "/" + ref + "/progress", progressForm, saveProgress},
	}
}

func newPlan(c *call) (*sheet, error) {
	list := c.who.places(c.who.plans)
	if len(list) == 0 {
		return nil, closed()
	}
	p := list[0]
	d := document{Kind: planKind, Region: p.Region.ID, Country: p.ID, FY: c.year(), Title: p.Name + " EdTech plan FY" + c.year()}
	if err := c.none(d); err != nil {
		return nil, err
	}
	var approved int
	if _, err := c.One(`SELECT count(*) FROM edtech.document WHERE kind = 'plan' AND country_id::text = $1 AND fy = $2 AND status = 'approved'`, []any{p.ID, d.FY}, &approved); err != nil {
		return nil, err
	}
	if approved > 0 {
		return nil, desk.Refuse("This year's plan is approved. Open it and start a new version to change it.")
	}
	return &sheet{title: "Start the EdTech plan", sub: d.Title, submit: "Start draft", about: d, in: writing(d),
		above: []*desk.Item{desk.Line("Write what you have, then add the planned work. The plan goes to the Regional EdTech Lead first and then to the Regional Vice President.")}}, nil
}

func savePlan(c *call, f *sheet) (desk.Answer, error) {
	d := f.about.(document)
	text := map[string]string{}
	for _, p := range parts[d.Kind] {
		text[p.key] = c.text(p.key)
	}
	id, err := c.makeDocument(d, text)
	return done("Draft started. Now add the planned work.", Root+"/documents/"+id), err
}

// planned is what a line's form is about.
type planned struct {
	plan document
	line line
}

// thePlan is the plan a line's form is about, and the line when it names one.
func (c *call) thePlan(status ...string) (planned, error) {
	d, err := c.theDocument(func(d document) bool { return d.Kind == planKind && c.who.plans(d.Country) })
	if err != nil {
		return planned{}, err
	}
	if !slices.Contains(status, d.Status) {
		if slices.Contains(status, "approved") {
			return planned{}, desk.Refuse("Progress is recorded on the approved plan.")
		}
		return planned{}, desk.Refuse("This version was submitted and its lines can no longer be changed.")
	}
	out := planned{plan: d}
	if len(c.Args) > 1 {
		lines, err := readLines(c, c.Q, d.ID)
		if err != nil {
			return out, err
		}
		i := slices.IndexFunc(lines, func(l line) bool { return l.ID == orgstructure.LongID(c.Args[1]) })
		if i < 0 {
			return out, closed()
		}
		out.line = lines[i]
	}
	return out, nil
}

func priorityChoices() desk.Choices {
	out := desk.Choices{}
	for _, p := range regional.EdTechPriorities {
		out = append(out, [2]string{p.Code, p.Title})
	}
	return out
}

func quarters(fy string) desk.Choices {
	out := desk.Choices{}
	for q := 1; q <= 4; q++ {
		a, b := regional.QuarterDays(fy, q)
		out = append(out, [2]string{strconv.Itoa(q), "Q" + strconv.Itoa(q) + ", " + a.Format("Jan") + " to " + b.Format("Jan 2006")})
	}
	return out
}

func lineForm(c *call) (*sheet, error) {
	p, err := c.thePlan("draft", "returned")
	if err != nil {
		return nil, err
	}
	l := p.line
	money, err := c.currencies(p.plan.Country)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Add planned work", sub: p.plan.name(), submit: "Add", about: p}
	if l.ID != "" {
		f.title, f.submit = "Change planned work", "Save"
	}
	if l.Currency == "" {
		l.Currency = money[0][0]
	}
	f.in = []in{
		{name: "priority", label: "Priority", kind: "select", value: l.Priority, must: true, pick: priorityChoices(), blank: "Choose a priority"},
		{name: "work", label: "Work", kind: "select", value: l.Work, must: true, pick: kinds, blank: "Choose the work"},
		{name: "what", label: "What will be done", value: l.What, must: true},
		{name: "quarter", label: "Quarter", kind: "select", value: number(int64(l.Quarter)), must: true, pick: quarters(p.plan.FY), blank: "Choose a quarter"},
		{name: "school_type", label: "Schools", kind: "select", value: l.Type, pick: schoolTypes, blank: "Core and client schools together"},
		{name: "schools", label: "Number of schools", kind: "number", value: number(int64(l.Schools)), most: 100000},
		{name: "target", label: "Adds to the priority's number", kind: "number", value: number(int64(l.Target)), most: 100000, help: "How many schools, loans, events or staff this work brings the priority. Leave empty when it only supports it."},
		{name: "budget", label: "Budget", kind: "number", value: number(l.Budget), help: "What it will cost. Money is still requested the usual way."},
		{name: "currency", label: "Currency", kind: "select", value: l.Currency, pick: money, must: true},
	}
	return f, nil
}

func saveLine(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(planned)
	l := line{ID: p.line.ID, Priority: c.text("priority"), Work: c.text("work"), What: c.text("what"), Type: c.text("school_type"), Quarter: int(c.whole("quarter")),
		Schools: int(c.whole("schools")), Target: int(c.whole("target")), Budget: c.whole("budget"), Currency: c.text("currency")}
	of, _ := regional.EdTechPriorityOf(l.Priority)
	if l.goal() == 0 {
		return desk.Answer{}, desk.Refuse("Give a number: how many schools, or what it adds to the priority.")
	}
	if !of.ByType && l.Target > 0 && l.Type != "" {
		return desk.Answer{}, desk.Refuse("%s is not counted by school type. Leave the schools at core and client together.", of.Title)
	}
	lines, err := readLines(c, c.Q, p.plan.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	// Two lines that count the same results in the same quarter would both
	// be shown as done by them.
	if counts := l.counter(); counts != "" {
		for _, x := range lines {
			if x.ID != l.ID && x.counter() == counts && x.Quarter == l.Quarter && (x.Type == l.Type || x.Type == "" || l.Type == "") {
				return desk.Answer{}, desk.Refuse("“%s” already plans these results in this quarter. Change that line instead.", x.What)
			}
		}
	}
	if l.ID == "" {
		if _, err := c.One(`INSERT INTO edtech.plan_line (document_id, priority, work, what, school_type, quarter, schools, target, budget, currency, created_by, created_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id::text`,
			[]any{p.plan.ID, l.Priority, l.Work, l.What, l.Type, l.Quarter, l.Schools, l.Target, l.Budget, l.Currency, c.Person.UserID, c.Now}, &l.ID); err != nil {
			return desk.Answer{}, err
		}
	} else if _, err := c.Exec(`UPDATE edtech.plan_line SET priority = $2, work = $3, what = $4, school_type = $5, quarter = $6, schools = $7, target = $8, budget = $9, currency = $10 WHERE id = $1::uuid`,
		l.ID, l.Priority, l.Work, l.What, l.Type, l.Quarter, l.Schools, l.Target, l.Budget, l.Currency); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", p.plan.page()), c.Audit("edtech.plan_line_saved", "EdTechPlanLine", l.ID, map[string]any{"plan": p.plan.ID, "priority": l.Priority, "quarter": l.Quarter, "schools": l.Schools, "target": l.Target, "budget": l.Budget})
}

func removeLine(c *call) (*sheet, error) {
	p, err := c.thePlan("draft", "returned")
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Remove planned work", sub: p.line.What, submit: "Remove", about: p, above: []*desk.Item{desk.Line("It leaves this version of the plan.")}}, nil
}

func saveRemoval(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(planned)
	if _, err := c.Exec(`UPDATE edtech.plan_line SET removed_at = $2 WHERE id = $1::uuid`, p.line.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Removed.", p.plan.page()), c.Audit("edtech.plan_line_removed", "EdTechPlanLine", p.line.ID, map[string]any{"plan": p.plan.ID})
}

func progressForm(c *call) (*sheet, error) {
	p, err := c.thePlan("approved")
	if err != nil {
		return nil, err
	}
	if p.line.counter() != "" {
		return nil, desk.Refuse("This line is counted from what is confirmed in schools. Record the work itself and it follows.")
	}
	return &sheet{title: "Record progress", sub: p.line.What, submit: "Save", about: p, in: []in{
		{name: "done", label: "Done so far, of " + strconv.Itoa(p.line.goal()), kind: "number", value: number(int64(p.line.Done)), must: true, most: 100000},
		{name: "note", label: "What was done", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveProgress(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(planned)
	if _, err := c.Exec(`INSERT INTO edtech.plan_progress (line_id, done, note, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5)`, p.line.ID, c.whole("done"), c.text("note"), c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Progress saved.", p.plan.page()), c.Audit("edtech.plan_progress", "EdTechPlanLine", p.line.ID, map[string]any{"done": c.whole("done")})
}

// progress works out how far each line is: the confirmed results of its
// quarter, or what the coordinator last said.
func (s *Service) progress(ctx context.Context, d document, lines []line, today time.Time) error {
	counted, err := s.region.Accepted(ctx, []string{d.Country}, d.FY, today)
	if err != nil {
		return err
	}
	for i, l := range lines {
		code := l.counter()
		if code == "" {
			continue
		}
		first, last := regional.QuarterDays(d.FY, l.Quarter)
		lines[i].Done, lines[i].DoneNote = 0, ""
		for _, x := range counted {
			if x.Priority == code && x.Country == d.Country && (l.Type == "" || x.Type == l.Type) && !x.Day.Before(first) && !x.Day.After(last) {
				lines[i].Done++
			}
		}
	}
	return nil
}

// standing says how a line is doing on a day.
func (l line) standing(fy string, today time.Time) (string, string) {
	first, last := regional.QuarterDays(fy, l.Quarter)
	switch {
	case l.Done >= l.goal():
		return "Done", "success"
	case today.Before(first):
		return "Not due yet", "neutral"
	case today.After(last):
		return "Behind", "danger"
	}
	gone := today.Sub(first).Hours() / 24 / 92
	if float64(l.Done) < float64(l.goal())*gone*0.8 {
		return "At risk", "warning"
	}
	return "On track", "info"
}

func cols(labels ...string) []*screensv1.PageColumn {
	out := []*screensv1.PageColumn{}
	for _, l := range labels {
		if n, ok := strings.CutPrefix(l, "#"); ok {
			out = append(out, regional.Num(n))
		} else {
			out = append(out, regional.Col(l))
		}
	}
	return out
}

func (v *view) planBlocks(d document) ([]*screensv1.PageBlock, error) {
	lines, err := readLines(v.ctx, v.s.db, d.ID)
	if err != nil {
		return nil, err
	}
	live := d.Status == "approved" || d.Status == "replaced"
	if live {
		if err := v.s.progress(v.ctx, d, lines, v.today); err != nil {
			return nil, err
		}
	}
	rows, budget := []*screensv1.PageRow{}, map[string]int64{}
	for _, l := range lines {
		p, _ := regional.EdTechPriorityOf(l.Priority)
		budget[l.Currency] += l.Budget
		who := "All"
		if l.Type != "" {
			who = strings.TrimSuffix(schoolTypes.Label(l.Type), " schools")
		}
		cells := []*screensv1.PageCell{regional.Cell("Q" + strconv.Itoa(l.Quarter)), {Text: l.What, Strong: true}, regional.Cell(p.Title), regional.Cell(kinds.Label(l.Work)), regional.Cell(who),
			regional.Cell(regional.Count(l.Schools)), regional.Cell(regional.Count(l.Target)), regional.Cell(regional.MoneyOf(l.Currency, l.Budget))}
		if live {
			state, tone := l.standing(d.FY, v.today)
			cells = append(cells, regional.Cell(regional.Of(l.Done, l.goal())), regional.Badge(state, tone))
		}
		row := regional.RowOf(cells...)
		if v.writes(d) {
			at := d.page() + "/lines/" + l.ID
			if d.open() {
				desk.Act(row, desk.Menu("Change", at+"/edit"), desk.Menu("Remove", at+"/remove"))
			} else if d.Status == "approved" && l.counter() == "" {
				desk.Act(row, desk.Menu("Record progress", at+"/progress"))
			}
		}
		rows = append(rows, row)
	}
	labels := []string{"Quarter", "Work", "Priority", "Kind", "Schools", "#Number of schools", "#Adds to priority", "#Budget"}
	if live {
		labels = append(labels, "#Done", "State")
	}
	t := regional.Table("Planned work", "No work added yet.", cols(labels...), rows)
	t.GetTable().Count = strconv.Itoa(len(lines))
	if s := sums(budget); s != "" {
		t.GetTable().Footnote = "Budget: " + s + "."
	}
	against, err := v.against(d, lines)
	return []*screensv1.PageBlock{t, against}, err
}

func sums(m map[string]int64) string {
	out := []string{}
	for _, k := range sorted(m) {
		if m[k] > 0 {
			out = append(out, regional.MoneyOf(k, m[k]))
		}
	}
	return strings.Join(out, ", ")
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// against is what the plan brings each priority beside the year's number.
func (v *view) against(d document, lines []line) (*screensv1.PageBlock, error) {
	at, ok := v.placeOf(d.Country)
	if !ok {
		return nil, nil
	}
	targets, err := v.s.region.EdTechTargets(v.ctx, []orgstructure.Country{at.Country}, d.FY, v.today)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, t := range targets {
		n := 0
		for _, l := range lines {
			if l.Priority == t.Priority.Code && l.Work != "other" {
				n += l.Target
			}
		}
		if t.Value == nil && n == 0 {
			continue
		}
		number, state, tone := "Not set", "No number yet", "neutral"
		if t.Value != nil {
			number = regional.Count(*t.Value)
			switch {
			case n >= *t.Value:
				state, tone = "Covered", "success"
			default:
				state, tone = regional.Count(*t.Value-n)+" not planned", "warning"
			}
		}
		rows = append(rows, regional.RowOf(&screensv1.PageCell{Text: t.Priority.Title, Strong: true}, regional.Cell(number), regional.Cell(regional.Count(n)), regional.Cell(regional.Count(t.Done)), regional.Badge(state, tone)))
	}
	return regional.Table("The plan beside the year's numbers", "No priority has a number yet.", cols("Priority", "#Year's number", "#In this plan", "#Done so far", "State"), rows), nil
}
