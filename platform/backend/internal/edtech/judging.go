package edtech

import (
	"context"
	"encoding/json"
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

// Judging. Two judges or more mark every project, its result is their
// average, and as many as the exhibition has places for qualify. The Regional
// EdTech Lead confirms the results before anybody else is told.

func judgingForms() []act {
	at := "/events/" + ref
	return []act{
		{at + "/judge", judgeForm, saveJudge},
		{"/judges/" + ref + "/remove", judgeRemove, saveJudgeRemoval},
		{"/judges/" + ref + "/link", judgeLink, saveJudgeLink},
		{"/entries/" + ref + "/score", scoreForm, saveScore},
		{at + "/results", resultsForm, saveResults},
		{at + "/results/confirm", resultsAnswer(true), saveResultsAnswer(true)},
		{at + "/results/return", resultsAnswer(false), saveResultsAnswer(false)},
	}
}

// criteria are what a project is marked on, and what each part weighs of 100.
var criteria = []struct {
	key, label string
	weight     int
}{
	{"creativity", "Creativity and originality", 20}, {"problem", "The problem it identifies", 15}, {"use", "Practical use", 15}, {"technical", "Technical work", 15},
	{"thinking", "Critical thinking", 15}, {"benefit", "Benefit to the community or to education", 10}, {"presentation", "Presentation", 5}, {"ethics", "Ethical and responsible use", 5},
}

// leastJudges is how many mark a project before it has a result, and topMark
// the most a judge gives for one part.
const leastJudges, topMark = 2, 10

type entry struct {
	ID, Event, EventTitle, Results, Innovation, Title, Category string
	School, Code, SchoolName, District, Mentor                  string
	At                                                          time.Time
	Withdrawn                                                   bool
	Problem, Does, Document, Photo, Consent                     string
	Scores                                                      int
	Score                                                       *float64
	Place                                                       *int
	Qualified, Shown                                            bool
}

func readEntries(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]entry, error) {
	return rowsOf[entry](ctx, q, "reading the entries", `SELECT n.id::text, n.event_id::text, v.title, x.results, i.id::text, i.title, i.category, s.id, s.school_id, s.name, COALESCE(d.name, ''), i.mentor, n.submitted_at, n.withdrawn_at IS NOT NULL, n.problem, n.does, n.document, n.photo, n.consent,
  COALESCE(m.n, 0)::int, COALESCE(n.score, m.mean)::float8, n.place, n.qualified, n.shown
 FROM edtech.entry n JOIN edtech.innovation i ON i.id = n.innovation_id JOIN edtech.event v ON v.id = n.event_id JOIN edtech.exhibition x ON x.event_id = n.event_id JOIN school s ON s.id = i.school_id LEFT JOIN district d ON d.id = s.district_id
 LEFT JOIN LATERAL (SELECT count(*) AS n, round(avg(k.total), 2) AS mean FROM edtech.score k WHERE k.entry_id = n.id AND k.void_at IS NULL) m ON true WHERE `+where, args...)
}

// entriesOf are the projects in an exhibition's competition, best first.
func entriesOf(ctx context.Context, q orgstructure.Querier, event string) ([]entry, error) {
	return readEntries(ctx, q, `n.event_id = $1::uuid AND n.withdrawn_at IS NULL ORDER BY COALESCE(n.score, m.mean) DESC NULLS LAST, i.title, n.id`, event)
}

type judge struct {
	ID, Event, User, Name, Organisation string
	Marked                              int
}

const judgeSQL = `SELECT j.id::text, j.event_id::text, j.user_id, j.name, j.organisation, (SELECT count(*) FROM edtech.score k WHERE k.judge_id = j.id AND k.void_at IS NULL)::int FROM edtech.judge j WHERE j.removed_at IS NULL AND `

func readJudges(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]judge, error) {
	return rowsOf[judge](ctx, q, "reading the judges", judgeSQL+where+` ORDER BY j.name, j.id`, args...)
}

