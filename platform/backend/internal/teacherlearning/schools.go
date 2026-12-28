package teacherlearning

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// prospectStates are how far a school teachers named is on its way to being
// an Edify school.
var (
	prospectStates = desk.Choices{{"identified", "Identified"}, {"review", "Duplicate review"}, {"verification", "Impact Assessment verification"}, {"assigned", "Assigned for follow-up"}, {"contacted", "Contacted"}, {"interested", "Interested"}, {"salesforce", "Salesforce registration"}, {"added", "Added to Edify"}, {"linked", "Linked"}, {"declined", "Declined"}, {"deferred", "Deferred"}, {"existing", "Already in Edify"}}
	prospectTones  = map[string]string{"identified": "info", "review": "warning", "verification": "warning", "linked": "success", "existing": "success", "declined": "danger", "deferred": "neutral", "added": "warning"}
	prospectOver   = []string{"linked", "existing", "declined"}
)

func (v *view) schoolsPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) > 0 {
		return nil, gone()
	}
	if v.tab == "prospects" {
		return v.prospects()
	}
	w := where{}
	w.and(country.SchoolIn("s", "%[1]s::text[]"), ids(v.places))
	w.and("s.deleted_at IS NULL")
	if v.owned {
		w.and(answersFor, v.p.UserID)
	}
	q, sought := v.sought()
	if q != "" {
		w.and("s.name ILIKE %[1]s OR s.school_id ILIKE %[1]s", like(q))
	}
	learns := `EXISTS (SELECT 1 FROM teacher_learning.teacher_school w JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id AND ` + learnerstate.Of("registered") + ` WHERE w.school_id = s.id AND w.ends_on IS NULL)`
	reach := v.filter("reach", "Teachers", "With teachers online", desk.Choices{{"none", "With no teacher online"}})
	kind := v.filter("type", "School type", "Every type", desk.Choices{{"core", "Core"}, {"client", "Client"}, {"champion", "Champion"}})
	if reach.Value == "none" {
		w.and("s.closed_at IS NULL AND NOT " + learns)
	} else {
		w.and(learns)
	}
	if kind.Value != "" {
		w.and("s.school_type = %s", kind.Value)
	}
	type line struct {
		ID, Code, Name, Type, District, Cluster, Officer string
		Learners                                         int
		Teachers, Onboarded, Completed, Seen             int
	}
	count := func(state string) string {
		return `(SELECT count(DISTINCT a.teacher_id) FROM teacher_learning.teacher_school w JOIN teacher_learning.application a ON a.teacher_id = w.teacher_id WHERE w.school_id = s.id AND w.ends_on IS NULL AND ` + learnerstate.Of(state) + `)::int`
	}
	list, pager, total, err := window[line](v, "reading the schools", "schools_page", `s.id, s.school_id, s.name, COALESCE(s.school_type, ''), COALESCE(d.name, ''), COALESCE(cl.name, ''), COALESCE((SELECT u.name FROM staff_profile o JOIN "user" u ON u.id = o.user_id WHERE o.id = s.account_owner_id), ''), COALESCE(s.enrollment, 0), `+count("registered")+`, `+count("onboarded")+`, `+count("completed")+`,
 (SELECT count(DISTINCT x.teacher_id) FROM teacher_learning.observation x WHERE x.school_id = s.id AND x.state = 'done')::int`, `school s LEFT JOIN district d ON d.id = s.district_id LEFT JOIN cluster cl ON cl.id = s.cluster_id`, w, "s.name, s.id")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Link(x.Name, "/schools/"+x.ID), regional.Cell(upper(x.Type)), regional.Cell(regional.OrNone(x.District)), regional.Cell(regional.OrNone(x.Cluster)), regional.Cell(regional.OrNone(x.Officer)), regional.Cell(regional.Count(x.Learners)), regional.Cell(regional.Count(x.Teachers)), regional.Cell(regional.Count(x.Onboarded)), regional.Cell(regional.Count(x.Completed)), regional.Cell(regional.Count(x.Seen))))
	}
	return answer(v.header("Participating Schools", "Edify schools whose teachers learn online. Schools teachers named that are not in Edify are kept apart.", v.find("Find a school", "schools")), v.filters(reach, kind), sought,
		tableOf("Schools", "No school here with these filters.", pager, total, cols("School", "Type", "District", "Cluster", "Officer", "#Learners", "#Teachers", "#Onboarded", "#Completed", "#Seen in class"), rows)), nil
}

