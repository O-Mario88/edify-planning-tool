package programlead

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Program quality: what was seen in the field, rated on a rubric the
// Regional Vice President approved. It is about the program's work. It is
// not a person's performance rating, and HR's pages never read it.

const qualityPage = Root + "/quality"

var qualityTabs = [][2]string{{"observations", "Observations"}, {"rubrics", "Rubrics"}}

var qualities = desk.Choices{{"visit", "School visit quality"}, {"training", "Training quality"}, {"classroom", "Classroom support quality"}, {"cluster", "Cluster meeting effectiveness"}, {"partner", "Partner implementation"}, {"ssa", "SSA application"},
	{"finance", "Financial health training"}, {"technology", "Technology integration"}, {"faith", "Christ-centered education"}, {"core", "Core package delivery"}, {"facilitation", "Staff facilitation"}, {"leadership", "School leadership engagement"},
	{"relevance", "Relevance of the intervention"}, {"evidence", "Evidence quality"}, {"followup", "Follow-up effectiveness"}}

// startingPoints are what a new rubric's form begins with, for the region to
// change. Nothing is rated on them until the Regional Vice President has
// approved the rubric they became.
var startingPoints = map[string][]string{
	"visit":        {"Purpose is clear: the school knew why the visit was made", "Weak SSA areas are addressed: the visit worked on the school's lowest areas", "School leader took part", "Next steps are agreed and written down"},
	"training":     {"Content is accurate", "Participants practise what they learn", "The right people attended", "Materials are used and left with the school", "Follow-up is planned"},
	"classroom":    {"Teacher was observed teaching", "Feedback is specific and kind", "Teacher tried the change", "Learners took part"},
	"cluster":      {"Most invited schools came", "Schools learned from each other", "The leader ran the meeting", "Decisions and next date are recorded"},
	"partner":      {"Work follows the agreed plan", "Work was done on the agreed day", "Evidence is complete", "The school is satisfied"},
	"ssa":          {"Results were explained to the school", "Activities match the weakest areas", "Progress on those areas is checked"},
	"finance":      {"Records are kept after the training", "Leader can explain the school's budget", "The school acts on its financial gaps"},
	"technology":   {"Devices work and are used", "Teachers use them in lessons", "Learners use them", "The school plans for upkeep"},
	"faith":        {"A biblical view is part of the lesson", "Staff model it", "Learners take part"},
	"core":         {"Visits and trainings are on schedule", "Each answers the school's plan", "The school's progress is recorded"},
	"facilitation": {"Prepared", "Explains clearly", "Involves everyone", "Keeps to time"},
	"leadership":   {"Leader takes part", "Leader follows the school's improvement plan", "Leader supports the teachers"},
	"relevance":    {"Answers a need the school named", "Answers a need the SSA shows", "Suits the school's means"},
	"evidence":     {"Complete", "Matches the activity", "Sent on time"},
	"followup":     {"Agreed actions were done", "The next visit checked them", "What is still open has a date"},
}

var ratings = desk.Choices{{"0", "Unassessed: not enough was seen"}, {"1", "1: Significant improvement required"}, {"2", "2: Improvement required"}, {"3", "3: Meets expectations"}, {"4", "4: Strong implementation"}, {"5", "5: Exemplary implementation"}, {"na", "N/A: does not apply"}}

func ratingWords(score *float64) string {
	if score == nil {
		return "Unassessed"
	}
	return map[int]string{1: "Significant improvement required", 2: "Improvement required", 3: "Meets expectations", 4: "Strong implementation", 5: "Exemplary implementation"}[max(1, min(5, int(*score+0.5)))]
}

func ratingTone(score *float64) string {
	switch {
	case score == nil:
		return "neutral"
	case *score < 1.5:
		return "danger"
	case *score < 2.5:
		return "warning"
	}
	return "success"
}

func qualityForms() []act {
	id := `([0-9a-f-]{36})`
	return []act{
		{"/quality/observe", observeForm, saveObservation},
		{"/quality/rubrics/new", rubricForm, saveRubric},
		{"/quality/rubrics/" + id + "/edit", rubricForm, saveRubric},
		{"/quality/rubrics/" + id + "/submit", rubricMove("Send for approval", "The Regional Vice President reads it and approves it or sends it back.", "", "draft", "returned"), moveRubric("submitted")},
		{"/quality/rubrics/" + id + "/approve", rubricMove("Approve rubric", "Observations of this kind are rated on it from now on. An earlier version stays with the observations made on it.", "", "submitted"), moveRubric("approved")},
		{"/quality/rubrics/" + id + "/return", rubricMove("Send back", "", "What has to change", "submitted"), moveRubric("returned")},
	}
}

