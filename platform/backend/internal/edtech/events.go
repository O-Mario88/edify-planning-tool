package edtech

import (
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Exhibitions, demonstrations and meetings with partners, and what people
// promised there. An exhibition is a conference with more to it
// (exhibition.go).

func eventForms() []act {
	at := "/events/" + ref
	return []act{
		{"/events/new", eventForm, saveEvent},
		{at + "/held", heldForm, saveHeld},
		{at + "/cancel", cancelForm, saveCancel},
		{at + "/pledge", pledgeForm, savePledge},
		{"/pledges/" + ref + "/received", receivedForm, saveReceived},
	}
}

func (r *reader) holdsEvents(country string) bool { return r.plans(country) || r.leadsIn(country) }

// promises is who sees what was promised; the RVP and other regional readers
// see what came.
func (r *reader) promises(country string) bool {
	return r.holdsEvents(country) || r.is(country, roleCD)
}

var eventKinds = desk.Choices{{"conference", "EdTech conference"}, {"demonstration", "Demonstration"}, {"partner", "Meeting with partners"}, {"fundraising", "Fundraising"}}

// plainKinds are the events that nobody has to approve.
var plainKinds = eventKinds[1:]

type event struct {
	ID, Country, Kind, Title string
	On                       time.Time
	Venue                    string
	Expected                 int
	Attended, Schools        *int
	Outcome, Status          string
}

const eventSQL = `SELECT e.id::text, e.country_id::text, e.kind, e.title, e.held_on, e.venue, e.expected, e.attended, e.schools, e.outcome, e.status FROM edtech.event e WHERE `

var eventStates = map[string][2]string{"planned": {"Planned", "info"}, "held": {"Held", "success"}, "cancelled": {"Cancelled", "neutral"}}

func (v *view) eventsTab() ([]*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, eventSQL+`e.country_id::text = ANY($1) ORDER BY e.held_on DESC, e.id`, v.ids())
	if err != nil {
		return nil, fail("reading the events", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[event])
	if err != nil {
		return nil, fail("reading the events", err)
	}
	shows, err := readExhibitions(v.ctx, v.s.db, `e.country_id::text = ANY($1) ORDER BY e.id`, v.ids())
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageRow{}
	for _, e := range list {
		state := eventStates[e.Status]
		if e.Status == "planned" && e.On.Before(v.today) {
			state = [2]string{"Say how it went", "warning"}
		}
		if i := slices.IndexFunc(shows, func(x exhibition) bool { return x.ID == e.ID }); i >= 0 {
			state[0], state[1] = shows[i].state(v.today)
		}
		out = append(out, regional.RowOf(regional.Link(e.Title, Root+"/events/"+e.ID), regional.Cell(eventKinds.Label(e.Kind)), regional.Cell(v.nameOfCountry(e.Country)), regional.Cell(dayWords(e.On)), regional.Cell(regional.Count(e.Expected)), regional.Cell(counted(e.Attended)), regional.Badge(state[0], state[1])))
	}
	return []*screensv1.PageBlock{regional.Paged("Events", "No event yet.", cols("Event", "Kind", "Country", "Day", "#Expected", "#Attended", "State"), out, v.query, "events_page")}, nil
}

func counted(n *int) string {
	if n == nil {
		return regional.None
	}
	return regional.Count(*n)
}

type pledge struct {
	ID, Event, Country, Giver, Gift string
	Promised                        int64
	Currency                        string
	Due                             time.Time
	Received                        int64
	ReceivedOn                      *time.Time
	Note                            string
}

const pledgeSQL = `SELECT p.id::text, p.event_id::text, e.country_id::text, p.giver, p.gift, p.promised, p.currency, p.due_on, p.received, p.received_on, p.note FROM edtech.pledge p JOIN edtech.event e ON e.id = p.event_id WHERE `

func (v *view) event(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	rows, err := v.s.db.Query(v.ctx, eventSQL+`e.id::text = $1`, orgstructure.LongID(args[0]))
	if err != nil {
		return nil, fail("reading the event", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[event])
	if err != nil {
		return nil, fail("reading the event", err)
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	e := list[0]
	me, err := v.judgesIn(v.ctx, v.s.db, e.ID)
	if err != nil {
		return nil, err
	}
	if !v.trades(e.Country) && me == nil {
		return nil, pagegate.ErrNotAvailable
	}
	shows, err := readExhibitions(v.ctx, v.s.db, `e.id = $1::uuid`, e.ID)
	if err != nil {
		return nil, err
	}
	if len(shows) == 1 {
		h, blocks, err := v.exhibition(shows[0], me)
		if err != nil {
			return nil, err
		}
		if v.trades(e.Country) {
			if e.Status == "held" {
				t, err := v.pledgeTable(e)
				if err != nil {
					return nil, err
				}
				blocks = append(blocks, t)
			}
			past, err := v.decisions("exhibition", e.ID)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, history(past))
		}
		return answer(h, blocks...), nil
	}
	at := Root + "/events/" + e.ID
	h := &screensv1.PageHeader{Eyebrow: v.nameOfCountry(e.Country), Title: e.Title, Description: eventKinds.Label(e.Kind) + ", " + dayWords(e.On) + "."}
	if v.holdsEvents(e.Country) {
		if e.Status == "planned" {
			h.Actions = append(h.Actions, desk.Button("Say how it went", at+"/held", true), desk.Button("Cancel the event", at+"/cancel", false))
		}
		if e.Status == "held" {
			h.Actions = append(h.Actions, desk.Button("Add a pledge", at+"/pledge", true))
		}
	}
	t, err := v.pledgeTable(e)
	if err != nil {
		return nil, err
	}
	return answer(h, panel("The event", "", facts("State", eventStates[e.Status][0], "Venue", e.Venue, "Expected", regional.Count(e.Expected), "Attended", counted(e.Attended), "Schools that came", counted(e.Schools), "What came of it", e.Outcome)), t), nil
}

// pledgeTable is what people promised at an event, and what came.
func (v *view) pledgeTable(e event) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, pledgeSQL+`p.event_id = $1::uuid ORDER BY p.due_on, p.id`, e.ID)
	if err != nil {
		return nil, fail("reading the pledges", err)
	}
	pledges, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pledge])
	if err != nil {
		return nil, fail("reading the pledges", err)
	}
	out := []*screensv1.PageRow{}
	all := v.promises(e.Country)
	labels := []string{"From", "What", "#Received", "Received on"}
	if all {
		labels = []string{"From", "What", "#Promised", "Due", "#Received", "Received on", "State", "Note"}
	}
	for _, p := range pledges {
		if !all {
			if p.Received > 0 {
				out = append(out, regional.RowOf(regional.Cell(p.Giver), regional.Cell(regional.OrNone(p.Gift)), regional.Cell(regional.MoneyOf(p.Currency, p.Received)), regional.Cell(regional.When(p.ReceivedOn))))
			}
			continue
		}
		state, tone := "Waiting", "info"
		switch {
		case p.Received >= p.Promised && p.ReceivedOn != nil:
			state, tone = "Received", "success"
		case p.Due.Before(v.today):
			state, tone = "Overdue", "danger"
		case p.Received > 0:
			state, tone = "Part received", "warning"
		}
		row := regional.RowOf(&screensv1.PageCell{Text: p.Giver, Strong: true}, regional.Cell(regional.OrNone(p.Gift)), regional.Cell(regional.MoneyOf(p.Currency, p.Promised)), regional.Cell(dayWords(p.Due)), regional.Cell(regional.MoneyOf(p.Currency, p.Received)), regional.Cell(regional.When(p.ReceivedOn)), regional.Badge(state, tone), regional.Cell(regional.OrNone(p.Note)))
		if v.holdsEvents(e.Country) && state != "Received" {
			desk.Act(row, desk.Menu("Record what came", Root+"/pledges/"+p.ID+"/received"))
		}
		out = append(out, row)
	}
	title := "Pledges"
	if !all {
		title = "Pledges received"
	}
	return regional.Table(title, "None yet.", cols(labels...), out), nil
}