type prospect struct {
	ID, Country, CountryName, Name, DistrictID, District, Area, Level, Contact, Phone string
	Status, SchoolID, SchoolName, AssignedTo, Assigned                                string
	Next                                                                              *time.Time
	Salesforce                                                                        string
	Teachers                                                                          int
	Created                                                                           time.Time
}

const prospectColumns = `p.id::text, p.country_id::text, (SELECT c.name FROM country_registry.country c WHERE c.id = p.country_id), p.name, p.district_id, COALESCE(d.name, ''), p.area, p.level, p.contact_name, p.contact_phone, p.status, COALESCE(p.school_id, ''), COALESCE(s.name, ''), COALESCE(p.assigned_to, ''), COALESCE((SELECT u.name FROM "user" u WHERE u.id = p.assigned_to), ''), p.next_on::timestamptz, p.salesforce_ref,
 (SELECT count(DISTINCT w.teacher_id) FROM teacher_learning.teacher_school w WHERE w.prospect_id = p.id AND w.ends_on IS NULL)::int, p.created_at`

const prospectFrom = `teacher_learning.prospect p LEFT JOIN district d ON d.id = NULLIF(p.district_id, '') LEFT JOIN school s ON s.id = p.school_id`

// prospectScope keeps the prospective schools to a reader's countries, and
// for an officer or a lead to those given to them.
func (v *view) prospectScope(w *where) {
	w.and("p.country_id::text = ANY(%s)", ids(v.places))
	if v.owned {
		w.and("p.assigned_to = %[1]s OR EXISTS (SELECT 1 FROM staff_profile o JOIN staff_supervisor_assignment sv ON sv.supervisee_id = o.id JOIN staff_profile l ON l.id = sv.supervisor_id WHERE o.user_id = p.assigned_to AND l.user_id = %[1]s)", v.p.UserID)
	}
}

func (v *view) prospects() (*screensv1.GetPageResponse, error) {
	w := where{}
	v.prospectScope(&w)
	q, sought := v.sought()
	if q != "" {
		w.and("p.name ILIKE %s", like(q))
	}
	status := v.filter("status", "Status", "Still open", append(desk.Choices{{"all", "Every status"}}, prospectStates...))
	type line struct {
		Status string
		N      int
	}
	tallied, err := rowsOf[line](v.ctx, v.s.DB, "counting the prospective schools", `SELECT p.status, count(*)::int FROM `+prospectFrom+` WHERE `+w.sql()+` GROUP BY 1`, w.args...)
	if err != nil {
		return nil, err
	}
	n, all := map[string]int{}, 0
	for _, x := range tallied {
		n[x.Status], all = x.N, all+x.N
	}
	switch status.Value {
	case "":
		w.and("p.status <> ALL(%s)", prospectOver)
	case "all":
	default:
		w.and("p.status = %s", status.Value)
	}
	list, pager, total, err := window[prospect](v, "reading the prospective schools", "prospects_page", prospectColumns, prospectFrom, w, "p.created_at DESC, p.id")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Link(x.Name, Root+"/prospects/"+x.ID), regional.Cell(regional.OrNone(x.District)), regional.Cell(regional.OrNone(labelOr(Levels, x.Level))), regional.Cell(regional.Count(x.Teachers)), regional.Cell(regional.When(&x.Created)), regional.Cell(regional.OrNone(x.Assigned)), regional.Cell(day(x.Next)), regional.Badge(prospectStates.Label(x.Status), first(prospectTones[x.Status], "info"))))
	}
	return answer(v.header("Prospective Schools", "Schools teachers named that are not in Edify. They count in no portfolio or target until they are verified and registered.", v.find("Find a school", "schools")), v.filters(status), sought,
		regional.Strip("", regional.MetricOf("Named by teachers", regional.Count(all), "", v.at("/schools", "tab", "prospects", "status", "all")), regional.MetricOf("To check", regional.Count(n["identified"]+n["review"]+n["verification"]), "", v.at("/schools", "tab", "prospects")), regional.MetricOf("Being followed up", regional.Count(n["assigned"]+n["contacted"]+n["interested"]+n["salesforce"]+n["added"]), "", ""), regional.MetricOf("Became Edify schools", regional.Count(n["linked"]), regional.Plural(n["existing"], "was in Edify already", "were in Edify already"), v.at("/schools", "tab", "prospects", "status", "linked"))),
		tableOf("Prospective schools", "No prospective school here with these filters.", pager, total, cols("School", "District", "Level", "#Teachers", "First named", "Followed up by", "Next step", "Status"), rows)), nil
}

