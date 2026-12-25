package edtech

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The students' projects of the innovation program
// (docs/migration/197-edtech-innovation.md). The Project Coordinator keeps
// them; a school may learn the skills and never enter the competition. From
// "Submitted" on, the stage follows from what was done with the project.

const innovationsPage = Root + "/innovations"

func innovationPage(id string) string { return innovationsPage + "/" + id }

func innovationForms() []act {
	at := "/innovations/" + ref
	return []act{
		{"/innovations/new", innovationForm, saveInnovation},
		{at + "/change", innovationChange, saveInnovationChange},
		{at + "/submit", submissionForm, saveSubmission},
		{at + "/take-back", submissionBack, saveSubmissionBack},
		{at + "/photo-off", photoOff, savePhotoOff},
		{at + "/support", supportForm, saveSupport},
		{at + "/stop", innovationStop, saveInnovationStop},
		{"/settings/categories/new", categoryForm, saveCategory},
		{"/settings/categories/([a-z0-9]+)/end", categoryEnd, saveCategoryEnd},
	}
}

// ── Categories ──────────────────────────────────────────────────────────────

// readKinds are the categories of students' projects: the tool's own, then
// those an administrator added. ended includes those taken off, for the names
// of what was recorded before.
func readKinds(ctx context.Context, q orgstructure.Querier, ended bool) (desk.Choices, error) {
	more, err := rowsOf[struct{ Code, Name string }](ctx, q, "reading the project categories", `SELECT code, name FROM edtech.category WHERE $1 OR ended_at IS NULL ORDER BY name, code`, ended)
	if err != nil {
		return nil, err
	}
	last := len(projectKinds) - 1
	out := slices.Clone(projectKinds[:last])
	for _, k := range more {
		out = append(out, [2]string{k.Code, k.Name})
	}
	return append(out, projectKinds[last]), nil
}

func categoryForm(c *call) (*sheet, error) {
	if err := c.administers(); err != nil {
		return nil, err
	}
	return &sheet{title: "Add a project category", submit: "Add", above: []*desk.Item{desk.Line("Every country can choose it from then on.")}, in: []in{{name: "name", label: "Category", must: true, long: 80}}}, nil
}

func saveCategory(c *call, _ *sheet) (desk.Answer, error) {
	kinds, err := readKinds(c, c.Q, false)
	if err != nil {
		return desk.Answer{}, err
	}
	name := c.text("name")
	if slices.ContainsFunc(kinds, func(k [2]string) bool { return strings.EqualFold(k[1], name) }) {
		return desk.Answer{}, desk.Refuse("%s is on the list already.", name)
	}
	var code string
	if _, err := c.One(`INSERT INTO edtech.category (code, name, added_by, added_at) VALUES ('k' || substr(replace(gen_random_uuid()::text, '-', ''), 1, 12), $1, $2, $3) RETURNING code`, []any{name, c.Person.UserID, c.Now}, &code); err != nil {
		return desk.Answer{}, err
	}
	return done("Added.", Root+"/settings"), c.Audit("edtech.category_added", "EdTechCategory", code, map[string]any{"name": name})
}

func categoryEnd(c *call) (*sheet, error) {
	if err := c.administers(); err != nil {
		return nil, err
	}
	var name string
	found, err := c.One(`SELECT k.name FROM edtech.category k WHERE k.code = $1 AND k.ended_at IS NULL`+c.lock("k"), []any{c.Args[0]}, &name)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, closed()
	}
	return &sheet{title: "Take the category off the list", sub: name, submit: "Take it off", about: name, above: []*desk.Item{desk.Line("Projects recorded under it keep it. New ones cannot choose it.")}}, nil
}

