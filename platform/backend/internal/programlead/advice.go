package programlead

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"

	analyticsv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/analytics/v1"
	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Recommendations. The analytics worker reads the figures and says what
// stands out and what could be done; it is sent no names and changes
// nothing. A person acts on a recommendation or sets it aside, and one whose
// reason is gone passes by itself.

const advicePage = Root + "/advice"

// Engine is the analytics worker, as far as these pages ask it.
type Engine interface {
	RecommendActions(context.Context, *analyticsv1.RecommendActionsRequest) (*analyticsv1.RecommendActionsResponse, error)
}

// perCondition is how many schools, clusters, people or partners of one
// country one condition may name: the worst first, few enough to act on.
const perCondition = 5

// actedFor is how long a condition someone acted on stays quiet.
const actedFor = 60 * 24 * time.Hour

// conditions are what the worker looks for: the gap a follow-up names, and
// what else can be done from here.
var conditions = []struct{ key, label, issue, also, path string }{
	{"planning_behind", "Planning is behind", "planning", "Plan a review", reviewPage + "/new"},
	{"low_execution", "Planned work is not done", "execution", "Plan a review", reviewPage + "/new"},
	{"core_package", "Core package is behind", "package", "", ""},
	{"ssa_declining", "SSA is declining", "ssa", "Plan a review", reviewPage + "/new"},
	{"lead_support", "A Program Lead needs support", "support", "Start coaching", Root + "/people/coaching/new"},
	{"no_training", "Schools have no training", "training", "", ""},
	{"low_attendance", "Cluster attendance is low", "attendance", "", ""},
	{"partner_completion", "Partner work is behind", "partner", "Observe the partner", qualityPage + "/observe"},
	{"not_applied", "Training not seen in use", "application", "Observe a classroom", qualityPage + "/observe"},
	{"edtech_use", "Technology is not working", "edtech", "", ""},
	{"online_completion", "Online courses are not completed", "online", "", ""},
	{"financial_health", "Financial health is low", "finance", "", ""},
	{"strong_cluster", "A strong cluster to learn from", "peer", "Record a good practice", practicePage + "/new"},
	{"champion_review", "Ready for Champion review", "champion", "", ""},
	{"missing_data", "Records are missing", "data", "", ""},
}

func conditionLabel(key string) string {
	for _, c := range conditions {
		if c.key == key {
			return c.label
		}
	}
	return words1(key)
}

func adviceForms() []act {
	at := "/advice/([0-9a-f-]{36})"
	return []act{
		{"/advice/refresh", refreshForm, saveRefresh},
		{at + "/done", adviceMove("Mark as acted on", "What was done"), settleAdvice("acted")},
		{at + "/set-aside", adviceMove("Set aside", "Why it does not need action"), settleAdvice("set_aside")},
	}
}