func (v *view) prospectPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) == 0 {
		return &screensv1.GetPageResponse{Redirect: Root + "/schools?tab=prospects"}, nil
	}
	w := where{}
	v.prospectScope(&w)
	w.and("p.id::text = %s", rest[0])
	list, err := rowsOf[prospect](v.ctx, v.s.DB, "reading a prospective school", `SELECT `+prospectColumns+` FROM `+prospectFrom+` WHERE `+w.sql(), w.args...)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, gone()
	}
	p := list[0]
	h := v.header(p.Name, "Not an Edify school yet, so it counts in no portfolio or target.")
	h.BackLabel, h.BackHref = "Prospective Schools", v.at("/schools", "tab", "prospects")
	h.Badges = []*screensv1.PageBadge{{Text: prospectStates.Label(p.Status), Tone: first(prospectTones[p.Status], "info")}}
	base := Root + "/prospects/" + p.ID
	if len(v.nextFor(p)) > 0 {
		h.Actions = append(h.Actions, desk.Button("Record a step", base+"/step", true))
	}
	if (v.is(p.Country, "ImpactAssessment") || in(v.managed(), p.Country)) && !slices.Contains([]string{"linked", "existing"}, p.Status) {
		h.Actions = append(h.Actions, desk.Button("Link to an Edify school", base+"/link", false))
	}
	about := facts("School", "Country", p.CountryName, "District", p.District, "Area", p.Area, "Level", labelOr(Levels, p.Level), "Contact", strings.Trim(p.Contact+", "+p.Phone, ", "), "Followed up by", p.Assigned, "Next step on", strings.Replace(day(p.Next), regional.None, "", 1), "Salesforce reference", p.Salesforce, "Edify school", p.SchoolName)
	near, err := v.near(p)
	if err != nil {
		return nil, err
	}
	type who struct {
		ID, Name, Number, Courses string
		Completed                 int
	}
	people, err := rowsOf[who](v.ctx, v.s.DB, "reading a prospective school's teachers", `SELECT t.id::text, t.name, t.number, COALESCE((SELECT string_agg(DISTINCT k.name, ', ') FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id WHERE a.teacher_id = t.id), ''), (SELECT count(*) FROM teacher_learning.application a WHERE a.teacher_id = t.id AND a.completed_on IS NOT NULL)::int
 FROM teacher_learning.teacher_school w JOIN teacher_learning.teacher t ON t.id = w.teacher_id AND t.merged_into IS NULL WHERE w.prospect_id::text = $1 AND w.ends_on IS NULL ORDER BY lower(t.name), t.id`, p.ID)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range people {
		name := regional.Cell(x.Name)
		if !v.owned {
			name = regional.Link(x.Name, Root+"/teachers/"+x.ID)
		}
		rows = append(rows, regional.RowOf(name, regional.Cell(x.Number), regional.Cell(regional.OrNone(x.Courses)), regional.Cell(regional.Count(x.Completed))))
	}
	type step struct {
		Status, Note, By string
		At               time.Time
	}
	steps, err := rowsOf[step](v.ctx, v.s.DB, "reading a prospective school's history", `SELECT e.status, e.note, COALESCE(u.name, ''), e.at FROM teacher_learning.prospect_event e LEFT JOIN "user" u ON u.id = e.by_user_id WHERE e.prospect_id::text = $1 ORDER BY e.id`, p.ID)
	if err != nil {
		return nil, err
	}
	history := []*screensv1.PageRow{}
	for _, e := range steps {
		history = append(history, regional.RowOf(regional.Cell(regional.When(&e.At)), regional.Cell(prospectStates.Label(e.Status)), regional.Cell(regional.OrNone(e.Note)), regional.Cell(first(e.By, "A teacher's registration"))))
	}
	return answer(h, about, near, regional.Paged("Teachers", "No teacher is at this school now.", cols("Teacher", "Teacher ID", "Courses", "#Completed"), rows, v.query, "people_page"), regional.Paged("What happened", "", cols("When", "Status", "Note", "By"), history, v.query, "steps_page")), nil
}