func eventForm(c *call) (*sheet, error) {
	list := c.who.places(c.who.holdsEvents)
	if len(list) == 0 {
		return nil, closed()
	}
	return &sheet{title: "Plan an event", submit: "Save", about: list, above: []*desk.Item{desk.Line("Its budget is requested the usual way.")}, in: []in{
		{name: "title", label: "Name", must: true, long: 200}, {name: "kind", label: "Kind", kind: "select", must: true, pick: plainKinds, blank: "Choose", help: "An EdTech conference is planned as an exhibition."}, {name: "country", label: "Country", kind: "select", value: list[0].ID, must: true, pick: countryChoices(list)},
		{name: "on", label: "Day", kind: "date", must: true}, {name: "venue", label: "Venue", must: true}, {name: "expected", label: "People expected", kind: "number", must: true, least: 1, most: 100000}}}, nil
}

func saveEvent(c *call, f *sheet) (desk.Answer, error) {
	p, ok := c.who.placeOf(c.text("country"))
	if !ok {
		return desk.Answer{}, closed()
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.event (region_id, country_id, kind, title, held_on, venue, expected, created_by, created_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
		[]any{p.Region.ID, p.ID, c.text("kind"), c.text("title"), c.day("on"), c.text("venue"), c.whole("expected"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if err := c.tell(office{roleCD, p.ID}, p.Region.ID, "events", id, "EdTech event planned", c.text("title")+", "+dayWords(*c.day("on"))+".", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Planned.", Root+"/events/"+id), c.Audit("edtech.event_planned", "EdTechEvent", id, map[string]any{"title": c.text("title"), "kind": c.text("kind")})
}

func (c *call) theEvent(status string) (event, error) {
	list, err := desk.Rows[event](c.Call, eventSQL+`e.id::text = $1`+c.lock("e"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return event{}, err
	}
	if len(list) == 0 || !c.who.holdsEvents(list[0].Country) {
		return event{}, closed()
	}
	if list[0].Status != status {
		return event{}, desk.Refuse("This event is %s.", lower1(eventStates[list[0].Status][0]))
	}
	return list[0], nil
}

// exhibitionOf is the exhibition an event is, or nil for any other event.
func (c *call) exhibitionOf(e event) (*exhibition, error) {
	list, err := readExhibitions(c, c.Q, `e.id = $1::uuid`+c.lock("x"), e.ID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func heldForm(c *call) (*sheet, error) {
	e, err := c.theEvent("planned")
	if err != nil {
		return nil, err
	}
	if e.On.After(c.Today()) {
		return nil, desk.Refuse("It is on %s. Say how it went after that.", dayWords(e.On))
	}
	if x, err := c.exhibitionOf(e); err != nil {
		return nil, err
	} else if x != nil {
		return c.exhibitionHeld(*x)
	}
	return &sheet{title: "Say how it went", sub: e.Title, submit: "Save", about: e, in: []in{{name: "attended", label: "People who came", kind: "number", must: true, least: 1, most: 100000}, {name: "schools", label: "Schools that came", kind: "number", must: true, most: 100000}, {name: "outcome", label: "What came of it", kind: "textarea", must: true, long: 4000}}}, nil
}

func saveHeld(c *call, f *sheet) (desk.Answer, error) {
	if h, ok := f.about.(holding); ok {
		return c.saveExhibitionHeld(h)
	}
	e := f.about.(event)
	if _, err := c.Exec(`UPDATE edtech.event SET status = 'held', attended = $2, schools = $3, outcome = $4 WHERE id = $1::uuid`, e.ID, c.whole("attended"), c.whole("schools"), c.text("outcome")); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/events/"+e.ID), c.Audit("edtech.event_held", "EdTechEvent", e.ID, map[string]any{"attended": c.whole("attended")})
}

func cancelForm(c *call) (*sheet, error) {
	e, err := c.theEvent("planned")
	if err != nil {
		return nil, err
	}
	if x, err := c.exhibitionOf(e); err != nil {
		return nil, err
	} else if x != nil && !c.who.plans(e.Country) {
		return nil, closed()
	}
	return &sheet{title: "Cancel the event", sub: e.Title, submit: "Cancel the event", about: e, in: []in{{name: "outcome", label: "Why", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveCancel(c *call, f *sheet) (desk.Answer, error) {
	e := f.about.(event)
	if _, err := c.Exec(`UPDATE edtech.event SET status = 'cancelled', outcome = $2 WHERE id = $1::uuid`, e.ID, c.text("outcome")); err != nil {
		return desk.Answer{}, err
	}
	x, err := c.exhibitionOf(e)
	if err != nil {
		return desk.Answer{}, err
	}
	if x != nil {
		// Its projects are free to enter another one.
		if err := c.withdraw(`e.event_id = $1::uuid`, e.ID); err != nil {
			return desk.Answer{}, err
		}
		if err := c.decide("exhibition", e.ID, "cancelled", "cancelled", c.text("outcome")); err != nil {
			return desk.Answer{}, err
		}
		if x.SentAt != nil {
			for _, o := range []office{{officeLead, x.Country}, {roleCD, x.Country}} {
				if err := c.tell(o, x.Region, "events", e.ID, "Exhibition cancelled", x.Title+": "+c.text("outcome"), "high"); err != nil {
					return desk.Answer{}, err
				}
			}
		}
	}
	return done("Cancelled.", Root+"/events/"+e.ID), c.Audit("edtech.event_cancelled", "EdTechEvent", e.ID, map[string]any{"why": c.text("outcome")})
}

func pledgeForm(c *call) (*sheet, error) {
	e, err := c.theEvent("held")
	if err != nil {
		return nil, err
	}
	money, err := c.currencies(e.Country)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Add a pledge", sub: e.Title, submit: "Save", about: e, in: []in{{name: "giver", label: "Who promised", must: true, long: 160}, {name: "gift", label: "What: money, equipment or time", must: true}, {name: "promised", label: "Its worth", kind: "number", must: true, least: 1},
		{name: "currency", label: "Currency", kind: "select", value: money[0][0], must: true, pick: money}, {name: "due", label: "By when", kind: "date", must: true}, {name: "note", label: "Note", kind: "textarea", long: 2000}}}, nil
}

func savePledge(c *call, f *sheet) (desk.Answer, error) {
	e := f.about.(event)
	var id string
	if _, err := c.One(`INSERT INTO edtech.pledge (event_id, giver, gift, promised, currency, due_on, note, created_by, created_at, updated_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $9) RETURNING id::text`,
		[]any{e.ID, c.text("giver"), c.text("gift"), c.whole("promised"), c.text("currency"), c.day("due"), c.text("note"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	return done("Pledge added.", Root+"/events/"+e.ID), c.Audit("edtech.pledge_added", "EdTechPledge", id, map[string]any{"event": e.ID, "promised": c.whole("promised"), "currency": c.text("currency")})
}

func receivedForm(c *call) (*sheet, error) {
	list, err := desk.Rows[pledge](c.Call, pledgeSQL+`p.id::text = $1`+c.lock("p"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !c.who.holdsEvents(list[0].Country) {
		return nil, closed()
	}
	p := list[0]
	return &sheet{title: "Record what came", sub: p.Giver, submit: "Save", about: p, above: []*desk.Item{desk.Facts("Promised", regional.MoneyOf(p.Currency, p.Promised), "Received before", regional.MoneyOf(p.Currency, p.Received))},
		in: []in{{name: "received", label: "Received in all", kind: "number", value: number(p.Received), must: true}, {name: "on", label: "Last received on", kind: "date", must: true, past: true}, {name: "note", label: "Note", kind: "textarea", value: p.Note, long: 2000}}}, nil
}

func saveReceived(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(pledge)
	if _, err := c.Exec(`UPDATE edtech.pledge SET received = $2, received_on = $3, note = $4, updated_at = $5 WHERE id = $1::uuid`, p.ID, c.whole("received"), c.day("on"), c.text("note"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", Root+"/events/"+p.Event), c.Audit("edtech.pledge_received", "EdTechPledge", p.ID, map[string]any{"received": c.whole("received"), "before": p.Received})
}