// implementation is what the worker is told of a country. What the records
// do not say is left out, so that nothing is concluded from it.
func (s *Service) implementation(ctx ctxt, at place, t *tables) ([]*analyticsv1.ImplementationFacts, error) {
	n := func(v int) *int32 { x := int32(min(max(v, 0), 1<<30)); return &x } //nolint:gosec // Held within an int32.
	ids := []string{at.ID}
	f := &sieve{Country: at.ID}
	all, leads := t.tallies(f, groupingOf("lead"))
	country := &analyticsv1.ImplementationFacts{Kind: "country", Id: at.ID, FellDue: n(all.Due), DoneOfDue: n(all.DueDone), Schools: n(all.Schools), Compared: n(all.Compared), Declined: n(all.Declined), SsaChange: all.change()}
	if _, ok := t.rules[at.ID]; ok {
		country.VisitsDue, country.VisitsPlanned = n(all.Demand), n(all.Covered)
	}
	out := []*analyticsv1.ImplementationFacts{country}
	untrained, missing, expected, scored, finance := 0, 0, 0, 0, 0.0
	lateSSA := yearGone(t.today, t.fy) >= 0.5 // The year's SSA is not missing while there is time to take it.
	for _, x := range t.schools {
		if !f.admits(x) {
			continue
		}
		if x.taught == 0 && x.trained == 0 {
			untrained++
		}
		for _, lacks := range []bool{x.Latitude == nil || x.Longitude == nil, x.Enrollment == 0, lateSSA && x.Now == nil} {
			expected++
			if lacks {
				missing++
			}
		}
		if v, ok := x.Scores["financial_health"]; ok {
			scored++
			finance += v
		}
		one := &analyticsv1.ImplementationFacts{Kind: "school", Id: x.ID, Ssa: x.Now, SsaChange: x.change()}
		say := false
		if set, _ := x.packaged(); set {
			whole := *x.Visits + *x.Trainings
			one.Package, one.PackageDue, one.PackageDone = n(whole), n(int(yearGone(t.today, t.fy)*float64(whole))), n(min(*x.VisitsDone, *x.Visits)+min(*x.TrainingsDone, *x.Trainings))
			say = true
		}
		if x.learned != nil && (x.seen == nil || x.seen.Before(*x.learned)) {
			one.DaysUnseen = n(int(t.today.Sub(*x.learned).Hours() / 24))
			say = true
		}
		if say {
			out = append(out, one)
		}
	}
	country.SchoolsWithoutTraining, country.RecordsExpected, country.RecordsMissing = n(untrained), n(expected), n(missing)
	country.FinanceSchools, country.FinanceAverage = n(scored), mean(finance, scored)
	tech, err := s.region.TechnologyByCountry(ctx, ids, t.fy)
	if err != nil {
		return nil, err
	}
	online, err := s.region.OnlineByCountry(ctx, ids, t.fy)
	if err != nil {
		return nil, err
	}
	country.DevicesChecked, country.DevicesWorking = n(tech[at.ID].UnitsChecked), n(tech[at.ID].Working)
	country.OnlineTeachers, country.OnlineCompleted = n(online[at.ID].Teachers), n(online[at.ID].Completed)
	for _, x := range leads {
		if x.Key != "" {
			out = append(out, &analyticsv1.ImplementationFacts{Kind: "staff", Id: x.Key, FellDue: n(x.Due), DoneOfDue: n(x.DueDone)})
		}
	}
	_, partners := t.tallies(f, groupingOf("partner"))
	for _, x := range partners {
		out = append(out, &analyticsv1.ImplementationFacts{Kind: "partner", Id: x.Key, FellDue: n(x.Due), DoneOfDue: n(x.DueDone)})
	}
	_, clusters := t.tallies(f, groupingOf("cluster"))
	for _, x := range clusters {
		g := t.clusters[x.Key]
		if g == nil {
			continue
		}
		one := &analyticsv1.ImplementationFacts{Kind: "cluster", Id: x.Key, Compared: n(x.Compared), SsaChange: x.change(), Meetings: n(len(g.Meetings))}
		invited, came := 0, 0
		for _, m := range g.lastOf(3) {
			invited += max(m.Invited, m.Came)
			came += m.Came
		}
		one.Invited, one.Came = n(invited), n(came)
		out = append(out, one)
	}
	return out, nil
}

// yearGone is how much of the fiscal year has passed, 0 to 1.
func yearGone(today time.Time, fy string) float64 {
	starts, ends := regional.YearDays(fy)
	return min(1, max(0, today.Sub(starts).Hours()/ends.Sub(starts).Hours()))
}

// named is a record's name, and how these pages refer to it.
func (t *tables) named(kind, id string, at place) (name, ref string) {
	switch kind {
	case "country":
		return at.Name, id
	case "school":
		if x := t.byID[id]; x != nil {
			return x.Name, id
		}
	case "cluster":
		if g := t.clusters[id]; g != nil {
			return g.Name, id
		}
	case "staff":
		for _, x := range t.schools {
			if x.Lead == id {
				return x.LeadName, id
			}
		}
	case "partner":
		for _, a := range t.work {
			if a.Partner == id {
				return a.PartnerName, id + "@" + at.ID
			}
		}
	}
	return "", id
}