func saveCategoryEnd(c *call, f *sheet) (desk.Answer, error) {
	if _, err := c.Exec(`UPDATE edtech.category SET ended_at = $2 WHERE code = $1`, c.Args[0], c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Taken off.", Root+"/settings"), c.Audit("edtech.category_ended", "EdTechCategory", c.Args[0], map[string]any{"name": f.about})
}

func (v *view) categoriesTable() (*screensv1.PageBlock, error) {
	kinds, err := readKinds(v.ctx, v.s.db, false)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, k := range kinds {
		own := projectKinds.Has(k[0])
		row := regional.RowOf(&screensv1.PageCell{Text: k[1], Strong: true}, regional.Cell(map[bool]string{true: "The tool", false: "An administrator"}[own]))
		if !own {
			desk.Act(row, desk.Menu("Take off", Root+"/settings/categories/"+k[0]+"/end"))
		}
		rows = append(rows, row)
	}
	return regional.Table("Categories of student projects", "", cols("Category", "Added by"), rows), nil
}

// ── Reading ─────────────────────────────────────────────────────────────────

type innovation struct {
	ID, Program, Country, School, Code, SchoolName, District string
	Learners                                                 int
	FY, Title, Category, About, Mentor, MentorUser           string
	Stage, Support, EndedWhy, EndedFY                        string
	// Entry is its last entry to a competition that was not taken back.
	Entry, Event, EventTitle, EventStatus, Results string
	Scores                                         int
	Score                                          *float64
	Qualified                                      bool
}

const innovationSQL = `SELECT i.id::text, i.project_id, i.country_id::text, s.id, s.school_id, s.name, COALESCE(d.name, ''), COALESCE(s.enrollment, 0), i.fy, i.title, i.category, i.about, i.mentor, i.mentor_user_id, i.stage, i.support, i.ended_why,
  COALESCE(to_char((i.ended_at AT TIME ZONE 'Africa/Kampala') + interval '3 months', 'YYYY'), ''), COALESCE(n.id::text, ''), COALESCE(n.event_id::text, ''), COALESCE(n.title, ''), COALESCE(n.status, ''), COALESCE(n.results, ''), COALESCE(m.n, 0)::int, COALESCE(n.score, m.mean)::float8, COALESCE(n.qualified, false)
 FROM edtech.innovation i JOIN school s ON s.id = i.school_id LEFT JOIN district d ON d.id = s.district_id
 LEFT JOIN LATERAL (SELECT e.id, e.event_id, e.score, e.qualified, v.title, v.status, x.results FROM edtech.entry e JOIN edtech.event v ON v.id = e.event_id JOIN edtech.exhibition x ON x.event_id = e.event_id
   WHERE e.innovation_id = i.id AND e.withdrawn_at IS NULL ORDER BY e.submitted_at DESC, e.id LIMIT 1) n ON true
 LEFT JOIN LATERAL (SELECT count(*) AS n, round(avg(k.total), 2) AS mean FROM edtech.score k WHERE k.entry_id = n.id AND k.void_at IS NULL) m ON true WHERE `

func readInnovations(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]innovation, error) {
	return rowsOf[innovation](ctx, q, "reading the students' projects", innovationSQL+where, args...)
}

// competes is whether it is in a competition whose results are not known.
func (p innovation) competes() bool {
	return p.Entry != "" && p.EventStatus == "planned" && p.Results != "confirmed"
}

func (p innovation) ended() bool { return p.EndedFY != "" }

var stageTones = map[string]string{"submitted": "info", "judged": "info", "qualified": "success", "exhibited": "success", "supported": "success"}

func (p innovation) badge() *screensv1.PageCell {
	if p.ended() {
		return regional.Badge("Stopped", "neutral")
	}
	tone := stageTones[p.Stage]
	if tone == "" {
		tone = "neutral"
	}
	return regional.Badge(projectStages.Label(p.Stage), tone)
}

// marksIn is who sees the marks before they are announced.
func (r *reader) marksIn(country string) bool { return r.plans(country) || r.leadsIn(country) }

func points(n *float64) string {
	if n == nil {
		return regional.None
	}
	return strconv.FormatFloat(*n, 'f', 2, 64)
}

func (v *view) scoreOf(p innovation) string {
	switch {
	case p.Entry == "":
		return regional.None
	case p.Results == "confirmed" || v.marksIn(p.Country) && p.Scores > 0:
		return points(p.Score)
	}
	return "Not announced"
}

func (p innovation) qualifiedCell() *screensv1.PageCell {
	switch {
	case p.Entry == "":
		return regional.Cell("Not entered")
	case p.Results != "confirmed":
		return regional.Cell("Not known yet")
	case p.Qualified:
		return regional.Badge("Yes", "success")
	}
	return regional.Badge("No", "neutral")
}

func (v *view) innovationTable(title, none string, list []innovation, kinds desk.Choices) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, p := range list {
		row := regional.RowOf(regional.Link(p.Title, innovationPage(p.ID)), regional.Link(p.SchoolName, schoolPage(p.School)), regional.Cell(p.Code), regional.Cell(regional.OrNone(p.District)), regional.Cell(kinds.Label(p.Category)), regional.Cell(p.Mentor), p.badge(), regional.Cell(v.scoreOf(p)), p.qualifiedCell())
		desk.Act(row, v.innovationActions(p)...)
		rows = append(rows, row)
	}
	return regional.Paged(title, none, cols("Project", "School", "School ID", "District", "Category", "Mentor", "Stage", "#Score", "Qualified"), rows, v.query, "projects_page")
}