// barred is why each judge does not mark the projects of a school: they said
// they have a link to it, they mentored there, it is in their care, or their
// organisation trained it.
func barred(ctx context.Context, q orgstructure.Querier, event string) (map[[2]string]string, error) {
	list, err := rowsOf[struct{ Judge, School, Why string }](ctx, q, "reading the judges' links to schools", `WITH j AS (SELECT * FROM edtech.judge WHERE event_id = $1::uuid AND removed_at IS NULL), s AS (SELECT DISTINCT i.school_id AS id FROM edtech.entry n JOIN edtech.innovation i ON i.id = n.innovation_id WHERE n.event_id = $1::uuid AND n.withdrawn_at IS NULL)
 SELECT j.id::text, l.school_id, 'Declared a link: ' || l.what FROM j JOIN edtech.judge_link l ON l.judge_id = j.id
 UNION ALL SELECT DISTINCT j.id::text, i.school_id, 'Mentored a project there' FROM j JOIN edtech.innovation i ON i.school_id IN (SELECT id FROM s) AND (j.user_id <> '' AND i.mentor_user_id = j.user_id OR lower(i.mentor) = lower(j.name))
 UNION ALL SELECT j.id::text, c.id, 'The school is in their care' FROM j JOIN staff_profile o ON o.user_id = j.user_id AND j.user_id <> '' JOIN school c ON c.account_owner_id = o.id WHERE c.id IN (SELECT id FROM s)
 UNION ALL SELECT DISTINCT j.id::text, h.school_id, 'Their organisation works with the school' FROM j JOIN partner p ON lower(p.name) = lower(j.organisation) JOIN partner_assignment h ON h.partner_id = p.id AND h.status IS DISTINCT FROM 'returned_to_staff' WHERE h.school_id IN (SELECT id FROM s)`, event)
	out := map[[2]string]string{}
	for _, x := range list {
		if k := [2]string{x.Judge, x.School}; out[k] == "" {
			out[k] = x.Why
		}
	}
	return out, err
}

// given are the marks that count, by entry and judge.
type given struct {
	ID, Entry, Judge, JudgeName string
	Total                       float64
	Note, Sheet                 string
	Marks                       []byte
	At                          time.Time
}

func givenIn(ctx context.Context, q orgstructure.Querier, where string, args ...any) ([]given, error) {
	return rowsOf[given](ctx, q, "reading the marks", `SELECT k.id::text, k.entry_id::text, k.judge_id::text, j.name, k.total::float8, k.note, k.sheet, k.marks, k.given_at FROM edtech.score k JOIN edtech.judge j ON j.id = k.judge_id JOIN edtech.entry n ON n.id = k.entry_id WHERE k.void_at IS NULL AND `+where+` ORDER BY j.name, k.id`, args...)
}

func (v *view) marksTable(e entry) (*screensv1.PageBlock, error) {
	list, err := givenIn(v.ctx, v.s.db, `k.entry_id = $1::uuid`, e.ID)
	if err != nil {
		return nil, err
	}
	labels := []string{"Part", "#Weight"}
	rows := []*screensv1.PageRow{}
	marks := make([]map[string]int, len(list))
	for i, g := range list {
		labels = append(labels, "#"+g.JudgeName)
		if err := json.Unmarshal(g.Marks, &marks[i]); err != nil {
			return nil, fail("reading the marks", err)
		}
	}
	for _, c := range criteria {
		row := regional.RowOf(regional.Cell(c.label), regional.Cell(strconv.Itoa(c.weight)+"%"))
		for i := range list {
			row.Cells = append(row.Cells, regional.Cell(strconv.Itoa(marks[i][c.key])))
		}
		rows = append(rows, row)
	}
	total, notes := regional.RowOf(&screensv1.PageCell{Text: "Out of 100", Strong: true}, regional.Cell("100%")), []string{}
	for _, g := range list {
		t := g.Total
		total.Cells = append(total.Cells, &screensv1.PageCell{Text: points(&t), Strong: true})
		if g.Note != "" {
			notes = append(notes, g.JudgeName+": "+g.Note)
		}
	}
	if len(list) == 0 {
		rows = nil
	} else {
		rows = append(rows, total)
	}
	t := regional.Table("Marks in "+e.EventTitle, "No judge has marked it yet.", cols(labels...), rows)
	t.GetTable().Footnote = strings.Join(notes, " ")
	return t, nil
}

// ── The judges ──────────────────────────────────────────────────────────────

type judging struct {
	of    exhibition
	staff desk.Choices
	who   judge
}

