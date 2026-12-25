package edtech

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The student innovation exhibition is the EdTech conference of the priority
// plan. The Project Coordinator plans it; the Regional EdTech Lead and the
// Country Director approve it side by side, each what is theirs to decide.

func exhibitionForms() []act {
	at := "/events/" + ref
	return []act{
		{"/events/exhibition", exhibitionForm, saveExhibition},
		{at + "/change", exhibitionChange, saveExhibitionChange},
		{at + "/send", exhibitionSend, saveExhibitionSend},
		{at + "/approve", exhibitionAnswer(true), saveExhibitionAnswer(true)},
		{at + "/return", exhibitionAnswer(false), saveExhibitionAnswer(false)},
		{at + "/invite", inviteForm, saveInvite},
		{at + "/register", registerForm, saveRegister},
		{at + "/document", documentForm, saveExhibitionDocument},
		{at + "/award", awardForm, saveAward},
		{at + "/close", closeForm, saveClose},
	}
}

// costItems are the parts of an exhibition's budget.
var costItems = desk.Choices{{"venue", "Venue and equipment"}, {"transport", "Transport"}, {"meals", "Meals and accommodation"}, {"materials", "Materials and printing"}, {"awards", "Awards"}, {"safety", "Safeguarding and first aid"}, {"other", "Other"}}

// closeDays is how long after the day an exhibition is to be closed.
const closeDays = 14

type exhibition struct {
	event
	Region, By, Theme, Purpose            string
	Planned, Teachers, Parents            int
	Businesses                            int
	Sponsors                              string
	Categories                            []string
	Places                                int
	Currency, Source, Transport, Safe     string
	Lead, Director                        string
	Version                               int
	SentAt                                *time.Time
	Results                               string
	CameTeachers, CameParents, CameOthers *int
	OverWhy                               string
	ClosedAt                              *time.Time
	Budget                                int64
	Spent                                 int64
	Judges                                int
}

const exhibitionSQL = `SELECT e.id::text, e.country_id::text, e.kind, e.title, e.held_on, e.venue, e.expected, e.attended, e.schools, e.outcome, e.status,
  e.region_id::text, e.created_by, x.theme, x.purpose, x.schools, x.teachers, x.parents, x.businesses, x.sponsors, x.categories::text[], x.places, x.currency, x.source, x.transport, x.safeguarding, x.lead, x.director, x.version, x.sent_at, x.results,
  x.came_teachers, x.came_parents, x.came_businesses, x.over_why, x.closed_at, COALESCE((SELECT sum(k.budget) FROM edtech.exhibition_cost k WHERE k.event_id = e.id), 0)::bigint, COALESCE((SELECT sum(k.spent) FROM edtech.exhibition_cost k WHERE k.event_id = e.id), 0)::bigint,
  (SELECT count(*) FROM edtech.judge j WHERE j.event_id = e.id AND j.removed_at IS NULL)::int
 FROM edtech.event e JOIN edtech.exhibition x ON x.event_id = e.id WHERE `

func readExhibitions(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]exhibition, error) {
	return rowsOf[exhibition](ctx, q, "reading the exhibitions", exhibitionSQL+where, args...)
}

func (x exhibition) page() string { return Root + "/events/" + x.ID }

// theExhibition is one of them; a save holds it, and so everything about its
// competition too.
func (c *call) theExhibition(id string) (exhibition, error) {
	list, err := readExhibitions(c, c.Q, `e.id::text = $1`+c.lock("e, x"), orgstructure.LongID(id))
	if err != nil {
		return exhibition{}, err
	}
	if len(list) == 0 {
		return exhibition{}, closed()
	}
	return list[0], nil
}

// approved is whether both offices agree to the plan as it is.
func (x exhibition) approved() bool { return x.Lead == "approved" && x.Director == "approved" }

func (x exhibition) either(state string) bool { return x.Lead == state || x.Director == state }

func (x exhibition) state(today time.Time) (string, string) {
	switch {
	case x.Status == "cancelled":
		return "Cancelled", "neutral"
	case x.Status == "held" && x.ClosedAt == nil:
		return "Close it with its costs", "warning"
	case x.Status == "held":
		return "Closed", "success"
	case x.approved() && x.On.Before(today):
		return "Say how it went", "warning"
	case x.approved():
		return "Approved", "success"
	case x.either("returned"):
		return "Returned", "danger"
	case x.either("waiting"):
		return "Waiting for approval", "info"
	case x.either("changed"):
		return "Changed, send it again", "warning"
	}
	return "Not sent yet", "neutral"
}

var answerStates = map[string][2]string{"draft": {"Not sent yet", "neutral"}, "waiting": {"Waiting", "info"}, "approved": {"Approved", "success"}, "returned": {"Returned", "danger"}, "changed": {"Changed since they approved", "warning"}}

// changeable is whether the plan may be altered now.
func (x exhibition) changeable() error {
	switch {
	case x.Status != "planned":
		return desk.Refuse("This exhibition is %s.", lower1(eventStates[x.Status][0]))
	case x.either("waiting") && !x.either("returned"):
		return desk.Refuse("It waits for approval. Change it once they have answered.")
	}
	return nil
}

// unsettled is whether the competition's results are still open.
func (x exhibition) unsettled() error {
	switch x.Results {
	case "waiting":
		return desk.Refuse("The results are with the Regional EdTech Lead. Wait for the answer.")
	case "confirmed":
		return desk.Refuse("The results are confirmed, so the judging is over.")
	}
	return nil
}

// takes is whether projects can be submitted to it.
func (x exhibition) takes() error {
	if x.Status != "planned" {
		return desk.Refuse("This exhibition is %s.", lower1(eventStates[x.Status][0]))
	}
	return x.unsettled()
}

func (c *call) changing() (exhibition, error) {
	x, err := c.theExhibition(c.Args[0])
	if err != nil {
		return x, err
	}
	if !c.who.plans(x.Country) {
		return x, closed()
	}
	return x, x.changeable()
}

// altered puts an approval back when what it was given for has changed. An
// office that has the plan before it answers for the new one: the version
// tells the two apart.
func (c *call) altered(x exhibition, lead, director bool) error {
	_, err := c.Exec(`UPDATE edtech.exhibition SET version = version + 1, lead = CASE WHEN $2 AND lead = 'approved' THEN 'changed' ELSE lead END, director = CASE WHEN $3 AND director = 'approved' THEN 'changed' ELSE director END WHERE event_id = $1::uuid`, x.ID, lead, director)
	return err
}

// ── The plan ────────────────────────────────────────────────────────────────

type exhibiting struct {
	at    place
	was   exhibition
	costs map[string][2]int64
}

