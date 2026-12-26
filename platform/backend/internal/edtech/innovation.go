package edtech

import (
	"context"
	"net/url"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The students' projects of the innovation program
// (docs/migration/197-edtech-innovation.md). The Project Coordinator keeps
// them; a school may learn the skills and never show a project. How projects
// are judged is settled outside the tool.

const innovationsPage = Root + "/innovations"

func innovationPage(id string) string { return innovationsPage + "/" + id }

func innovationForms() []act {
	at := "/innovations/" + ref
	return []act{
		{"/innovations/new", innovationForm, saveInnovation},
		{at + "/change", innovationChange, saveInnovationChange},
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
	// Event is the last exhibition it was shown at.
	Event, EventTitle string
}

var innovationSQL = `SELECT i.id::text, i.project_id, i.country_id::text, s.id, s.school_id, s.name, COALESCE(d.name, ''), COALESCE(s.enrollment, 0), i.fy, i.title, i.category, i.about, i.mentor, i.mentor_user_id, i.stage, i.support, i.ended_why,
  COALESCE(to_char((i.ended_at AT TIME ZONE '` + homecountry.ZoneName + `') + interval '3 months', 'YYYY'), ''), COALESCE(n.id::text, ''), COALESCE(n.title, '')
 FROM edtech.innovation i JOIN school s ON s.id = i.school_id LEFT JOIN district d ON d.id = s.district_id
 LEFT JOIN LATERAL (SELECT v.id, v.title FROM edtech.exhibition_project e JOIN edtech.event v ON v.id = e.event_id WHERE e.innovation_id = i.id ORDER BY v.held_on DESC, v.id LIMIT 1) n ON true WHERE `

func readInnovations(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]innovation, error) {
	return rowsOf[innovation](ctx, q, "reading the students' projects", innovationSQL+where, args...)
}

// shown is whether it was at an exhibition.
func (p innovation) shown() bool { return p.Stage == "exhibited" || p.Stage == "supported" }

func (p innovation) ended() bool { return p.EndedFY != "" }

var stageTones = map[string]string{"exhibited": "success", "supported": "success"}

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

func (v *view) innovationTable(title, none string, list []innovation, kinds desk.Choices) *screensv1.PageBlock {
	rows := []*screensv1.PageRow{}
	for _, p := range list {
		row := regional.RowOf(regional.Link(p.Title, innovationPage(p.ID)), regional.Link(p.SchoolName, schoolPage(p.School)), regional.Cell(p.Code), regional.Cell(regional.OrNone(p.District)), regional.Cell(kinds.Label(p.Category)), regional.Cell(p.Mentor), p.badge(), regional.Cell(regional.OrNone(p.EventTitle)))
		desk.Act(row, v.innovationActions(p)...)
		rows = append(rows, row)
	}
	return regional.Paged(title, none, cols("Project", "School", "School ID", "District", "Category", "Mentor", "Stage", "Shown at"), rows, v.query, "projects_page")
}

func (v *view) innovationActions(p innovation) []*screensv1.PageAction {
	if !v.plans(p.Country) || p.ended() {
		return nil
	}
	at := innovationPage(p.ID)
	out := []*screensv1.PageAction{desk.Menu("Change", at+"/change")}
	if p.shown() {
		out = append(out, desk.Menu("Say how it is supported further", at+"/support"))
	}
	out = append(out, desk.Menu("Stop the project", at+"/stop"))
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
	found, err := readInnovations(v.ctx, v.s.db, `i.project_id = ANY($1) AND i.school_id = ANY($2) AND i.fy <= $3 AND (i.ended_at IS NULL OR to_char((i.ended_at AT TIME ZONE '`+homecountry.ZoneName+`') + interval '3 months', 'YYYY') >= $3) ORDER BY i.registered_at DESC, i.id`, projectsOf(list), schools, v.fy)
	if err != nil {
		return nil, err
	}
	kinds, err := readKinds(v.ctx, v.s.db, true)
	if err != nil {
		return nil, err
	}
	at, shown, supported := map[string]bool{}, 0, 0
	for _, p := range found {
		at[p.School] = true
		if p.shown() {
			shown++
		}
		if p.Stage == "supported" {
			supported++
		}
	}
	t := v.innovationTable("Student projects", "No student project is registered yet.", found, kinds)
	t.GetTable().Footnote = "A school can learn the skills without showing a project. No student is named, and a school's learners are its enrollment."
	return []*screensv1.PageBlock{regional.Strip("Student projects", regional.MetricOf("Projects", regional.Count(len(found)), "At "+regional.Plural(len(at), "school", "schools"), ""), regional.MetricOf("Exhibited", regional.Count(shown), "Shown at an exhibition", ""),
		regional.MetricOf("Supported further", regional.Count(supported), "After an exhibition", "")), t}, nil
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
		out = append(out, in{name: "stage", label: "Stage", kind: "select", value: p.Stage, must: true, pick: projectStages[:2], help: "It is exhibited once an exhibition it was shown at is completed."})
	}
	return append(out, in{name: "mentor", label: "Mentor", kind: "select", value: p.MentorUser, pick: staff, blank: "Somebody outside Edify"}, in{name: "mentor_name", label: "Mentor's name, if outside Edify", value: outside, long: 160})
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

// theInnovation is a project the coordinator works on; a save holds it.
func (c *call) theInnovation() (innovation, error) {
	id := orgstructure.LongID(c.Args[0])
	list, err := readInnovations(c, c.Q, `i.id::text = $1`, id)
	if err == nil && len(list) == 1 && c.saving {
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
	return &sheet{title: "Change the project", sub: p.SchoolName, submit: "Save", about: registering{was: p, staff: staff}, in: innovationFields(p, kinds, staff, !p.shown())}, nil
}

func saveInnovationChange(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(registering)
	mentor, name, err := c.somebody("mentor", x.staff, "mentor")
	if err != nil {
		return desk.Answer{}, err
	}
	stage := x.was.Stage
	if !x.was.shown() {
		stage = c.text("stage")
	}
	if err := c.twin(x.was.School, c.text("title"), x.was.ID); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.innovation SET title = $2, category = $3, about = $4, mentor = $5, mentor_user_id = $6, stage = $7, updated_at = $8 WHERE id = $1::uuid`, x.was.ID, c.text("title"), c.text("category"), c.text("about"), name, mentor, stage, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done("Saved.", innovationPage(x.was.ID)), c.Audit("edtech.innovation_changed", "EdTechInnovation", x.was.ID, map[string]any{"title": c.text("title"), "stage": stage, "before": x.was.Title, "stage_before": x.was.Stage, "mentor_before": x.was.Mentor})
}

// ── After the exhibition ────────────────────────────────────────────────────

func supportForm(c *call) (*sheet, error) {
	p, err := c.theInnovation()
	if err != nil {
		return nil, err
	}
	if !p.shown() {
		return nil, desk.Refuse("Only a project that was shown at an exhibition is supported further.")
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
// the country, those whose school it is and its mentor.
func (r *reader) seesProject(ctx context.Context, s *Service, p innovation) (bool, error) {
	if r.watches(p.Country) || p.MentorUser != "" && p.MentorUser == r.p.UserID {
		return true, nil
	}
	return r.visits(ctx, school{ID: p.School, Country: p.Country}, s.now())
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
	items := []*screensv1.PagePanelItem{facts("Stage", stage, "Category", kinds.Label(p.Category), "School ID", p.Code, "District", p.District, "Enrollment", regional.Count(p.Learners), "Mentor", p.Mentor, "Shown at", p.EventTitle)}
	if p.About != "" {
		items = append(items, heading("What it is about"), words(p.About))
	}
	if p.Support != "" {
		items = append(items, heading("Supported further"), words(p.Support))
	}
	if p.Event != "" && v.trades(p.Country) {
		items = append(items, links(&screensv1.PageLink{Text: "Open the exhibition", Href: Root + "/events/" + p.Event}))
	}
	return answer(h, panel("The project", "", items...)), nil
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