func judgeForm(c *call) (*sheet, error) {
	x, err := c.changing()
	if err != nil {
		return nil, err
	}
	if err := x.unsettled(); err != nil {
		return nil, err
	}
	staff, err := c.countryStaff(x.Country)
	if err != nil {
		return nil, err
	}
	above := []*desk.Item{desk.Line("Staff mark the projects themselves. For somebody from outside, you enter the sheet they signed.")}
	if x.Lead == "approved" {
		above = append(above, desk.Note("The Regional EdTech Lead approved the judges, so they look again after this.", "warning"))
	}
	return &sheet{title: "Add a judge", sub: x.Title, submit: "Add", about: judging{of: x, staff: staff}, above: above, in: []in{{name: "judge", label: "Member of staff", kind: "select", pick: staff, blank: "Somebody outside Edify"}, {name: "judge_name", label: "Name, if outside Edify", long: 160}, {name: "organisation", label: "Their organisation", long: 160}}}, nil
}

func saveJudge(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(judging)
	user, name, err := c.somebody("judge", x.staff, "judge")
	if err != nil {
		return desk.Answer{}, err
	}
	organisation := c.text("organisation")
	if user != "" {
		organisation = "Edify"
	}
	var id string
	found, err := c.One(`INSERT INTO edtech.judge (event_id, user_id, name, organisation, added_by, added_at) VALUES ($1::uuid, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING RETURNING id::text`, []any{x.of.ID, user, name, organisation, c.Person.UserID, c.Now}, &id)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("%s is a judge already.", name)
	}
	if err := c.altered(x.of, true, false); err != nil {
		return desk.Answer{}, err
	}
	if user != "" {
		c.says("events", x.of.ID, "You are a judge", x.of.Title+", "+dayWords(x.of.On)+". Say first if you have a link to any school in it.", "normal", user)
	}
	return done("Added.", x.of.page()), c.Audit("edtech.judge_added", "EdTechEvent", x.of.ID, map[string]any{"judge": id, "name": name})
}

func (c *call) theJudge() (judging, error) {
	list, err := readJudges(c, c.Q, `j.id::text = $1`, orgstructure.LongID(c.Args[0]))
	if err != nil {
		return judging{}, err
	}
	if len(list) == 0 {
		return judging{}, closed()
	}
	x, err := c.theExhibition(list[0].Event)
	return judging{of: x, who: list[0]}, err
}

func judgeRemove(c *call) (*sheet, error) {
	x, err := c.theJudge()
	if err != nil {
		return nil, err
	}
	if !c.who.plans(x.of.Country) {
		return nil, closed()
	}
	if err := x.of.changeable(); err != nil {
		return nil, err
	}
	if err := x.of.unsettled(); err != nil {
		return nil, err
	}
	return &sheet{title: "Take the judge off", sub: x.who.Name, submit: "Take off", about: x, above: []*desk.Item{desk.Line("Marks they gave no longer count, and the Regional EdTech Lead looks at the judges again.")}, in: []in{{name: "why", label: "Why", must: true}}}, nil
}

