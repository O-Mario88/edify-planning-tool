package programlead

import (
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Coaching and staff development. The Regional Program Lead recommends and
// coaches; a person's own supervisor agrees to it, and HR's appraisal and
// professional development stay where they are.

const peoplePage = Root + "/people"

var peopleTabs = [][2]string{{"coaching", "Coaching"}, {"needs", "Staff development"}, {"competencies", "Competencies"}}

// competencies are what a region may start its framework from.
var competencies = [][2]string{{"Program knowledge", "Understanding approved Edify programs"}, {"Planning", "Preparing effective intervention plans"}, {"School support", "Supporting schools appropriately"}, {"SSA application", "Interpreting weaknesses and recommending activities"},
	{"Training facilitation", "Delivering effective training"}, {"Cluster leadership", "Supporting effective school networks"}, {"Monitoring", "Recording and interpreting implementation"}, {"Accountability", "Completing required operational records"},
	{"Coaching", "Supporting staff and school leaders"}, {"Data quality", "Maintaining reliable program information"}}

func peopleForms() []act {
	id := `([0-9a-f-]{36})`
	need, coach := "/people/needs/"+id, "/people/coaching/"+id
	return []act{
		{"/people/competencies/start", startCompetencies, saveCompetencies},
		{"/people/competencies/new", competencyForm, saveCompetency},
		{"/people/competencies/" + id + "/retire", retireForm, saveRetire},
		{"/people/needs/new", needForm, saveNeed},
		{need + "/agree", needStep("Agree", "You agree this development is needed. HR is told.", "supervisor", "", false, "recommended"), moveNeed("agreed")},
		{need + "/decline", needStep("Decline", "", "supervisor", "Why it is not needed", false, "recommended"), moveNeed("declined")},
		{need + "/schedule", scheduleNeed, moveNeed("scheduled")},
		{need + "/attended", needStep("Record attendance", "", "either", "", true, "scheduled"), moveNeed("attended")},
		{need + "/applied", needStep("Record how it is used", "", "either", "What the person now does differently, and how you know", false, "attended"), moveNeed("applied")},
		{need + "/improved", needStep("Confirm improvement", "", "lead", "What improved", false, "applied"), moveNeed("improved")},
		{need + "/more", needStep("More coaching needed", "", "lead", "What still has to improve", false, "applied"), moveNeed("more_coaching")},
		{"/people/coaching/new", coachingForm, saveCoaching},
		{coach + "/session", sessionForm, saveSession},
		{coach + "/next", nextForm, saveNext},
		{coach + "/finish", finishForm, saveFinish},
	}
}

func (c *call) region() (orgstructure.Region, error) {
	list := slices.DeleteFunc(slices.Clone(c.who.regionList()), func(r orgstructure.Region) bool { return !c.who.leadsRegion(r.ID) })
	if len(list) == 0 {
		return orgstructure.Region{}, closed()
	}
	return list[0], nil
}

// Competencies.

func startCompetencies(c *call) (*sheet, error) {
	r, err := c.region()
	if err != nil {
		return nil, err
	}
	list := []string{}
	for _, x := range competencies {
		list = append(list, x[0], x[1])
	}
	return &sheet{title: "Use the suggested competencies", submit: "Add competencies", about: r, above: []*desk.Item{desk.Line("You can add to them or retire any of them later."), desk.Facts(list...)}}, nil
}

func saveCompetencies(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(orgstructure.Region)
	for i, x := range competencies {
		if err := c.addCompetency(r.ID, x[0], x[1], i+1); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Competencies added."), c.Audit("program_lead.competencies_started", "Region", r.ID, nil)
}

func (c *call) addCompetency(region, label, focus string, place int) error {
	_, err := c.Exec(`INSERT INTO program_lead.competency (region_id, label, focus, place, created_by, created_at) VALUES ($1::uuid, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`, region, label, focus, place, c.Person.UserID, c.Now)
	return err
}

func competencyForm(c *call) (*sheet, error) {
	r, err := c.region()
	return &sheet{title: "New competency", submit: "Add competency", about: r, in: []in{{name: "label", label: "Competency", must: true, long: 80}, {name: "focus", label: "What it looks at", must: true}}}, err
}

func saveCompetency(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(orgstructure.Region)
	n, err := c.Exec(`INSERT INTO program_lead.competency (region_id, label, focus, place, created_by, created_at) SELECT $1::uuid, $2, $3, COALESCE(max(place), 0) + 1, $4, $5 FROM program_lead.competency WHERE region_id = $1::uuid ON CONFLICT DO NOTHING`, r.ID, c.text("label"), c.text("focus"), c.Person.UserID, c.Now)
	if err == nil && n == 0 {
		err = desk.Refuse("There is already a competency called %s.", c.text("label"))
	}
	if err != nil {
		return desk.Answer{}, err
	}
	return done("Competency added."), c.Audit("program_lead.competency_added", "Region", r.ID, map[string]any{"label": c.text("label")})
}

func retireForm(c *call) (*sheet, error) {
	r, err := c.region()
	if err != nil {
		return nil, err
	}
	var label string
	found, err := c.One(`SELECT label FROM program_lead.competency WHERE id::text = $1 AND region_id = $2::uuid AND retired_at IS NULL`, []any{c.Args[0], r.ID}, &label)
	if err == nil && !found {
		err = closed()
	}
	return &sheet{title: "Retire competency", sub: label, submit: "Retire competency", above: []*desk.Item{desk.Line("It can no longer be chosen. What was recorded under it stays.")}}, err
}

func saveRetire(c *call, _ *sheet) (desk.Answer, error) {
	_, err := c.Exec(`UPDATE program_lead.competency SET retired_at = $2 WHERE id::text = $1`, c.Args[0], c.Now)
	return done("Competency retired."), err
}

const activeCompetencies = `SELECT id::text, label FROM program_lead.competency WHERE region_id = $1::uuid AND retired_at IS NULL ORDER BY place, label`

func (c *call) competencyChoices(region string) (desk.Choices, error) {
	list, err := pairs(c, c.Q, "reading the competencies", activeCompetencies, region)
	if err == nil && len(list) == 0 {
		err = desk.Refuse("Set up the competencies first, under Coaching and Development.")
	}
	return list, err
}

// Staff development.

type need struct {
	ID, Region, Country, Staff, StaffName, Role, Competency, Gap, Proposed, Observation string
	Status, Supervisor, SupervisorName, Answer                                          string
	Scheduled, Attended                                                                 *time.Time
	Request, Applied, Outcome                                                           string
	Created                                                                             time.Time
	Author                                                                              string
}

const needSQL = `SELECT n.id::text, n.region_id::text, n.country_id::text, n.staff_user_id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), k.label, n.gap, n.proposed, COALESCE(n.observation_id::text, ''), n.status, COALESCE(n.supervisor_id, ''), COALESCE(s.name, ''), n.answer,
 n.scheduled_on, n.attended_on, COALESCE(n.request_id, ''), n.applied, n.outcome, n.created_at, COALESCE(a.name, '') FROM program_lead.need n JOIN program_lead.competency k ON k.id = n.competency_id LEFT JOIN "user" u ON u.id = n.staff_user_id LEFT JOIN "user" s ON s.id = n.supervisor_id LEFT JOIN "user" a ON a.id = n.created_by WHERE `

var needStates = desk.Choices{{"recommended", "Waiting for the supervisor"}, {"agreed", "Agreed"}, {"declined", "Declined"}, {"scheduled", "Scheduled"}, {"attended", "Attended"}, {"applied", "In use"}, {"improved", "Improved"}, {"more_coaching", "More coaching needed"}}

func needTone(s string) string {
	return map[string]string{"recommended": "warning", "agreed": "info", "scheduled": "info", "attended": "info", "applied": "info", "improved": "success", "more_coaching": "warning", "declined": "neutral"}[s]
}

func readNeeds(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]need, error) {
	return collect[need](ctx, q, "reading the development needs", needSQL+where, args...)
}

// staffOf are the country leaders and program staff a region develops, by
// account.
func (r *reader) staffOf(ctx ctxt, places []place) (desk.Choices, map[string]person, error) {
	out, who := desk.Choices{}, map[string]person{}
	for _, p := range places {
		list, err := r.people(ctx, p.ID, roleCD, roleACD, roleLead, roleCCEO)
		if err != nil {
			return nil, nil, err
		}
		for _, x := range list {
			if x.User != r.p.UserID {
				who[x.User] = person{x.User, x.Name, p.ID, x.Role}
				out = append(out, [2]string{x.User, x.Name + " (" + roleWords(x.Role) + ", " + p.Name + ")"})
			}
		}
	}
	return out, who, nil
}

func roleWords(role string) string {
	switch role {
	case roleCD:
		return "Country Director"
	case roleACD:
		return "Associate Country Director"
	}
	return role
}

type needing struct {
	region      orgstructure.Region
	who         map[string]person
	observation string
}

func needForm(c *call) (*sheet, error) {
	r, err := c.region()
	if err != nil {
		return nil, err
	}
	n := needing{region: r}
	places := c.who.places(c.who.leads)
	staff, who, err := c.who.staffOf(c, places)
	if err != nil {
		return nil, err
	}
	n.who = who
	list, err := c.competencyChoices(r.ID)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Recommend development", submit: "Send to the supervisor", about: &n}
	value, gap := c.Query.Get("staff"), ""
	if id := c.Query.Get("observation"); id != "" {
		var country string
		if found, err := c.One(`SELECT id::text, country_id::text, COALESCE(staff_user_id, ''), gaps FROM program_lead.observation WHERE id::text = $1`, []any{id}, &n.observation, &country, &value, &gap); err != nil {
			return nil, err
		} else if !found || !c.who.leads(country) {
			return nil, closed()
		}
	}
	f.in = []in{{name: "staff", label: "Who", kind: "select", must: true, pick: staff, value: value, blank: "Choose a person"}, {name: "competency", label: "Competency", kind: "select", must: true, pick: list, blank: "Choose a competency"},
		{name: "gap", label: "What was seen", kind: "textarea", must: true, value: gap, help: "The person's supervisor and HR read this. Keep to the work."}, {name: "proposed", label: "What you propose", kind: "textarea", must: true, place: "A course, a training, coaching or a joint visit"}}
	return f, nil
}

// supervisorOf is who a person reports to in their own country: a CCEO to
// their Program Lead, a Program Lead to the Country Director, and a Country
// Director or Associate Country Director to the Regional Vice President.
func (c *call) supervisorOf(x person, at place) (string, error) {
	switch x.Role {
	case roleCD, roleACD:
		vp, _ := c.who.Structure.VicePresident(at.Region.ID)
		return vp.UserID, nil
	case roleCCEO:
		var id string
		found, err := c.One(`SELECT u.id FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisee_id JOIN staff_profile l ON l.id = a.supervisor_id AND l.deleted_at IS NULL JOIN "user" u ON u.id = l.user_id AND u.is_active WHERE sp.user_id = $1 ORDER BY a.id LIMIT 1`, []any{x.User}, &id)
		if err != nil || found {
			return id, err
		}
	}
	for _, a := range c.who.holdersOf(at.Region.ID, at.ID, orgstructure.CD) {
		return a.UserID, nil
	}
	return "", nil
}

func saveNeed(c *call, f *sheet) (desk.Answer, error) {
	n, none := f.about.(*needing), desk.Answer{}
	x := n.who[c.text("staff")]
	at, _ := c.who.placeOf(x.Staff)
	boss, err := c.supervisorOf(x, at)
	if err != nil {
		return none, err
	}
	if boss == "" {
		return none, desk.Refuse("%s has no supervisor on record to agree to this.", x.Name)
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.need (region_id, country_id, staff_user_id, competency_id, gap, proposed, observation_id, supervisor_id, created_by, created_at) VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, NULLIF($7, '')::uuid, $8, $9, $10) RETURNING id::text`,
		[]any{at.Region.ID, at.ID, x.User, c.text("competency"), c.text("gap"), c.text("proposed"), n.observation, boss, c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	// Human Resources is told what is proposed, not what was seen.
	tell, err := c.who.personnel(c, at)
	if err != nil {
		return none, err
	}
	c.says("need", id, "Development recommended for "+x.Name, c.text("proposed"), "normal", append(tell, boss)...)
	return done("Sent to the supervisor.", peoplePage+"?tab=needs"), c.Audit("program_lead.development_recommended", "ProgramNeed", id, map[string]any{"staff": x.User, "country": at.Name})
}

// need is the need a form is about.
func (c *call) need(part string, from ...string) (need, error) {
	list, err := readNeeds(c, c.Q, `n.id::text = $1`+c.lock("n"), c.Args[0])
	if err != nil {
		return need{}, err
	}
	if len(list) == 0 || !slices.Contains(from, list[0].Status) {
		return need{}, closed()
	}
	n := list[0]
	boss, lead := n.Supervisor == c.Person.UserID, c.who.leads(n.Country)
	if part == "supervisor" && !boss || part == "lead" && !lead || !boss && !lead {
		return need{}, closed()
	}
	return n, nil
}

func (n need) facts() *desk.Item {
	return desk.Facts("Who", n.StaffName, "Competency", n.Competency, "What was seen", n.Gap, "What is proposed", n.Proposed)
}

func needStep(title, line, part, note string, day bool, from ...string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		n, err := c.need(part, from...)
		if err != nil {
			return nil, err
		}
		f := &sheet{title: title, sub: n.StaffName, submit: title, about: n, above: []*desk.Item{n.facts()}}
		if line != "" {
			f.above = append(f.above, desk.Line(line))
		}
		if note != "" {
			f.in = append(f.in, in{name: "note", label: note, kind: "textarea", must: true})
		}
		if day {
			f.in = append(f.in, in{name: "on", label: "Day attended", kind: "date", must: true, past: true, value: iso(n.Scheduled)})
		}
		return f, nil
	}
}

// scheduleNeed gives it a day, and names the professional development
// request that pays for it when there is one.
func scheduleNeed(c *call) (*sheet, error) {
	n, err := c.need("either", "agreed")
	if err != nil {
		return nil, err
	}
	requests, err := pairs(c, c.Q, "reading their professional development", `SELECT r.id, r.course_name || ' (' || replace(r.status, '_', ' ') || ')' FROM pd_request r JOIN staff_profile sp ON sp.id = r.staff_id WHERE sp.user_id = $1 AND r.status NOT IN ('rejected', 'cancelled', 'draft') ORDER BY r.created_at DESC, r.id LIMIT 30`, n.Staff)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Schedule", sub: n.StaffName, submit: "Schedule", about: n, above: []*desk.Item{n.facts()}, in: []in{{name: "on", label: "Day", kind: "date", must: true, ahead: true}}}
	if len(requests) > 0 {
		f.in = append(f.in, in{name: "request", label: "Professional development request", kind: "select", pick: requests, blank: "None", help: "When the course is one they asked for under Professional Development."})
	}
	return f, nil
}

func moveNeed(to string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		n, none := f.about.(need), desk.Answer{}
		sql, args := "", []any{n.ID, to}
		put := func(column string, v any) {
			args = append(args, v)
			sql += ", " + column + " = $" + whole(len(args))
		}
		switch to {
		case "agreed", "declined":
			put("agreed_by", c.Person.UserID)
			put("agreed_at", c.Now)
			put("answer", c.text("note"))
		case "scheduled":
			put("scheduled_on", *c.day("on"))
			if v := c.text("request"); v != "" {
				put("request_id", v)
			}
		case "attended":
			put("attended_on", *c.day("on"))
		case "applied":
			put("applied", c.text("note"))
		case "improved", "more_coaching":
			put("outcome", c.text("note"))
			put("closed_at", c.Now)
		}
		if _, err := c.Exec(`UPDATE program_lead.need SET status = $2`+sql+` WHERE id::text = $1`, args...); err != nil {
			return none, err
		}
		tell := usersOf(c.who.holdersOf(n.Region, "", orgstructure.RPL))
		if to == "scheduled" || to == "agreed" {
			tell = append(tell, n.Staff)
		}
		if to == "agreed" {
			at, _ := c.who.placeOf(n.Country)
			hr, err := c.who.personnel(c, at)
			if err != nil {
				return none, err
			}
			tell = append(tell, hr...)
		}
		if to == "applied" || to == "attended" || to == "more_coaching" {
			tell = append(tell, n.Supervisor)
		}
		slices.Sort(tell)
		c.says("need", n.ID, "Development of "+n.StaffName+": "+lower1(needStates.Label(to)), n.Competency+". "+n.Proposed, "normal", slices.Compact(tell)...)
		return done("Saved."), c.Audit("program_lead.development_"+to, "ProgramNeed", n.ID, map[string]any{"staff": n.Staff})
	}
}

// Coaching.

var coachingKinds = desk.Choices{{"individual", "One person"}, {"group", "A group"}, {"country", "A country's team"}, {"region", "Across countries"}, {"peer", "Peers learning from each other"}}
var approaches = desk.Choices{{"one_to_one", "One to one"}, {"joint_visit", "Joint school visit"}, {"demonstration", "Demonstration"}, {"observation", "Observation and feedback"}, {"online", "Online"}, {"workshop", "Workshop"}}

// Coaching follows the reporting line (the owner, 2026-12-28): the Regional
// Vice President coaches Country Directors and Associate Country Directors,
// the Regional Program Lead coaches Program Leads, and a Program Lead coaches
// their CCEOs on Team Coaching.

// heads is whether they are the region's Regional Vice President, or stand in
// for them.
func (r *reader) heads(region string) bool {
	v, ok := r.Structure.VicePresident(region)
	return ok && !r.p.InActingAppointment && r.p.UserID != "" && v.UserID == r.p.UserID
}

// coaches is whether they coach somebody of a role in a region.
func (r *reader) coaches(region, role string) bool {
	switch role {
	case roleCD, roleACD:
		return r.heads(region)
	case roleLead:
		return r.leadsRegion(region)
	}
	return false
}

// coachable are the people of a region that the reader coaches.
func (r *reader) coachable(ctx ctxt, region string) (desk.Choices, map[string]person, error) {
	staff, who, err := r.staffOf(ctx, r.places(func(country string) bool { at, _ := r.placeOf(country); return at.Region.ID == region }))
	return slices.DeleteFunc(staff, func(x [2]string) bool { return !r.coaches(region, who[x[0]].Role) }), who, err
}

// coachingRegion is the region somebody starts coaching in.
func (c *call) coachingRegion() (orgstructure.Region, error) {
	for _, r := range c.who.regionList() {
		if c.who.leadsRegion(r.ID) || c.who.heads(r.ID) {
			return r, nil
		}
	}
	return orgstructure.Region{}, closed()
}

// coachOf is who coaches a role, in words.
func coachOf(role string) string {
	switch role {
	case roleCCEO:
		return "their own Program Lead"
	case roleLead:
		return "the Regional Program Lead"
	}
	return "the Regional Vice President"
}

func coachingForm(c *call) (*sheet, error) {
	r, err := c.coachingRegion()
	if err != nil {
		return nil, err
	}
	staff, who, err := c.who.coachable(c, r.ID)
	if err != nil {
		return nil, err
	}
	// The competencies are those of program staff: a Country Director's
	// coaching may name one, and does not wait for them to be set up.
	programs := c.who.leadsRegion(r.ID)
	list, err := pairs(c, c.Q, "reading the competencies", activeCompetencies, r.ID)
	if programs {
		list, err = c.competencyChoices(r.ID)
	}
	if err != nil {
		return nil, err
	}
	n, gap, ticked := needing{region: r, who: who}, "", c.Query.Get("staff")
	if _, account := who[ticked]; ticked != "" && !account {
		// The regional pages know staff by their staff record.
		if _, err := c.One(`SELECT COALESCE(user_id, '') FROM staff_profile WHERE id = $1 AND deleted_at IS NULL`, []any{ticked}, &ticked); err != nil {
			return nil, err
		}
	}
	if id := c.Query.Get("need"); id != "" {
		x, err := readNeeds(c, c.Q, `n.id::text = $1`, id)
		if err != nil {
			return nil, err
		}
		if len(x) == 0 || x[0].Region != r.ID {
			return nil, closed()
		}
		n.observation, gap, ticked = x[0].ID, x[0].Gap, x[0].Staff
	}
	if x := who[ticked]; x.Role != "" && !c.who.coaches(r.ID, x.Role) {
		return nil, desk.Refuse("%s is coached by %s.", x.Name, coachOf(x.Role))
	}
	note := "CCEOs are coached by their own Program Lead, and Country Directors by the Regional Vice President."
	if !programs {
		note = "Program Leads are coached by the Regional Program Lead."
	}
	return &sheet{title: "Start coaching", submit: "Start coaching", about: &n, in: []in{{name: "kind", label: "Kind", kind: "select", must: true, pick: coachingKinds, value: "individual"}, {name: "people", label: "Who is coached", kind: "checklist", must: true, pick: staff, value: ticked, help: note},
		{name: "competency", label: "Development area", kind: "select", must: programs, pick: list, blank: "Choose a competency"}, {name: "objective", label: "What they will be able to do", kind: "textarea", must: true}, {name: "gap", label: "Where they are now", kind: "textarea", value: gap},
		{name: "next_on", label: "First session", kind: "date", must: true, ahead: true, value: inDays(7, c.Today())}, {name: "review_on", label: "Review progress on", kind: "date", ahead: true, value: inDays(90, c.Today())}}}, nil
}

func saveCoaching(c *call, f *sheet) (desk.Answer, error) {
	n, none := f.about.(*needing), desk.Answer{}
	people := c.Values.List("people")
	kind := c.text("kind")
	if kind == "individual" && len(people) != 1 {
		return none, desk.Refuse("Choose one person, or another kind of coaching.")
	}
	if kind != "individual" && len(people) < 2 {
		return none, desk.Refuse("Choose at least two people, or coaching of one person.")
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.coaching (region_id, kind, title, objective, gap, competency_id, need_id, next_on, review_on, coach_id, created_at) VALUES ($1::uuid, $2, $3, $4, $5, NULLIF($6, '')::uuid, NULLIF($7, '')::uuid, $8, $9, $10, $11) RETURNING id::text`,
		[]any{n.region.ID, kind, "", c.text("objective"), c.text("gap"), c.text("competency"), n.observation, c.day("next_on"), c.day("review_on"), c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	for _, u := range people {
		if _, err := c.Exec(`INSERT INTO program_lead.coaching_person (coaching_id, user_id, country_id) VALUES ($1::uuid, $2, $3::uuid)`, id, u, n.who[u].Staff); err != nil {
			return none, err
		}
	}
	c.says("coaching", id, "Coaching with "+c.Person.Name, c.text("objective")+" First session "+dayWords(*c.day("next_on"))+".", "normal", people...)
	return done("Coaching started.", peoplePage+"/"+id), c.Audit("program_lead.coaching_started", "ProgramCoaching", id, map[string]any{"people": len(people)})
}

type coaching struct {
	ID, Region, Kind, Objective, Gap, Area, Status string
	Next, Review, Last                             *time.Time
	Outcome, Coach, CoachName                      string
	Sessions                                       int
	People                                         []coached
}

type coached struct{ Coaching, User, Name, Role, Country string }

const coachingSQL = `SELECT g.id::text, g.region_id::text, g.kind, g.objective, g.gap, COALESCE(k.label, ''), g.status, g.next_on, g.review_on, (SELECT max(s.held_on) FROM program_lead.coaching_session s WHERE s.coaching_id = g.id), g.outcome, g.coach_id, COALESCE(u.name, ''),
 (SELECT count(*)::int FROM program_lead.coaching_session s WHERE s.coaching_id = g.id) FROM program_lead.coaching g LEFT JOIN program_lead.competency k ON k.id = g.competency_id LEFT JOIN "user" u ON u.id = g.coach_id WHERE `

func readCoaching(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]coaching, error) {
	type row struct {
		ID, Region, Kind, Objective, Gap, Area, Status string
		Next, Review, Last                             *time.Time
		Outcome, Coach, CoachName                      string
		Sessions                                       int
	}
	rows, err := collect[row](ctx, q, "reading the coaching", coachingSQL+where, args...)
	if err != nil {
		return nil, err
	}
	out, at, ids := []coaching{}, map[string]int{}, []string{}
	for i, x := range rows {
		out = append(out, coaching{x.ID, x.Region, x.Kind, x.Objective, x.Gap, x.Area, x.Status, x.Next, x.Review, x.Last, x.Outcome, x.Coach, x.CoachName, x.Sessions, nil})
		at[x.ID], ids = i, append(ids, x.ID)
	}
	people, err := collect[coached](ctx, q, "reading who is coached", `SELECT p.coaching_id::text, p.user_id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), p.country_id::text FROM program_lead.coaching_person p LEFT JOIN "user" u ON u.id = p.user_id WHERE p.coaching_id::text = ANY($1) ORDER BY 3, 2`, ids)
	for _, p := range people {
		g := &out[at[p.Coaching]]
		g.People = append(g.People, p)
	}
	return out, err
}

// inside is whether the reader is the coach or one of the people coached:
// only they read the notes of a session.
func (g coaching) inside(user string) bool {
	return g.Coach == user || slices.ContainsFunc(g.People, func(p coached) bool { return p.User == user })
}

// ofLeaders is whether a Country Director or Associate Country Director is
// among those coached. It stays between them and whoever they report to.
func (r *reader) ofLeaders(g coaching) bool {
	return slices.ContainsFunc(g.People, func(p coached) bool {
		return p.Role == roleCD || p.Role == roleACD || slices.ContainsFunc(r.Structure.Appointments, func(a orgstructure.Appointment) bool {
			return a.UserID == p.User && (a.Position.Key == orgstructure.CD || a.Position.Key == orgstructure.ACD)
		})
	})
}

// steers is whether somebody may set the next session of a coaching that is
// not theirs, or finish it, as when its coach has left.
func (r *reader) steers(g coaching) bool {
	if r.ofLeaders(g) {
		return r.heads(g.Region)
	}
	return r.leadsRegion(g.Region)
}

func (c *call) coaching() (coaching, error) {
	list, err := readCoaching(c, c.Q, `g.id::text = $1 AND g.status = 'active'`+c.lock("g"), c.Args[0])
	if err != nil {
		return coaching{}, err
	}
	if len(list) == 0 || list[0].Coach != c.Person.UserID && !c.who.steers(list[0]) {
		return coaching{}, closed()
	}
	return list[0], nil
}

func sessionForm(c *call) (*sheet, error) {
	g, err := c.coaching()
	if err != nil {
		return nil, err
	}
	if g.Coach != c.Person.UserID {
		return nil, closed()
	}
	return &sheet{title: "Record a session", sub: g.names(), submit: "Save session", about: g, in: []in{{name: "held_on", label: "Day", kind: "date", must: true, past: true, value: c.Today().Format(time.DateOnly)}, {name: "approach", label: "How", kind: "select", must: true, pick: approaches, value: "one_to_one"},
		{name: "actions", label: "Actions agreed", kind: "textarea", must: true}, {name: "responsible", label: "Who does them"}, {name: "resources", label: "Resources shared", kind: "textarea"}, {name: "progress", label: "Progress since last time", kind: "textarea", help: "Leaders of the country may read this."},
		{name: "private", label: "Private note", kind: "textarea", help: "Only you and the people coached can read this."}, {name: "next_on", label: "Next session", kind: "date", ahead: true}, {name: "attachment", label: "Document", kind: "file"}}}, nil
}

func (g coaching) names() string {
	out := []string{}
	for _, p := range g.People {
		out = append(out, p.Name)
	}
	if len(out) > 3 {
		return strings.Join(out[:3], ", ") + " and " + whole(len(out)-3) + " more"
	}
	return strings.Join(out, ", ")
}

func (g coaching) users() []string {
	out := []string{}
	for _, p := range g.People {
		out = append(out, p.User)
	}
	return out
}

func saveSession(c *call, f *sheet) (desk.Answer, error) {
	g, none := f.about.(coaching), desk.Answer{}
	if _, err := c.Exec(`INSERT INTO program_lead.coaching_session (coaching_id, held_on, approach, actions, resources, responsible, progress, private, created_by, created_at) VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		g.ID, *c.day("held_on"), c.text("approach"), c.text("actions"), c.text("resources"), c.text("responsible"), c.text("progress"), c.text("private"), c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE program_lead.coaching SET next_on = $2, reminded_on = NULL WHERE id::text = $1`, g.ID, c.day("next_on")); err != nil {
		return none, err
	}
	if err := c.keepFile("coaching", g.ID, "attachment"); err != nil {
		return none, err
	}
	body := c.text("actions")
	if d := c.day("next_on"); d != nil {
		body += " Next session " + dayWords(*d) + "."
	}
	c.says("coaching", g.ID, "Coaching session recorded", body, "normal", g.users()...)
	return done("Session saved.", peoplePage+"/"+g.ID), c.Audit("program_lead.coaching_session", "ProgramCoaching", g.ID, nil)
}

func nextForm(c *call) (*sheet, error) {
	g, err := c.coaching()
	return &sheet{title: "Set the next session", sub: g.names(), submit: "Set day", about: g, in: []in{{name: "next_on", label: "Day", kind: "date", must: true, ahead: true, value: iso(g.Next)}}}, err
}

func saveNext(c *call, f *sheet) (desk.Answer, error) {
	g := f.about.(coaching)
	if err := c.OpenDay(*c.day("next_on")); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE program_lead.coaching SET next_on = $2, reminded_on = NULL WHERE id::text = $1`, g.ID, c.day("next_on")); err != nil {
		return desk.Answer{}, err
	}
	c.says("coaching", g.ID, "Coaching session on "+dayWords(*c.day("next_on")), g.Objective, "normal", g.users()...)
	return done("Day set."), nil
}

func finishForm(c *call) (*sheet, error) {
	g, err := c.coaching()
	return &sheet{title: "Finish coaching", sub: g.names(), submit: "Finish coaching", about: g, in: []in{{name: "result", label: "How it ended", kind: "select", must: true, pick: desk.Choices{{"achieved", "The objective was reached"}, {"stopped", "It stopped before that"}}, blank: "Choose one"},
		{name: "outcome", label: "What came of it", kind: "textarea", must: true, help: "Leaders of the country may read this."}}}, err
}

func saveFinish(c *call, f *sheet) (desk.Answer, error) {
	g := f.about.(coaching)
	if _, err := c.Exec(`UPDATE program_lead.coaching SET status = $2, outcome = $3, closed_at = $4, next_on = NULL WHERE id::text = $1`, g.ID, c.text("result"), c.text("outcome"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	c.says("coaching", g.ID, "Coaching finished", c.text("outcome"), "normal", g.users()...)
	return done("Coaching finished.", peoplePage+"/"+g.ID), c.Audit("program_lead.coaching_"+c.text("result"), "ProgramCoaching", g.ID, nil)
}

// The page.

func (v *view) peoples(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.coached(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Coaching and Development", "Who is being coached, what each person needs next, and what it changed. HR's appraisal and professional development stay where they are.")
	switch v.tab {
	case "needs":
		return v.needs(h)
	case "competencies":
		return v.framework(h)
	}
	watching := idsOf(slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.reviewsWork(p.ID) }))
	list, err := readCoaching(v.ctx, v.s.db, `g.coach_id = $1 OR EXISTS (SELECT 1 FROM program_lead.coaching_person p WHERE p.coaching_id = g.id AND (p.user_id = $1 OR p.country_id::text = ANY($2))) ORDER BY g.status <> 'active', g.next_on NULLS LAST, g.id`, v.p.UserID, watching)
	if err != nil {
		return nil, err
	}
	var ready bool // whether coaching has competencies to choose from
	if v.may(v.leads) {
		if err := v.s.db.QueryRow(v.ctx, `SELECT EXISTS (SELECT 1 FROM program_lead.competency WHERE region_id::text = ANY($1) AND retired_at IS NULL)`, regionIDs(v.regionsOf())).Scan(&ready); err != nil {
			return nil, fail("reading the competencies", err)
		}
		if ready {
			h.Actions = append(h.Actions, desk.Button("Start coaching", peoplePage+"/coaching/new", true))
		} else {
			h.Actions = append(h.Actions, desk.Button("Set up competencies", peoplePage+"?tab=competencies", true))
		}
	}
	if slices.ContainsFunc(v.regionList(), func(r orgstructure.Region) bool { return v.heads(r.ID) }) {
		h.Actions = append(h.Actions, desk.Button("Start coaching", peoplePage+"/coaching/new", true))
	}
	// A leader's coaching is no news to the rest of the region.
	list = slices.DeleteFunc(list, func(g coaching) bool { return !v.hearsOf(g) })
	rows, active, late := []*screensv1.PageRow{}, 0, 0
	for _, g := range list {
		state := regional.Badge("Active", "success")
		switch {
		case g.Status == "achieved":
			state = regional.Badge("Objective reached", "success")
		case g.Status == "stopped":
			state = regional.Badge("Stopped", "neutral")
		case g.Next == nil:
			state = regional.Badge("No next session", "warning")
			active++
		case g.Next.Before(v.today):
			state = regional.Badge("Session overdue", "danger")
			active++
			late++
		default:
			active++
		}
		countries, roles := []string{}, []string{}
		for _, p := range g.People {
			if n := v.nameOf(p.Country); !slices.Contains(countries, n) {
				countries = append(countries, n)
			}
			if n := roleWords(p.Role); !slices.Contains(roles, n) {
				roles = append(roles, n)
			}
		}
		row := regional.RowOf(regional.Link(g.names(), peoplePage+"/"+g.ID), regional.Cell(strings.Join(countries, ", ")), regional.Cell(strings.Join(roles, ", ")), regional.Cell(g.Area), regional.Cell(regional.When(g.Last)), regional.Cell(regional.When(g.Next)), state)
		if g.Coach == v.p.UserID && g.Status == "active" {
			desk.Act(row, desk.Button("Record session", peoplePage+"/coaching/"+g.ID+"/session", false))
		}
		rows = append(rows, row)
	}
	strip := regional.Strip("", regional.MetricOf("Active", regional.Count(active), "People and groups being coached", ""), regional.MetricOf("Overdue", regional.Count(late), "The next session's day has passed", ""), regional.MetricOf("Objectives reached", regional.Count(len(slices.DeleteFunc(slices.Clone(list), func(g coaching) bool { return g.Status != "achieved" }))), "", ""))
	teams, err := v.teamCoaching(ready)
	if err != nil {
		return nil, err
	}
	blocks := []*screensv1.PageBlock{v.filters(), strip, regional.Paged("Coaching", "Nobody is being coached yet.", []*screensv1.PageColumn{regional.Col("Staff"), regional.Col("Country"), regional.Col("Role"), regional.Col("Development area"), regional.Col("Last session"), regional.Col("Next session"), regional.Col("Status")}, rows, v.query, "coaching_page")}
	blocks = append(append(blocks, teams...), v.related(&screensv1.PageLink{Text: "Engagement Log", Href: "/cce-leadership/engagements"})...)
	return answer(h, blocks...), nil
}

// coachedLately is how many days back a CCEO's last coaching counts.
const coachedLately = 90

// teamCoaching is how each Program Lead coaches their CCEOs, in numbers: what
// was said stays on Team Coaching.
func (v *view) teamCoaching(ready bool) ([]*screensv1.PageBlock, error) {
	places := v.places(v.reviewsWork)
	if len(places) == 0 {
		return nil, nil
	}
	type lead struct {
		User, Name, Country string
		Team, Lately, Held  int
		Last                *time.Time
	}
	list, err := collect[lead](v.ctx, v.s.db, "reading how CCEOs are coached", `SELECT u.id, COALESCE(u.name, ''), al.country_id::text, count(DISTINCT m.id)::int, count(DISTINCT m.id) FILTER (WHERE g.held_on > $2::date - $3::int)::int, count(DISTINCT g.id) FILTER (WHERE g.held_on > $2::date - $3::int)::int, max(g.held_on)
 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL AND u.active_role = $4 JOIN country_registry.country_alias al ON al.alias = sp.country
 LEFT JOIN staff_supervisor_assignment a ON a.supervisor_id = sp.id LEFT JOIN staff_profile m ON m.id = a.supervisee_id AND m.deleted_at IS NULL AND EXISTS (SELECT 1 FROM "user" c WHERE c.id = m.user_id AND c.is_active AND c.deleted_at IS NULL AND c.active_role = $5)
 LEFT JOIN cce_cceo_coaching g ON g.cceo_staff_id = m.id AND g.author_id = u.id AND g.held_on <= $2::date
 WHERE sp.deleted_at IS NULL AND al.country_id::text = ANY($1) GROUP BY u.id, u.name, al.country_id ORDER BY max(g.held_on) NULLS FIRST, u.name, u.id`, idsOf(places), v.today, coachedLately, roleLead, roleCCEO)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		row := regional.RowOf(regional.Cell(x.Name), regional.Cell(v.nameOf(x.Country)), num(x.Team), num(x.Lately), num(x.Held), regional.Cell(regional.When(x.Last)))
		if ready && v.leads(x.Country) {
			desk.Act(row, desk.Menu("Coach this Program Lead", peoplePage+"/coaching/new?staff="+url.QueryEscape(x.User)))
		}
		rows = append(rows, row)
	}
	t := regional.Table("How Program Leads coach their CCEOs", "No Program Lead works in these countries yet.", []*screensv1.PageColumn{regional.Col("Program Lead"), regional.Col("Country"), regional.Num("CCEOs"), regional.Num("CCEOs coached"), regional.Num("Sessions"), regional.Col("Last coached")}, rows)
	t.GetTable().Footnote = "CCEOs coached and sessions are those of the last " + whole(coachedLately) + " days. What was said stays between the Program Lead and the CCEO."
	return []*screensv1.PageBlock{t}, nil
}

// hearsOf is whether somebody may see that a coaching exists and how it goes.
func (r *reader) hearsOf(g coaching) bool {
	return g.inside(r.p.UserID) || r.steers(g) || !r.ofLeaders(g) && slices.ContainsFunc(g.People, func(p coached) bool { return r.reviewsWork(p.Country) })
}

func (v *view) needs(h *screensv1.PageHeader) (*screensv1.GetPageResponse, error) {
	// The region, the Country Director and Human Resources see a country's;
	// others their own and those they supervise.
	watching := idsOf(slices.DeleteFunc(slices.Clone(v.countries), func(p place) bool { return !v.leads(p.ID) && !v.directs(p.ID) && !v.employs(p.ID) }))
	list, err := readNeeds(v.ctx, v.s.db, `(n.staff_user_id = $1 AND n.status <> 'recommended') OR n.supervisor_id = $1 OR n.country_id::text = ANY($2) ORDER BY n.closed_at IS NOT NULL, n.created_at DESC, n.id`, v.p.UserID, watching)
	if err != nil {
		return nil, err
	}
	leads := v.may(v.leads)
	if leads {
		h.Actions = append(h.Actions, desk.Button("Recommend development", peoplePage+"/needs/new", true))
	}
	rows := []*screensv1.PageRow{}
	for _, n := range list {
		row := regional.RowOf(regional.Cell(n.StaffName), regional.Cell(v.nameOf(n.Country)), regional.Cell(roleWords(n.Role)), regional.Cell(n.Competency), regional.Cell(n.Proposed), regional.Cell(n.SupervisorName), regional.Badge(needStates.Label(n.Status), needTone(n.Status)))
		seen := n.Gap
		if n.Staff != v.p.UserID && n.Supervisor != v.p.UserID && !v.leads(n.Country) && !v.directs(n.Country) {
			seen = "Read by the supervisor only"
		}
		row.Details = factsOf("What was seen", seen, "Recommended by", n.Author+", "+dayWords(n.Created.In(zone)), "Supervisor's answer", n.Answer, "Day", regional.When(n.Scheduled), "Attended", regional.When(n.Attended), "How it is used", n.Applied, "Outcome", n.Outcome).Facts
		boss, lead := n.Supervisor == v.p.UserID, v.leads(n.Country)
		at := peoplePage + "/needs/" + n.ID
		do := func(on bool, label, action string) {
			if on {
				desk.Act(row, desk.Button(label, at+"/"+action, false))
			}
		}
		do(boss && n.Status == "recommended", "Agree", "agree")
		do(boss && n.Status == "recommended", "Decline", "decline")
		do((boss || lead) && n.Status == "agreed", "Schedule", "schedule")
		do((boss || lead) && n.Status == "scheduled", "Record attendance", "attended")
		do((boss || lead) && n.Status == "attended", "Record use", "applied")
		do(lead && n.Status == "applied", "Improved", "improved")
		do(lead && n.Status == "applied", "More coaching", "more")
		if n.Status == "agreed" || n.Status == "more_coaching" {
			switch {
			case v.coaches(n.Region, n.Role):
				desk.Act(row, desk.Menu("Start coaching", peoplePage+"/coaching/new?need="+n.ID))
			case n.Role == roleCCEO && boss && v.p.ActiveRole == roleLead:
				desk.Act(row, desk.Menu("Log coaching", "/team/coaching/new?cceo="+url.QueryEscape(n.Staff)))
			}
		}
		rows = append(rows, row)
	}
	return answer(h, v.filters(), regional.Paged("Staff development", "Nothing recommended yet.", []*screensv1.PageColumn{regional.Col("Staff"), regional.Col("Country"), regional.Col("Role"), regional.Col("Competency"), regional.Col("Proposed"), regional.Col("Supervisor"), regional.Col("Status")}, rows, v.query, "needs_page")), nil
}

func (v *view) framework(h *screensv1.PageHeader) (*screensv1.GetPageResponse, error) {
	type one struct {
		ID, Label, Focus        string
		Open, Improved, Coached int
	}
	list, err := collect[one](v.ctx, v.s.db, "reading the competencies", `SELECT k.id::text, k.label, k.focus, (SELECT count(*)::int FROM program_lead.need n WHERE n.competency_id = k.id AND n.closed_at IS NULL AND n.status <> 'declined' AND n.country_id::text = ANY($2)), (SELECT count(*)::int FROM program_lead.need n WHERE n.competency_id = k.id AND n.status = 'improved' AND n.country_id::text = ANY($2)),
 (SELECT count(DISTINCT p.user_id)::int FROM program_lead.coaching g JOIN program_lead.coaching_person p ON p.coaching_id = g.id WHERE g.competency_id = k.id AND p.country_id::text = ANY($2)) FROM program_lead.competency k WHERE k.region_id::text = ANY($1) AND k.retired_at IS NULL ORDER BY k.place, k.label`, regionIDs(v.regionsOf()), idsOf(v.countries))
	if err != nil {
		return nil, err
	}
	leads := v.may(v.leads)
	if leads {
		h.Actions = append(h.Actions, desk.Button("Add competency", peoplePage+"/competencies/new", len(list) > 0))
		if len(list) == 0 {
			h.Actions = append(h.Actions, desk.Button("Use the suggested ten", peoplePage+"/competencies/start", true))
		}
	}
	rows := []*screensv1.PageRow{}
	for _, k := range list {
		row := regional.RowOf(regional.Cell(k.Label), regional.Cell(k.Focus), num(k.Open), num(k.Improved), num(k.Coached))
		if leads {
			desk.Act(row, desk.Menu("Retire", peoplePage+"/competencies/"+k.ID+"/retire"))
		}
		rows = append(rows, row)
	}
	return answer(h, regional.Table("Competencies", "No competency set up yet.", []*screensv1.PageColumn{regional.Col("Competency"), regional.Col("What it looks at"), regional.Num("Needs open"), regional.Num("Improved"), regional.Num("People coached")}, rows)), nil
}

func (v *view) coached(id string) (*screensv1.GetPageResponse, error) {
	list, err := readCoaching(v.ctx, v.s.db, `g.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	g := list[0]
	inside := g.inside(v.p.UserID)
	if !v.hearsOf(g) {
		return nil, pagegate.ErrNotAvailable
	}
	h := &screensv1.PageHeader{Eyebrow: "Coaching", Title: g.names(), Description: g.Area + ", with " + g.CoachName, BackLabel: "Coaching and Development", BackHref: peoplePage}
	if g.Status == "active" && (g.Coach == v.p.UserID || v.steers(g)) {
		if g.Coach == v.p.UserID {
			h.Actions = append(h.Actions, desk.Button("Record session", peoplePage+"/coaching/"+g.ID+"/session", true))
		}
		h.Actions = append(h.Actions, desk.Button("Set next session", peoplePage+"/coaching/"+g.ID+"/next", false), desk.Button("Finish coaching", peoplePage+"/coaching/"+g.ID+"/finish", false))
	}
	type session struct {
		On                                                   time.Time
		Approach, Actions, Resources, Who, Progress, Private string
	}
	sessions, err := collect[session](v.ctx, v.s.db, "reading the sessions", `SELECT held_on, approach, actions, resources, responsible, progress, CASE WHEN $2 THEN private ELSE '' END FROM program_lead.coaching_session WHERE coaching_id::text = $1 ORDER BY held_on DESC, id`, id, inside)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, s := range sessions {
		row := regional.RowOf(regional.Cell(dayWords(s.On)), regional.Cell(approaches.Label(s.Approach)), regional.Cell(regional.OrNone(s.Progress)))
		if inside {
			// What was agreed in the room stays with those who were in it.
			row.Cells = append(row.Cells, regional.Cell(s.Actions))
			row.Details = factsOf("Who does it", s.Who, "Resources", s.Resources, "Private note", s.Private).Facts
		}
		rows = append(rows, row)
	}
	columns := []*screensv1.PageColumn{regional.Col("Day"), regional.Col("How"), regional.Col("Progress")}
	if inside {
		columns = append(columns, regional.Col("Actions agreed"))
	}
	table := regional.Table("Sessions", "No session held yet.", columns, rows)
	if !inside {
		table.GetTable().Footnote = "The actions and notes of a session are read only by the coach and the people coached."
	}
	facts := []string{"Kind", coachingKinds.Label(g.Kind), "Objective", g.Objective, "Next session", regional.When(g.Next), "Review on", regional.When(g.Review), "Sessions held", whole(g.Sessions), "Outcome", g.Outcome}
	if inside {
		facts = append(facts, "Where they started", g.Gap)
	}
	blocks := []*screensv1.PageBlock{factBlock(facts...), table}
	if inside {
		files, err := v.keptFiles("coaching", g.ID)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, files)
	}
	return answer(h, blocks...), nil
}