// near are the directory's schools that a prospective one may really be.
func (v *view) near(p prospect) (*screensv1.PageBlock, error) {
	if slices.Contains([]string{"linked", "existing"}, p.Status) || p.DistrictID == "" || v.owned {
		return nil, nil
	}
	type held struct{ ID, Code, Name, Area string }
	list, err := rowsOf[held](v.ctx, v.s.DB, "looking for the same school", `SELECT s.id, s.school_id, s.name, COALESCE(sc.name, '') FROM school s LEFT JOIN sub_county sc ON sc.id = s.sub_county_id WHERE s.deleted_at IS NULL AND s.district_id = $1 AND similarity(lower(s.name), lower($2)) > 0.35 ORDER BY similarity(lower(s.name), lower($2)) DESC, s.name LIMIT 8`, p.DistrictID, p.Name)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Link(x.Name, "/schools/"+x.ID), regional.Cell(x.Code), regional.Cell(regional.OrNone(x.Area))))
	}
	return regional.Table("Edify schools with a name like it in the district", "", cols("School", "School code", "Sub-county"), rows), nil
}

// nextFor are the steps a reader can record of a prospective school now.
func (r *reader) nextFor(p prospect) desk.Choices {
	steps := map[string][]string{
		"identified": {"review", "verification", "declined", "deferred"}, "review": {"verification", "declined", "deferred"}, "verification": {"assigned", "declined", "deferred"},
		"assigned": {"contacted", "assigned", "declined", "deferred"}, "contacted": {"interested", "contacted", "declined", "deferred"}, "interested": {"salesforce", "declined", "deferred"},
		"salesforce": {"added", "declined", "deferred"}, "added": {"deferred"}, "deferred": {"review", "verification", "assigned"}, "declined": {"review"},
	}[p.Status]
	manages, checks, mine := in(r.managed(), p.Country), r.is(p.Country, "ImpactAssessment"), p.AssignedTo == r.p.UserID && r.p.UserID != ""
	out := desk.Choices{}
	for _, k := range steps {
		may := manages || checks || mine
		switch k {
		case "assigned", "added":
			// Impact Assessment says a school is real, and that it is in.
			may = checks || p.Status == "assigned" && manages
		case "review", "verification":
			may = manages || checks
		}
		if may {
			out = append(out, [2]string{k, prospectStates.Label(k)})
		}
	}
	return out
}

func (s *Service) prospectRoutes() []desk.Route {
	p := Root + "/prospects/" + uuidPart
	return []desk.Route{{Path: p + "/step", Drawer: s.stepForm, Save: s.saveStep}, {Path: p + "/link", Drawer: s.linkSchoolForm, Save: s.saveLinkSchool}}
}