func saveJudgeRemoval(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(judging)
	if _, err := c.Exec(`UPDATE edtech.judge SET removed_at = $2 WHERE id = $1::uuid`, x.who.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE edtech.score SET void_at = $2 WHERE judge_id = $1::uuid AND void_at IS NULL`, x.who.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.recount(x.of.ID); err != nil {
		return desk.Answer{}, err
	}
	if err := c.altered(x.of, true, false); err != nil {
		return desk.Answer{}, err
	}
	return done("Taken off.", x.of.page()), c.Audit("edtech.judge_removed", "EdTechEvent", x.of.ID, map[string]any{"judge": x.who.ID, "name": x.who.Name, "why": c.text("why")})
}

// recount puts the projects of a competition where their marks say they are.
func (c *call) recount(event string) error {
	_, err := c.Exec(`UPDATE edtech.innovation i SET stage = x.stage, updated_at = $2 FROM (SELECT n.innovation_id AS id, CASE WHEN (SELECT count(*) FROM edtech.score k WHERE k.entry_id = n.id AND k.void_at IS NULL) >= $3::int THEN 'judged' ELSE 'submitted' END AS stage
  FROM edtech.entry n WHERE n.event_id = $1::uuid AND n.withdrawn_at IS NULL) x WHERE i.id = x.id AND i.stage IN ('submitted', 'judged') AND i.stage <> x.stage`, event, c.Now, leastJudges)
	return err
}

// acts is whether the person acts for a judge: the judge themself, or the
// coordinator for somebody from outside.
func (r *reader) actsFor(j judge, country string) bool {
	if j.User != "" {
		return j.User == r.p.UserID
	}
	return r.plans(country)
}

func judgeLink(c *call) (*sheet, error) {
	x, err := c.theJudge()
	if err != nil {
		return nil, err
	}
	if !c.who.actsFor(x.who, x.of.Country) {
		return nil, closed()
	}
	if err := x.of.unsettled(); err != nil {
		return nil, err
	}
	pick, err := c.Pairs(`SELECT s.id, s.name || ' (' || s.school_id || ')' FROM edtech.exhibition_school e JOIN school s ON s.id = e.school_id WHERE e.event_id = $1::uuid AND NOT EXISTS (SELECT 1 FROM edtech.judge_link l WHERE l.judge_id = $2::uuid AND l.school_id = s.id) ORDER BY s.name, s.id`, x.of.ID, x.who.ID)
	if err != nil {
		return nil, err
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("No school is left to declare a link to.")
	}
	return &sheet{title: "Declare a link to a school", sub: x.who.Name, submit: "Declare it", about: x, above: []*desk.Item{desk.Line("Family, work or money. A judge with a link does not mark that school's projects.")}, in: []in{
		{name: "school", label: "School", kind: "select", must: true, pick: pick, blank: "Choose"}, {name: "what", label: "What the link is", kind: "textarea", must: true, long: 1000}}}, nil
}

func saveJudgeLink(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(judging)
	return done("Declared.", x.of.page()), c.declare(x, c.text("school"), c.text("what"))
}

// declare keeps a judge's link to a school; what they marked there before
// no longer counts.
func (c *call) declare(x judging, school, what string) error {
	if _, err := c.Exec(`INSERT INTO edtech.judge_link (judge_id, school_id, what, said_by, said_at) VALUES ($1::uuid, $2, $3, $4, $5) ON CONFLICT (judge_id, school_id) DO UPDATE SET what = excluded.what, said_by = excluded.said_by, said_at = excluded.said_at`, x.who.ID, school, what, c.Person.UserID, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE edtech.score k SET void_at = $3 FROM edtech.entry n JOIN edtech.innovation i ON i.id = n.innovation_id WHERE k.entry_id = n.id AND n.event_id = $4::uuid AND k.judge_id = $1::uuid AND i.school_id = $2 AND k.void_at IS NULL`, x.who.ID, school, c.Now, x.of.ID); err != nil {
		return err
	}
	if err := c.recount(x.of.ID); err != nil {
		return err
	}
	if x.who.User != "" {
		if err := c.tell(office{officeCoordinator, x.of.Country}, "", "events", x.of.ID, "A judge has a link to a school", x.who.Name+" does not mark its projects. Check that two judges are left.", "normal"); err != nil {
			return err
		}
	}
	return c.Audit("edtech.judge_link_declared", "EdTechEvent", x.of.ID, map[string]any{"judge": x.who.ID, "school": school, "what": what})
}

// ── Marks ───────────────────────────────────────────────────────────────────

type marking struct {
	judging
	entry entry
}