func (v *view) innovationActions(p innovation) []*screensv1.PageAction {
	if !v.plans(p.Country) || p.ended() {
		return nil
	}
	at, out := innovationPage(p.ID), []*screensv1.PageAction{}
	if p.enters() == nil {
		out = append(out, desk.Menu("Submit to a competition", at+"/submit"))
	}
	if p.competes() {
		if p.Results != "waiting" {
			out = append(out, desk.Menu("Take it back from the competition", at+"/take-back"))
		}
	} else if p.Stage == "idea" || p.Stage == "building" {
		out = append(out, desk.Menu("Change", at+"/change"))
	}
	if slices.Contains([]string{"qualified", "exhibited", "supported"}, p.Stage) {
		out = append(out, desk.Menu("Say how it is supported further", at+"/support"))
	}
	if !p.competes() && p.Stage != "qualified" {
		out = append(out, desk.Menu("Stop the project", at+"/stop"))
	}
	return out
}

// innovationTables are the projects of the schools a reader sees, on the
// program's own tab.
func (v *view) innovationTables(list []running, members []member, kind string) ([]*screensv1.PageBlock, error) {
	schools := []string{}
	for _, m := range members {
		if kind == "" || m.Type == kind {
			schools = append(schools, m.School)
		}
	}
	found, err := readInnovations(v.ctx, v.s.db, `i.project_id = ANY($1) AND i.school_id = ANY($2) AND i.fy <= $3 AND (i.ended_at IS NULL OR to_char((i.ended_at AT TIME ZONE 'Africa/Kampala') + interval '3 months', 'YYYY') >= $3) ORDER BY i.registered_at DESC, i.id`, projectsOf(list), schools, v.fy)
	if err != nil {
		return nil, err
	}
	kinds, err := readKinds(v.ctx, v.s.db, true)
	if err != nil {
		return nil, err
	}
	at, entered, qualified, shown := map[string]bool{}, 0, 0, 0
	for _, p := range found {
		at[p.School] = true
		if p.Entry != "" {
			entered++
		}
		if p.Entry != "" && p.Results == "confirmed" && p.Qualified {
			qualified++
		}
		if p.Stage == "exhibited" || p.Stage == "supported" {
			shown++
		}
	}
	t := v.innovationTable("Student projects", "No student project is registered yet.", found, kinds)
	t.GetTable().Footnote = "A school can learn the skills without entering the competition. No student is named, and a school's learners are its enrollment."
	return []*screensv1.PageBlock{regional.Strip("Student projects", regional.MetricOf("Projects", regional.Count(len(found)), "At "+regional.Plural(len(at), "school", "schools"), ""), regional.MetricOf("Entered", regional.Count(entered), "In a competition", ""),
		regional.MetricOf("Qualified", regional.Count(qualified), "Confirmed by the EdTech Lead", ""), regional.MetricOf("Exhibited", regional.Count(shown), "Shown or supported further", "")), t}, nil
}

// ── Registering ─────────────────────────────────────────────────────────────

// theProgram is the coordinator's own innovation program, with its schools.
func (c *call) innovators() (running, []member, error) {
	home := c.who.home
	if home.ID == "" || !c.who.plans(home.ID) {
		return running{}, nil, closed()
	}
	list, err := c.openPrograms(home.ID)
	if err != nil {
		return running{}, nil, err
	}
	i := slices.IndexFunc(list, func(p running) bool { return p.Code == "eic" })
	if i < 0 {
		return running{}, nil, desk.Refuse("%s is not set up in %s, or it is paused.", kindOf("eic").Title, home.Name)
	}
	members, err := membersOf(c, c.Q, []string{list[i].Project}, "")
	return list[i], members, err
}

// countryStaff are the people who work in a country, except those who run
// its EdTech project.
func (c *call) countryStaff(country string) (desk.Choices, error) {
	runs, err := c.who.holders(c, office{officeCoordinator, country}, "")
	if err != nil {
		return nil, err
	}
	return c.Pairs(`SELECT DISTINCT u.id, u.name || ' (' || COALESCE(NULLIF(sp.title, ''), u.active_role) || ')' FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country
 WHERE u.is_active AND u.deleted_at IS NULL AND COALESCE(u.name, '') <> '' AND al.country_id::text = $1 AND NOT u.id = ANY($2) ORDER BY 2, 1`, country, runs)
}

// somebody is a person chosen from the staff or, for one from outside, named.
func (c *call) somebody(field string, staff desk.Choices, what string) (id, name string, err error) {
	id, name = c.text(field), c.text(field+"_name")
	switch {
	case id == "" && name == "":
		return "", "", desk.Refuse("Choose the %s, or write their name.", what)
	case id != "" && name != "":
		return "", "", desk.Refuse("Choose the %s from the staff or write a name, not both.", what)
	case id != "":
		name = staff.Label(id)
		if i := strings.LastIndex(name, " ("); i > 0 {
			name = name[:i]
		}
	}
	return id, short(name, 160), nil
}