// rubric is a set of points a kind of work is rated on.
type rubric struct {
	ID, Region, Category string
	Version              int
	Title, Status        string
	Least                int
	Author, Note         string
	Submitted, Decided   *time.Time
	Points               []point
}

type point struct {
	ID, Label, Look string
}

// pointField is a point's field on the observation form; a field's name
// holds no dash.
func pointField(p point) string { return "point_" + orgstructure.ShortID(p.ID) }

const rubricSQL = `SELECT b.id::text, b.region_id::text, b.category, b.version, b.title, b.status, b.least, COALESCE(u.name, ''), b.note, b.submitted_at, b.decided_at FROM program_lead.rubric b LEFT JOIN "user" u ON u.id = b.created_by WHERE `

func readRubrics(ctx ctxt, q orgstructure.Querier, where string, args ...any) ([]rubric, error) {
	rows, err := q.Query(ctx, rubricSQL+where, args...)
	if err != nil {
		return nil, fail("reading the rubrics", err)
	}
	list, at := []rubric{}, map[string]int{}
	var x rubric
	if _, err := pgx.ForEachRow(rows, []any{&x.ID, &x.Region, &x.Category, &x.Version, &x.Title, &x.Status, &x.Least, &x.Author, &x.Note, &x.Submitted, &x.Decided}, func() error {
		at[x.ID] = len(list)
		list = append(list, x)
		return nil
	}); err != nil {
		return nil, fail("reading the rubrics", err)
	}
	ids := make([]string, len(list))
	for i, b := range list {
		ids[i] = b.ID
	}
	type row struct{ Rubric, ID, Label, Look string }
	points, err := collect[row](ctx, q, "reading the rubrics' points", `SELECT rubric_id::text, id::text, label, look_for FROM program_lead.rubric_point WHERE rubric_id::text = ANY($1) ORDER BY rubric_id, place`, ids)
	for _, p := range points {
		b := &list[at[p.Rubric]]
		b.Points = append(b.Points, point{p.ID, p.Label, p.Look})
	}
	return list, err
}