// proposal is what the worker said of one country.
type proposal struct {
	at     place
	t      *tables
	answer *analyticsv1.RecommendActionsResponse
}

func (s *Service) propose(ctx ctxt, at place, fy string) (*proposal, error) {
	t, err := s.facts(ctx, []string{at.ID}, fy)
	if err != nil {
		return nil, err
	}
	facts, err := s.implementation(ctx, at, t)
	if err != nil {
		return nil, err
	}
	said, err := s.Engine.RecommendActions(ctx, &analyticsv1.RecommendActionsRequest{Facts: facts, LimitPerCondition: perCondition})
	if err != nil {
		return nil, fail("asking the analytics", err)
	}
	return &proposal{at, t, said}, nil
}

// store keeps what was said: a new recommendation, or the figures of one
// that still stands. What is no longer said passes. fresh are the new ones.
func (c *call) store(p *proposal) (fresh int, err error) {
	from, to := regional.YearDays(p.t.fy)
	if to.After(p.t.today) {
		to = p.t.today
	}
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('program_advice:' || $1, 0))`, p.at.ID); err != nil {
		return 0, err
	}
	still := []string{}
	for _, a := range p.answer.GetActions() {
		name, ref := p.t.named(a.GetKind(), a.GetId(), p.at)
		if name == "" {
			continue
		}
		evidence := [][2]string{}
		for _, e := range a.GetEvidence() {
			evidence = append(evidence, [2]string{e.GetLabel(), e.GetValue()})
		}
		raw, err := json.Marshal(evidence)
		if err != nil {
			return 0, err
		}
		still = append(still, a.GetCondition()+" "+a.GetKind()+" "+ref)
		var isNew bool
		// What was acted on is given time, and what was set aside stays so
		// for the year.
		found, err := c.One(`INSERT INTO program_lead.recommendation (region_id, country_id, condition, about_kind, about_id, about_name, problem, action, outcome, answers, priority, evidence, fy, period_start, period_end, made_at, seen_at, engine)
 SELECT $1::uuid, $2::uuid, $3::varchar, $4::varchar, $5::varchar, $6, $7, $8, $9, $10, $11, $12, $13::varchar, $14, $15, $16, $16::timestamptz, $17
 WHERE NOT EXISTS (SELECT 1 FROM program_lead.recommendation x WHERE x.region_id = $1::uuid AND x.condition = $3::varchar AND x.about_kind = $4::varchar AND x.about_id = $5::varchar AND x.fy = $13::varchar AND (x.status = 'set_aside' OR x.status = 'acted' AND x.settled_at > $18))
 ON CONFLICT (region_id, condition, about_kind, about_id, fy) WHERE status = 'open' DO UPDATE SET about_name = excluded.about_name, problem = excluded.problem, action = excluded.action, outcome = excluded.outcome, answers = excluded.answers, priority = excluded.priority,
  evidence = excluded.evidence, period_end = excluded.period_end, seen_at = excluded.seen_at, engine = excluded.engine RETURNING made_at = seen_at`,
			[]any{p.at.Region.ID, p.at.ID, a.GetCondition(), a.GetKind(), ref, short(name, 255), a.GetProblem(), a.GetAction(), a.GetOutcome(), short(a.GetResponsibleRole(), 60), a.GetPriority(), raw, p.t.fy, from, to, c.Now, p.answer.GetEngine(), c.Now.Add(-actedFor)}, &isNew)
		if err != nil {
			return 0, err
		}
		if found && isNew {
			fresh++
		}
	}
	_, err = c.Exec(`UPDATE program_lead.recommendation SET status = 'passed', settled_at = $4, settled_note = 'The figures no longer show it.' WHERE status = 'open' AND country_id = $1::uuid AND fy = $2 AND condition || ' ' || about_kind || ' ' || about_id <> ALL($3::text[])`, p.at.ID, p.t.fy, still, c.Now)
	return fresh, err
}

// Advise asks the analytics once a day about every country whose region has
// a Regional Program Lead, and tells them what is new in one notice.
func Advise(ctx context.Context, d *desk.Desk, s *Service) error {
	if s.Engine == nil {
		return nil
	}
	c := &call{Call: d.System(ctx), s: s, sent: map[string]string{}}
	structure, err := orgstructure.Load(ctx, s.db, c.Today())
	if err != nil {
		return err
	}
	c.who = &reader{Access: &orgstructure.Access{Structure: structure}, q: s.db, today: c.Today()}
	fy := schooldirectory.OperationalFY(c.Now)
	for _, r := range structure.Regions {
		lead := usersOf(c.who.holdersOf(r.ID, "", orgstructure.RPL))
		if len(lead) == 0 {
			continue
		}
		var today bool
		if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM program_lead.recommendation WHERE region_id::text = $1 AND fy = $2 AND seen_at >= $3)`, r.ID, fy, c.Now.Add(-20*time.Hour)).Scan(&today); err != nil {
			return fail("reading when the analytics were asked", err)
		}
		if today {
			continue
		}
		list := []*proposal{}
		for _, k := range r.Countries {
			at, ok := c.who.placeOf(k.ID)
			if !ok || s.elsewhere(at) {
				continue // Its own copy asks about it.
			}
			p, err := s.propose(ctx, at, fy)
			if err != nil {
				return err
			}
			list = append(list, p)
		}
		if err := c.InTx(func() error {
			c.who.q = c.Q
			fresh := 0
			for _, p := range list {
				n, err := c.store(p)
				if err != nil {
					return err
				}
				fresh += n
			}
			if fresh > 0 {
				c.says("advice", "", regional.Plural(fresh, "new recommendation", "new recommendations"), "The figures of your countries show something to act on.", "normal", lead...)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func refreshForm(c *call) (*sheet, error) {
	if !c.who.anywhere(c.who.leads) {
		return nil, closed()
	}
	return &sheet{title: "Look again", submit: "Look again", above: []*desk.Item{desk.Line("The figures of your countries are read again. New recommendations are added, and those the figures no longer show are closed.")}}, nil
}

func saveRefresh(c *call, _ *sheet) (desk.Answer, error) {
	none := desk.Answer{}
	if c.s.Engine == nil {
		return none, desk.Refuse("Recommendations are not switched on here. The figures and lists on the other pages still work.")
	}
	fresh := 0
	for _, at := range c.who.places(c.who.leads) {
		p, err := c.s.propose(c, at, c.year())
		if err != nil {
			c.Logger().Warn("the analytics did not answer", "error", err)
			return none, desk.Refuse("The analytics did not answer. Try again in a few minutes; what was recommended before is still here.")
		}
		n, err := c.store(p)
		if err != nil {
			return none, err
		}
		fresh += n
	}
	return done(regional.Plural(fresh, "new recommendation.", "new recommendations."), advicePage), nil
}

type advised struct {
	ID, Region, Country, Condition, Kind, About, Name string
	Problem, Action, Outcome, Answers, Priority       string
	Evidence                                          [][2]string
	From, To, Made                                    time.Time
	Engine, Status, Note, By                          string
	Settled                                           *time.Time
}

func readAdvice(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]advised, error) {
	return collect[advised](ctx, q, "reading the recommendations", `SELECT a.id::text, a.region_id::text, a.country_id::text, a.condition, a.about_kind, a.about_id, a.about_name, a.problem, a.action, a.outcome, a.answers, a.priority, a.evidence, a.period_start, a.period_end, a.made_at, a.engine, a.status, a.settled_note, COALESCE(u.name, ''), a.settled_at
 FROM program_lead.recommendation a LEFT JOIN "user" u ON u.id = a.settled_by WHERE `+where, args...)
}

func adviceMove(title, label string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		list, err := readAdvice(c, c.Q, `a.id::text = $1 AND a.status = 'open'`+c.lock("a"), c.Args[0])
		if err != nil {
			return nil, err
		}
		if len(list) == 0 || !c.who.leads(list[0].Country) {
			return nil, closed()
		}
		return &sheet{title: title, sub: conditionLabel(list[0].Condition) + ": " + list[0].Name, submit: title, about: list[0], in: []in{{name: "note", label: label, kind: "textarea", must: true, long: 1000}}}, nil
	}
}

func settleAdvice(status string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		return done("Saved."), c.settle(f.about.(advised).ID, status, c.text("note"))
	}
}