type registering struct {
	program running
	members []member
	was     innovation
	staff   desk.Choices
}

func innovationFields(p innovation, kinds, staff desk.Choices, early bool) []in {
	outside := ""
	if p.MentorUser == "" {
		outside = p.Mentor
	}
	out := []in{{name: "title", label: "Title of the project", value: p.Title, must: true, long: 200}, {name: "category", label: "Category", kind: "select", value: p.Category, must: true, pick: kinds, blank: "Choose"},
		{name: "about", label: "What it is about", kind: "textarea", value: p.About, long: 4000, help: "Do not name a student."}}
	if early {
		out = append(out, in{name: "stage", label: "Stage", kind: "select", value: p.Stage, must: true, pick: projectStages[:2], help: "Later stages follow from the competition."})
	}
	return append(out, in{name: "mentor", label: "Mentor", kind: "select", value: p.MentorUser, pick: staff, blank: "Somebody outside Edify", help: "A mentor never judges a project of a school they supported."}, in{name: "mentor_name", label: "Mentor's name, if outside Edify", value: outside, long: 160})
}

func innovationForm(c *call) (*sheet, error) {
	p, members, err := c.innovators()
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, desk.Refuse("No school is in %s yet.", p.kind().Title)
	}
	x := registering{program: p, members: members, was: innovation{Stage: "idea"}}
	pick := desk.Choices{}
	for _, m := range members {
		pick = append(pick, [2]string{m.School, m.Name + " (" + m.Code + ")"})
	}
	kinds, err := readKinds(c, c.Q, false)
	if err != nil {
		return nil, err
	}
	if x.staff, err = c.countryStaff(p.Country); err != nil {
		return nil, err
	}
	f := &sheet{title: "Register a student project", submit: "Register"}
	school := c.Query.Get("school")
	if pick.Has(school) {
		// What was last seen there is not typed again.
		var kind, stage string
		if _, err := c.One(`SELECT l.title, l.kind, l.stage FROM edtech.project_look l WHERE l.school_id = $1 AND l.status <> 'returned' AND NOT EXISTS (SELECT 1 FROM edtech.innovation i WHERE i.school_id = l.school_id AND lower(i.title) = lower(l.title)) ORDER BY l.seen_on DESC, l.id LIMIT 1`, []any{school}, &x.was.Title, &kind, &stage); err != nil {
			return nil, err
		}
		if kinds.Has(kind) {
			x.was.Category = kind
		}
		if stage != "" && stage != "idea" {
			x.was.Stage = "building"
		}
	} else {
		school = ""
	}
	f.about, f.in = x, append([]in{{name: "school", label: "School", kind: "select", value: school, must: true, pick: pick, blank: "Choose"}}, innovationFields(x.was, kinds, x.staff, true)...)
	return f, nil
}