// rubricForm writes a version: a new rubric, or a change to one not yet
// approved. An approved one is never changed; its next version replaces it.
func rubricForm(c *call) (*sheet, error) {
	regions := slices.DeleteFunc(c.who.regionList(), func(r orgstructure.Region) bool { return !c.who.leadsRegion(r.ID) })
	if len(regions) == 0 {
		return nil, closed()
	}
	f := &sheet{title: "New rubric", submit: "Save rubric"}
	b := rubric{Region: regions[0].ID, Category: c.Query.Get("category"), Least: 3}
	if len(c.Args) > 0 {
		list, err := readRubrics(c, c.Q, `b.id::text = $1`+c.lock("b"), c.Args[0])
		if err != nil {
			return nil, err
		}
		if len(list) == 0 || !c.who.leadsRegion(list[0].Region) || list[0].Status == "submitted" {
			return nil, closed()
		}
		b = list[0]
		f.title = "Change rubric"
		if b.Status == "approved" || b.Status == "replaced" {
			f.title, f.sub = "New version", "The approved version stays in use until this one is approved."
		}
	}
	lines := []string{}
	for _, p := range b.Points {
		line := p.Label
		if p.Look != "" {
			line += ": " + p.Look
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		lines = startingPoints[b.Category]
	}
	category := in{name: "category", label: "What it rates", kind: "select", must: true, pick: qualities, value: b.Category, blank: "Choose what it rates"}
	if len(c.Args) > 0 {
		category.pick = desk.Choices{{b.Category, qualities.Label(b.Category)}}
	}
	f.about = b
	f.in = []in{category, {name: "title", label: "Name", must: true, long: 200, value: b.Title, place: "For example, Training quality 2027"},
		{name: "points", label: "Points to rate, one on each line", kind: "textarea", must: true, value: strings.Join(lines, "\n"), help: "After a colon you may add what to look for. Up to 20 points, each rated from 1 to 5."},
		{name: "least", label: "Points that must be rated before there is a score", kind: "number", must: true, least: 1, most: 20, value: strconv.Itoa(b.Least), help: "With fewer rated, the observation says Unassessed instead of a number."}}
	return f, nil
}

func saveRubric(c *call, f *sheet) (desk.Answer, error) {
	b, none := f.about.(rubric), desk.Answer{}
	points := [][2]string{}
	for _, line := range strings.Split(c.text("points"), "\n") {
		label, look, _ := strings.Cut(strings.TrimSpace(line), ":")
		if label = strings.TrimSpace(label); label != "" {
			points = append(points, [2]string{label, strings.TrimSpace(look)})
		}
	}
	if len(points) == 0 || len(points) > 20 {
		return none, desk.Refuse("Write between 1 and 20 points, one on each line.")
	}
	for _, p := range points {
		if len([]rune(p[0])) > 200 || len([]rune(p[1])) > 500 {
			return none, desk.Refuse("Keep each point under 200 characters, and what to look for under 500.")
		}
	}
	least := int(c.whole("least"))
	if least > len(points) {
		return none, desk.Refuse("There are %d points, so at most %d can be needed for a score.", len(points), len(points))
	}
	// Every save is a version of its own: what was rated keeps its points.
	if b.ID != "" && (b.Status == "draft" || b.Status == "returned") {
		if _, err := c.Exec(`UPDATE program_lead.rubric SET status = 'replaced' WHERE id::text = $1`, b.ID); err != nil {
			return none, err
		}
	}
	var id string
	if _, err := c.One(`INSERT INTO program_lead.rubric (region_id, category, version, title, least, created_by, created_at) SELECT $1::uuid, $2::varchar, COALESCE(max(version), 0) + 1, $3, $4, $5, $6 FROM program_lead.rubric WHERE region_id = $1::uuid AND category = $2::varchar RETURNING id::text`,
		[]any{b.Region, c.text("category"), c.text("title"), least, c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	for i, p := range points {
		if _, err := c.Exec(`INSERT INTO program_lead.rubric_point (rubric_id, place, label, look_for) VALUES ($1::uuid, $2, $3, $4)`, id, i+1, p[0], p[1]); err != nil {
			return none, err
		}
	}
	return done("Rubric saved as a draft.", qualityPage+"?tab=rubrics"), c.Audit("program_lead.rubric_saved", "ProgramRubric", id, map[string]any{"category": c.text("category"), "points": len(points)})
}

func rubricMove(title, line, note string, from ...string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		list, err := readRubrics(c, c.Q, `b.id::text = $1`+c.lock("b"), c.Args[0])
		if err != nil {
			return nil, err
		}
		if len(list) == 0 || !slices.Contains(from, list[0].Status) {
			return nil, closed()
		}
		b := list[0]
		// The author's side sends it; only the Regional Vice President decides.
		if from[0] == "submitted" && !c.who.Leads(b.Region) || from[0] == "draft" && !c.who.leadsRegion(b.Region) {
			return nil, closed()
		}
		f := &sheet{title: title, sub: b.Title, submit: title, about: b}
		if line != "" {
			f.above = append(f.above, desk.Line(line))
		}
		list1 := []string{}
		for i, p := range b.Points {
			list1 = append(list1, strconv.Itoa(i+1), strings.TrimSpace(p.Label+". "+p.Look))
		}
		f.above = append(f.above, desk.Facts(append(list1, "Needed for a score", fmt.Sprintf("%d of %d points", b.Least, len(b.Points)))...))
		if note != "" {
			f.in = []in{{name: "note", label: note, kind: "textarea", must: true, long: 1000}}
		}
		return f, nil
	}
}

func moveRubric(to string) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		b, none := f.about.(rubric), desk.Answer{}
		sql, args := `UPDATE program_lead.rubric SET status = $2, note = $3, decided_by = $4, decided_at = $5 WHERE id::text = $1`, []any{b.ID, to, c.text("note"), c.Person.UserID, c.Now}
		if to == "submitted" {
			sql, args = `UPDATE program_lead.rubric SET status = $2, submitted_at = $3 WHERE id::text = $1`, []any{b.ID, to, c.Now}
		}
		if to == "approved" {
			if _, err := c.Exec(`UPDATE program_lead.rubric SET status = 'replaced' WHERE region_id = $1::uuid AND category = $2 AND status = 'approved'`, b.Region, b.Category); err != nil {
				return none, err
			}
		}
		if _, err := c.Exec(sql, args...); err != nil {
			return none, err
		}
		if to == "submitted" {
			vp, _ := c.who.Structure.VicePresident(b.Region)
			c.says("rubric", b.ID, "Rubric for your approval: "+b.Title, qualities.Label(b.Category)+", "+regional.Plural(len(b.Points), "point", "points")+".", "normal", vp.UserID)
		} else {
			c.says("rubric", b.ID, "Rubric "+to+": "+b.Title, c.text("note"), "normal", usersOf(c.who.holdersOf(b.Region, "", orgstructure.RPL))...)
		}
		return done(map[string]string{"submitted": "Sent to the Regional Vice President.", "approved": "Rubric approved.", "returned": "Sent back."}[to]), c.Audit("program_lead.rubric_"+to, "ProgramRubric", b.ID, map[string]any{"title": b.Title, "note": c.text("note")})
	}
}

// seen is what an observation is made on.
type seen struct {
	x      subject
	at     place
	rubric rubric
	to     desk.Choices
}