func scoreForm(c *call) (*sheet, error) {
	list, err := readEntries(c, c.Q, `n.id::text = $1 AND n.withdrawn_at IS NULL`, orgstructure.LongID(c.Args[0]))
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, closed()
	}
	x, err := c.theExhibition(list[0].Event)
	if err != nil {
		return nil, err
	}
	judges, err := readJudges(c, c.Q, `j.event_id = $1::uuid`, x.ID)
	if err != nil {
		return nil, err
	}
	want := orgstructure.LongID(c.Query.Get("judge"))
	i := slices.IndexFunc(judges, func(j judge) bool {
		return c.who.actsFor(j, x.Country) && (j.ID == want || c.Query.Get("judge") == "" && j.User != "")
	})
	if i < 0 {
		return nil, closed()
	}
	m := marking{judging{of: x, who: judges[i]}, list[0]}
	switch {
	case x.Status != "planned":
		return nil, desk.Refuse("This exhibition is %s.", lower1(eventStates[x.Status][0]))
	case x.Lead != "approved":
		return nil, desk.Refuse("The Regional EdTech Lead has to approve the judges and the categories first.")
	}
	if err := x.unsettled(); err != nil {
		return nil, err
	}
	why, err := barred(c, c.Q, x.ID)
	if err != nil {
		return nil, err
	}
	if w := why[[2]string{m.who.ID, m.entry.School}]; w != "" {
		return nil, desk.Refuse("%s does not mark this project. %s.", m.who.Name, strings.TrimSuffix(w, "."))
	}
	before, err := givenIn(c, c.Q, `k.entry_id = $1::uuid AND k.judge_id = $2::uuid`, m.entry.ID, m.who.ID)
	if err != nil {
		return nil, err
	}
	marks, note := map[string]int{}, ""
	if len(before) > 0 {
		note = before[0].Note
		if err := json.Unmarshal(before[0].Marks, &marks); err != nil {
			return nil, err
		}
	}
	f := &sheet{title: "Mark the project", sub: m.entry.Title + ", " + m.entry.SchoolName, submit: "Save the marks", about: m, above: []*desk.Item{desk.Facts("Judge", m.who.Name, "The problem it solves", m.entry.Problem, "What it does", m.entry.Does)}}
	for _, l := range [][3]string{{m.entry.Document, "Open the document", "submission"}, {m.entry.Photo, "Open the photo", "picture"}} {
		if l[0] != "" {
			f.above = append(f.above, desk.Link(l[1], Root+"/files/"+l[2]+"/"+m.entry.ID))
		}
	}
	linked := ""
	if len(before) > 0 {
		linked = "no"
	}
	f.in = []in{{name: "linked", label: "Is there any link to this school: family, work or money?", kind: "select", value: linked, must: true, pick: yesNo, blank: "Choose"}, {name: "what", label: "If yes, what the link is", long: 255, help: "Then leave the marks empty: another judge marks it."},
		{kind: headingLine, label: "Marks from 0 to " + strconv.Itoa(topMark)}}
	for _, k := range criteria {
		value := ""
		if len(before) > 0 {
			value = strconv.Itoa(marks[k.key])
		}
		f.in = append(f.in, in{name: "m_" + k.key, label: fmt.Sprintf("%s (%d%%)", k.label, k.weight), kind: "number", value: value, most: topMark})
	}
	f.in = append(f.in, in{name: "note", label: "What to tell the students", kind: "textarea", value: note, long: 2000})
	if m.who.User == "" {
		f.in = append(f.in, in{name: "sheet", label: "The sheet the judge signed", kind: "file", help: "It is needed with the marks."})
	}
	return f, nil
}

