package edtech

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Staff skills, set by the supervisor after seeing the work, and the
// training content, published after three reviews.

func peopleForms() []act {
	return []act{
		{"/skills/new", skillForm, saveSkill},
		{"/content/new", contentForm, saveContent},
		{"/content/" + ref + "/(technical|local|mission)/approve", contentAnswer(true), saveContentAnswer(true)},
		{"/content/" + ref + "/(technical|local|mission)/return", contentAnswer(false), saveContentAnswer(false)},
	}
}

var skills = desk.Choices{{"readiness", "Assessing readiness"}, {"coaching", "Coaching teachers"}, {"observing", "Observing use"}, {"checking", "Checking equipment"}, {"safe_use", "Safe and wise use"}, {"paying", "Explaining ways to pay"}}

var levels = desk.Choices{{"1", "1, has not done it"}, {"2", "2, does it with help"}, {"3", "3, does it alone"}, {"4", "4, does it well"}, {"5", "5, teaches others"}}

// coached is how many rounds of coaching come before the supervisor and HR
// talk about it.
const coached = 2

// team are the people a supervisor marks: those who report to them, and a
// Country Director's own Project Coordinators.
func (c *call) team() (desk.Choices, error) {
	return c.Pairs(`SELECT DISTINCT sp.id, u.name || ' (' || trim(regexp_replace(u.active_role, '([a-z])([A-Z])', '\1 \2', 'g')) || ')' FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL
 WHERE sp.deleted_at IS NULL AND u.id <> $1 AND u.active_role IN ('ProjectCoordinator', 'Program Lead', 'CCEO', 'RegionalEducationTechnologyLead')
  AND (EXISTS (SELECT 1 FROM staff_supervisor_assignment a JOIN staff_profile m ON m.id = a.supervisor_id WHERE a.supervisee_id = sp.id AND m.user_id = $1)
   OR u.active_role = 'ProjectCoordinator' AND $2 <> '' AND sp.country IN (SELECT alias FROM country_registry.country_alias WHERE country_id::text = $2)) ORDER BY 2, 1`, c.Person.UserID, c.heads())
}

// heads is the country a Country Director leads.
func (c *call) heads() string {
	if c.who.is(c.who.home.ID, roleCD) {
		return c.who.home.ID
	}
	return ""
}

func skillForm(c *call) (*sheet, error) {
	people, err := c.team()
	if err != nil {
		return nil, err
	}
	if len(people) == 0 {
		return nil, desk.Refuse("Only a supervisor marks skills, for the people who report to them.")
	}
	return &sheet{title: "Mark a skill", submit: "Save", about: people, above: []*desk.Item{desk.Line("Mark what you saw the person do. Attending a course does not raise a level.")}, in: []in{
		{name: "person", label: "Person", kind: "select", value: c.Query.Get("person"), must: true, pick: people, blank: "Choose"}, {name: "skill", label: "Skill", kind: "select", must: true, pick: skills, blank: "Choose"}, {name: "level", label: "Level", kind: "select", must: true, pick: levels, blank: "Choose"},
		{name: "seen", label: "What you saw, where and when", kind: "textarea", must: true, long: 4000}, {name: "coaching", label: "Coaching planned", kind: "textarea", long: 4000, help: "Needed below level " + strconv.Itoa(regional.Skilled) + "."}}}, nil
}