func (c *call) settle(id, status, note string) error {
	if _, err := c.Exec(`UPDATE program_lead.recommendation SET status = $2, settled_by = $3, settled_at = $4, settled_note = $5 WHERE id::text = $1 AND status = 'open'`, id, status, c.Person.UserID, c.Now, short(note, 1000)); err != nil {
		return err
	}
	return c.Audit("program_lead.recommendation_"+status, "ProgramRecommendation", id, map[string]any{"note": note})
}

// acted settles the recommendation a follow-up was raised from, when it is
// about the same record.
func (c *call) acted(id string, x subject, note string) error {
	list, err := readAdvice(c, c.Q, `a.id::text = $1 AND a.status = 'open' AND a.country_id::text = $2`+c.lock("a"), id, x.Country)
	if err != nil || len(list) == 0 {
		return err
	}
	return c.settle(id, "acted", note)
}

func (a advised) subject() subject { return subject{Kind: a.Kind, ID: a.About} }

// href is the page of the record itself.
func (a advised) href(v *view) string {
	if a.Kind == "country" {
		at, _ := v.placeOf(a.Country)
		return v.at(oversightPage, "country", at.Code)
	}
	id, _, partner := strings.Cut(a.About, "@")
	if partner {
		at, _ := v.placeOf(a.Country)
		return partnerPage(id, at)
	}
	return recordPage(a.Kind, id)
}