func (c *call) twin(school, title, but string) error {
	var twin bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM edtech.innovation WHERE school_id = $1 AND lower(title) = lower($2) AND ended_at IS NULL AND id::text <> $3)`, []any{school, title, but}, &twin); err != nil {
		return err
	}
	if twin {
		return desk.Refuse("This school has a project with this title already.")
	}
	return nil
}

func saveInnovation(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(registering)
	school := c.text("school")
	mentor, name, err := c.somebody("mentor", x.staff, "mentor")
	if err != nil {
		return desk.Answer{}, err
	}
	if err := c.hold([]string{x.program.Project}); err != nil {
		return desk.Answer{}, err
	}
	if err := c.twin(school, c.text("title"), ""); err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.innovation (project_id, country_id, school_id, fy, title, category, about, mentor, mentor_user_id, stage, registered_by, registered_at, updated_at) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12) RETURNING id::text`,
		[]any{x.program.Project, x.program.Country, school, fiscal(c.Today()), c.text("title"), c.text("category"), c.text("about"), name, mentor, c.text("stage"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if mentor != "" {
		i := slices.IndexFunc(x.members, func(m member) bool { return m.School == school })
		c.says("innovations", id, "You mentor a student project", c.text("title")+", "+x.members[i].Name+".", "normal", mentor)
	}
	return done("Registered.", innovationPage(id)), c.Audit("edtech.innovation_registered", "EdTechInnovation", id, map[string]any{"school": school, "category": c.text("category")})
}

// theInnovation is a project the coordinator works on. Every change of one
// holds its row, and an exhibition's changes hold the exhibition first.
func (c *call) theInnovation() (innovation, error) {
	id := orgstructure.LongID(c.Args[0])
	list, err := readInnovations(c, c.Q, `i.id::text = $1`, id)
	if err == nil && len(list) == 1 && c.saving {
		if list[0].Event != "" {
			if _, err := c.theExhibition(list[0].Event); err != nil {
				return innovation{}, err
			}
		}
		if _, err := c.Exec(`SELECT 1 FROM edtech.innovation WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
			return innovation{}, err
		}
		list, err = readInnovations(c, c.Q, `i.id::text = $1`, id)
	}
	if err != nil {
		return innovation{}, err
	}
	if len(list) == 0 || !c.who.plans(list[0].Country) {
		return innovation{}, closed()
	}
	if list[0].ended() {
		return innovation{}, desk.Refuse("This project was stopped.")
	}
	return list[0], nil
}

func innovationChange(c *call) (*sheet, error) {
	p, err := c.theInnovation()
	if err != nil {
		return nil, err
	}
	if p.Stage != "idea" && p.Stage != "building" {
		return nil, desk.Refuse("It is %s. Take it back from the competition to change it.", lower1(projectStages.Label(p.Stage)))
	}
	kinds, err := readKinds(c, c.Q, false)
	if err != nil {
		return nil, err
	}
	if !kinds.Has(p.Category) {
		p.Category = ""
	}
	staff, err := c.countryStaff(p.Country)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Change the project", sub: p.SchoolName, submit: "Save", about: registering{was: p, staff: staff}, in: innovationFields(p, kinds, staff, true)}, nil
}

func saveInnovationChange(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(registering)
	mentor, name, err := c.somebody("mentor", x.staff, "mentor")
	if err != nil {
		return desk.Answer{}, err
	}
	if err := c.twin(x.was.School, c.text("title"), x.was.ID); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.innovation SET title = $2, category = $3, about = $4, mentor = $5, mentor_user_id = $6, stage = $7, updated_at = $8 WHERE id = $1::uuid`, x.was.ID, c.text("title"), c.text("category"), c.text("about"), name, mentor, c.text("stage"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", innovationPage(x.was.ID)), c.Audit("edtech.innovation_changed", "EdTechInnovation", x.was.ID, map[string]any{"title": c.text("title"), "stage": c.text("stage"), "before": x.was.Title, "stage_before": x.was.Stage, "mentor_before": x.was.Mentor})
}

// ── Submitting ──────────────────────────────────────────────────────────────

// enters is why the project cannot be submitted now, or nil.
func (p innovation) enters() error {
	switch {
	case p.competes():
		return desk.Refuse("It is in the competition of %s already.", p.EventTitle)
	case p.Stage == "idea" || p.Stage == "building" || p.Stage == "judged":
		return nil
	}
	return desk.Refuse("It has qualified once. Say how it is supported further instead.")
}

type submitting struct {
	was  innovation
	open []exhibition
}

func submissionForm(c *call) (*sheet, error) {
	p, err := c.theInnovation()
	if err != nil {
		return nil, err
	}
	if err := p.enters(); err != nil {
		return nil, err
	}
	open, err := readExhibitions(c, c.Q, `e.country_id::text = $1 AND e.status = 'planned' AND e.held_on >= $2 AND x.results IN ('open', 'returned') ORDER BY e.held_on, e.id`, p.Country, c.Today())
	if err != nil {
		return nil, err
	}
	if len(open) == 0 {
		return nil, desk.Refuse("No exhibition takes projects now. Plan one under Events in EdTech Partners first.")
	}
	pick := desk.Choices{}
	for _, x := range open {
		pick = append(pick, [2]string{x.ID, x.Title + ", " + dayWords(x.On)})
	}
	return &sheet{title: "Submit to a competition", sub: p.Title, submit: "Submit", about: submitting{p, open}, above: []*desk.Item{desk.Line("At least two judges mark it. Its title and category stay as they are once it is submitted.")}, in: []in{
		{name: "event", label: "Exhibition", kind: "select", value: open[0].ID, must: true, pick: pick},
		{name: "problem", label: "The problem it solves", kind: "textarea", must: true, long: 4000}, {name: "does", label: "What it does, and how the students built it", kind: "textarea", value: p.About, must: true, long: 4000, help: "Do not name a student."},
		{name: "document", label: "Document", kind: "file", help: "Optional. Drawings, a report or a presentation."}, {name: "photo", label: "Photo", kind: "file", help: "Optional."},
		{name: "child", label: "Does the photo show a child?", kind: "select", pick: yesNo, blank: "There is no photo"},
		{name: "consent", label: "Signed consent, when a child is shown", kind: "file"}, {name: "guardian", label: "When a child is shown: the parent or guardian signed", kind: "checkbox"}}}, nil
}

func saveSubmission(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(submitting)
	p := s.was
	x, err := c.theExhibition(c.text("event"))
	if err != nil {
		return desk.Answer{}, err
	}
	if err := x.takes(); err != nil {
		return desk.Answer{}, err
	}
	if !slices.Contains(x.Categories, p.Category) {
		return desk.Answer{}, desk.Refuse("%s does not take this category. Its categories are in its plan.", x.Title)
	}
	shown := c.Values.Text("photo") != ""
	switch {
	case shown && c.text("child") == "":
		return desk.Answer{}, desk.Refuse("Say whether the photo shows a child.")
	case !shown && (c.text("child") != "" || c.Values.Text("consent") != ""):
		return desk.Answer{}, desk.Refuse("Attach the photo too, or leave the questions about it empty.")
	case shown && c.text("child") == "yes" && c.Values.Text("consent") == "":
		return desk.Answer{}, desk.Refuse("The photo shows a child. Attach the signed consent of the parent or guardian.")
	}
	if err := c.consented(); err != nil {
		return desk.Answer{}, err
	}
	kept := map[string][2]string{}
	for _, name := range []string{"document", "photo", "consent"} {
		stored, original, err := c.keep(name)
		if err != nil {
			return desk.Answer{}, err
		}
		kept[name] = [2]string{stored, original}
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.entry (event_id, innovation_id, problem, does, document, document_name, photo, photo_name, child_shown, consent, consent_name, submitted_by, submitted_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
 ON CONFLICT (event_id, innovation_id) DO UPDATE SET problem = excluded.problem, does = excluded.does, document = excluded.document, document_name = excluded.document_name, photo = excluded.photo, photo_name = excluded.photo_name, child_shown = excluded.child_shown,
  consent = excluded.consent, consent_name = excluded.consent_name, submitted_by = excluded.submitted_by, submitted_at = excluded.submitted_at, withdrawn_at = NULL, score = NULL, place = NULL RETURNING id::text`,
		[]any{x.ID, p.ID, c.text("problem"), c.text("does"), kept["document"][0], kept["document"][1], kept["photo"][0], kept["photo"][1], c.text("child") == "yes", kept["consent"][0], kept["consent"][1], c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if err := c.stage(p.ID, "submitted"); err != nil {
		return desk.Answer{}, err
	}
	// A school with a project in it comes to the exhibition.
	if _, err := c.Exec(`INSERT INTO edtech.exhibition_school (event_id, school_id, invited_at, registered_at) VALUES ($1::uuid, $2, $3, $3) ON CONFLICT (event_id, school_id) DO UPDATE SET registered_at = COALESCE(edtech.exhibition_school.registered_at, excluded.registered_at)`, x.ID, p.School, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Submitted.", innovationPage(p.ID)), c.Audit("edtech.innovation_submitted", "EdTechInnovation", p.ID, map[string]any{"event": x.ID, "entry": id})
}

func (c *call) stage(innovation, stage string) error {
	_, err := c.Exec(`UPDATE edtech.innovation SET stage = $2, updated_at = $3 WHERE id = $1::uuid`, innovation, stage, c.Now)
	return err
}

// undecided is a project in a competition whose results are still open.
func (c *call) undecided() (innovation, error) {
	p, err := c.theInnovation()
	if err != nil {
		return p, err
	}
	if !p.competes() {
		return p, desk.Refuse("It is in no open competition.")
	}
	if p.Results == "waiting" {
		return p, desk.Refuse("The results are with the Regional EdTech Lead. Wait for the answer.")
	}
	return p, nil
}

func submissionBack(c *call) (*sheet, error) {
	p, err := c.undecided()
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Take it back from the competition", sub: p.Title, submit: "Take it back", about: p, above: []*desk.Item{desk.Line("Marks already given no longer count. It can be submitted again.")}, in: []in{{name: "why", label: "Why", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveSubmissionBack(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(innovation)
	if err := c.withdraw(`e.id = $1::uuid`, p.Entry); err != nil {
		return desk.Answer{}, err
	}
	return done("Taken back.", innovationPage(p.ID)), c.Audit("edtech.innovation_taken_back", "EdTechInnovation", p.ID, map[string]any{"event": p.Event, "why": c.text("why")})
}

// withdraw takes entries out of a competition: their marks are void and the
// projects are being built again.
func (c *call) withdraw(where, id string) error {
	if _, err := c.Exec(`UPDATE edtech.score k SET void_at = $2 FROM edtech.entry e WHERE k.entry_id = e.id AND k.void_at IS NULL AND e.withdrawn_at IS NULL AND `+where, id, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE edtech.innovation i SET stage = 'building', updated_at = $2 FROM edtech.entry e WHERE i.id = e.innovation_id AND e.withdrawn_at IS NULL AND i.ended_at IS NULL AND `+where, id, c.Now); err != nil {
		return err
	}
	_, err := c.Exec(`UPDATE edtech.entry e SET withdrawn_at = $2, qualified = false WHERE e.withdrawn_at IS NULL AND `+where, id, c.Now)
	return err
}

func photoOff(c *call) (*sheet, error) {
	p, err := c.theInnovation()
	if err != nil {
		return nil, err
	}
	var name string
	if p.Entry != "" {
		if _, err := c.One(`SELECT photo_name FROM edtech.entry WHERE id = $1::uuid`, []any{p.Entry}, &name); err != nil {
			return nil, err
		}
	}
	if name == "" {
		return nil, desk.Refuse("There is no photo to take down.")
	}
	return &sheet{title: "Take the photo down", sub: p.Title, submit: "Take it down", about: p, above: []*desk.Item{desk.Line("The photo and its consent leave the tool at once. This cannot be undone.")}, in: []in{{name: "why", label: "Who asked, and when", kind: "textarea", must: true, long: 2000}}}, nil
}

func savePhotoOff(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(innovation)
	if _, err := c.Exec(`UPDATE edtech.entry SET photo = '', photo_name = '', child_shown = false, consent = '', consent_name = '' WHERE innovation_id = $1::uuid`, p.ID); err != nil {
		return desk.Answer{}, err
	}
	return done("Taken down.", innovationPage(p.ID)), c.Audit("edtech.innovation_photo_removed", "EdTechInnovation", p.ID, map[string]any{"why": c.text("why")})
}

// ── After the exhibition ────────────────────────────────────────────────────

func supportForm(c *call) (*sheet, error) {
	p, err := c.theInnovation()
	if err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"qualified", "exhibited", "supported"}, p.Stage) {
		return nil, desk.Refuse("Only a project that qualified is supported further.")
	}
	return &sheet{title: "Say how it is supported further", sub: p.Title, submit: "Save", about: p, in: []in{{name: "support", label: "Who supports it, and with what", kind: "textarea", value: p.Support, must: true, long: 4000}}}, nil
}

func saveSupport(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(innovation)
	if _, err := c.Exec(`UPDATE edtech.innovation SET support = $2, stage = 'supported', updated_at = $3 WHERE id = $1::uuid`, p.ID, c.text("support"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", innovationPage(p.ID)), c.Audit("edtech.innovation_supported", "EdTechInnovation", p.ID, map[string]any{"support": c.text("support")})
}

func innovationStop(c *call) (*sheet, error) {
	p, err := c.theInnovation()
	if err != nil {
		return nil, err
	}
	if p.competes() {
		return nil, desk.Refuse("Take it back from the competition first.")
	}
	if p.Stage == "qualified" {
		return nil, desk.Refuse("It has a place at %s. Say after the exhibition whether it was shown.", p.EventTitle)
	}
	return &sheet{title: "Stop the project", sub: p.Title, submit: "Stop it", about: p, in: []in{{name: "why", label: "Why", kind: "textarea", must: true, long: 2000}}}, nil
}

func saveInnovationStop(c *call, f *sheet) (desk.Answer, error) {
	p := f.about.(innovation)
	if _, err := c.Exec(`UPDATE edtech.innovation SET ended_at = $2, ended_why = $3, updated_at = $2 WHERE id = $1::uuid`, p.ID, c.Now, c.text("why")); err != nil {
		return desk.Answer{}, err
	}
	return done("Stopped.", innovationPage(p.ID)), c.Audit("edtech.innovation_stopped", "EdTechInnovation", p.ID, map[string]any{"why": c.text("why")})
}

// ── Its page ────────────────────────────────────────────────────────────────

// seesProject is whether a project is open to the reader: those who watch
// the country, those whose school it is, its mentor and the judges of its
// competition.
func (r *reader) seesProject(ctx context.Context, s *Service, p innovation) (bool, error) {
	if r.watches(p.Country) || p.MentorUser != "" && p.MentorUser == r.p.UserID {
		return true, nil
	}
	if in, err := r.visits(ctx, school{ID: p.School, Country: p.Country}, s.now()); in || err != nil {
		return in, err
	}
	var judge bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM edtech.entry e JOIN edtech.judge j ON j.event_id = e.event_id AND j.removed_at IS NULL WHERE e.innovation_id = $1::uuid AND e.withdrawn_at IS NULL AND j.user_id = $2)`, p.ID, r.p.UserID).Scan(&judge)
	return judge, err
}

func (v *view) innovation(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) != 1 {
		return nil, pagegate.ErrNotAvailable
	}
	list, err := readInnovations(v.ctx, v.s.db, `i.id::text = $1`, orgstructure.LongID(args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	p := list[0]
	if may, err := v.seesProject(v.ctx, v.s, p); err != nil {
		return nil, err
	} else if !may {
		return nil, pagegate.ErrNotAvailable
	}
	kinds, err := readKinds(v.ctx, v.s.db, true)
	if err != nil {
		return nil, err
	}
	h := &screensv1.PageHeader{Eyebrow: "Student project", Title: p.Title, Description: p.SchoolName + ", " + v.nameOfCountry(p.Country) + "."}
	for i, a := range v.innovationActions(p) {
		h.Actions = append(h.Actions, desk.Button(a.Label, a.Href, i == 0))
	}
	stage := projectStages.Label(p.Stage)
	if p.ended() {
		stage = "Stopped. " + p.EndedWhy
	}
	items := []*screensv1.PagePanelItem{facts("Stage", stage, "Category", kinds.Label(p.Category), "School ID", p.Code, "District", p.District, "Enrollment", regional.Count(p.Learners), "Mentor", p.Mentor, "Score", v.scoreOf(p))}
	if p.About != "" {
		items = append(items, heading("What it is about"), words(p.About))
	}
	if p.Support != "" {
		items = append(items, heading("Supported further"), words(p.Support))
	}
	blocks := []*screensv1.PageBlock{panel("The project", "", items...)}
	entries, err := readEntries(v.ctx, v.s.db, `n.innovation_id = $1::uuid ORDER BY n.submitted_at DESC, n.id`, p.ID)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Withdrawn {
			continue
		}
		about := facts("Submitted", dayWords(e.At), "Judges who marked it", regional.Count(e.Scores), "Place", regional.None)
		if e.Results == "confirmed" {
			about = facts("Submitted", dayWords(e.At), "Judges who marked it", regional.Count(e.Scores), "Score", points(e.Score), "Place", counted(e.Place), "Qualified", map[bool]string{true: "Yes", false: "No"}[e.Qualified])
		}
		items := []*screensv1.PagePanelItem{about, heading("The problem it solves"), words(e.Problem), heading("What it does"), words(e.Does)}
		open := []*screensv1.PageLink{}
		if e.Document != "" {
			open = append(open, file("Open the document", "submission", e.ID))
		}
		if e.Photo != "" {
			open = append(open, file("Open the photo", "picture", e.ID))
		}
		if e.Consent != "" && v.marksIn(p.Country) {
			open = append(open, file("Open the signed consent", "permission", e.ID))
		}
		if e.Photo != "" && v.plans(p.Country) && !p.ended() {
			open = append(open, &screensv1.PageLink{Text: "Take the photo down", Href: innovationPage(p.ID) + "/photo-off", Caption: "When the consent is withdrawn"})
		}
		if v.trades(p.Country) {
			open = append(open, &screensv1.PageLink{Text: "Open the exhibition", Href: Root + "/events/" + e.Event})
		}
		if len(open) > 0 {
			items = append(items, links(open...))
		}
		blocks = append(blocks, panel("Entered in "+e.EventTitle, "", items...))
		if v.marksIn(p.Country) {
			t, err := v.marksTable(e)
			if err != nil {
				return nil, err
			}
			blocks = append(blocks, t)
			marks, err := givenIn(v.ctx, v.s.db, `k.entry_id = $1::uuid AND k.sheet <> ''`, e.ID)
			if err != nil {
				return nil, err
			}
			signed := []*screensv1.PageLink{}
			for _, g := range marks {
				signed = append(signed, file("The sheet "+g.JudgeName+" signed", "sheet", g.ID))
			}
			if len(signed) > 0 {
				blocks = append(blocks, panel("Signed sheets", "", links(signed...)))
			}
		}
	}
	return answer(h, blocks...), nil
}

// schoolInnovations are a school's projects, on its own page.
func (v *view) schoolInnovations(s school) (*screensv1.PageBlock, error) {
	list, err := readInnovations(v.ctx, v.s.db, `i.school_id = $1 ORDER BY i.registered_at DESC, i.id`, s.ID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	kinds, err := readKinds(v.ctx, v.s.db, true)
	if err != nil {
		return nil, err
	}
	return v.innovationTable("Student projects", "", list, kinds), nil
}

// registerLink is the form that registers a project of a school.
func registerLink(school string) string {
	return innovationsPage + "/new?school=" + url.QueryEscape(school)
}