func saveSkill(c *call, f *sheet) (desk.Answer, error) {
	people := f.about.(desk.Choices)
	person, skill, level := c.text("person"), c.text("skill"), int(c.whole("level"))
	if level < regional.Skilled && c.text("coaching") == "" {
		return desk.Answer{}, desk.Refuse("Say what coaching is planned, because the level is below %d.", regional.Skilled)
	}
	// The rounds since the person last reached the level.
	round := 0
	if level < regional.Skilled {
		if _, err := c.One(`SELECT count(*) + 1 FROM edtech.skill_mark m WHERE m.staff_id = $1 AND m.skill = $2 AND m.at > COALESCE((SELECT max(at) FROM edtech.skill_mark WHERE staff_id = $1 AND skill = $2 AND level >= $3), '-infinity')`, []any{person, skill, regional.Skilled}, &round); err != nil {
			return desk.Answer{}, err
		}
		round = min(round, coached+1)
	}
	var id, country string
	if _, err := c.One(`SELECT COALESCE((SELECT al.country_id::text FROM staff_profile sp JOIN country_registry.country_alias al ON al.alias = sp.country WHERE sp.id = $1), '')`, []any{person}, &country); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.One(`INSERT INTO edtech.skill_mark (staff_id, country_id, skill, level, seen, coaching, round, by_user_id, at) VALUES ($1, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
		[]any{person, country, skill, level, c.text("seen"), c.text("coaching"), round, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	// HR's own list of skills holds the level too.
	name := "EdTech: " + lower1(skills.Label(skill))
	if _, err := c.Exec(`INSERT INTO hr_skill (id, created_at, updated_at, name) VALUES ($1, $2, $2, $3) ON CONFLICT (name) DO NOTHING`, cuid.New(), c.Now, name); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO hr_employee_skill (id, created_at, updated_at, staff_id, skill_id, level) SELECT $1, $2, $2, $3, s.id, $5 FROM hr_skill s WHERE s.name = $4 ON CONFLICT (staff_id, skill_id) DO UPDATE SET level = excluded.level, updated_at = excluded.updated_at`, cuid.New(), c.Now, person, name, level); err != nil {
		return desk.Answer{}, err
	}
	message := "Level saved."
	if round > coached {
		// Two rounds did not bring it: a conversation, which HR leads.
		hr, err := c.Holders("HumanResources", c.who.home.Name)
		if err != nil {
			return desk.Answer{}, err
		}
		c.says("skills", "", "Skill conversation needed", people.Label(person)+": "+lower1(skills.Label(skill))+" is still below level "+strconv.Itoa(regional.Skilled)+" after two rounds of coaching.", "normal", hr...)
		message = "Level saved. Two rounds of coaching have passed, so HR has been asked to talk about it with you."
	}
	return done(message), c.Audit("edtech.skill_marked", "StaffProfile", person, map[string]any{"skill": skill, "level": level, "round": round})
}