// observeForm rates one record on the approved rubric of the kind chosen.
func observeForm(c *call) (*sheet, error) {
	r, category := c.who, c.Query.Get("category")
	f := &sheet{title: "New observation", submit: "Save observation"}
	s := seen{}
	var err error
	places := r.places(r.leads)
	if len(places) == 0 {
		return nil, closed()
	}
	if about := c.Query.Get("about"); about != "" {
		if s.x, err = r.about(c, about, c.year()); err != nil {
			return nil, err
		}
		if !r.leads(s.x.Country) {
			return nil, closed()
		}
		s.at, _ = r.placeOf(s.x.Country)
		f.above = []*desk.Item{desk.Facts("What was observed", s.x.Name, "Country", s.at.Name, "Responsible", regional.OrNone(s.x.Responsible))}
	} else {
		list := countryChoices(places)
		value := ""
		if len(places) == 1 {
			value = places[0].ID
		}
		f.in = append(f.in, in{name: "country", label: "Country", kind: "select", must: true, pick: list, value: value, blank: "Choose a country"},
			in{name: "school", label: "School ID", long: 60, help: "When it was at one school. Leave it empty when it is about the country."})
		s.at = places[0]
		if picked := c.Values.Text("country"); c.saving && list.Has(picked) {
			s.at, _ = r.placeOf(picked)
			reference := "country:" + picked
			if code := strings.TrimSpace(c.Values.Text("school")); code != "" {
				var id string
				if found, err := c.One(`SELECT id FROM school WHERE upper(school_id) = upper($1) AND deleted_at IS NULL`, []any{code}, &id); err != nil {
					return nil, err
				} else if !found {
					return nil, desk.Refuse("No school has the ID %s.", code)
				}
				reference = "school:" + id
			}
			if s.x, err = r.about(c, reference, c.year()); err != nil {
				return nil, err
			}
			if s.x.Country != picked {
				return nil, desk.Refuse("%s is not in %s.", s.x.Name, s.at.Name)
			}
		}
	}
	list, err := readRubrics(c, c.Q, `b.region_id = $1::uuid AND b.category = $2 AND b.status = 'approved'`, s.at.Region.ID, category)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("There is no approved rubric for this yet. Write one and send it to the Regional Vice President first.")
	}
	s.rubric = list[0]
	f.sub = qualities.Label(category)
	if s.x.Kind != "" && c.saving || c.Query.Get("about") != "" {
		activities, err := pairs(c, c.Q, "reading what was done", `SELECT a.id, COALESCE(NULLIF(a.activity_name_snapshot, ''), initcap(replace(a.activity_type, '_', ' '))) || COALESCE(', ' || to_char(a.planned_date, 'FMDD Mon YYYY'), '') FROM activity a
 WHERE a.deleted_at IS NULL AND a.planned_date <= $3 AND a.planned_date > $3::date - 365 AND (($1 = 'school' AND a.school_id = $2) OR ($1 = 'cluster' AND a.cluster_id = $2) OR ($1 = 'activity' AND a.id = $2)) ORDER BY a.planned_date DESC, a.id LIMIT 60`, s.x.Kind, s.x.ID, c.Today())
		if err != nil {
			return nil, err
		}
		if len(activities) > 0 {
			value := ""
			if s.x.Kind == "activity" {
				value = s.x.ID
			}
			f.in = append(f.in, in{name: "activity", label: "Activity observed", kind: "select", pick: activities, value: value, blank: "None in particular"})
		}
	}
	f.in = append(f.in, in{name: "observed_on", label: "Day observed", kind: "date", must: true, past: true, value: c.Today().Format(time.DateOnly)}, in{kind: headingLine, label: s.rubric.Title})
	for _, p := range s.rubric.Points {
		f.in = append(f.in, in{name: pointField(p), label: p.Label, kind: "select", must: true, pick: ratings, value: "0", help: p.Look})
	}
	if s.to, err = r.recipients(c, []place{s.at}); err != nil {
		return nil, err
	}
	f.in = append(f.in, in{name: "strengths", label: "What was strong", kind: "textarea", must: true}, in{name: "gaps", label: "What needs work", kind: "textarea", must: true}, in{name: "seen", label: "What this rests on", kind: "textarea", must: true, place: "What you saw, who you spoke to, what you read"},
		in{name: "attachment", label: "Photo or document", kind: "file"}, in{kind: headingLine, label: "Corrective action, when one is needed"},
		in{name: "action", label: "Action needed", kind: "textarea"}, in{name: "to", label: "Who answers for it", kind: "select", pick: s.to, blank: "Choose who answers", help: "Sent as a follow-up. The Country Director passes it on inside the country."},
		in{name: "due_date", label: "Due date", kind: "date", ahead: true, value: ""})
	f.about = s
	return f, nil
}