func (s *Service) oneProspect(c *desk.Call, lock bool) (*reader, prospect, error) {
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, prospect{}, err
	}
	if lock {
		if _, err := c.Exec(`SELECT 1 FROM teacher_learning.prospect WHERE id::text = $1 FOR UPDATE`, c.Args[0]); err != nil {
			return nil, prospect{}, err
		}
	}
	list, err := desk.Rows[prospect](c, `SELECT `+prospectColumns+` FROM `+prospectFrom+` WHERE p.id::text = $1`, c.Args[0])
	if err != nil {
		return nil, prospect{}, err
	}
	if len(list) == 0 || !in(r.managed(), list[0].Country) && !r.is(list[0].Country, "ImpactAssessment") && list[0].AssignedTo != c.Person.UserID {
		return nil, prospect{}, desk.Refuse("This school is not open to you.")
	}
	return r, list[0], nil
}

// officers are who can follow up a school that is in no portfolio.
func officers(c *desk.Call, countryID string) (desk.Choices, error) {
	return c.Pairs(`SELECT u.id, u.name || CASE u.active_role WHEN 'CCEO' THEN ' (CCEO)' ELSE ' (Program Lead)' END FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL AND u.active_role IN ('CCEO', 'Program Lead') AND `+country.AccountIn("u.id", "$1")+` ORDER BY u.name, u.id`, countryID)
}

func (s *Service) stepForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, p, err := s.oneProspect(c, false)
	if err != nil {
		return nil, err
	}
	next := r.nextFor(p)
	if len(next) == 0 {
		return nil, desk.Refuse("There is nothing for you to record about this school now.")
	}
	who, err := officers(c, p.Country)
	if err != nil {
		return nil, err
	}
	show := func(i *desk.Item, values ...string) *desk.Item {
		i.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "to", Values: values}}
		return i
	}
	out := []*desk.Item{desk.Facts("Now", prospectStates.Label(p.Status)), desk.Select("to", "Next", "", true, next.Options("Choose"))}
	if next.Has("assigned") {
		out = append(out, show(desk.Select("officer", "Follow-up by", p.AssignedTo, false, who.Options("Choose a person")), "assigned"))
	}
	d := desk.Day("next", "Next step on", "", false, "")
	d.GetField().MinDate = c.Today().Format(time.DateOnly)
	out = append(out, show(d, "assigned", "contacted", "interested", "salesforce", "deferred"), show(desk.Input("text", "salesforce", "Salesforce reference", p.Salesforce, false), "salesforce", "added"), desk.Area("note", "Note", "", false, 1000, ""),
		desk.Note("This plans no visit and costs nothing. A visit is planned as any other work.", "info"))
	return desk.Form("Record a step", p.Name, "Save", out...), nil
}