// skillsTable is how many people in each country reached the level in each
// skill. Names are for their own supervisors and HR.
func (v *view) skillsTable() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT al.country_id::text, m.skill, count(*) FILTER (WHERE m.level >= $2), count(*) FROM (SELECT DISTINCT ON (staff_id, skill) staff_id, skill, level FROM edtech.skill_mark ORDER BY staff_id, skill, at DESC, id) m
 JOIN staff_profile sp ON sp.id = m.staff_id AND sp.deleted_at IS NULL JOIN country_registry.country_alias al ON al.alias = sp.country WHERE al.country_id::text = ANY($1) GROUP BY 1, 2`, v.ids(), regional.Skilled)
	if err != nil {
		return nil, fail("reading the staff skills", err)
	}
	got := map[string][2]int{}
	var country, skill string
	var able, marked int
	if _, err := pgx.ForEachRow(rows, []any{&country, &skill, &able, &marked}, func() error { got[country+skill] = [2]int{able, marked}; return nil }); err != nil {
		return nil, fail("reading the staff skills", err)
	}
	labels, out := []string{"Country"}, []*screensv1.PageRow{}
	for _, s := range skills {
		labels = append(labels, "#"+s[1])
	}
	for _, p := range v.countries {
		cells := []*screensv1.PageCell{regional.Cell(p.Name)}
		for _, s := range skills {
			n := got[p.ID+s[0]]
			if n[1] == 0 {
				cells = append(cells, regional.Cell("Not marked"))
			} else {
				cells = append(cells, regional.Cell(regional.Of(n[0], n[1])))
			}
		}
		out = append(out, regional.RowOf(cells...))
	}
	t := regional.Table("Staff at level "+strconv.Itoa(regional.Skilled)+" or higher", "", cols(labels...), out)
	t.GetTable().Footnote = "Supervisors set the level after seeing the work. The figures here name nobody."
	return t, nil
}

// teamTable is a supervisor's own people and their levels.
func (v *view) teamTable() (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT u.name, sp.id, m.skill, m.level, m.round, m.at FROM (SELECT DISTINCT ON (staff_id, skill) * FROM edtech.skill_mark ORDER BY staff_id, skill, at DESC, id) m JOIN staff_profile sp ON sp.id = m.staff_id JOIN "user" u ON u.id = sp.user_id
 WHERE m.by_user_id = $1 OR u.id = $1 OR EXISTS (SELECT 1 FROM staff_supervisor_assignment a JOIN staff_profile b ON b.id = a.supervisor_id WHERE a.supervisee_id = sp.id AND b.user_id = $1) ORDER BY 1, 2, 3`, v.p.UserID)
	if err != nil {
		return nil, fail("reading the team's skills", err)
	}
	var name, id, skill string
	var level, round int
	var at time.Time
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&name, &id, &skill, &level, &round, &at}, func() error {
		state, tone := "Ready", "success"
		if level < regional.Skilled {
			state, tone = "Coaching, round "+strconv.Itoa(round)+" of "+strconv.Itoa(coached), "warning"
			if round > coached {
				state, tone = "Talk with HR", "danger"
			}
		}
		day := at
		out = append(out, regional.RowOf(&screensv1.PageCell{Text: name, Strong: true}, regional.Cell(skills.Label(skill)), regional.Cell(strconv.Itoa(level)), regional.Badge(state, tone), regional.Cell(regional.When(&day))))
		return nil
	}); err != nil {
		return nil, fail("reading the team's skills", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return regional.Table("EdTech skills of your team and yours", "", cols("Person", "Skill", "#Level", "State", "Marked"), out), nil
}

// Training content.

var contentParts = desk.Choices{{"technical", "Technical"}, {"local", "Local context"}, {"mission", "Mission and Bible integration"}}

type content struct {
	ID, Region, Title string
	Version           int
	Changes, File     string
	Status, Author    string
	At                time.Time
}

const contentSQL = `SELECT t.id::text, t.region_id::text, t.title, t.version, t.changes, t.file_name, t.status, t.created_by, t.created_at FROM edtech.content t WHERE `

// reviews is whether the person gives one of the three reviews: another
// lead or the Teacher Online Learning Manager the technical one, a country's
// Project Coordinator the local one, a Country Director or the RVP the
// mission one. Nobody reviews their own.
func (r *reader) reviewsContent(x content, part string) bool {
	if x.Author == r.p.UserID {
		return false
	}
	switch part {
	case "technical":
		return r.May(x.Region, orgstructure.EdTechManage) || r.May(x.Region, orgstructure.OnlineManage)
	case "local":
		return r.coordinates && r.home.Region.ID == x.Region
	}
	return r.home.Region.ID == x.Region && r.is(r.home.ID, roleCD) || r.May(x.Region, orgstructure.EdTechApprove)
}

func contentForm(c *call) (*sheet, error) {
	region := orgstructure.Region{}
	if list := c.who.leading(); len(list) > 0 {
		region = list[0]
	} else if c.who.coordinates {
		region = c.who.home.Region
	}
	if region.ID == "" {
		return nil, closed()
	}
	courses, err := c.Pairs(`SELECT id, display_name FROM activity_catalogue_item WHERE training_category = 'EdTech' AND status = 'active' ORDER BY display_name, id`)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Put training content to review", sub: region.Name, submit: "Send for review", about: region, above: []*desk.Item{desk.Line("It is used once the technical, local and mission reviews approve it. The version in use stays until then.")}, in: []in{
		{name: "title", label: "Title", must: true, long: 200, help: "The same title as before makes the next version."}, {name: "course", label: "Course", kind: "select", pick: courses, blank: "A new course"}, {name: "changes", label: "What is new in it", kind: "textarea", must: true, long: 4000}, {name: "file", label: "The guide", kind: "file", must: true}}}, nil
}