func (c *call) exhibitionFields(x exhibition, costs map[string][2]int64) ([]in, error) {
	kinds, err := readKinds(c, c.Q, false)
	if err != nil {
		return nil, err
	}
	money, err := c.currencies(x.Country)
	if err != nil {
		return nil, err
	}
	on, currency, fresh := "", x.Currency, x.ID == ""
	if !fresh {
		on = x.On.Format(time.DateOnly)
	} else {
		currency = money[0][0]
	}
	ticked := []string{}
	for _, k := range kinds {
		if fresh || slices.Contains(x.Categories, k[0]) {
			ticked = append(ticked, k[0])
		}
	}
	n := func(v int) string {
		if fresh {
			return ""
		}
		return strconv.Itoa(v)
	}
	out := []in{
		{name: "title", label: "Name", value: x.Title, must: true, long: 200}, {name: "theme", label: "Theme", value: x.Theme, must: true}, {name: "purpose", label: "Purpose", kind: "textarea", value: x.Purpose, must: true, long: 4000},
		{name: "on", label: "Day", kind: "date", value: on, must: true, ahead: true}, {name: "venue", label: "Venue", value: x.Venue, must: true},
		{kind: headingLine, label: "Who comes"},
		{name: "schools", label: "Schools expected", kind: "number", value: n(x.Planned), must: true, least: 1, most: 10000, help: "Their learners are counted from the schools' enrollment."},
		{name: "teachers", label: "Teachers expected", kind: "number", value: n(x.Teachers), must: true, most: 100000}, {name: "parents", label: "Parents expected", kind: "number", value: n(x.Parents), must: true, most: 100000},
		{name: "businesses", label: "People from businesses and sponsors expected", kind: "number", value: n(x.Businesses), must: true, most: 100000}, {name: "sponsors", label: "Businesses and sponsors", kind: "textarea", value: x.Sponsors, long: 2000},
		{kind: headingLine, label: "The competition"},
		{name: "categories", label: "Categories", kind: "checklist", value: strings.Join(ticked, ","), must: true, pick: kinds}, {name: "places", label: "Places for qualified projects", kind: "number", value: number(int64(x.Places)), must: true, least: 1, most: 1000, help: "The highest scores qualify."},
		{kind: headingLine, label: "Budget"},
		{name: "currency", label: "Currency", kind: "select", value: currency, must: true, pick: money}}
	for _, k := range costItems {
		value := ""
		if !fresh {
			value = number(costs[k[0]][0])
		}
		out = append(out, in{name: "c_" + k[0], label: k[1], kind: "number", value: value})
	}
	return append(out, in{name: "source", label: "Where the money comes from", value: x.Source, must: true, help: "The money itself is requested the usual way."},
		in{kind: headingLine, label: "Arrangements"},
		in{name: "transport", label: "Transport and other arrangements", kind: "textarea", value: x.Transport, must: true, long: 4000}, in{name: "safeguarding", label: "Safeguarding arrangements", kind: "textarea", value: x.Safe, must: true, long: 4000, help: "Who is responsible for the children, adults present, travel, and photos only with signed consent."}), nil
}

func exhibitionForm(c *call) (*sheet, error) {
	home := c.who.home
	if home.ID == "" || !c.who.plans(home.ID) {
		return nil, closed()
	}
	fields, err := c.exhibitionFields(exhibition{event: event{Country: home.ID}}, nil)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Plan an exhibition", sub: "Student Innovation Exhibition, " + home.Name, submit: "Save", about: exhibiting{at: home}, above: []*desk.Item{desk.Line("Save it, add at least two judges, then send it. The Regional EdTech Lead and the Country Director approve it. It counts as the EdTech conference of the priority plan.")}, in: fields}, nil
}

// budgeted are the parts of the budget as they were sent.
func (c *call) budgeted() (map[string]int64, error) {
	out, sum := map[string]int64{}, int64(0)
	for _, k := range costItems {
		out[k[0]] = c.whole("c_" + k[0])
		sum += out[k[0]]
	}
	if sum == 0 {
		return nil, desk.Refuse("Give the budget at least one amount.")
	}
	return out, nil
}

func (c *call) coming() int64 {
	return c.whole("teachers") + c.whole("parents") + c.whole("businesses")
}

func (c *call) keepBudget(id string, budget map[string]int64) error {
	for _, k := range costItems {
		if _, err := c.Exec(`INSERT INTO edtech.exhibition_cost (event_id, item, budget) VALUES ($1::uuid, $2, $3) ON CONFLICT (event_id, item) DO UPDATE SET budget = excluded.budget`, id, k[0], budget[k[0]]); err != nil {
			return err
		}
	}
	return nil
}