func saveScore(c *call, f *sheet) (desk.Answer, error) {
	m := f.about.(marking)
	if c.text("linked") == "yes" {
		if c.text("what") == "" {
			return desk.Answer{}, desk.Refuse("Say what the link is.")
		}
		return done("The link is declared, and somebody else marks this project.", m.of.page()), c.declare(m.judging, m.entry.School, c.text("what"))
	}
	marks, sum := map[string]any{}, int64(0)
	for _, k := range criteria {
		if c.text("m_"+k.key) == "" {
			return desk.Answer{}, desk.Refuse("Give a mark: %s.", lower1(k.label))
		}
		n := c.whole("m_" + k.key)
		marks[k.key] = n
		sum += n * int64(k.weight)
	}
	body, err := json.Marshal(marks)
	if err != nil {
		return desk.Answer{}, err
	}
	sheet, name, err := c.keep("sheet")
	if err != nil {
		return desk.Answer{}, err
	}
	if m.who.User == "" && sheet == "" {
		var kept string
		if _, err := c.One(`SELECT sheet FROM edtech.score WHERE entry_id = $1::uuid AND judge_id = $2::uuid AND void_at IS NULL`, []any{m.entry.ID, m.who.ID}, &kept); err != nil {
			return desk.Answer{}, err
		}
		if kept == "" {
			return desk.Answer{}, desk.Refuse("Attach the sheet the judge signed.")
		}
	}
	total := float64(sum) / topMark
	if _, err := c.Exec(`INSERT INTO edtech.score (entry_id, judge_id, marks, total, note, sheet, sheet_name, given_by, given_at) VALUES ($1::uuid, $2::uuid, $3, $4::float8::numeric, $5, $6, $7, $8, $9)
 ON CONFLICT (entry_id, judge_id) DO UPDATE SET marks = excluded.marks, total = excluded.total, note = excluded.note, sheet = COALESCE(NULLIF(excluded.sheet, ''), edtech.score.sheet), sheet_name = COALESCE(NULLIF(excluded.sheet_name, ''), edtech.score.sheet_name), given_by = excluded.given_by, given_at = excluded.given_at, void_at = NULL`,
		m.entry.ID, m.who.ID, body, total, c.text("note"), sheet, name, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.recount(m.of.ID); err != nil {
		return desk.Answer{}, err
	}
	return done(fmt.Sprintf("Saved: %s of 100.", points(&total)), m.of.page()), c.Audit("edtech.project_marked", "EdTechInnovation", m.entry.Innovation, map[string]any{"judge": m.who.ID, "marks": marks, "total": total})
}

// ── Results ─────────────────────────────────────────────────────────────────

type outcome struct {
	of      exhibition
	entries []entry
}

// ranked gives each project its place: equal scores share one.
func ranked(list []entry) []entry {
	out := slices.Clone(list)
	for i := range out {
		n := i + 1
		if i > 0 && *out[i].Score == *out[i-1].Score {
			n = *out[i-1].Place
		}
		out[i].Place = &n
	}
	return out
}

// settleable is what still stands between a competition and its results.
func (x exhibition) settleable(entries []entry) error {
	if len(entries) == 0 {
		return desk.Refuse("No project was submitted.")
	}
	few := []string{}
	for _, e := range entries {
		if e.Scores < leastJudges {
			few = append(few, e.Title)
		}
	}
	if len(few) > 0 {
		return desk.Refuse("Every project needs the marks of at least %d judges. Still to mark: %s.", leastJudges, someOf(few))
	}
	if n := x.Places; len(entries) > n && *entries[n-1].Score == *entries[n].Score {
		return desk.Refuse("%s and %s have the same score for the last of the %d places. Have another judge mark both, or change the number of places.", entries[n-1].Title, entries[n].Title, n)
	}
	return nil
}

func (x exhibition) resultLines(list []entry) *desk.Item {
	out := []string{}
	for i, e := range list {
		said := points(e.Score)
		if i < x.Places {
			said += ", qualifies"
		}
		out = append(out, fmt.Sprintf("%d. %s, %s", *e.Place, e.Title, e.SchoolName), said)
	}
	return desk.Lines(out...)
}

func resultsForm(c *call) (*sheet, error) {
	x, err := c.theExhibition(c.Args[0])
	if err != nil {
		return nil, err
	}
	if !c.who.plans(x.Country) {
		return nil, closed()
	}
	if err := x.unsettled(); err != nil {
		return nil, err
	}
	if x.Status != "planned" || x.Lead != "approved" {
		return nil, desk.Refuse("The Regional EdTech Lead has to approve the judging first.")
	}
	entries, err := entriesOf(c, c.Q, x.ID)
	if err != nil {
		return nil, err
	}
	if err := x.settleable(entries); err != nil {
		return nil, err
	}
	entries = ranked(entries)
	return &sheet{title: "Send the results", sub: x.Title, submit: "Send to the EdTech Lead", about: outcome{x, entries}, above: []*desk.Item{desk.Line("Nobody else is told before the Regional EdTech Lead confirms them. Marks cannot be changed while they wait."), x.resultLines(entries)}, in: []in{{name: "note", label: "Note", kind: "textarea", long: 2000}}}, nil
}

func saveResults(c *call, f *sheet) (desk.Answer, error) {
	o := f.about.(outcome)
	for _, e := range o.entries {
		if _, err := c.Exec(`UPDATE edtech.entry SET score = $2::float8::numeric, place = $3 WHERE id = $1::uuid`, e.ID, e.Score, e.Place); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`UPDATE edtech.exhibition SET results = 'waiting', results_at = $2 WHERE event_id = $1::uuid`, o.of.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.decide("exhibition", o.of.ID, "results", "results_sent", c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	if err := c.tell(office{officeLead, o.of.Country}, o.of.Region, "events", o.of.ID, "Competition results to confirm", o.of.Title+": "+regional.Plural(len(o.entries), "project", "projects")+".", "high"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent to the Regional EdTech Lead.", o.of.page()), c.Audit("edtech.results_sent", "EdTechEvent", o.of.ID, map[string]any{"projects": len(o.entries)})
}

func resultsAnswer(confirm bool) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		x, err := c.theExhibition(c.Args[0])
		if err != nil {
			return nil, err
		}
		if !c.who.leadsIn(x.Country) {
			return nil, closed()
		}
		if x.Results != "waiting" {
			return nil, desk.Refuse("No results wait for you here.")
		}
		entries, err := entriesOf(c, c.Q, x.ID)
		if err != nil {
			return nil, err
		}
		f := &sheet{title: "Confirm the results", sub: x.Title, submit: "Confirm", about: outcome{x, entries}, above: []*desk.Item{desk.Line("The country is told once you confirm."), x.resultLines(entries)}, in: []in{{name: "note", label: "Note", kind: "textarea", long: 2000}}}
		if !confirm {
			f.title, f.submit, f.above = "Return the results", "Return", f.above[1:]
			f.in = []in{{name: "note", label: "What has to be looked at again", kind: "textarea", must: true, long: 2000}}
		}
		return f, nil
	}
}

func saveResultsAnswer(confirm bool) func(*call, *sheet) (desk.Answer, error) {
	return func(c *call, f *sheet) (desk.Answer, error) {
		o := f.about.(outcome)
		x := o.of
		state, word := "returned", "results_returned"
		if confirm {
			state, word = "confirmed", "results_confirmed"
		}
		if _, err := c.Exec(`UPDATE edtech.exhibition SET results = $2, results_at = $3 WHERE event_id = $1::uuid`, x.ID, state, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if err := c.decide("exhibition", x.ID, "results", word, c.text("note")); err != nil {
			return desk.Answer{}, err
		}
		if !confirm {
			// The marks are open again, so the score is theirs once more.
			if _, err := c.Exec(`UPDATE edtech.entry SET score = NULL, place = NULL WHERE event_id = $1::uuid AND withdrawn_at IS NULL`, x.ID); err != nil {
				return desk.Answer{}, err
			}
			if err := c.tell(office{officeCoordinator, x.Country}, "", "events", x.ID, "Competition results returned", x.Title+": "+c.text("note"), "high"); err != nil {
				return desk.Answer{}, err
			}
			return done("Returned.", x.page()), c.Audit("edtech.results_returned", "EdTechEvent", x.ID, map[string]any{"note": c.text("note")})
		}
		if _, err := c.Exec(`UPDATE edtech.entry SET qualified = true WHERE event_id = $1::uuid AND withdrawn_at IS NULL AND place <= $2`, x.ID, x.Places); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE edtech.innovation i SET stage = 'qualified', updated_at = $2 FROM edtech.entry n WHERE n.innovation_id = i.id AND n.event_id = $1::uuid AND n.qualified AND n.withdrawn_at IS NULL`, x.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if err := c.tell(office{officeCoordinator, x.Country}, "", "events", x.ID, "Competition results confirmed", x.Title+": the results can be announced.", "high"); err != nil {
			return desk.Answer{}, err
		}
		of := map[string][]string{}
		for i, e := range o.entries {
			who, err := c.officerOf(e.School)
			if err != nil {
				return desk.Answer{}, err
			}
			for _, u := range who {
				said := e.Title + " did not qualify"
				if i < x.Places {
					said = e.Title + " qualified"
				}
				of[u] = append(of[u], said)
			}
		}
		for u, list := range of {
			c.says("innovations", "", "Competition results for your schools", x.Title+": "+someOf(list)+".", "normal", u)
		}
		return done("Confirmed.", x.page()), c.Audit("edtech.results_confirmed", "EdTechEvent", x.ID, map[string]any{"projects": len(o.entries), "places": x.Places})
	}
}