func saveContent(c *call, f *sheet) (desk.Answer, error) {
	r := f.about.(orgstructure.Region)
	var busy bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM edtech.content WHERE region_id = $1::uuid AND title = $2 AND status = 'review')`, []any{r.ID, c.text("title")}, &busy); err != nil {
		return desk.Answer{}, err
	}
	if busy {
		return desk.Answer{}, desk.Refuse("A version of this is already in review.")
	}
	stored, name, err := c.keep("file")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.content (region_id, catalogue_item_id, title, version, changes, file_name, stored_name, created_by, created_at) VALUES ($1::uuid, $2, $3::varchar, 1 + COALESCE((SELECT max(version) FROM edtech.content WHERE region_id = $1::uuid AND title = $3), 0), $4, $5, $6, $7, $8) RETURNING id::text`,
		[]any{r.ID, c.text("course"), c.text("title"), c.text("changes"), name, stored, c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	to := []string{}
	for _, x := range append([]office{{officeLead, ""}, {officeVP, ""}, {officeOnline, ""}}, perCountry(r, officeCoordinator, roleCD)...) {
		more, err := c.who.holders(c, x, r.ID)
		if err != nil {
			return desk.Answer{}, err
		}
		to = append(to, more...)
	}
	slices.Sort(to)
	c.says("content", "", "Training content to review", c.text("title")+". "+c.text("changes"), "normal", slices.Compact(to)...)
	return done("Sent for review.", Root+"/content"), c.Audit("edtech.content_sent", "EdTechContent", id, map[string]any{"title": c.text("title")})
}

func perCountry(r orgstructure.Region, roles ...string) []office {
	out := []office{}
	for _, x := range r.Countries {
		for _, role := range roles {
			out = append(out, office{role, x.ID})
		}
	}
	return out
}