func saveObservation(c *call, f *sheet) (desk.Answer, error) {
	s, none := f.about.(seen), desk.Answer{}
	action, to, due := c.text("action"), c.text("to"), c.day("due_date")
	if (action != "" || to != "" || due != nil) && (action == "" || to == "" || due == nil) {
		return none, desk.Refuse("A corrective action needs the action, who answers for it and a due date.")
	}
	sum, rated := 0, 0
	for _, p := range s.rubric.Points {
		if n, err := strconv.Atoi(c.text(pointField(p))); err == nil && n > 0 {
			sum += n
			rated++
		}
	}
	var score *float64
	if rated >= s.rubric.Least {
		score = mean(float64(sum), rated)
	}
	x := s.x
	activity, partner, staff := c.text("activity"), "", ""
	if x.Kind == "partner" {
		partner = x.ID
	}
	if activity == "" && x.Kind == "activity" {
		activity = x.ID
	}
	owner := x.Owner
	if activity != "" {
		var did, by string
		if _, err := c.One(`SELECT COALESCE(assigned_partner_id, ''), COALESCE(responsible_staff_id, '') FROM activity WHERE id = $1`, []any{activity}, &did, &by); err != nil {
			return none, err
		}
		if did != "" {
			partner = did
		}
		if by != "" {
			owner = by
		}
	}
	if owner == "" {
		owner = x.Lead
	}
	if owner != "" {
		if _, err := c.One(`SELECT user_id FROM staff_profile WHERE id = $1 OR user_id = $1`, []any{owner}, &staff); err != nil {
			return none, err
		}
	}
	day := *c.day("observed_on")
	var id string
	if _, err := c.One(`INSERT INTO program_lead.observation (region_id, country_id, rubric_id, category, about_kind, about_id, about_name, district, activity_id, staff_user_id, partner_id, observed_on, fy, strengths, gaps, evidence, score, rated, observed_by, created_at)
 VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6::varchar, $7, COALESCE((SELECT d.name FROM school s JOIN district d ON d.id = s.district_id WHERE s.id = $6::varchar), ''), NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''), $11, $12, $13, $14, $15, $16, $17, $18, $19) RETURNING id::text`,
		[]any{s.at.Region.ID, s.at.ID, s.rubric.ID, s.rubric.Category, x.Kind, x.ID, short(x.Name, 255), activity, staff, partner, day, schooldirectory.FYOfDay(day), c.text("strengths"), c.text("gaps"), c.text("seen"), score, rated, c.Person.UserID, c.Now}, &id); err != nil {
		return none, err
	}
	for _, p := range s.rubric.Points {
		var n *int
		v := c.text(pointField(p))
		if k, err := strconv.Atoi(v); err == nil && k > 0 {
			n = &k
		}
		if _, err := c.Exec(`INSERT INTO program_lead.observation_rating (observation_id, point_id, rating, applies) VALUES ($1::uuid, $2::uuid, $3, $4)`, id, p.ID, n, v != "na"); err != nil {
			return none, err
		}
	}
	if err := c.keepFile("observation", id, "attachment"); err != nil {
		return none, err
	}
	if action != "" {
		delete(c.Values, "attachment") // The observation has the file already.
		if _, err := c.assign(follow{Region: s.at.Region.ID, Country: s.at.ID, Ask: "correct", Issue: "quality", Source: qualityPage + "/" + id, AboutKind: x.Kind, AboutID: x.ID, AboutName: x.Name, Responsible: x.Responsible, Gap: c.text("gaps"), Figures: x.Figures,
			OriginKind: "observation", OriginID: id, Title: short(qualities.Label(s.rubric.Category)+": "+x.Name, 200), Instruction: action, Expected: "The gap observed is closed.", Urgency: "normal", Assignee: to, Due: *due, EvidenceRequired: true}); err != nil {
			return none, err
		}
	}
	c.says("observation", id, "Quality observed: "+x.Name, qualities.Label(s.rubric.Category)+". "+ratingWords(score)+".", "normal", usersOf(c.who.holdersOf(s.at.Region.ID, s.at.ID, orgstructure.CD))...)
	return done("Observation saved.", qualityPage+"/"+id), c.Audit("program_lead.observation_made", "ProgramObservation", id, map[string]any{"category": s.rubric.Category, "about": x.Kind + ":" + x.ID, "rated": rated})
}

// keepFile keeps a sent file with a record of these pages.
func (c *call) keepFile(kind, id, field string) error {
	if c.Values.Text(field) == "" {
		return nil
	}
	file, err := c.document(field)
	if err != nil {
		return err
	}
	_, err = c.Exec(`INSERT INTO program_lead.kept_file (of_kind, of_id, file_name, stored_name, content_type, by_user_id, at) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7)`, kind, id, short(file.Name, 255), file.Stored, file.MIME, c.Person.UserID, c.Now)
	return err
}