func (v *view) adviceActions(a advised) []*screensv1.PageAction {
	if a.Status != "open" || !v.leads(a.Country) {
		return nil
	}
	i := slices.IndexFunc(conditions, func(c struct{ key, label, issue, also, path string }) bool { return c.key == a.Condition })
	if i < 0 {
		return nil
	}
	k := conditions[i]
	out := []*screensv1.PageAction{v.raise("Follow up", a.subject(), k.issue, "origin", "advice", "origin_id", a.ID)}
	if k.also != "" {
		q := url.Values{"fy": {v.fy}}
		switch k.path {
		case reviewPage + "/new":
			q.Set("country_id", a.Country)
		case qualityPage + "/observe":
			q.Set("about", a.subject().ref())
			q.Set("category", map[string]string{"school": "classroom", "partner": "partner"}[a.Kind])
		case Root + "/people/coaching/new":
			q.Set("staff", a.About)
		}
		out = append(out, desk.Menu(k.also, k.path+"?"+q.Encode()))
	}
	return append(out, desk.Menu("Mark as acted on", advicePage+"/"+a.ID+"/done"), desk.Menu("Set aside", advicePage+"/"+a.ID+"/set-aside"))
}

var priorityTones = map[string]string{"high": "danger", "medium": "warning", "low": "neutral"}

var adviceStates = desk.Choices{{"open", "Open"}, {"acted", "Acted on"}, {"set_aside", "Set aside"}, {"passed", "No longer shown"}}

const byUrgency = ` ORDER BY array_position(ARRAY['high', 'medium', 'low'], a.priority::text), a.made_at DESC, a.id`

func (v *view) adviceTable(title, none string, list []advised, paged bool) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, a := range list {
		row := regional.RowOf(regional.Link(conditionLabel(a.Condition), advicePage+"/"+a.ID), regional.Cell(a.Name), regional.Cell(v.nameOf(a.Country)), regional.Cell(a.Problem), regional.Cell(a.Answers), regional.Badge(desk.Upper1(a.Priority), priorityTones[a.Priority]), regional.Cell(dayWords(a.Made.In(zone))))
		for _, do := range v.adviceActions(a) {
			desk.Act(row, do)
		}
		rows = append(rows, row)
	}
	columns := []*screensv1.PageColumn{regional.Col("What stands out"), regional.Col("About"), regional.Col("Country"), regional.Col("Problem"), regional.Col("Who answers"), regional.Col("Priority"), regional.Col("Found")}
	if !paged {
		return regional.Table(title, none, columns, rows)
	}
	return regional.Paged(title, none, columns, rows, v.query, "advice_page")
}