func contentAnswer(approve bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		list, err := desk.Rows[content](c.Call, contentSQL+`t.id::text = $1`+c.lock("t"), orgstructure.LongID(c.Args[0]))
		if err != nil {
			return nil, err
		}
		part := c.Args[1]
		if len(list) == 0 || !c.who.reviewsContent(list[0], part) {
			return nil, closed()
		}
		x := list[0]
		var had bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM edtech.content_review WHERE content_id = $1::uuid AND part = $2)`, []any{x.ID, part}, &had); err != nil {
			return nil, err
		}
		if x.Status != "review" || had {
			return nil, desk.Refuse("This review is already given.")
		}
		f := &sheet{title: "Approve: " + lower1(contentParts.Label(part)), sub: x.Title + ", version " + strconv.Itoa(x.Version), submit: "Approve", about: x, above: []*desk.Item{desk.Line(x.Changes)}, in: []in{{name: "note", label: "Note", kind: "textarea", long: 2000}}}
		if !approve {
			f.title, f.submit = "Return: "+lower1(contentParts.Label(part)), "Return"
			f.in[0].label, f.in[0].must = "What has to change", true
		}
		return f, nil
	}
}

func saveContentAnswer(approve bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		x := f.about.(content)
		word := "approved"
		if !approve {
			word = "returned"
		}
		if _, err := c.Exec(`INSERT INTO edtech.content_review (content_id, part, decision, note, by_user_id, at) VALUES ($1::uuid, $2, $3, $4, $5, $6)`, x.ID, c.Args[1], word, c.text("note"), c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		message := upperFirst(word) + "."
		status := ""
		if !approve {
			status = "returned"
		} else {
			var n int
			if _, err := c.One(`SELECT count(*) FROM edtech.content_review WHERE content_id = $1::uuid AND decision = 'approved'`, []any{x.ID}, &n); err != nil {
				return desk.Answer{}, err
			}
			if n == len(contentParts) {
				status, message = "approved", "Approved. All three reviews are in, so this version is now the one to use."
				if _, err := c.Exec(`UPDATE edtech.content SET status = 'replaced' WHERE region_id = $1::uuid AND title = $2 AND status = 'approved'`, x.Region, x.Title); err != nil {
					return desk.Answer{}, err
				}
			}
		}
		if status != "" {
			if _, err := c.Exec(`UPDATE edtech.content SET status = $2 WHERE id = $1::uuid`, x.ID, status); err != nil {
				return desk.Answer{}, err
			}
		}
		if status != "" {
			c.says("content", "", "Training content "+status, x.Title+", version "+strconv.Itoa(x.Version)+". "+c.text("note"), "normal", x.Author)
		}
		return done(message, Root+"/content"), c.Audit("edtech.content_"+word, "EdTechContent", x.ID, map[string]any{"part": c.Args[1], "note": c.text("note")})
	}
}

// content is the page of the training content: the reviewers' own, for the
// Teacher Online Learning Manager too, whose field is not EdTech.
func (v *view) content([]string) (*screensv1.GetPageResponse, error) {
	h := v.header("EdTech Training Content", "What trainers use, and the three reviews each version needs before it is used.")
	if len(v.leading()) > 0 || v.coordinates {
		h.Actions = append(h.Actions, desk.Button("Put content to review", Root+"/content/new", true))
	}
	t, err := v.contentTable()
	if err != nil {
		return nil, err
	}
	return answer(h, t), nil
}

func (v *view) contentTable() (*screensv1.PageBlock, error) {
	ids := []string{}
	for _, r := range v.regionsOf() {
		ids = append(ids, r.ID)
	}
	rows, err := v.s.db.Query(v.ctx, contentSQL+`t.region_id::text = ANY($1) AND t.status <> 'replaced' ORDER BY t.title, t.version DESC`, ids)
	if err != nil {
		return nil, fail("reading the training content", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[content])
	if err != nil {
		return nil, fail("reading the training content", err)
	}
	seen, err := v.contentReviews(list)
	if err != nil {
		return nil, err
	}
	out := []*screensv1.PageRow{}
	for _, x := range list {
		state := map[string][2]string{"review": {"In review", "info"}, "returned": {"Returned", "danger"}, "approved": {"In use", "success"}}[x.Status]
		given := []string{}
		row := regional.RowOf(&screensv1.PageCell{Text: x.Title, Strong: true}, regional.Cell(strconv.Itoa(x.Version)), regional.Badge(state[0], state[1]), nil, regional.Cell(x.Changes), &screensv1.PageCell{Text: "Open", Href: Root + "/files/content/" + x.ID})
		for _, p := range contentParts {
			said := seen[x.ID+p[0]]
			if said != "" {
				given = append(given, p[1]+": "+said)
			} else if x.Status == "review" && v.reviewsContent(x, p[0]) {
				at := Root + "/content/" + x.ID + "/" + p[0]
				desk.Act(row, desk.Menu("Approve: "+lower1(p[1]), at+"/approve"), desk.Menu("Return: "+lower1(p[1]), at+"/return"))
			}
		}
		row.Cells[3] = regional.Cell(regional.OrNone(strings.Join(given, ", ")))
		out = append(out, row)
	}
	t := regional.Table("Training content", "No content has been put to review yet.", cols("Content", "#Version", "State", "Reviews", "What is new", "Guide"), out)
	return t, nil
}

func (v *view) contentReviews(list []content) (map[string]string, error) {
	ids := []string{}
	for _, x := range list {
		ids = append(ids, x.ID)
	}
	rows, err := v.s.db.Query(v.ctx, `SELECT content_id::text, part, decision FROM edtech.content_review WHERE content_id::text = ANY($1)`, ids)
	if err != nil {
		return nil, fail("reading the content reviews", err)
	}
	out := map[string]string{}
	var id, part, said string
	_, err = pgx.ForEachRow(rows, []any{&id, &part, &said}, func() error { out[id+part] = said; return nil })
	return out, err
}
