package edtech

import (
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// A country's number for a priority is the strategic plan's own until the
// country agrees another: the Country Director or the Project Coordinator
// proposes it, Impact Assessment agrees it.

func targetForms() []act {
	return []act{
		{"/targets/new", targetForm, saveTarget},
		{"/targets/" + ref + "/agree", targetAnswer("agreed"), saveTargetAnswer("agreed")},
		{"/targets/" + ref + "/decline", targetAnswer("declined"), saveTargetAnswer("declined")},
		{"/milestones/new", milestoneForm, saveMilestone},
		{"/milestones/" + ref + "/done", milestoneDone, saveMilestoneDone},
	}
}

func (r *reader) proposes(country string) bool { return r.plans(country) || r.is(country, roleCD) }

func targetForm(c *call) (*sheet, error) {
	list := c.who.places(c.who.proposes)
	if len(list) == 0 {
		return nil, closed()
	}
	return &sheet{title: "Propose a number", sub: list[0].Name + ", FY" + c.year(), submit: "Propose", about: list[0],
		above: []*desk.Item{desk.Line("Impact Assessment agrees it before it counts. Until then the present number stays.")},
		in: []in{
			{name: "priority", label: "Priority", kind: "select", value: c.Query.Get("priority"), must: true, pick: priorityChoices(), blank: "Choose a priority"},
			{name: "school_type", label: "Schools", kind: "select", value: c.Query.Get("type"), pick: schoolTypes, blank: "Not by school type"},
			{name: "value", label: "Number for the year", kind: "number", must: true, most: 1000000},
			{name: "why", label: "Why this number", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveTarget(c *call, f *sheet) (desk.Answer, error) {
	at := f.about.(place)
	p, _ := regional.EdTechPriorityOf(c.text("priority"))
	kind := c.text("school_type")
	if p.ByType && kind == "" {
		return desk.Answer{}, desk.Refuse("%s is counted for core and client schools apart. Choose which.", p.Title)
	}
	if !p.ByType && kind != "" {
		return desk.Answer{}, desk.Refuse("%s is not counted by school type.", p.Title)
	}
	n, err := c.Exec(`INSERT INTO edtech.target (country_id, fy, priority, school_type, value, why, proposed_by, proposed_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (country_id, fy, priority, school_type) WHERE status = 'proposed' DO NOTHING`,
		at.ID, c.year(), p.Code, kind, c.whole("value"), c.text("why"), c.Person.UserID, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("A number for this priority already waits for Impact Assessment.")
	}
	if err := c.tell(office{roleIA, at.ID}, at.Region.ID, "priorities", "", "EdTech number to agree", at.Name+": "+p.Title+", "+regional.Big(c.whole("value"))+" for FY"+c.year()+".", "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Proposed. Impact Assessment has been told.", Root+"/strategy?tab=priorities"), c.Audit("edtech.target_proposed", "EdTechTarget", at.ID, map[string]any{"priority": p.Code, "type": kind, "value": c.whole("value"), "fy": c.year()})
}

type target struct {
	ID, Country, FY, Priority, Type string
	Value                           int
	Why, Proposer                   string
}

func targetAnswer(to string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		list, err := desk.Rows[target](c.Call, `SELECT t.id::text, t.country_id::text, t.fy, t.priority, t.school_type, t.value, t.why, t.proposed_by FROM edtech.target t WHERE t.id::text = $1 AND t.status = 'proposed'`+c.lock("t"), orgstructure.LongID(c.Args[0]))
		if err != nil {
			return nil, err
		}
		if len(list) == 0 || !c.who.confirms(list[0].Country, list[0].Proposer) {
			return nil, closed()
		}
		t := list[0]
		p, _ := regional.EdTechPriorityOf(t.Priority)
		f := &sheet{title: "Agree the number", sub: p.Title + ", FY" + t.FY, submit: "Agree", about: t, above: []*desk.Item{desk.Facts("Number", regional.Count(t.Value), "Schools", desk.Choices(schoolTypes).Label(t.Type)), desk.Line(t.Why)},
			in: []in{{name: "note", label: "Note", kind: "textarea", long: 2000}}}
		if to == "declined" {
			f.title, f.submit = "Decline the number", "Decline"
			f.in[0].label, f.in[0].must = "Why, and what would be right", true
		}
		return f, nil
	}
}

func saveTargetAnswer(to string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		t := f.about.(target)
		if to == "agreed" {
			if _, err := c.Exec(`UPDATE edtech.target SET status = 'replaced' WHERE country_id = $1::uuid AND fy = $2 AND priority = $3 AND school_type = $4 AND status = 'agreed'`, t.Country, t.FY, t.Priority, t.Type); err != nil {
				return desk.Answer{}, err
			}
		}
		if _, err := c.Exec(`UPDATE edtech.target SET status = $2, decided_by = $3, decided_at = $4, note = $5 WHERE id = $1::uuid`, t.ID, to, c.Person.UserID, c.Now, c.text("note")); err != nil {
			return desk.Answer{}, err
		}
		p, _ := regional.EdTechPriorityOf(t.Priority)
		c.says("priorities", "", "EdTech number "+to, p.Title+", "+regional.Count(t.Value)+" for FY"+t.FY+". "+c.text("note"), "normal", t.Proposer)
		return done("Number "+to+".", Root+"/strategy?tab=priorities"), c.Audit("edtech.target_"+to, "EdTechTarget", t.ID, map[string]any{"value": t.Value, "note": c.text("note")})
	}
}

// Milestones.

// owners are who a region's milestone can belong to.
func (c *call) owners(r orgstructure.Region) (desk.Choices, error) {
	ids := []string{}
	for _, o := range []office{{officeLead, ""}, {officeVP, ""}} {
		more, err := c.who.holders(c, o, r.ID)
		if err != nil {
			return nil, err
		}
		ids = append(ids, more...)
	}
	for _, x := range r.Countries {
		for _, o := range []office{{officeCoordinator, x.ID}, {roleCD, x.ID}, {roleIA, x.ID}, {roleBTO, x.ID}} {
			more, err := c.who.holders(c, o, r.ID)
			if err != nil {
				return nil, err
			}
			ids = append(ids, more...)
		}
	}
	return c.Pairs(`SELECT u.id, u.name || ' (' || trim(regexp_replace(COALESCE(u.active_role, ''), '([a-z])([A-Z])', '\1 \2', 'g')) || ')' FROM "user" u WHERE u.id = ANY($1) ORDER BY u.name, u.id`, ids)
}

type inRegion struct {
	region orgstructure.Region
	pick   desk.Choices
}

func milestoneForm(c *call) (*sheet, error) {
	r, err := c.itsRegion()
	if err != nil {
		return nil, err
	}
	who, err := c.owners(r)
	if err != nil {
		return nil, err
	}
	where := desk.Choices{}
	for _, x := range r.Countries {
		where = append(where, [2]string{x.ID, x.Name})
	}
	return &sheet{title: "Add a milestone", sub: r.Name + ", FY" + c.year(), submit: "Add", about: inRegion{r, who}, in: []in{
		{name: "title", label: "Milestone", must: true, long: 200},
		{name: "country", label: "Country", kind: "select", pick: where, blank: "The whole region"},
		{name: "priority", label: "Priority", kind: "select", pick: priorityChoices(), blank: "None"},
		{name: "owner", label: "Who answers for it", kind: "select", must: true, pick: who, blank: "Choose a person"},
		{name: "due", label: "Due", kind: "date", must: true, ahead: true}}}, nil
}

func saveMilestone(c *call, f *sheet) (desk.Answer, error) {
	at := f.about.(inRegion)
	first, last := regional.YearDays(c.year())
	due := *c.day("due")
	if due.Before(first) || due.After(last) {
		return desk.Answer{}, desk.Refuse("Choose a day in FY%s.", c.year())
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.milestone (region_id, country_id, fy, title, priority, owner_user_id, due_on, created_by, created_at) VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
		[]any{at.region.ID, c.text("country"), c.year(), c.text("title"), c.text("priority"), c.text("owner"), due, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	c.says("milestones", "", "EdTech milestone", c.text("title")+". Due "+dayWords(due)+".", "normal", c.text("owner"))
	return done("Milestone added.", Root+"/strategy?tab=milestones"), c.Audit("edtech.milestone_added", "EdTechMilestone", id, map[string]any{"title": c.text("title"), "owner": c.text("owner")})
}

type milestone struct {
	ID, Region, Country, Title, Priority, Owner, OwnerName string
	Due                                                    time.Time
	Done                                                   *time.Time
	Note, Maker                                            string
}

const milestoneSQL = `SELECT m.id::text, m.region_id::text, COALESCE(m.country_id::text, ''), m.title, m.priority, m.owner_user_id, COALESCE(u.name, ''), m.due_on, m.done_at, m.done_note, m.created_by FROM edtech.milestone m LEFT JOIN "user" u ON u.id = m.owner_user_id WHERE `

func milestoneDone(c *call) (*sheet, error) {
	list, err := desk.Rows[milestone](c.Call, milestoneSQL+`m.id::text = $1 AND m.done_at IS NULL`+c.lock("m"), orgstructure.LongID(c.Args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || list[0].Owner != c.Person.UserID && !c.who.May(list[0].Region, orgstructure.EdTechManage) {
		return nil, closed()
	}
	return &sheet{title: "Mark as done", sub: list[0].Title, submit: "Mark as done", about: list[0], in: []in{{name: "note", label: "What was delivered, and where it is", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveMilestoneDone(c *call, f *sheet) (desk.Answer, error) {
	m := f.about.(milestone)
	if _, err := c.Exec(`UPDATE edtech.milestone SET done_at = $2, done_note = $3 WHERE id = $1::uuid`, m.ID, c.Now, c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	c.says("milestones", "", "EdTech milestone done", m.Title+". "+c.text("note"), "normal", m.Maker)
	return done("Marked as done.", Root+"/strategy?tab=milestones"), c.Audit("edtech.milestone_done", "EdTechMilestone", m.ID, map[string]any{"note": c.text("note")})
}

// The page.

func (v *view) strategy([]string) (*screensv1.GetPageResponse, error) {
	h := v.header("Strategy and Priorities", "What the region sets out to do with technology, each country's plan and how the year's numbers stand.")
	year := "?fy=" + v.fy
	var blocks []*screensv1.PageBlock
	var err error
	switch v.tab {
	case "plans":
		if v.anywhere(v.plans) {
			made, err := readDocuments(v.ctx, v.s.db, `d.kind = 'plan' AND d.country_id::text = $1 AND d.fy = $2`, v.home.ID, v.fy)
			if err != nil {
				return nil, err
			}
			if len(made) == 0 {
				h.Actions = append(h.Actions, desk.Button("Start the plan", Root+"/plans/new"+year, true))
			}
		}
		blocks, err = v.plansTab()
	case "priorities":
		if v.anywhere(v.proposes) {
			h.Actions = append(h.Actions, desk.Button("Propose a number", Root+"/targets/new"+year, true))
		}
		blocks, err = v.prioritiesTab()
	case "milestones":
		for _, r := range v.leading() {
			h.Actions = append(h.Actions, desk.Button("Add a milestone", Root+"/milestones/new"+year+"&region="+r.ID, true))
		}
		blocks, err = v.milestonesTab()
	default:
		for _, r := range v.leading() {
			h.Actions = append(h.Actions, desk.Button("Start the strategy", Root+"/strategy/new"+year+"&region="+r.ID, true))
		}
		blocks, err = v.strategyTab()
	}
	if err != nil {
		return nil, err
	}
	return answer(h, append([]*screensv1.PageBlock{v.filters()}, blocks...)...), nil
}

func (v *view) strategyTab() ([]*screensv1.PageBlock, error) {
	list, err := readDocuments(v.ctx, v.s.db, `d.kind = 'strategy' AND d.fy = $1 ORDER BY d.region_id, d.version DESC`, v.fy)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	blocks := []*screensv1.PageBlock{}
	for _, d := range list {
		if !v.sees(d) {
			continue
		}
		state, tone := d.state()
		rows = append(rows, regional.RowOf(regional.Link(d.name(), d.page()), regional.Badge(state, tone), regional.Cell(regional.When(d.Submitted)), regional.Cell(regional.When(d.Settled))))
		if d.Status == "approved" {
			items := []*screensv1.PagePanelItem{}
			for _, p := range parts[strategyKind] {
				if t := d.Parts[p.key]; t != "" {
					items = append(items, heading(p.label), words(t))
				}
			}
			blocks = append(blocks, panel(d.Title, "In force since "+regional.When(d.Settled), items...))
		}
	}
	return append([]*screensv1.PageBlock{regional.Table("Strategy", "No strategy for this year yet.", cols("Version", "State", "Submitted", "Approved"), rows)}, blocks...), nil
}

func (v *view) plansTab() ([]*screensv1.PageBlock, error) {
	list, err := readDocuments(v.ctx, v.s.db, `d.kind = 'plan' AND d.fy = $1 AND d.country_id::text = ANY($2) AND d.status <> 'replaced' ORDER BY d.version DESC`, v.fy, v.ids())
	if err != nil {
		return nil, err
	}
	type total struct {
		lines, schools, behind int
		budget                 map[string]int64
	}
	rows := []*screensv1.PageRow{}
	for _, p := range v.countries {
		shown := false
		for _, d := range list {
			if d.Country != p.ID || !v.sees(d) {
				continue
			}
			lines, err := readLines(v.ctx, v.s.db, d.ID)
			if err != nil {
				return nil, err
			}
			if d.Status == "approved" {
				if err := v.s.progress(v.ctx, d, lines, v.today); err != nil {
					return nil, err
				}
			}
			t := total{lines: len(lines), budget: map[string]int64{}}
			for _, l := range lines {
				t.schools += l.Schools
				t.budget[l.Currency] += l.Budget
				if s, _ := l.standing(d.FY, v.today); s == "Behind" && d.Status == "approved" {
					t.behind++
				}
			}
			state, tone := d.state()
			late := regional.None
			if d.Status == "approved" {
				late = strconv.Itoa(t.behind)
			}
			row := regional.RowOf(regional.Cell(p.Name), regional.Link("Version "+strconv.Itoa(d.Version), d.page()), regional.Badge(state, tone), regional.Cell(strconv.Itoa(t.lines)), regional.Cell(regional.OrNone(sums(t.budget))), regional.Cell(late), regional.Cell(regional.When(d.Submitted)))
			rows = append(rows, row)
			shown = true
		}
		if !shown {
			rows = append(rows, regional.RowOf(regional.Cell(p.Name), regional.Cell(regional.None), regional.Badge("Not submitted", "warning"), regional.Cell(regional.None), regional.Cell(regional.None), regional.Cell(regional.None), regional.Cell(regional.None)))
		}
	}
	t := regional.Table("Country plans", "No country to show.", cols("Country", "Plan", "State", "#Lines of work", "#Budget", "#Behind", "Submitted"), rows)
	t.GetTable().Footnote = "The Project Coordinator plans. The Regional EdTech Lead approves first, then the Regional Vice President."
	return []*screensv1.PageBlock{t}, nil
}

func (v *view) prioritiesTab() ([]*screensv1.PageBlock, error) {
	targets, err := v.s.region.EdTechTargets(v.ctx, countriesOf(v.countries), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	rows, unset := []*screensv1.PageRow{}, 0
	split := func(n *int, done int) string {
		if n == nil {
			return regional.None
		}
		return regional.Of(done, *n)
	}
	for _, t := range targets {
		if t.Value == nil && t.Done == 0 {
			unset++
			continue
		}
		number, whole, due := "Not set", regional.Count(t.Done), regional.None
		from := "Agreed number needed"
		if t.Value != nil {
			number, due = regional.Count(*t.Value), regional.Decimal(&t.ToDate)
			from = "Strategic plan"
			if t.AgreedHere {
				from = "Agreed in the country"
			}
			if t.Sent {
				from = "Sent by the country"
			}
		}
		state, tone := "Not due yet", "neutral"
		if p := t.Progress(); p != nil {
			switch {
			case *p >= 100:
				state, tone = "On track", "success"
			case *p >= 80:
				state, tone = "Slightly behind", "warning"
			default:
				state, tone = "Behind", "danger"
			}
		} else if t.Value == nil {
			state = "No number"
		}
		rows = append(rows, regional.RowOf(&screensv1.PageCell{Text: t.Priority.Title, Strong: true}, regional.Cell(v.nameOfCountry(t.Country)), regional.Cell(number), regional.Cell(split(t.Core, t.CoreDone)), regional.Cell(split(t.Client, t.ClientDone)),
			regional.Cell(whole), regional.Cell(due), regional.Badge(state, tone), regional.Cell(from)))
	}
	t := regional.Table("Priorities", "No priority has a number or a result this year.", cols("Priority", "Country", "#Year's number", "#Core", "#Client", "#Done", "#Due by today", "State", "Number from"), rows)
	t.GetTable().Footnote = "Only confirmed results count. Due by today follows the approved country plan where it has the priority, else the days of the year."
	if unset > 0 {
		t.GetTable().Footnote += " " + regional.Plural(unset, "priority has", "priorities have") + " no number and no result yet."
	}
	waiting, err := v.waitingTargets()
	if err != nil {
		return nil, err
	}
	how := []*screensv1.PageRow{}
	for _, p := range regional.EdTechPriorities {
		kind := "Strategic plan"
		if p.Added {
			kind = "Added for EdTech"
		}
		how = append(how, regional.RowOf(&screensv1.PageCell{Text: p.Title, Strong: true}, regional.Cell(p.Counts), regional.Cell(kind)))
	}
	return []*screensv1.PageBlock{t, waiting, regional.Table("How each is counted", "", cols("Priority", "Counts", "From"), how)}, nil
}

func (v *view) waitingTargets() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT t.id::text, t.country_id::text, t.fy, t.priority, t.school_type, t.value, t.why, t.proposed_by FROM edtech.target t WHERE t.status = 'proposed' AND t.fy = $1 AND t.country_id::text = ANY($2) ORDER BY t.proposed_at, t.id`, v.fy, v.ids())
	if err != nil {
		return nil, fail("reading the proposed numbers", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[target])
	if err != nil || len(list) == 0 {
		return nil, err
	}
	out := []*screensv1.PageRow{}
	for _, t := range list {
		p, _ := regional.EdTechPriorityOf(t.Priority)
		row := regional.RowOf(&screensv1.PageCell{Text: p.Title, Strong: true}, regional.Cell(v.nameOfCountry(t.Country)), regional.Cell(regional.OrNone(schoolTypes.Label(t.Type))), regional.Cell(regional.Count(t.Value)), regional.Cell(t.Why))
		if v.confirms(t.Country, t.Proposer) {
			desk.Act(row, desk.Menu("Agree", Root+"/targets/"+t.ID+"/agree"), desk.Menu("Decline", Root+"/targets/"+t.ID+"/decline"))
		}
		out = append(out, row)
	}
	return regional.Table("Numbers waiting for Impact Assessment", "", cols("Priority", "Country", "Schools", "#Number", "Why"), out), nil
}

func (v *view) milestones(where string, args ...any) ([]milestone, error) {
	rows, err := v.s.db.Query(v.ctx, milestoneSQL+where, args...)
	if err != nil {
		return nil, fail("reading the milestones", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[milestone])
}

func (v *view) milestonesTab() ([]*screensv1.PageBlock, error) {
	ids := []string{}
	for _, r := range v.regionsOf() {
		ids = append(ids, r.ID)
	}
	list, err := v.milestones(`m.region_id::text = ANY($1) AND m.fy = $2 ORDER BY m.due_on, m.id`, ids, v.fy)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, m := range list {
		if m.Country != "" && !slices.Contains(v.ids(), m.Country) {
			continue
		}
		where, state, tone := "Whole region", "Open", "info"
		if m.Country != "" {
			where = v.nameOfCountry(m.Country)
		}
		if m.Done != nil {
			state, tone = "Done", "success"
		} else if m.Due.Before(v.today) {
			state, tone = "Overdue", "danger"
		}
		p, _ := regional.EdTechPriorityOf(m.Priority)
		row := regional.RowOf(&screensv1.PageCell{Text: m.Title, Strong: true}, regional.Cell(where), regional.Cell(regional.OrNone(p.Title)), regional.Cell(m.OwnerName), regional.Cell(dayWords(m.Due)), regional.Badge(state, tone), regional.Cell(regional.OrNone(m.Note)))
		if m.Done == nil && (m.Owner == v.p.UserID || v.May(m.Region, orgstructure.EdTechManage)) {
			desk.Act(row, desk.Menu("Mark as done", Root+"/milestones/"+m.ID+"/done"))
		}
		rows = append(rows, row)
	}
	return []*screensv1.PageBlock{regional.Table("Milestones", "No milestone for this year yet.", cols("Milestone", "Where", "Priority", "Who answers for it", "Due", "State", "What was delivered"), rows)}, nil
}