// observation is one look at the program's work.
type observation struct {
	ID, Country, Rubric, Category, AboutKind, AboutID, AboutName, District string
	Activity, Staff, Partner                                               string
	On                                                                     time.Time
	Strengths, Gaps, Evidence                                              string
	Score                                                                  *float64
	Rated, Points                                                          int
	Observer                                                               string
	Open                                                                   int
}

func (v *view) observations(where string, args ...any) ([]observation, error) {
	return collect[observation](v.ctx, v.s.db, "reading the observations", `SELECT o.id::text, o.country_id::text, o.rubric_id::text, o.category, o.about_kind, o.about_id, o.about_name, o.district, COALESCE(o.activity_id, ''), COALESCE(s.name, ''), COALESCE(p.name, ''), o.observed_on, o.strengths, o.gaps, o.evidence, o.score::float8, o.rated,
 (SELECT count(*)::int FROM program_lead.rubric_point k WHERE k.rubric_id = o.rubric_id), COALESCE(u.name, ''),
 (SELECT count(*)::int FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id WHERE f.origin_kind = 'observation' AND f.origin_id = o.id AND x.status NOT IN ('verified', 'cancelled'))
 FROM program_lead.observation o LEFT JOIN "user" u ON u.id = o.observed_by LEFT JOIN "user" s ON s.id = o.staff_user_id LEFT JOIN partner p ON p.id = o.partner_id WHERE `+where, args...)
}

// reviewsWork is whether they read what was observed and reviewed in a
// country: the region's program leaders and its own Country Director.
func (r *reader) reviewsWork(country string) bool { return r.watches(country) || r.directs(country) }