func (s *Service) saveStep(c *desk.Call) (desk.Answer, error) {
	r, p, err := s.oneProspect(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	v := c.Values
	to, note := v.Text("to"), cut(v.Text("note"), 1000)
	if !r.nextFor(p).Has(to) {
		return desk.Answer{}, desk.Refuse("Choose what happened from the list.")
	}
	if to == "declined" && note == "" {
		return desk.Answer{}, desk.Refuse("Say why.")
	}
	assigned, ref := p.AssignedTo, first(v.Text("salesforce"), p.Salesforce)
	if to == "assigned" {
		who, err := officers(c, p.Country)
		if err != nil {
			return desk.Answer{}, err
		}
		if assigned = v.Text("officer"); !who.Has(assigned) {
			return desk.Answer{}, desk.Refuse("Choose who follows it up.")
		}
	}
	if to == "added" && ref == "" {
		return desk.Answer{}, desk.Refuse("Give the Salesforce reference.")
	}
	var next *time.Time
	if v.Text("next") != "" {
		d, ok := desk.ISODay(v.Text("next"))
		if !ok {
			return desk.Answer{}, desk.Refuse("Choose the day again.")
		}
		next = &d
	}
	var to1 *string
	if assigned != "" {
		to1 = &assigned
	}
	if _, err := c.Exec(`UPDATE teacher_learning.prospect SET status = $2, assigned_to = $3, next_on = $4, salesforce_ref = $5, updated_at = $6 WHERE id::text = $1`, p.ID, to, to1, next, cut(ref, 64), c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := prospectEvent(c, p.ID, to, note); err != nil {
		return desk.Answer{}, err
	}
	if to == "assigned" && assigned != p.AssignedTo && assigned != c.Person.UserID {
		c.Tells(desk.Notice{Event: "teacher_learning.prospect_assigned", Category: "schedule", Priority: "normal", Title: "Follow up a prospective school", Body: p.Name + ", " + first(p.District, p.CountryName), Kind: "teacher_prospect", ID: orgstructure.ShortID(p.ID), Sender: c.Person.UserID}, assigned)
	}
	return desk.Answer{Message: "Saved."}, c.Audit("teacher_learning.prospect_step", "ProspectiveSchool", p.ID, map[string]any{"from": p.Status, "to": to})
}

func (s *Service) linkSchoolForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, p, err := s.oneProspect(c, false)
	if err != nil {
		return nil, err
	}
	if !in(r.managed(), p.Country) && !r.is(p.Country, "ImpactAssessment") {
		return nil, desk.Refuse(desk.NoPage)
	}
	return desk.Form("Link to an Edify school", p.Name, "Link", desk.Input("text", "code", "School code", "", true), desk.Select("how", "This school", "", true, desk.Choices{{"existing", "Was in Edify already"}, {"linked", "Has now joined Edify"}}.Options("Choose")),
		desk.Note("Its teachers move to the Edify school. Their registrations, attendance, progress and certificates stay as they are.", "info")), nil
}

func (s *Service) saveLinkSchool(c *desk.Call) (desk.Answer, error) {
	r, p, err := s.oneProspect(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	if !in(r.managed(), p.Country) && !r.is(p.Country, "ImpactAssessment") {
		return desk.Answer{}, desk.Refuse(desk.NoPage)
	}
	how := c.Values.Text("how")
	if how != "existing" && how != "linked" {
		return desk.Answer{}, desk.Refuse("Say whether it was in Edify already.")
	}
	if how == "linked" && !r.is(p.Country, "ImpactAssessment") {
		return desk.Answer{}, desk.Refuse("Impact Assessment confirms that a school has joined Edify.")
	}
	if p.SchoolID != "" {
		return desk.Answer{}, desk.Refuse("This school is linked already.")
	}
	var id, name string
	if found, err := c.One(`SELECT s.id, s.name FROM school s WHERE s.school_id = $1 AND s.deleted_at IS NULL AND `+country.SchoolIn("s", "ARRAY[$2::text]"), []any{c.Values.Text("code"), p.Country}, &id, &name); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("No school of this country has that code. Add the school to Edify first.")
	}
	if _, err := c.Exec(`UPDATE teacher_learning.prospect SET status = $2, school_id = $3, updated_at = $4 WHERE id::text = $1`, p.ID, how, id, c.Now); err != nil {
		return desk.Answer{}, err
	}
	// The same stay at the same school: it gains the official record, and
	// keeps the prospective one it began as.
	n, err := c.Exec(`UPDATE teacher_learning.teacher_school SET school_id = $2, linked_at = $3 WHERE prospect_id::text = $1 AND school_id IS NULL`, p.ID, id, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE org_structure.meeting_person m SET school_id = $2, school_name = $3 FROM teacher_learning.teacher_school w WHERE w.prospect_id::text = $1 AND w.teacher_id = m.teacher_id AND m.school_id IS NULL`, p.ID, id, cut(name, 300)); err != nil {
		return desk.Answer{}, err
	}
	if err := prospectEvent(c, p.ID, how, "Linked to "+name); err != nil {
		return desk.Answer{}, err
	}
	// Courses finished while the school was not in Edify are now looked at
	// in its classrooms like any other.
	if err := s.wantLooks(c, id); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: name + " is linked, with " + regional.Plural(int(n), "teacher.", "teachers.")}, c.Audit("teacher_learning.prospect_linked", "ProspectiveSchool", p.ID, map[string]any{"school": id, "how": how, "teachers": n})
}