func (v *view) advices(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.advisedPage(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	state, about := v.query.Get("state"), v.query.Get("condition")
	if !adviceStates.Has(state) {
		state = "open"
	}
	list, err := readAdvice(v.ctx, v.s.db, `a.fy = $1 AND a.country_id::text = ANY($2) AND a.status = $3 AND ($4 = '' OR a.condition = $4)`+byUrgency, v.fy, idsOf(v.countries), state, about)
	if err != nil {
		return nil, err
	}
	kinds := desk.Choices{}
	for _, c := range conditions {
		kinds = append(kinds, [2]string{c.key, c.label})
	}
	h := v.header("Recommendations", "What the figures suggest, worst first. Nothing changes until someone acts.")
	if v.may(v.leads) {
		h.Actions = append(h.Actions, desk.Button("Look again", v.at(advicePage+"/refresh"), false))
	}
	states := pick("state", "Status", "Open", state, adviceStates[1:])
	return answer(h, v.filters(states, pick("condition", "What stands out", "Everything", about, kinds)), v.adviceTable("Recommendations", "Nothing is recommended for these choices.", list, true)), nil
}

func (v *view) advisedPage(id string) (*screensv1.GetPageResponse, error) {
	list, err := readAdvice(v.ctx, v.s.db, `a.id::text = $1 AND a.country_id::text = ANY($2)`, id, idsOf(v.allowed))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	a := list[0]
	h := &screensv1.PageHeader{Eyebrow: "Recommendation", Title: conditionLabel(a.Condition), Description: a.Name + ", " + v.nameOf(a.Country), BackLabel: "Recommendations", BackHref: advicePage, Actions: v.adviceActions(a),
		Badges: []*screensv1.PageBadge{{Text: desk.Upper1(a.Priority) + " priority", Tone: priorityTones[a.Priority]}, {Text: adviceStates.Label(a.Status), Tone: "neutral"}}}
	evidence := []string{}
	for _, e := range a.Evidence {
		evidence = append(evidence, e[0], e[1])
	}
	about := regional.Table("About", "", []*screensv1.PageColumn{regional.Col("Record"), regional.Col("Country")}, []*screensv1.PageRow{regional.RowOf(regional.Link(a.Name, a.href(v)), regional.Cell(v.nameOf(a.Country)))})
	blocks := []*screensv1.PageBlock{panel("Problem", "", words(a.Problem), factItem(evidence...)), panel("What to do", "", words(a.Action), heading("Expected outcome"), words(a.Outcome)), about,
		factBlock("Who answers", a.Answers, "Found", dayWords(a.Made.In(zone)), "Period measured", dayWords(a.From)+" to "+dayWords(a.To), "Version of the conditions", a.Engine)}
	if a.Status != "open" {
		blocks = append(blocks, factBlock(adviceStates.Label(a.Status), regional.When(a.Settled), "By", a.By, "Note", a.Note))
	}
	follow, err := v.origin("advice", a.ID)
	if err != nil {
		return nil, err
	}
	return answer(h, append(blocks, follow)...), nil
}

// adviceNow are the most urgent recommendations, for the dashboard.
func (v *view) adviceNow() (*screensv1.PageBlock, error) {
	list, err := readAdvice(v.ctx, v.s.db, `a.fy = $1 AND a.country_id::text = ANY($2) AND a.status = 'open'`+byUrgency+` LIMIT 5`, v.fy, idsOf(v.countries))
	if err != nil || len(list) == 0 {
		return nil, err
	}
	b := v.adviceTable("What the figures suggest", "", list, false)
	b.GetTable().HeaderLink = &screensv1.PageLink{Text: "All recommendations", Href: v.at(advicePage)}
	return b, nil
}