func saveExhibition(c *call, f *sheet) (desk.Answer, error) {
	at := f.about.(exhibiting).at
	budget, err := c.budgeted()
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.event (region_id, country_id, kind, title, held_on, venue, expected, created_by, created_at) VALUES ($1::uuid, $2::uuid, 'conference', $3, $4, $5, $6, $7, $8) RETURNING id::text`,
		[]any{at.Region.ID, at.ID, c.text("title"), c.day("on"), c.text("venue"), c.coming(), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO edtech.exhibition (event_id, theme, purpose, schools, teachers, parents, businesses, sponsors, categories, places, currency, source, transport, safeguarding) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		id, c.text("theme"), c.text("purpose"), c.whole("schools"), c.whole("teachers"), c.whole("parents"), c.whole("businesses"), c.text("sponsors"), c.Values.List("categories"), c.whole("places"), c.text("currency"), c.text("source"), c.text("transport"), c.text("safeguarding")); err != nil {
		return desk.Answer{}, err
	}
	if err := c.keepBudget(id, budget); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved. Add the judges, then send it for approval.", Root+"/events/"+id), c.Audit("edtech.exhibition_planned", "EdTechEvent", id, map[string]any{"title": c.text("title")})
}

func costsOf(ctx context.Context, q orgstructure.Querier, event string) (map[string][2]int64, error) {
	list, err := rowsOf[struct {
		Item          string
		Budget, Spent int64
	}](ctx, q, "reading the budget", `SELECT item, budget, COALESCE(spent, 0) FROM edtech.exhibition_cost WHERE event_id = $1::uuid`, event)
	out := map[string][2]int64{}
	for _, k := range list {
		out[k.Item] = [2]int64{k.Budget, k.Spent}
	}
	return out, err
}

func exhibitionChange(c *call) (*sheet, error) {
	x, err := c.changing()
	if err != nil {
		return nil, err
	}
	costs, err := costsOf(c, c.Q, x.ID)
	if err != nil {
		return nil, err
	}
	fields, err := c.exhibitionFields(x, costs)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Change the plan", sub: x.Title, submit: "Save", about: exhibiting{was: x, costs: costs}, in: fields}
	if x.either("approved") {
		f.above = []*desk.Item{desk.Note("A new day or venue goes back to the Country Director, new categories or places to the Regional EdTech Lead, and a new budget or purpose to both.", "warning")}
	}
	return f, nil
}

func saveExhibitionChange(c *call, f *sheet) (desk.Answer, error) {
	e := f.about.(exhibiting)
	x := e.was
	budget, err := c.budgeted()
	if err != nil {
		return desk.Answer{}, err
	}
	categories := c.Values.List("categories")
	judged := c.whole("places") != int64(x.Places) || !sameSet(categories, x.Categories)
	if judged {
		if err := x.unsettled(); err != nil {
			return desk.Answer{}, err
		}
		entries, err := entriesOf(c, c.Q, x.ID)
		if err != nil {
			return desk.Answer{}, err
		}
		for _, n := range entries {
			if !slices.Contains(categories, n.Category) {
				return desk.Answer{}, desk.Refuse("%s was submitted in a category you are taking off. Take it back from the competition first.", n.Title)
			}
		}
	}
	where := !c.day("on").Equal(x.On) || c.text("venue") != x.Venue
	both := c.text("purpose") != x.Purpose || c.text("currency") != x.Currency || c.text("source") != x.Source
	for _, k := range costItems {
		both = both || budget[k[0]] != e.costs[k[0]][0]
	}
	if _, err := c.Exec(`UPDATE edtech.event SET title = $2, held_on = $3, venue = $4, expected = $5 WHERE id = $1::uuid`, x.ID, c.text("title"), c.day("on"), c.text("venue"), c.coming()); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.exhibition SET theme = $2, purpose = $3, schools = $4, teachers = $5, parents = $6, businesses = $7, sponsors = $8, categories = $9, places = $10, currency = $11, source = $12, transport = $13, safeguarding = $14 WHERE event_id = $1::uuid`,
		x.ID, c.text("theme"), c.text("purpose"), c.whole("schools"), c.whole("teachers"), c.whole("parents"), c.whole("businesses"), c.text("sponsors"), categories, c.whole("places"), c.text("currency"), c.text("source"), c.text("transport"), c.text("safeguarding")); err != nil {
		return desk.Answer{}, err
	}
	if err := c.keepBudget(x.ID, budget); err != nil {
		return desk.Answer{}, err
	}
	if err := c.altered(x, judged || both, where || both); err != nil {
		return desk.Answer{}, err
	}
	now, err := c.theExhibition(x.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	message := "Saved."
	if to := now.unsent(); len(to) > 0 {
		message = "Saved. Send it now: it goes to the " + strings.Join(to, " and the ") + "."
	}
	return done(message, x.page()), c.Audit("edtech.exhibition_changed", "EdTechEvent", x.ID, map[string]any{"judging": judged, "day_or_venue": where, "budget_or_purpose": both, "day_before": x.On.Format(time.DateOnly), "venue_before": x.Venue, "budget_before": x.Budget, "places_before": x.Places})
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// ── The two approvals ───────────────────────────────────────────────────────

// unsent are the offices the plan has to go to.
func (x exhibition) unsent() []string {
	out := []string{}
	for _, o := range [][2]string{{x.Lead, "Regional EdTech Lead"}, {x.Director, "Country Director"}} {
		if o[0] != "approved" && o[0] != "waiting" {
			out = append(out, o[1])
		}
	}
	return out
}

func exhibitionSend(c *call) (*sheet, error) {
	x, err := c.theExhibition(c.Args[0])
	if err != nil {
		return nil, err
	}
	if !c.who.plans(x.Country) {
		return nil, closed()
	}
	to := x.unsent()
	switch {
	case x.Status != "planned":
		return nil, desk.Refuse("This exhibition is %s.", lower1(eventStates[x.Status][0]))
	case len(to) == 0:
		return nil, desk.Refuse("Nothing has to be sent: it is approved, or it waits for an answer.")
	case x.Judges < leastJudges:
		return nil, desk.Refuse("Add at least %d judges first.", leastJudges)
	case x.On.Before(c.Today()):
		return nil, desk.Refuse("Its day has passed. Choose a new one first.")
	}
	f := &sheet{title: "Send for approval", sub: x.Title, submit: "Send", about: x, above: []*desk.Item{desk.Line("It goes to the " + strings.Join(to, " and the ") + "."), desk.Facts("Day", dayWords(x.On), "Venue", x.Venue, "Budget", regional.MoneyOf(x.Currency, x.Budget), "Judges", regional.Count(x.Judges), "Places", regional.Count(x.Places))},
		in: []in{{name: "note", label: "Note", kind: "textarea", long: 2000}}}
	if x.either("returned") || x.either("changed") {
		f.in[0].label, f.in[0].must = "What you changed", true
	}
	return f, nil
}

func saveExhibitionSend(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(exhibition)
	if _, err := c.Exec(`UPDATE edtech.exhibition SET lead = CASE lead WHEN 'approved' THEN lead ELSE 'waiting' END, director = CASE director WHEN 'approved' THEN director ELSE 'waiting' END, sent_at = $2, reminded_at = NULL WHERE event_id = $1::uuid`, x.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("exhibition", x.ID, "sent", "submitted", c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	body := x.Title + ", " + dayWords(x.On) + ", " + regional.MoneyOf(x.Currency, x.Budget) + "."
	if x.Lead != "approved" && x.Lead != "waiting" {
		if err := c.tell(office{officeLead, x.Country}, x.Region, "events", x.ID, "Exhibition to approve", body, "high"); err != nil {
			return desk.Answer{}, err
		}
	}
	if x.Director != "approved" && x.Director != "waiting" {
		if err := c.tell(office{roleCD, x.Country}, x.Region, "events", x.ID, "Exhibition to approve", body, "high"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Sent.", x.page()), c.Audit("edtech.exhibition_sent", "EdTechEvent", x.ID, map[string]any{"to": x.unsent(), "version": x.Version})
}

// answersExhibition is the column of the office the person answers for, when
// the plan waits for it.
func (r *reader) answersExhibition(x exhibition) string {
	switch {
	case x.Status != "planned":
		return ""
	case x.Lead == "waiting" && r.leadsIn(x.Country):
		return "lead"
	case x.Director == "waiting" && r.is(x.Country, roleCD):
		return "director"
	}
	return ""
}

func exhibitionAnswer(approve bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		x, err := c.theExhibition(c.Args[0])
		if err != nil {
			return nil, err
		}
		if !c.who.leadsIn(x.Country) && !c.who.is(x.Country, roleCD) {
			return nil, closed()
		}
		if c.who.answersExhibition(x) == "" {
			return nil, desk.Refuse("This does not wait for your answer.")
		}
		f := &sheet{title: "Approve the exhibition", sub: x.Title, submit: "Approve", about: x, above: []*desk.Item{desk.Facts("Day", dayWords(x.On), "Venue", x.Venue, "Budget", regional.MoneyOf(x.Currency, x.Budget), "Money from", x.Source, "Judges", regional.Count(x.Judges), "Places", regional.Count(x.Places))},
			in: []in{{name: "note", label: "Note", kind: "textarea", long: 2000}, {name: "version", kind: "hidden", value: strconv.Itoa(x.Version), label: "Version", must: true}}}
		if !approve {
			f.title, f.submit = "Return the exhibition", "Return"
			f.in[0] = in{name: "note", label: "What has to change", kind: "textarea", must: true, long: 2000}
		}
		return f, nil
	}
}

func saveExhibitionAnswer(approve bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(exhibition)
		if c.text("version") != strconv.Itoa(x.Version) {
			return desk.Answer{}, desk.Refuse("The plan was changed after you opened this. Close it, read the plan again and then answer.")
		}
		column, word := c.who.answersExhibition(x), "returned"
		if approve {
			word = "approved"
		}
		if _, err := c.Exec(`UPDATE edtech.exhibition SET lead = CASE WHEN $3 = 'lead' THEN $2 ELSE lead END, director = CASE WHEN $3 = 'director' THEN $2 ELSE director END WHERE event_id = $1::uuid`, x.ID, word, column); err != nil {
			return desk.Answer{}, err
		}
		if err := c.decide("exhibition", x.ID, column, word, c.text("note")); err != nil {
			return desk.Answer{}, err
		}
		by, other := "Regional EdTech Lead", office{roleCD, x.Country}
		if column == "director" {
			by, other = "Country Director", office{officeLead, x.Country}
		}
		priority := "normal"
		if !approve {
			priority = "high"
		}
		body := strings.TrimSpace("The " + by + " " + word + " " + x.Title + ". " + c.text("note"))
		for _, o := range []office{{officeCoordinator, x.Country}, other} {
			if err := c.tell(o, x.Region, "events", x.ID, "Exhibition "+word, body, priority); err != nil {
				return desk.Answer{}, err
			}
		}
		return done(upperFirst(word)+".", x.page()), c.Audit("edtech.exhibition_"+word, "EdTechEvent", x.ID, map[string]any{"office": column, "version": x.Version, "note": c.text("note")})
	}
}

// ── Schools ─────────────────────────────────────────────────────────────────

type attending struct {
	of   exhibition
	pick desk.Choices
}

// preparing is an exhibition the coordinator still prepares, whatever the
// approvals are at.
func (c *call) preparing() (exhibition, error) {
	x, err := c.theExhibition(c.Args[0])
	if err != nil {
		return x, err
	}
	if !c.who.plans(x.Country) {
		return x, closed()
	}
	if x.Status != "planned" {
		return x, desk.Refuse("This exhibition is %s.", lower1(eventStates[x.Status][0]))
	}
	return x, nil
}

func inviteForm(c *call) (*sheet, error) {
	x, err := c.preparing()
	if err != nil {
		return nil, err
	}
	if !x.approved() {
		return nil, desk.Refuse("Invite the schools once both have approved the exhibition.")
	}
	_, members, err := c.innovators()
	if err != nil {
		return nil, err
	}
	asked, err := desk.Column[string](c.Call, `SELECT school_id FROM edtech.exhibition_school WHERE event_id = $1::uuid`, x.ID)
	if err != nil {
		return nil, err
	}
	pick := desk.Choices{}
	for _, m := range members {
		if !slices.Contains(asked, m.School) {
			pick = append(pick, [2]string{m.School, m.Name + " (" + m.Code + ")"})
		}
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("Every school in %s is invited already.", kindOf("eic").Title)
	}
	return &sheet{title: "Invite schools", sub: x.Title, submit: "Invite", about: attending{x, pick}, above: []*desk.Item{desk.Line("The schools' CCEOs are told. " + regional.Count(x.Planned) + " schools are in the plan, " + regional.Count(len(asked)) + " are invited.")}, in: []in{{name: "which", label: "Schools", kind: "checklist", must: true, pick: pick}}}, nil
}

func saveInvite(c *call, f *sheet) (desk.Answer, error) {
	a := f.about.(attending)
	list := c.Values.List("which")
	if _, err := c.Exec(`INSERT INTO edtech.exhibition_school (event_id, school_id, invited_at) SELECT $1::uuid, k, $3 FROM unnest($2::text[]) k ON CONFLICT DO NOTHING`, a.of.ID, list, c.Now); err != nil {
		return desk.Answer{}, err
	}
	of := map[string][]string{}
	for _, id := range list {
		who, err := c.officerOf(id)
		if err != nil {
			return desk.Answer{}, err
		}
		for _, u := range who {
			of[u] = append(of[u], a.pick.Label(id))
		}
	}
	for u, names := range of {
		c.says("innovations", "", "Your schools are invited to an exhibition", a.of.Title+", "+dayWords(a.of.On)+", "+a.of.Venue+": "+someOf(names)+".", "normal", u)
	}
	return done(regional.Plural(len(list), "school", "schools")+" invited.", a.of.page()), c.Audit("edtech.exhibition_schools_invited", "EdTechEvent", a.of.ID, map[string]any{"schools": list})
}

func registerForm(c *call) (*sheet, error) {
	x, err := c.preparing()
	if err != nil {
		return nil, err
	}
	list, err := schoolsAt(c, c.Q, x.ID)
	if err != nil {
		return nil, err
	}
	pick, ticked := desk.Choices{}, []string{}
	for _, s := range list {
		if s.Entered {
			continue // It has a project in the competition, so it comes.
		}
		pick = append(pick, [2]string{s.ID, s.Name + " (" + s.Code + ")"})
		if s.Registered != nil {
			ticked = append(ticked, s.ID)
		}
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("Invite schools first. A school with a project in the competition is registered already.")
	}
	return &sheet{title: "Say which schools registered", sub: x.Title, submit: "Save", about: attending{x, pick}, in: []in{{name: "which", label: "Schools", kind: "checklist", pick: pick, value: strings.Join(ticked, ",")}}}, nil
}

func saveRegister(c *call, f *sheet) (desk.Answer, error) {
	a := f.about.(attending)
	shown := make([]string, len(a.pick))
	for i, p := range a.pick {
		shown[i] = p[0]
	}
	if _, err := c.Exec(`UPDATE edtech.exhibition_school SET registered_at = CASE WHEN school_id = ANY($3) THEN COALESCE(registered_at, $4) END WHERE event_id = $1::uuid AND school_id = ANY($2)`, a.of.ID, shown, c.Values.List("which"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", a.of.page()), c.Audit("edtech.exhibition_schools_registered", "EdTechEvent", a.of.ID, map[string]any{"schools": c.Values.List("which")})
}

type guest struct {
	ID, Code, Name, District string
	Registered               *time.Time
	Present, Entered         bool
	Learners                 int
}

// schoolsAt are the schools of an exhibition; the learners are the
// enrollment, as it was when the school came.
func schoolsAt(ctx context.Context, q orgstructure.Querier, event string) ([]guest, error) {
	return rowsOf[guest](ctx, q, "reading the exhibition's schools", `SELECT s.id, s.school_id, s.name, COALESCE(d.name, ''), g.registered_at, g.present, EXISTS (SELECT 1 FROM edtech.entry n JOIN edtech.innovation i ON i.id = n.innovation_id WHERE n.event_id = g.event_id AND n.withdrawn_at IS NULL AND i.school_id = s.id), COALESCE(g.learners, s.enrollment, 0)
 FROM edtech.exhibition_school g JOIN school s ON s.id = g.school_id LEFT JOIN district d ON d.id = s.district_id WHERE g.event_id = $1::uuid ORDER BY s.name, s.id`, event)
}

// ── Documents ───────────────────────────────────────────────────────────────

func documentForm(c *call) (*sheet, error) {
	x, err := c.theExhibition(c.Args[0])
	if err != nil {
		return nil, err
	}
	if !c.who.plans(x.Country) {
		return nil, closed()
	}
	if x.Status == "cancelled" {
		return nil, desk.Refuse("This exhibition is cancelled.")
	}
	return &sheet{title: "Attach a document", sub: x.Title, submit: "Attach", about: x, in: []in{{name: "what", label: "What it is", must: true, long: 200}, {name: "file", label: "File", kind: "file", must: true, help: "No list of students' names, and no photo of a child without signed consent."}}}, nil
}

func saveExhibitionDocument(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(exhibition)
	stored, name, err := c.keep("file")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.exhibition_file (event_id, what, stored, name, added_by, added_at) VALUES ($1::uuid, $2, $3, $4, $5, $6) RETURNING id::text`, []any{x.ID, c.text("what"), stored, name, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	return done("Attached.", x.page()), c.Audit("edtech.exhibition_document", "EdTechEvent", x.ID, map[string]any{"file": id, "what": c.text("what")})
}

// ── The day and after ───────────────────────────────────────────────────────

type holding struct {
	of      exhibition
	schools []guest
	entries []entry
}

// exhibitionHeld is the form that says how it went, for an exhibition.
func (c *call) exhibitionHeld(x exhibition) (*sheet, error) {
	switch {
	case !c.who.plans(x.Country):
		return nil, closed()
	case !x.approved():
		return nil, desk.Refuse("The Regional EdTech Lead and the Country Director both have to approve it first.")
	}
	h := holding{of: x}
	var err error
	if h.schools, err = schoolsAt(c, c.Q, x.ID); err != nil {
		return nil, err
	}
	if h.entries, err = entriesOf(c, c.Q, x.ID); err != nil {
		return nil, err
	}
	if len(h.entries) > 0 && x.Results != "confirmed" {
		return nil, desk.Refuse("The competition has no confirmed results yet. Send them to the Regional EdTech Lead first.")
	}
	if len(h.schools) == 0 {
		return nil, desk.Refuse("No school is invited yet. Invite the schools that came first.")
	}
	came, registered, projects, qualified := desk.Choices{}, []string{}, desk.Choices{}, []string{}
	for _, s := range h.schools {
		came = append(came, [2]string{s.ID, s.Name + " (" + s.Code + ")"})
		if s.Registered != nil {
			registered = append(registered, s.ID)
		}
	}
	for _, e := range h.entries {
		if e.Qualified {
			projects, qualified = append(projects, [2]string{e.ID, e.Title + ", " + e.SchoolName}), append(qualified, e.ID)
		}
	}
	f := &sheet{title: "Say how it went", sub: x.Title, submit: "Save", about: h, above: []*desk.Item{desk.Line("Learners are counted from the enrollment of the schools that came.")}, in: []in{{name: "came", label: "Schools that came", kind: "checklist", must: true, pick: came, value: strings.Join(registered, ",")}}}
	if len(projects) > 0 {
		f.in = append(f.in, in{name: "shown", label: "Projects that were shown", kind: "checklist", pick: projects, value: strings.Join(qualified, ",")})
	}
	f.in = append(f.in, in{name: "teachers", label: "Teachers who came", kind: "number", must: true, most: 100000}, in{name: "parents", label: "Parents who came", kind: "number", must: true, most: 100000}, in{name: "businesses", label: "People from businesses and sponsors who came", kind: "number", must: true, most: 100000}, in{name: "outcome", label: "What came of it", kind: "textarea", must: true, long: 4000})
	return f, nil
}

func (c *call) saveExhibitionHeld(h holding) (desk.Answer, error) {
	x, came, shown := h.of, c.Values.List("came"), c.Values.List("shown")
	if c.coming() == 0 {
		return desk.Answer{}, desk.Refuse("Nobody came? Check the numbers, or cancel the exhibition.")
	}
	for _, e := range h.entries {
		if slices.Contains(shown, e.ID) && !slices.Contains(came, e.School) {
			return desk.Answer{}, desk.Refuse("%s was shown, but %s is not among the schools that came.", e.Title, e.SchoolName)
		}
	}
	if _, err := c.Exec(`UPDATE edtech.event SET status = 'held', attended = $2, schools = $3, outcome = $4 WHERE id = $1::uuid`, x.ID, c.coming(), len(came), c.text("outcome")); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.exhibition SET came_teachers = $2, came_parents = $3, came_businesses = $4 WHERE event_id = $1::uuid`, x.ID, c.whole("teachers"), c.whole("parents"), c.whole("businesses")); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.exhibition_school g SET present = true, learners = s.enrollment FROM school s WHERE s.id = g.school_id AND g.event_id = $1::uuid AND g.school_id = ANY($2)`, x.ID, came); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.entry SET shown = true WHERE event_id = $1::uuid AND id::text = ANY($2)`, x.ID, shown); err != nil {
		return desk.Answer{}, err
	}
	// One that qualified and was not shown may enter again.
	if _, err := c.Exec(`UPDATE edtech.innovation i SET stage = CASE WHEN n.shown THEN 'exhibited' ELSE 'judged' END, updated_at = $2 FROM edtech.entry n WHERE n.innovation_id = i.id AND n.event_id = $1::uuid AND n.qualified AND n.withdrawn_at IS NULL AND i.stage = 'qualified'`, x.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved. Now add the awards and the pledges, and close it with its costs.", x.page()), c.Audit("edtech.event_held", "EdTechEvent", x.ID, map[string]any{"attended": c.coming(), "schools": came, "shown": shown})
}

func (c *call) wasHeld() (exhibition, error) {
	x, err := c.theExhibition(c.Args[0])
	if err != nil {
		return x, err
	}
	if !c.who.plans(x.Country) {
		return x, closed()
	}
	if x.Status != "held" {
		return x, desk.Refuse("Say first how the exhibition went.")
	}
	return x, nil
}

func awardForm(c *call) (*sheet, error) {
	x, err := c.wasHeld()
	if err != nil {
		return nil, err
	}
	entries, err := entriesOf(c, c.Q, x.ID)
	if err != nil {
		return nil, err
	}
	pick := desk.Choices{}
	for _, e := range entries {
		pick = append(pick, [2]string{e.ID, e.Title + ", " + e.SchoolName})
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("No project was in the competition.")
	}
	return &sheet{title: "Add an award", sub: x.Title, submit: "Add", about: x, in: []in{{name: "project", label: "Project", kind: "select", must: true, pick: pick, blank: "Choose"}, {name: "title", label: "Award", must: true, long: 160}, {name: "gift", label: "What was given"}, {name: "giver", label: "Given by", long: 160}}}, nil
}

func saveAward(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(exhibition)
	var id string
	if _, err := c.One(`INSERT INTO edtech.award (event_id, entry_id, title, gift, giver, added_by, added_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7) RETURNING id::text`, []any{x.ID, c.text("project"), c.text("title"), c.text("gift"), c.text("giver"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	return done("Added.", x.page()), c.Audit("edtech.award_added", "EdTechEvent", x.ID, map[string]any{"award": id, "title": c.text("title")})
}

func closeForm(c *call) (*sheet, error) {
	x, err := c.wasHeld()
	if err != nil {
		return nil, err
	}
	if x.ClosedAt != nil {
		return nil, desk.Refuse("It was closed on %s.", dayWords(*x.ClosedAt))
	}
	costs, err := costsOf(c, c.Q, x.ID)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Close it with its costs", sub: x.Title, submit: "Close the exhibition", about: x, above: []*desk.Item{desk.Line("Say what was spent, in " + x.Currency + ". The costs cannot be changed after this.")}}
	for _, k := range costItems {
		f.in = append(f.in, in{name: "c_" + k[0], label: k[1], kind: "number", help: "Budget: " + regional.MoneyOf(x.Currency, costs[k[0]][0]), must: costs[k[0]][0] > 0})
	}
	f.in = append(f.in, in{name: "why", label: "Why more was spent, if it was", kind: "textarea", long: 2000})
	return f, nil
}

func saveClose(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(exhibition)
	spent := int64(0)
	for _, k := range costItems {
		spent += c.whole("c_" + k[0])
	}
	if spent > x.Budget && c.text("why") == "" {
		return desk.Answer{}, desk.Refuse("%s was spent and the budget was %s. Say why.", regional.MoneyOf(x.Currency, spent), regional.MoneyOf(x.Currency, x.Budget))
	}
	for _, k := range costItems {
		if _, err := c.Exec(`UPDATE edtech.exhibition_cost SET spent = $3 WHERE event_id = $1::uuid AND item = $2`, x.ID, k[0], c.whole("c_"+k[0])); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`UPDATE edtech.exhibition SET closed_at = $2, closed_by = $3, over_why = $4 WHERE event_id = $1::uuid`, x.ID, c.Now, c.Person.UserID, c.text("why")); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("exhibition", x.ID, "closed", "closed", c.text("why")); err != nil {
		return desk.Answer{}, err
	}
	for _, o := range []office{{officeLead, x.Country}, {roleCD, x.Country}} {
		if err := c.tell(o, x.Region, "events", x.ID, "Exhibition closed", fmt.Sprintf("%s: %s of %s was spent.", x.Title, regional.MoneyOf(x.Currency, spent), regional.MoneyOf(x.Currency, x.Budget)), "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Closed.", x.page()), c.Audit("edtech.exhibition_closed", "EdTechEvent", x.ID, map[string]any{"spent": spent, "budget": x.Budget, "why": c.text("why")})
}

// ── Its page ────────────────────────────────────────────────────────────────

// judgesIn is the reader's own place among an exhibition's judges.
func (r *reader) judgesIn(ctx context.Context, q orgstructure.Querier, event string) (*judge, error) {
	list, err := readJudges(ctx, q, `j.event_id = $1::uuid AND j.user_id = $2`, event, r.p.UserID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func (v *view) exhibition(x exhibition, me *judge) (*screensv1.PageHeader, []*screensv1.PageBlock, error) {
	at, runs, reads := x.page(), v.plans(x.Country), v.trades(x.Country)
	state, tone := x.state(v.today)
	h := &screensv1.PageHeader{Eyebrow: v.nameOfCountry(x.Country), Title: x.Title, Description: "Student innovation exhibition, " + dayWords(x.On) + ". " + state + "."}
	kinds, err := readKinds(v.ctx, v.s.db, true)
	if err != nil {
		return nil, nil, err
	}
	entries, err := entriesOf(v.ctx, v.s.db, x.ID)
	if err != nil {
		return nil, nil, err
	}
	judges, err := readJudges(v.ctx, v.s.db, `j.event_id = $1::uuid`, x.ID)
	if err != nil {
		return nil, nil, err
	}
	why, err := barred(v.ctx, v.s.db, x.ID)
	if err != nil {
		return nil, nil, err
	}
	marks, err := givenIn(v.ctx, v.s.db, `n.event_id = $1::uuid`, x.ID)
	if err != nil {
		return nil, nil, err
	}
	total := map[[2]string]float64{}
	for _, g := range marks {
		total[[2]string{g.Entry, g.Judge}] = g.Total
	}
	marking := x.Status == "planned" && x.Lead == "approved" && x.unsettled() == nil

	if v.answersExhibition(x) != "" {
		h.Actions = append(h.Actions, desk.Button("Return", at+"/return", false), desk.Button("Approve", at+"/approve", true))
	}
	if x.Results == "waiting" && v.leadsIn(x.Country) {
		h.Actions = append(h.Actions, desk.Button("Return the results", at+"/results/return", false), desk.Button("Confirm the results", at+"/results/confirm", true))
	}
	prepare := []*screensv1.PageLink{}
	if runs {
		link := func(text, path, caption string) {
			prepare = append(prepare, &screensv1.PageLink{Text: text, Href: at + path, Caption: caption})
		}
		switch x.Status {
		case "planned":
			if x.approved() && !x.On.After(v.today) {
				h.Actions = append(h.Actions, desk.Button("Say how it went", at+"/held", true))
			} else if len(x.unsent()) > 0 && len(judges) >= leastJudges && !x.On.Before(v.today) {
				h.Actions = append(h.Actions, desk.Button("Send for approval", at+"/send", true))
			}
			if x.changeable() == nil {
				h.Actions = append(h.Actions, desk.Button("Change the plan", at+"/change", false))
				if x.unsettled() == nil {
					link("Add a judge", "/judge", regional.Plural(len(judges), "judge", "judges")+" now, at least "+strconv.Itoa(leastJudges)+" needed")
				}
			}
			if x.approved() {
				link("Invite schools", "/invite", "Those in the innovation program")
			}
			link("Say which schools registered", "/register", "A school with a project entered is registered already")
			if marking && x.settleable(entries) == nil {
				link("Send the results", "/results", "To the Regional EdTech Lead, who confirms them")
			}
			link("Attach a document", "/document", "")
			h.Actions = append(h.Actions, desk.Button("Cancel the event", at+"/cancel", false))
		case "held":
			if x.ClosedAt == nil {
				h.Actions = append(h.Actions, desk.Button("Close it with its costs", at+"/close", true))
			}
			h.Actions = append(h.Actions, desk.Button("Add a pledge", at+"/pledge", false))
			if len(entries) > 0 {
				link("Add an award", "/award", "")
			}
			link("Attach a document", "/document", "")
		}
	}

	blocks := []*screensv1.PageBlock{}
	names := make([]string, len(x.Categories))
	for i, k := range x.Categories {
		names[i] = kinds.Label(k)
	}
	if !reads {
		// A judge from outside those who watch the country reads the day and
		// what they mark.
		return h, append(blocks, panel("The exhibition", "", facts("Day", dayWords(x.On), "Venue", x.Venue, "Theme", x.Theme, "Categories", strings.Join(names, ", "))), v.toMark(x, me, entries, why, total, kinds, marking)), nil
	}
	schools, err := schoolsAt(v.ctx, v.s.db, x.ID)
	if err != nil {
		return nil, nil, err
	}
	invited, registered, present, learners, qualified, shown := len(schools), 0, 0, 0, 0, 0
	for _, s := range schools {
		if s.Registered != nil {
			registered++
		}
		if s.Present {
			present++
			learners += s.Learners
		}
	}
	for _, e := range entries {
		if e.Qualified {
			qualified++
		}
		if e.Shown {
			shown++
		}
	}
	schoolsQualified := map[string]bool{}
	for _, e := range entries {
		if e.Qualified {
			schoolsQualified[e.School] = true
		}
	}
	strip := []*screensv1.PageMetric{regional.MetricOf("Schools invited", regional.Count(invited), regional.Count(x.Planned)+" in the plan", ""), regional.MetricOf("Schools registered", regional.Count(registered), "", ""), regional.MetricOf("Schools qualified", regional.Count(len(schoolsQualified)), regional.Plural(qualified, "project", "projects"), "")}
	if x.Status == "held" {
		strip = append(strip, regional.MetricOf("Schools present", regional.Count(present), "", ""), regional.MetricOf("Learners at those schools", regional.Count(learners), "Their enrollment", ""), regional.MetricOf("Teachers", counted(x.CameTeachers), regional.Count(x.Teachers)+" expected", ""), regional.MetricOf("Parents", counted(x.CameParents), regional.Count(x.Parents)+" expected", ""),
			regional.MetricOf("Businesses and sponsors", counted(x.CameOthers), regional.Count(x.Businesses)+" expected", ""), regional.MetricOf("Projects shown", regional.Count(shown), regional.Count(x.Places)+" places", ""))
	} else {
		strip = append(strip, regional.MetricOf("Projects entered", regional.Count(len(entries)), regional.Count(x.Places)+" places", ""), regional.MetricOf("People expected", regional.Count(x.Expected), "Teachers, parents, businesses", ""))
	}
	blocks = append(blocks, regional.Strip("", strip...))
	if len(prepare) > 0 {
		blocks = append(blocks, panel("What to do next", "", links(prepare...)))
	}
	if x.Status == "planned" {
		rows := []*screensv1.PageRow{}
		for _, o := range [][3]string{{"Regional EdTech Lead", x.Lead, "Categories, judges and places"}, {"Country Director", x.Director, "Day and venue"}} {
			s := answerStates[o[1]]
			rows = append(rows, regional.RowOf(regional.Cell(o[0]), regional.Badge(s[0], s[1]), regional.Cell(o[2])))
		}
		t := regional.Table("The two approvals", "", cols("Who", "State", "Looks again after a change of"), rows)
		t.GetTable().Footnote = "Both look again when the budget or the purpose changes. After a return, only who returned it looks again unless one of these changed."
		blocks = append(blocks, t)
	}
	if me != nil {
		blocks = append(blocks, v.toMark(x, me, entries, why, total, kinds, marking))
	}
	about := []*screensv1.PagePanelItem{facts("State", state, "Theme", x.Theme, "Day", dayWords(x.On), "Venue", x.Venue, "Categories", strings.Join(names, ", "), "Places for projects", regional.Count(x.Places), "Businesses and sponsors", x.Sponsors, "Money from", x.Source),
		heading("Purpose"), words(x.Purpose), heading("Transport and other arrangements"), words(x.Transport), heading("Safeguarding arrangements"), words(x.Safe)}
	if x.Outcome != "" {
		about = append(about, heading(map[bool]string{true: "Why it was cancelled", false: "What came of it"}[x.Status == "cancelled"]), words(x.Outcome))
	}
	files, err := rowsOf[struct{ ID, What string }](v.ctx, v.s.db, "reading the documents", `SELECT id::text, what FROM edtech.exhibition_file WHERE event_id = $1::uuid ORDER BY added_at, id`, x.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(files) > 0 {
		open := []*screensv1.PageLink{}
		for _, d := range files {
			open = append(open, file(d.What, "exhibition", d.ID))
		}
		about = append(about, heading("Documents"), links(open...))
	}
	blocks = append(blocks, panel("The plan", "", about...))
	blocks[len(blocks)-1].GetPanel().Subtitle = map[string]string{"danger": "Returned for changes"}[tone]

	costs, err := costsOf(v.ctx, v.s.db, x.ID)
	if err != nil {
		return nil, nil, err
	}
	blocks = append(blocks, x.costTable(costs), v.entryTable(x, entries, kinds), v.judgeTable(x, judges, entries, why, total, marking))
	list := []*screensv1.PageRow{}
	for _, s := range schools {
		state, tone := "Invited", "neutral"
		switch {
		case s.Present:
			state, tone = "Came", "success"
		case x.Status == "held":
			state, tone = "Did not come", "warning"
		case s.Registered != nil:
			state, tone = "Registered", "info"
		}
		list = append(list, regional.RowOf(regional.Link(s.Name, schoolPage(s.ID)), regional.Cell(s.Code), regional.Cell(regional.OrNone(s.District)), regional.Cell(regional.Count(s.Learners)), regional.Badge(state, tone)))
	}
	blocks = append(blocks, regional.Paged("Schools", "No school is invited yet.", cols("School", "School ID", "District", "#Enrollment", "State"), list, v.query, "schools_page"))
	if x.Status == "held" {
		rows, err := v.awards(x.ID)
		if err != nil {
			return nil, nil, err
		}
		blocks = append(blocks, regional.Table("Awards", "None yet.", cols("Award", "Project", "School", "What was given", "Given by"), rows))
	}
	return h, blocks, nil
}

func (v *view) awards(event string) ([]*screensv1.PageRow, error) {
	list, err := rowsOf[struct{ Title, Innovation, Project, School, Gift, Giver string }](v.ctx, v.s.db, "reading the awards", `SELECT a.title, i.id::text, i.title, s.name, a.gift, a.giver FROM edtech.award a JOIN edtech.entry n ON n.id = a.entry_id JOIN edtech.innovation i ON i.id = n.innovation_id JOIN school s ON s.id = i.school_id WHERE a.event_id = $1::uuid ORDER BY a.added_at, a.id`, event)
	rows := []*screensv1.PageRow{}
	for _, a := range list {
		rows = append(rows, regional.RowOf(&screensv1.PageCell{Text: a.Title, Strong: true}, regional.Link(a.Project, innovationPage(a.Innovation)), regional.Cell(a.School), regional.Cell(regional.OrNone(a.Gift)), regional.Cell(regional.OrNone(a.Giver))))
	}
	return rows, err
}

func (x exhibition) costTable(costs map[string][2]int64) *screensv1.PageBlock {
	rows, over := []*screensv1.PageRow{}, x.ClosedAt != nil
	add := func(label string, budget, spent int64, strong bool) {
		row := regional.RowOf(&screensv1.PageCell{Text: label, Strong: strong}, &screensv1.PageCell{Text: regional.MoneyOf(x.Currency, budget), Strong: strong})
		if over {
			left := regional.MoneyOf(x.Currency, max(budget-spent, 0)) + " left"
			if spent > budget {
				left = regional.MoneyOf(x.Currency, spent-budget) + " over"
			}
			row.Cells = append(row.Cells, &screensv1.PageCell{Text: regional.MoneyOf(x.Currency, spent), Strong: strong}, &screensv1.PageCell{Text: left, Strong: strong})
		}
		rows = append(rows, row)
	}
	for _, k := range costItems {
		if c := costs[k[0]]; c[0] > 0 || c[1] > 0 {
			add(k[1], c[0], c[1], false)
		}
	}
	add("In all", x.Budget, x.Spent, true)
	if !over {
		return regional.Table("Budget", "", cols("Part", "#Budget"), rows)
	}
	t := regional.Table("Cost against budget", "", cols("Part", "#Budget", "#Spent", "#Difference"), rows)
	t.GetTable().Footnote = x.OverWhy
	return t
}

func (v *view) entryTable(x exhibition, entries []entry, kinds desk.Choices) *screensv1.PageBlock {
	known, sees := x.Results == "confirmed", v.marksIn(x.Country)
	rows := []*screensv1.PageRow{}
	for _, e := range entries {
		score, place := "Not announced", "Not announced"
		if known || sees && x.Results == "waiting" {
			score, place = points(e.Score), counted(e.Place)
		} else if sees {
			score, place = points(e.Score), "Not decided"
		}
		state, tone := "Not known yet", "neutral"
		switch {
		case e.Shown:
			state, tone = "Shown", "success"
		case e.Qualified && x.Status == "held":
			state, tone = "Qualified, not shown", "warning"
		case e.Qualified:
			state, tone = "Qualified", "success"
		case known:
			state = "Did not qualify"
		}
		rows = append(rows, regional.RowOf(regional.Link(e.Title, innovationPage(e.Innovation)), regional.Cell(e.SchoolName), regional.Cell(kinds.Label(e.Category)), regional.Cell(regional.Count(e.Scores)), regional.Cell(score), regional.Cell(place), regional.Badge(state, tone)))
	}
	if !known {
		// The order would give the results away.
		if !sees {
			slices.SortStableFunc(rows, func(a, b *screensv1.PageRow) int { return strings.Compare(a.Cells[0].Text, b.Cells[0].Text) })
		}
	}
	t := regional.Paged("Projects in the competition", "No project was submitted yet.", cols("Project", "School", "Category", "#Judges who marked it", "#Score", "#Place", "Result"), rows, v.query, "projects_page")
	t.GetTable().Footnote = "The score is the average of the judges' marks, out of 100. The highest scores take the places, once the Regional EdTech Lead confirms them."
	return t
}

// menuMost is how many projects a judge's menu lists at once; the next come up
// as these are marked.
const menuMost = 8

func (v *view) judgeTable(x exhibition, judges []judge, entries []entry, why map[[2]string]string, total map[[2]string]float64, marking bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, j := range judges {
		left, linked := 0, []string{}
		for _, e := range entries {
			if w := why[[2]string{j.ID, e.School}]; w != "" {
				if line := e.SchoolName + ": " + lower1(w); !slices.Contains(linked, line) {
					linked = append(linked, line)
				}
			} else if _, ok := total[[2]string{e.ID, j.ID}]; !ok {
				left++
			}
		}
		row := regional.RowOf(&screensv1.PageCell{Text: j.Name, Strong: true}, regional.Cell(regional.OrNone(j.Organisation)), regional.Cell(regional.Count(j.Marked)), regional.Cell(regional.Count(left)), regional.Cell(regional.OrNone(strings.Join(linked, "; "))))
		if v.plans(x.Country) && j.User == "" && x.Status == "planned" && x.unsettled() == nil {
			if marking {
				listed := 0
				for _, e := range entries {
					if why[[2]string{j.ID, e.School}] == "" && listed < menuMost {
						if _, ok := total[[2]string{e.ID, j.ID}]; !ok {
							listed++
							desk.Act(row, desk.Menu("Enter marks: "+e.Title, Root+"/entries/"+e.ID+"/score?judge="+j.ID))
						}
					}
				}
			}
			desk.Act(row, desk.Menu("Declare a link to a school", Root+"/judges/"+j.ID+"/link"))
		}
		if v.plans(x.Country) && x.changeable() == nil && x.unsettled() == nil {
			desk.Act(row, desk.Menu("Take off", Root+"/judges/"+j.ID+"/remove"))
		}
		rows = append(rows, row)
	}
	t := regional.Table("Judges", "No judge yet. At least "+strconv.Itoa(leastJudges)+" are needed.", cols("Judge", "Organisation", "#Marked", "#Left to mark", "Does not mark"), rows)
	t.GetTable().Footnote = "A judge does not mark a school they have a link to, mentored or look after."
	return t
}

// toMark is a judge's own list.
func (v *view) toMark(x exhibition, me *judge, entries []entry, why map[[2]string]string, total map[[2]string]float64, kinds desk.Choices, marking bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(a, b entry) int { return strings.Compare(a.Title, b.Title) })
	for _, e := range entries {
		state, tone, mine := "To mark", "warning", regional.None
		n, marked := total[[2]string{e.ID, me.ID}]
		w := why[[2]string{me.ID, e.School}]
		switch {
		case w != "":
			state, tone = "Not for you: "+lower1(w), "neutral"
		case marked:
			state, tone, mine = "Marked", "success", points(&n)
		case !marking:
			state, tone = "Not open for marks", "neutral"
		}
		row := regional.RowOf(regional.Link(e.Title, innovationPage(e.Innovation)), regional.Cell(e.SchoolName), regional.Cell(kinds.Label(e.Category)), regional.Cell(mine), regional.Badge(state, tone))
		if marking && w == "" {
			label := "Mark it"
			if marked {
				label = "Change your marks"
			}
			desk.Act(row, desk.Menu(label, Root+"/entries/"+e.ID+"/score?judge="+me.ID))
		}
		rows = append(rows, row)
	}
	t := regional.Table("Projects for you to mark", "No project was submitted yet.", cols("Project", "School", "Category", "#Your score", "State"), rows)
	t.GetTable().Footnote = "Say first if you have a link to a school. The results are not announced before the Regional EdTech Lead confirms them."
	return t
}

// ── What waits ──────────────────────────────────────────────────────────────

func (s *Service) exhibitionsWaiting(ctx context.Context, r *reader) ([]Item, error) {
	list, err := readExhibitions(ctx, s.db, `e.status = 'planned' OR e.status = 'held' AND x.closed_at IS NULL ORDER BY e.held_on, e.id LIMIT 200`)
	if err != nil {
		return nil, err
	}
	out := []Item{}
	add := func(x exhibition, kind, title, about, label string, by *time.Time) {
		out = append(out, Item{"e" + kind + "-" + x.ID, title, about, label, x.page(), by})
	}
	for _, x := range list {
		if r.answersExhibition(x) != "" {
			by := workday(x.SentAt.AddDate(0, 0, 1), answerDays)
			add(x, "exh", "Approve the exhibition", x.Title, "Review", &by)
		}
		if x.Results == "waiting" && x.Status == "planned" && r.leadsIn(x.Country) {
			add(x, "res", "Confirm the competition's results", x.Title, "Review", nil)
		}
		if r.plans(x.Country) {
			on, end := x.On, x.On.AddDate(0, 0, closeDays)
			switch {
			case x.Status == "held":
				add(x, "exh", "Close the exhibition with its costs", x.Title, "Open", &end)
			case x.either("returned"):
				add(x, "exh", "Correct the exhibition's plan", x.Title, "Open", nil)
			case x.either("changed"):
				add(x, "exh", "Send the exhibition for approval again", x.Title, "Open", nil)
			case x.approved() && !x.On.After(r.today):
				add(x, "exh", "Say how the exhibition went", x.Title, "Open", &on)
			}
		}
		if x.Status != "planned" || x.Lead != "approved" || x.unsettled() != nil {
			continue
		}
		me, err := r.judgesIn(ctx, s.db, x.ID)
		if err != nil {
			return nil, err
		}
		if me == nil && !r.plans(x.Country) {
			continue
		}
		entries, err := entriesOf(ctx, s.db, x.ID)
		if err != nil {
			return nil, err
		}
		if r.plans(x.Country) && x.settleable(entries) == nil {
			add(x, "res", "Send the competition's results", x.Title+": every project is marked by "+strconv.Itoa(leastJudges)+" judges or more", "Open", nil)
		}
		if me == nil {
			continue
		}
		why, err := barred(ctx, s.db, x.ID)
		if err != nil {
			return nil, err
		}
		marks, err := givenIn(ctx, s.db, `n.event_id = $1::uuid AND k.judge_id = $2::uuid`, x.ID, me.ID)
		if err != nil {
			return nil, err
		}
		left := 0
		for _, e := range entries {
			if why[[2]string{me.ID, e.School}] == "" && !slices.ContainsFunc(marks, func(g given) bool { return g.Entry == e.ID }) {
				left++
			}
		}
		if left > 0 {
			on := x.On
			add(x, "jdg", "Mark the students' projects", x.Title+": "+regional.Plural(left, "project", "projects"), "Open", &on)
		}
	}
	return out, nil
}

// remindExhibitions asks once more for an approval left for five working
// days.
func (c *call) remindExhibitions(today time.Time) error {
	list, err := readExhibitions(c, c.Q, `e.status = 'planned' AND (x.lead = 'waiting' OR x.director = 'waiting') AND x.sent_at < $1::date - 5 AND (x.reminded_at IS NULL OR x.reminded_at < x.sent_at) ORDER BY x.sent_at, e.id LIMIT 200 FOR UPDATE OF x SKIP LOCKED`, today)
	if err != nil {
		return err
	}
	for _, x := range list {
		if !workday(x.SentAt.AddDate(0, 0, 1), answerDays).Before(today) {
			continue
		}
		if _, err := c.Exec(`UPDATE edtech.exhibition SET reminded_at = $2 WHERE event_id = $1::uuid`, x.ID, c.Now); err != nil {
			return err
		}
		for _, o := range []struct {
			state string
			to    office
		}{{x.Lead, office{officeLead, x.Country}}, {x.Director, office{roleCD, x.Country}}} {
			if o.state != "waiting" {
				continue
			}
			if err := c.tell(o.to, x.Region, "events", x.ID, "Still waiting for your answer", x.Title+" has waited since "+dayWords(*x.SentAt)+".", "high"); err != nil {
				return err
			}
		}
	}
	return nil
}