func (v *view) quality(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 {
		return v.observed(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	h := v.header("Quality Assurance", "What was seen in schools, trainings and partners' work, rated on approved rubrics. It is not a staff performance rating.")
	if v.tab == "rubrics" {
		return v.rubrics(h)
	}
	category := v.query.Get("category")
	list, err := v.observations(`o.fy = $1 AND o.country_id::text = ANY($2) AND ($3 = '' OR o.category = $3) ORDER BY o.observed_on DESC, o.id`, v.fy, idsOf(v.countries), category)
	if err != nil {
		return nil, err
	}
	in, err := readRubrics(v.ctx, v.s.db, `b.status = 'approved' AND b.region_id::text = ANY($1) ORDER BY b.category`, regionIDs(v.regionsOf()))
	if err != nil {
		return nil, err
	}
	type sum struct {
		n, rated, open int
		total          float64
	}
	at := map[string]*sum{}
	rows := []*screensv1.PageRow{}
	for _, o := range list {
		s := at[o.Category]
		if s == nil {
			s = &sum{}
			at[o.Category] = s
		}
		s.n++
		s.open += o.Open
		if o.Score != nil {
			s.rated++
			s.total += *o.Score
		}
		who := o.Staff
		if o.Partner != "" {
			who = o.Partner
		}
		rows = append(rows, regional.RowOf(regional.Link(o.AboutName, qualityPage+"/"+o.ID), regional.Cell(v.nameOf(o.Country)), regional.Cell(qualities.Label(o.Category)), regional.Cell(regional.OrNone(who)), regional.Cell(dayWords(o.On)), regional.Cell(regional.Decimal(o.Score)), regional.Badge(ratingWords(o.Score), ratingTone(o.Score)), num(o.Open)))
	}
	kinds := []*screensv1.PageRow{}
	for _, q := range qualities {
		i := slices.IndexFunc(in, func(b rubric) bool { return b.Category == q[0] })
		s := at[q[0]]
		if s == nil {
			s = &sum{}
		}
		if i < 0 && s.n == 0 {
			continue
		}
		var avg *float64
		if s.rated > 0 {
			avg = mean(s.total, s.rated)
		}
		row := regional.RowOf(regional.Link(q[1], v.at(qualityPage, "category", q[0])), num(s.n), regional.Cell(regional.Decimal(avg)), regional.Badge(ratingWords(avg), ratingTone(avg)), num(s.open))
		if i >= 0 && v.may(v.leads) {
			desk.Act(row, desk.Button("Observe", qualityPage+"/observe?category="+q[0]+"&fy="+v.fy, false))
		}
		kinds = append(kinds, row)
	}
	h.Actions = append(h.Actions, v.export())
	summary := regional.Table("By kind of work", "No rubric is approved yet. Write one under Rubrics and send it to the Regional Vice President.", []*screensv1.PageColumn{regional.Col("Kind"), regional.Num("Observations"), regional.Num("Average"), regional.Col("Rating"), regional.Num("Follow-ups open")}, kinds)
	summary.GetTable().Footnote = "An average is of the observations with enough points rated. The others say Unassessed and are left out."
	return answer(h, v.filters(pick("category", "Kind", "Every kind", category, qualities)), summary, regional.Paged("Observations", "Nothing observed yet this year.", []*screensv1.PageColumn{regional.Col("What was observed"), regional.Col("Country"), regional.Col("Kind"), regional.Col("Who did the work"), regional.Col("Day"), regional.Num("Score"), regional.Col("Rating"), regional.Num("Follow-ups open")}, rows, v.query, "quality_page")), nil
}

// observable are the kinds of work a record can be observed for.
var observable = map[string][]string{
	"school":   {"visit", "classroom", "core", "ssa", "finance", "technology", "faith", "leadership", "relevance", "followup"},
	"cluster":  {"cluster"},
	"partner":  {"partner"},
	"activity": {"visit", "training", "classroom", "facilitation", "relevance", "evidence"},
}

// observing are the observations the reader can start from a record: one for
// each approved rubric that fits it.
func (v *view) observing(x subject) ([]*screensv1.PageAction, error) {
	kinds := observable[x.Kind]
	if len(kinds) == 0 {
		return nil, nil
	}
	at, _ := v.placeOf(x.Country)
	in, err := readRubrics(v.ctx, v.s.db, `b.status = 'approved' AND b.region_id::text = $1 AND b.category = ANY($2) ORDER BY b.category`, at.Region.ID, kinds)
	out := []*screensv1.PageAction{}
	for _, b := range in {
		out = append(out, desk.Menu("Observe: "+lower1(qualities.Label(b.Category)), qualityPage+"/observe?"+url.Values{"category": {b.Category}, "about": {x.ref()}, "fy": {v.fy}}.Encode()))
	}
	if x.Kind != "activity" {
		out = append(out, desk.Menu("Record a good practice", practicePage+"/new?"+url.Values{"about": {x.ref()}}.Encode()))
	}
	return out, err
}

func regionIDs(list []orgstructure.Region) []string {
	out := []string{}
	for _, r := range list {
		out = append(out, r.ID)
	}
	return out
}

// regionList is every region of the structure.
func (r *reader) regionList() []orgstructure.Region { return r.Structure.Regions }

func (v *view) rubrics(h *screensv1.PageHeader) (*screensv1.GetPageResponse, error) {
	list, err := readRubrics(v.ctx, v.s.db, `b.region_id::text = ANY($1) AND b.status <> 'replaced' ORDER BY b.category, b.version DESC`, regionIDs(v.regionsOf()))
	if err != nil {
		return nil, err
	}
	leads := slices.ContainsFunc(v.regionsOf(), func(r orgstructure.Region) bool { return v.leadsRegion(r.ID) })
	if leads {
		h.Actions = append(h.Actions, desk.Button("New rubric", qualityPage+"/rubrics/new", true))
	}
	rows, missing := []*screensv1.PageRow{}, []*screensv1.PageRow{}
	have := map[string]bool{}
	for _, b := range list {
		have[b.Category] = true
		tone := map[string]string{"approved": "success", "submitted": "warning", "returned": "danger"}[b.Status]
		state := map[string]string{"approved": "In use", "submitted": "Waiting for approval", "returned": "Sent back", "draft": "Draft"}[b.Status]
		row := regional.RowOf(regional.Cell(qualities.Label(b.Category)), regional.Cell(b.Title), num(b.Version), num(len(b.Points)), num(b.Least), regional.Cell(b.Author), regional.Badge(state, tone))
		facts := []string{}
		for i, p := range b.Points {
			facts = append(facts, "Point "+strconv.Itoa(i+1), strings.TrimSpace(p.Label+". "+p.Look))
		}
		if b.Note != "" {
			facts = append(facts, "Note", b.Note)
		}
		row.Details = factsOf(facts...).Facts
		at := qualityPage + "/rubrics/" + b.ID
		if leads && b.Status != "submitted" {
			desk.Act(row, desk.Menu(map[bool]string{true: "New version", false: "Change"}[b.Status == "approved"], at+"/edit"))
		}
		if leads && (b.Status == "draft" || b.Status == "returned") {
			desk.Act(row, desk.Button("Send for approval", at+"/submit", false))
		}
		if v.Leads(b.Region) && b.Status == "submitted" {
			desk.Act(row, desk.Button("Approve", at+"/approve", false), desk.Menu("Send back", at+"/return"))
		}
		rows = append(rows, row)
	}
	for _, q := range qualities {
		if !have[q[0]] {
			row := regional.RowOf(regional.Cell(q[1]))
			if leads {
				desk.Act(row, desk.Button("Write rubric", qualityPage+"/rubrics/new?category="+q[0], false))
			}
			missing = append(missing, row)
		}
	}
	return answer(h, regional.Table("Rubrics", "No rubric written yet.", []*screensv1.PageColumn{regional.Col("Kind"), regional.Col("Name"), regional.Num("Version"), regional.Num("Points"), regional.Num("Needed for a score"), regional.Col("Written by"), regional.Col("State")}, rows),
		regional.Table("Kinds of work without a rubric", "Every kind has one.", []*screensv1.PageColumn{regional.Col("Kind")}, missing)), nil
}

func (v *view) observed(id string) (*screensv1.GetPageResponse, error) {
	list, err := v.observations(`o.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.reviewsWork(list[0].Country) {
		return nil, pagegate.ErrNotAvailable
	}
	o := list[0]
	h := &screensv1.PageHeader{Eyebrow: v.nameOf(o.Country), Title: o.AboutName, Description: qualities.Label(o.Category) + ", " + dayWords(o.On), BackLabel: "Quality Assurance", BackHref: qualityPage, Badges: []*screensv1.PageBadge{{Text: ratingWords(o.Score), Tone: ratingTone(o.Score)}}}
	if v.leads(o.Country) {
		about := subject{Kind: o.AboutKind, ID: o.AboutID}
		if about.Kind == "partner" {
			about.ID += "@" + o.Country
		}
		h.Actions = append(h.Actions, v.raise("Follow up", about, "quality", "origin", "observation", "origin_id", o.ID))
		if o.Staff != "" {
			h.Actions = append(h.Actions, desk.Button("Recommend development", peoplePage+"/needs/new?observation="+o.ID, false))
		}
	}
	type rated struct {
		Label, Look string
		Rating      *int
		Applies     bool
	}
	points, err := collect[rated](v.ctx, v.s.db, "reading an observation's ratings", `SELECT p.label, p.look_for, r.rating, r.applies FROM program_lead.observation_rating r JOIN program_lead.rubric_point p ON p.id = r.point_id WHERE r.observation_id::text = $1 ORDER BY p.place`, id)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, p := range points {
		mark := regional.Badge("Unassessed", "neutral")
		if !p.Applies {
			mark = regional.Badge("N/A", "neutral")
		} else if p.Rating != nil {
			s := float64(*p.Rating)
			mark = regional.Badge(ratings.Label(strconv.Itoa(*p.Rating)), ratingTone(&s))
		}
		rows = append(rows, regional.RowOf(regional.Cell(p.Label), regional.Cell(regional.OrNone(p.Look)), mark))
	}
	files, err := v.keptFiles("observation", id)
	if err != nil {
		return nil, err
	}
	follow, err := v.origin("observation", id)
	if err != nil {
		return nil, err
	}
	table := regional.Table("Ratings", "", []*screensv1.PageColumn{regional.Col("Point"), regional.Col("What to look for"), regional.Col("Rating")}, rows)
	table.GetTable().Footnote = regional.Of(o.Rated, o.Points) + " points were rated."
	return answer(h, factBlock("District", o.District, "Who did the work", o.Staff, "Partner", o.Partner, "Observed by", o.Observer, "Score", regional.Decimal(o.Score)), table,
		panel("What was seen", "", slices.Concat(said("Strong", o.Strengths), said("Needs work", o.Gaps), said("What this rests on", o.Evidence))...), files, follow), nil
}

// origin are the follow-ups raised from a record.
func (v *view) origin(kind, id string) (*screensv1.PageBlock, error) {
	list, err := v.follows(v.ctx, `f.root_id IS NULL AND f.origin_kind = $1 AND f.origin_id::text = $2 ORDER BY x.due_date, x.id`, kind, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return v.followTable("Follow-ups", "", list), nil
}

// keptFiles are the files kept with a record of these pages.
func (v *view) keptFiles(kind, id string) (*screensv1.PageBlock, error) {
	type file struct {
		ID, Name, Who string
		At            time.Time
	}
	list, err := collect[file](v.ctx, v.s.db, "reading a record's files", `SELECT k.id::text, k.file_name, COALESCE(u.name, ''), k.at FROM program_lead.kept_file k LEFT JOIN "user" u ON u.id = k.by_user_id WHERE k.of_kind = $1 AND k.of_id::text = $2 ORDER BY k.at, k.id`, kind, id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Link(x.Name, Root+"/files/kept/"+x.ID), regional.Cell(x.Who), regional.Cell(regional.When(&x.At))))
	}
	return regional.Table("Files", "", []*screensv1.PageColumn{regional.Col("File"), regional.Col("By"), regional.Col("Date")}, rows), nil
}
