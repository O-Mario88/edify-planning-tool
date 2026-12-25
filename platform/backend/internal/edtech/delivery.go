package edtech

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
)

// What a partner says when it finishes a program's work
// (docs/migration/195-edtech-partner-work.md): the questions of its own
// program, and the devices it found at the school. Impact Assessment reads
// both, with what looks wrong, before it confirms the work.

// visit is one activity a partner does for a program.
type visit struct {
	Activity, Project, Code, Work, Status, Partner string
	School, SchoolName                             string
	Online                                         bool
	Quarter                                        int
	FY, Evidence                                   string
	FollowUps                                      int
	// Also are the other programs whose follow-up was added to the visit.
	Also []string
	// Kinds are the categories of students' projects.
	Kinds desk.Choices `db:"-"`
}

const visitSQL = `SELECT a.id, g.project_id, g.code, COALESCE(NULLIF(x.work, ''), CASE COALESCE(h.purpose_of_visit, '') WHEN 'in_school_training' THEN 'training' WHEN 'training_follow_up' THEN 'observe' WHEN 'equipment_visit' THEN 'check'
   ELSE CASE WHEN a.activity_type = 'training_follow_up_visit' THEN 'observe' WHEN a.activity_type LIKE '%training%' THEN 'training' ELSE 'check' END END),
  a.status, COALESCE(a.assigned_partner_id, ''), s.id, s.name, COALESCE(a.programme_delivery_mode, '') = 'online', COALESCE(x.quarter, 0), COALESCE(x.fy, ''), COALESCE(x.evidence, ''), COALESCE(x.follow_ups, 0), ARRAY(SELECT k.code::text FROM edtech.follow_up f JOIN edtech.program k ON k.project_id = f.project_id WHERE f.activity_id = a.id AND f.dropped_at IS NULL AND f.project_id <> g.project_id ORDER BY 1)
 FROM activity a JOIN school s ON s.id = a.school_id
 LEFT JOIN LATERAL (SELECT p.id, p.project_id, p.partner_id, p.purpose_of_visit, p.training_course_id FROM partner_assignment p WHERE p.scheduled_activity_id = a.id ORDER BY p.created_at DESC, p.id LIMIT 1) h ON true
 LEFT JOIN edtech.assignment x ON x.assignment_id = h.id JOIN edtech.program g ON g.project_id = COALESCE(h.project_id, a.project_id)
 WHERE a.id = $1 AND a.deleted_at IS NULL AND a.delivery_type = 'partner'`

// visitOf is the program's work, or nil for any other.
func visitOf(ctx context.Context, q orgstructure.Querier, activity string) (*visit, error) {
	list, err := rowsOf[visit](ctx, q, "reading the partner's work", visitSQL, activity)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	list[0].Kinds, err = readKinds(ctx, q, true)
	return &list[0], err
}

func (v *visit) training() bool { return workOf(v.Work).Purpose == activities.ProgramTraining }

func (v *visit) followUp() bool { return workOf(v.Work).Purpose == activities.ProgramFollowUp }

// ── The questions ───────────────────────────────────────────────────────────

var projectKinds = desk.Choices{{"robotics", "Robotics"}, {"coding", "Coding"}, {"agriculture", "Agriculture"}, {"environment", "Environment"}, {"education", "Education"}, {"business", "Business"}, {"ai", "Artificial intelligence"},
	{"digital", "Digital creativity"}, {"community", "Community problems"}, {"assistive", "Assistive technology"}, {"other", "Other"}}

var projectStages = desk.Choices{{"idea", "Idea"}, {"building", "Building"}, {"exhibited", "Exhibited"}, {"supported", "Supported further"}}

const askTeachers, askReached, askUsed = "p_teachers", "p_reached", "p_used"

func askFor(name, label string) in { return in{name: name, label: label, must: true} }

func askMuch(name, label string) in {
	return in{name: name, label: label, kind: "textarea", must: true, long: 2000}
}

func askCount(name, label string) in {
	return in{name: name, label: label, kind: "number", must: true, most: 100000}
}

// questions are the program's own, beside the day, who attended, the
// evidence, the problems and the advice that every activity is asked for, and
// those of a follow-up added to the visit.
func (v *visit) questions() []in {
	out := v.asked()
	for _, i := range sawFields(v.Also, v.Kinds) {
		if !slices.ContainsFunc(out, func(o in) bool { return o.name == i.name }) {
			out = append(out, i)
		}
	}
	return out
}

func (v *visit) asked() []in {
	support := in{name: "p_support", label: "Support still needed", kind: "textarea", long: 2000}
	switch {
	case v.followUp():
		hours := askCount("p_hours", "Hours a week the devices are used")
		hours.most, hours.long = 168, -1
		return append(sawFields([]string{v.Code}, v.Kinds), askMuch("p_changed", "What changed since the training"), askMuch("p_skills", "Skills teachers are using"), askFor("p_devices", "Devices they are using"), hours, support)
	case !v.training():
		return []in{askMuch("p_done", "What was done"), support}
	}
	of := []in{{name: askTeachers, label: "Teachers at the school, in all", kind: "number", must: true, least: 1, most: 1000, help: "Not only those who came."}}
	switch v.Code {
	case "eft":
		return append(of, askFor("p_modules", "Modules taught"), askMuch("p_skills", "Skills teachers showed"), askCount(askReached, "Teachers who reached the level expected"))
	case "eit":
		return append(of, askFor("p_subjects", "Subjects and classes"), askFor("p_technology", "Technology used"), askCount(askUsed, "Teachers who used it in a lesson"))
	case "eic":
		return append(of, askMuch("p_skills", "Skills taught"), askFor("p_mentor", "Mentor"), in{name: "p_project", label: "Title of the students' project", help: "Leave it empty while there is none."},
			in{name: "p_kind", label: "Kind of project", kind: "select", pick: v.Kinds, blank: "No project yet"}, in{name: "p_stage", label: "Stage of the project", kind: "select", pick: projectStages, blank: "No project yet"})
	case "olp":
		return append(of, askCount("p_started", "Teachers who started"),
			in{name: "p_technical", label: "Technical problems", kind: "textarea", long: 2000})
	}
	return of
}

// said are the answers as a person reads them, label and answer.
func (v *visit) said(answers map[string]string) []string {
	out := []string{}
	for _, i := range v.questions() {
		if a := answers[i.name]; a != "" {
			if i.kind == "select" {
				a = i.pick.Label(a)
			}
			out = append(out, i.label, a)
		}
	}
	return out
}

func answersOf(ctx context.Context, q orgstructure.Querier, activity string) (map[string]string, error) {
	out := map[string]string{}
	list, err := rowsOf[struct{ Body []byte }](ctx, q, "reading the partner's answers", `SELECT answers FROM edtech.answer WHERE activity_id = $1`, activity)
	if err != nil || len(list) == 0 {
		return out, err
	}
	if err := json.Unmarshal(list[0].Body, &out); err != nil {
		return nil, fail("reading the partner's answers", err)
	}
	return out, nil
}

// Asks are the program's questions for the form that hands the work in
// (formdesk.Programs).
func (s *Service) Asks(c *desk.Call, activity string) ([]*desk.Item, error) {
	v, err := visitOf(c, c.Q, activity)
	if err != nil || v == nil {
		return nil, err
	}
	before, err := answersOf(c, c.Q, activity)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{}
	if !v.Online {
		found, err := found(c, c.Q, activity)
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			out = append(out, desk.Note(devicesFirst, "warning"))
		}
	}
	out = append(out, desk.Heading(kindOf(v.Code).Title))
	for _, i := range v.questions() {
		i.value = before[i.name]
		out = append(out, i.draw())
	}
	return out, nil
}

const devicesFirst = "Record the devices you found at the school first. The button is on this activity's page."

// Answers reads the answers, and gives back what keeps them in the same save
// as the work itself (formdesk.Programs).
func (s *Service) Answers(c *desk.Call, activity string) (func(context.Context, pgx.Tx) error, error) {
	v, err := visitOf(c, c.Q, activity)
	if err != nil || v == nil {
		return nil, err
	}
	x := &call{Call: c, s: s, sent: map[string]string{}}
	f := &sheet{in: append(v.questions(), in{name: "actual_observations", label: "Problems met. Write none if there were none", kind: "textarea", must: true}, in{name: "follow_up_note", label: "What you advise next", kind: "textarea", must: true})}
	if err := x.read(f); err != nil {
		return nil, err
	}
	came, _ := strconv.Atoi(c.Values.Text("teachers_attended"))
	for name, words := range map[string]string{askReached: "reached the level expected", askUsed: "used it in a lesson"} {
		if n := x.whole(name); int(n) > came {
			return nil, desk.Refuse("%d teachers %s, but %d attended. Check the two numbers.", n, words, came)
		}
	}
	if err := x.sawRight(); err != nil {
		return nil, err
	}
	delete(x.sent, "actual_observations")
	delete(x.sent, "follow_up_note")
	body, err := json.Marshal(x.sent)
	if err != nil {
		return nil, fail("keeping the partner's answers", err)
	}
	by, now := c.Person.UserID, c.Now
	return func(ctx context.Context, tx pgx.Tx) error {
		if !v.Online {
			n, err := tx.Exec(ctx, `UPDATE edtech.device_report SET status = 'sent', sent_by = $2, sent_at = $3, decided_by = NULL, decided_at = NULL WHERE activity_id = $1 AND status IN ('draft', 'returned', 'sent')`, activity, by, now)
			if err != nil {
				return fail("sending the devices", err)
			}
			if n.RowsAffected() == 0 {
				return &activities.Refusal{Message: devicesFirst}
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO edtech.answer (activity_id, project_id, school_id, program, work, answers, sent_by, sent_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
 ON CONFLICT (activity_id) DO UPDATE SET answers = excluded.answers, work = excluded.work, sent_by = excluded.sent_by, sent_at = excluded.sent_at, status = 'sent', decided_by = NULL, decided_at = NULL`,
			activity, v.Project, v.School, v.Code, v.Work, body, by, now); err != nil {
			return fail("keeping the partner's answers", err)
		}
		return nil
	}, nil
}

// ── The devices ─────────────────────────────────────────────────────────────

const noDevices = "none"

func deviceKinds() desk.Choices {
	out := desk.Choices{}
	for _, a := range schoolevidence.AssetChoices() {
		out = append(out, a)
	}
	return out
}

// device is one line of a visit's report: a kind of device, the loan's own
// apart from the rest.
type device struct {
	Kind                                   string
	OnLoan                                 bool
	Listed, Found, Working, InUse, Damaged int
	Status                                 string
	// told is whether the partner has counted it, not only the records.
	Told bool
}

func (d device) name() string {
	if d.Kind == noDevices {
		return "No devices"
	}
	out := deviceKinds().Label(d.Kind)
	if d.OnLoan {
		out += ", on the loan"
	}
	return out
}

func (d device) key() string {
	if d.OnLoan {
		return d.Kind + "_loan"
	}
	return d.Kind
}

// differs is a count that is not what the records say.
func (d device) differs() bool { return d.Kind != noDevices && d.Listed != d.Found }

func (d device) says() string {
	if d.Kind == noDevices {
		return "The school has none."
	}
	return fmt.Sprintf("%d found, %d working, %d in use, %d damaged or missing. The records say %d.", d.Found, d.Working, d.InUse, d.Damaged, d.Listed)
}

func found(ctx context.Context, q orgstructure.Querier, activity string) ([]device, error) {
	return rowsOf[device](ctx, q, "reading the devices found", `SELECT kind, on_loan, listed, found, working, in_use, damaged, status, true FROM edtech.device_report WHERE activity_id = $1 AND status <> 'removed' ORDER BY on_loan DESC, kind`, activity)
}

// listed is what is known to be at the school, a loan's own first: the
// confirmed records, and what an earlier visit found beside them.
func listed(ctx context.Context, q orgstructure.Querier, school string) ([]device, error) {
	return rowsOf[device](ctx, q, "reading the school's devices", `WITH `+regional.Gear("gear", "school_id = $1", "'-infinity'::date", false)+`
 SELECT g.kind, k.on_loan, k.n, 0, 0, 0, 0, '', false FROM gear g CROSS JOIN LATERAL (VALUES (true, g.loaned), (false, g.units - g.loaned)) k (on_loan, n) WHERE k.n > 0 ORDER BY 2 DESC, 1`, school)
}

// lines puts what was counted on what the records list.
func (c *call) lines(v *visit) ([]device, error) {
	out, err := listed(c, c.Q, v.School)
	if err != nil {
		return nil, err
	}
	told, err := found(c, c.Q, v.Activity)
	if err != nil {
		return nil, err
	}
	for _, t := range told {
		if i := slices.IndexFunc(out, func(d device) bool { return d.key() == t.key() }); i >= 0 {
			t.Listed = out[i].Listed
			out[i] = t
		} else {
			t.Listed = 0
			out = append(out, t)
		}
	}
	return out, nil
}

func deliveryForms() []act {
	return []act{{"/programs/visits/" + key + "/devices", devicesForm, saveDevices}}
}

func devicesPath(activity string) string { return programsPage + "/visits/" + activity + "/devices" }

// theirs is the program's work of the partner asking, still open to it.
func (c *call) theirs(activity string) (*visit, error) {
	v, err := visitOf(c, c.Q, activity)
	if err != nil {
		return nil, err
	}
	partners, err := partnerassigned.PartnerIDs(c, c.Q, c.Person)
	if err != nil {
		return nil, err
	}
	if v == nil || v.Partner == "" || !slices.Contains(partners, v.Partner) || c.Person.InActingAppointment {
		return nil, closed()
	}
	schools, err := partnerassigned.MemberSchools(c, c.Q, c.Person)
	if err != nil {
		return nil, err
	}
	if schools != nil && !slices.Contains(schools, v.School) {
		return nil, closed()
	}
	return v, nil
}

type counting struct {
	visit *visit
	lines []device
}

func countFields(key string, d device) []in {
	of := func(name, label string, n int) in {
		i := in{name: name + "_" + key, label: label, kind: "number", must: true, most: 100000}
		if d.Told {
			i.value = strconv.Itoa(n)
		}
		return i
	}
	return []in{of("found", "How many are there", d.Found), of("working", "Working", d.Working), of("in_use", "In use", d.InUse), of("damaged", "Damaged or missing", d.Damaged)}
}

func devicesForm(c *call) (*sheet, error) {
	v, err := c.theirs(c.Args[0])
	if err != nil {
		return nil, err
	}
	if c.saving {
		// Two phones of one team keep one count.
		if _, err := c.Exec(`SELECT 1 FROM edtech.program WHERE project_id = $1 FOR UPDATE`, v.Project); err != nil {
			return nil, err
		}
	}
	switch {
	case v.Online:
		return nil, desk.Refuse("This training is online, so there are no devices to count.")
	case !activities.CanBeHandedIn(v.Status):
		return nil, desk.Refuse("The devices are counted after the activity has started and before it is submitted.")
	}
	lines, err := c.lines(v)
	if err != nil {
		return nil, err
	}
	f := &sheet{title: "Devices at the school", sub: v.SchoolName, submit: "Save devices", about: counting{v, lines}, above: []*desk.Item{desk.Line("Count what is at the school today. Impact Assessment sees this before confirming your work.")}}
	other := deviceKinds()
	for _, d := range lines {
		if d.Kind == noDevices {
			continue
		}
		words := d.name()
		if d.Listed > 0 {
			words += fmt.Sprintf(" (the records say %d)", d.Listed)
		}
		f.in = append(f.in, in{kind: headingLine, label: words})
		fields := countFields(d.key(), d)
		for i := range fields {
			// Ticking that there are none answers for every kind.
			fields[i].must = !c.saving || !c.Values.On(noDevices)
		}
		f.in = append(f.in, fields...)
		if !d.OnLoan {
			other = slices.DeleteFunc(slices.Clone(other), func(x [2]string) bool { return x[0] == d.Kind })
		}
	}
	more := countFields("more", device{})
	for i := range more {
		more[i].must = false
	}
	rest := "Devices not listed above"
	if len(f.in) == 0 {
		rest = "What you found"
	}
	f.in = append(f.in, in{kind: headingLine, label: rest}, in{name: "more", label: "Kind of device", kind: "select", pick: other, blank: "Nothing to add", help: "For a second kind, save and open this again."})
	f.in = append(f.in, more...)
	f.in = append(f.in, in{name: noDevices, label: "The school has no devices at all", kind: "checkbox", value: tickedOn(slices.ContainsFunc(lines, func(d device) bool { return d.Kind == noDevices }))})
	return f, nil
}

func tickedOn(on bool) string {
	if on {
		return "on"
	}
	return ""
}

func saveDevices(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(counting)
	none, more := c.Values.On(noDevices), c.text("more")
	keep := []device{}
	read := func(d device, key string) (device, error) {
		d.Found, d.Working, d.InUse, d.Damaged = int(c.whole("found_"+key)), int(c.whole("working_"+key)), int(c.whole("in_use_"+key)), int(c.whole("damaged_"+key))
		switch {
		case d.Working > d.Found:
			return d, desk.Refuse("%s: %d work, but only %d are there. Check the two numbers.", d.name(), d.Working, d.Found)
		case d.InUse > d.Working:
			return d, desk.Refuse("%s: %d are in use, but only %d work. Check the two numbers.", d.name(), d.InUse, d.Working)
		case d.Damaged > max(d.Found, d.Listed):
			return d, desk.Refuse("%s: %d are damaged or missing, which is more than there are. Check the number.", d.name(), d.Damaged)
		case d.Working+d.Damaged < d.Listed && d.Found < d.Listed:
			return d, desk.Refuse("%s: the records say %d and you found %d. Count those not there as damaged or missing.", d.name(), d.Listed, d.Found)
		}
		return d, nil
	}
	for _, d := range x.lines {
		if d.Kind == noDevices {
			continue
		}
		if none && c.text("found_"+d.key()) == "" {
			d.Found, d.Working, d.InUse, d.Damaged = 0, 0, 0, d.Listed
			keep = append(keep, d)
			continue
		}
		d, err := read(d, d.key())
		if err != nil {
			return desk.Answer{}, err
		}
		keep = append(keep, d)
	}
	if more != "" {
		if c.text("found_more") == "" || c.text("working_more") == "" || c.text("in_use_more") == "" || c.text("damaged_more") == "" {
			return desk.Answer{}, desk.Refuse("Fill in all four numbers for the devices you are adding.")
		}
		d, err := read(device{Kind: more}, "more")
		if err != nil {
			return desk.Answer{}, err
		}
		if d.Found == 0 {
			return desk.Answer{}, desk.Refuse("Say how many there are of the devices you are adding.")
		}
		keep = append(keep, d)
	} else if c.text("found_more") != "" {
		return desk.Answer{}, desk.Refuse("Choose the kind of device you are adding.")
	}
	there := slices.ContainsFunc(keep, func(d device) bool { return d.Found > 0 })
	switch {
	case none && there:
		return desk.Answer{}, desk.Refuse("You counted devices and said there are none. Untick the last line, or put 0.")
	case none:
		keep = append(keep, device{Kind: noDevices})
	case len(keep) == 0:
		return desk.Answer{}, desk.Refuse("Add the devices you found, or tick that the school has none.")
	}
	if _, err := c.Exec(`UPDATE edtech.device_report SET status = 'removed' WHERE activity_id = $1`, x.visit.Activity); err != nil {
		return desk.Answer{}, err
	}
	for _, d := range keep {
		if d.Listed == 0 && d.Found == 0 && d.Kind != noDevices {
			continue // added by mistake, and put back to nothing
		}
		if _, err := c.Exec(`INSERT INTO edtech.device_report (activity_id, school_id, kind, on_loan, listed, found, working, in_use, damaged, sent_by, sent_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
 ON CONFLICT (activity_id, kind, on_loan) DO UPDATE SET listed = excluded.listed, found = excluded.found, working = excluded.working, in_use = excluded.in_use, damaged = excluded.damaged, sent_by = excluded.sent_by, sent_at = excluded.sent_at, status = 'draft', decided_by = NULL, decided_at = NULL`,
			x.visit.Activity, x.visit.School, d.Kind, d.OnLoan, d.Listed, d.Found, d.Working, d.InUse, d.Damaged, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Devices saved. They go to Impact Assessment when you submit the activity.", "/partner/activities/"+x.visit.Activity+"/evidence"),
		c.Audit("edtech.devices_counted", "Activity", x.visit.Activity, map[string]any{"school_id": x.visit.School, "lines": len(keep)})
}

// Brief is what the partner's page for the activity adds for a program: what
// was asked, and the devices it found (formdesk.Programs).
func (s *Service) Brief(ctx context.Context, activity string, open bool) ([]*screensv1.PageBlock, error) {
	v, err := visitOf(ctx, s.db, activity)
	if err != nil || v == nil {
		return nil, err
	}
	list := []string{"Program", kindOf(v.Code).Title, "What is required", workOf(v.Work).Title}
	if v.Quarter > 0 {
		list = append(list, "Planned quarter", fmt.Sprintf("Quarter %d, FY%s", v.Quarter, v.FY))
	}
	if v.FollowUps > 0 {
		list = append(list, "Follow-up visits expected after it", strconv.Itoa(v.FollowUps))
	}
	if v.Evidence != "" {
		list = append(list, "Evidence needed", v.Evidence)
	}
	out := []*screensv1.PageBlock{panel("What the program asks", "", facts(list...))}
	if v.Online {
		return out, nil
	}
	told, err := found(ctx, s.db, activity)
	if err != nil {
		return nil, err
	}
	items := []*screensv1.PagePanelItem{}
	if len(told) == 0 {
		items = append(items, words("Not recorded yet. Count the devices at the school before you submit."))
	} else {
		list := []string{}
		for _, d := range told {
			list = append(list, d.name(), d.says())
		}
		items = append(items, facts(list...))
	}
	if open {
		label := "Record the devices"
		if len(told) > 0 {
			label = "Change the devices"
		}
		items = append(items, links(&screensv1.PageLink{Text: label, Href: devicesPath(activity), Drawer: true}))
	}
	return append(out, panel("Devices at the school", "Impact Assessment confirms these with your work.", items...)), nil
}

// ── What Impact Assessment sees ─────────────────────────────────────────────

// Shown is what the partner answered for its program, the devices it found
// and what looks wrong, for the person deciding the work. Any other work has
// none of it.
func (s *Service) Shown(c *desk.Call, activity string) ([]*desk.Item, error) {
	v, err := visitOf(c, c.Q, activity)
	if err != nil || v == nil {
		return nil, err
	}
	out := []*desk.Item{}
	flags, err := flagsOf(c, c.Q, []string{activity})
	if err != nil {
		return nil, err
	}
	if of := flags[activity]; len(of) > 0 {
		out = append(out, desk.Heading("Look at this first"))
		for _, words := range of {
			out = append(out, desk.Note(words, "warning"))
		}
	}
	answers, err := answersOf(c, c.Q, activity)
	if err != nil {
		return nil, err
	}
	out = append(out, desk.Heading(kindOf(v.Code).Title), desk.Facts(append([]string{"What was asked", workOf(v.Work).Title}, v.said(answers)...)...))
	if v.Online {
		return out, nil
	}
	told, err := found(c, c.Q, activity)
	if err != nil {
		return nil, err
	}
	out = append(out, desk.Heading("Devices at the school"))
	if len(told) == 0 {
		return append(out, desk.Line("Not reported.")), nil
	}
	list := []string{}
	for _, d := range told {
		if d.differs() {
			out = append(out, desk.Note(fmt.Sprintf("%s: the records say %d, the partner found %d.", d.name(), d.Listed, d.Found), "warning"))
		}
		list = append(list, d.name(), d.says())
	}
	return append(out, desk.Facts(list...)), nil
}

// Decided marks what the partner answered as its work was: confirmed or
// returned.
func (s *Service) Decided(c *desk.Call, activity string, confirmed bool) error {
	status := "returned"
	if confirmed {
		status = "confirmed"
	}
	for _, table := range []string{"answer", "device_report"} {
		if _, err := c.Exec(`UPDATE edtech.`+table+` SET status = $2, decided_by = $3, decided_at = $4 WHERE activity_id = $1 AND status = 'sent'`, activity, status, c.Person.UserID, c.Now); err != nil {
			return err
		}
	}
	return nil
}

// Flags are what looks wrong in partners' work for a program. A flag stops
// nothing: it says what to look at first.
func (s *Service) Flags(ctx context.Context, list []string) (map[string][]string, error) {
	return flagsOf(ctx, s.db, list)
}

func flagsOf(ctx context.Context, q orgstructure.Querier, list []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(list) == 0 {
		return out, nil
	}
	type sign struct {
		Activity, Profile, Kind string
		Held                    []string
		Came                    int
		Teachers                *int
		Again                   *time.Time
		Other, OtherPartner     bool
		Who                     string
	}
	signs, err := rowsOf[sign](ctx, q, "reading what to look at", `SELECT a.id, COALESCE(a.evidence_profile_snapshot, ''), a.activity_type, ARRAY(SELECT DISTINCT e.kind::text FROM evidence_record e WHERE e.activity_id = a.id AND NOT e.quarantined),
  COALESCE(a.teachers_attended, 0), (w.answers->>'`+askTeachers+`')::int,
  CASE WHEN h.training_course_id IS NOT NULL THEN (SELECT max(COALESCE(o.actual_delivery_date, o.planned_date)) FROM activity o LEFT JOIN partner_assignment oh ON oh.scheduled_activity_id = o.id
     WHERE o.school_id = a.school_id AND o.id <> a.id AND o.deleted_at IS NULL AND COALESCE(oh.training_course_id, o.training_course_id) = h.training_course_id AND o.status = ANY($2::text[]) AND o.activity_type NOT LIKE '%follow_up%')::timestamptz END,
  a.project_id IS DISTINCT FROM h.project_id OR a.training_course_id IS DISTINCT FROM h.training_course_id AND a.training_course_id IS NOT NULL AND h.training_course_id IS NOT NULL,
  a.assigned_partner_id IS DISTINCT FROM h.partner_id,
  CASE WHEN COALESCE(a.delivery_contact_name, '') = '' OR EXISTS (SELECT 1 FROM partner_member m WHERE m.partner_id = h.partner_id AND lower(trim(m.name)) = lower(trim(a.delivery_contact_name)))
    OR EXISTS (SELECT 1 FROM "user" u LEFT JOIN partner p ON p.user_id = u.id WHERE (p.id = h.partner_id OR u.id = a.partner_date_set_by) AND lower(trim(u.name)) = lower(trim(a.delivery_contact_name))) THEN '' ELSE a.delivery_contact_name END
 FROM activity a JOIN LATERAL (SELECT p.id, p.project_id, p.partner_id, p.purpose_of_visit, p.training_course_id FROM partner_assignment p WHERE p.scheduled_activity_id = a.id ORDER BY p.created_at DESC, p.id LIMIT 1) h ON true
 JOIN edtech.program g ON g.project_id = h.project_id LEFT JOIN edtech.answer w ON w.activity_id = a.id WHERE a.id = ANY($1)`, list, slices.Concat(regional.DeliveredStatuses(), handedIn))
	if err != nil {
		return nil, err
	}
	for _, s := range signs {
		of := []string{}
		for _, form := range activities.RequiredForms(s.Profile, s.Kind) {
			if !slices.Contains(s.Held, form) {
				of = append(of, "Evidence is missing: "+activities.FormLabel(form)+".")
			}
		}
		if s.Teachers != nil && s.Came > *s.Teachers {
			of = append(of, fmt.Sprintf("%d teachers attended, but the school has %d.", s.Came, *s.Teachers))
		}
		if s.Again != nil {
			of = append(of, "The same training was given at this school already, on "+dayWords(*s.Again)+".")
		}
		if s.Other {
			of = append(of, "This is not the program or training that was assigned.")
		}
		if s.OtherPartner {
			of = append(of, "Another partner did this than the one it was assigned to.")
		}
		if s.Who != "" {
			of = append(of, s.Who+" did this and is not on the partner's team.")
		}
		if len(of) > 0 {
			out[s.Activity] = of
		}
	}
	return out, nil
}

// flagged is the coordinator's table of partners' work that looks wrong and
// waits for Impact Assessment; nothing when there is none.
func (v *view) flagged(list []running) (*screensv1.PageBlock, error) {
	watched := slices.DeleteFunc(slices.Clone(list), func(p running) bool { return !v.watches(p.Country) })
	if len(watched) == 0 {
		return nil, nil
	}
	type waiting struct {
		ID, School, Name, Partner string
		On                        *time.Time
	}
	work, err := rowsOf[waiting](v.ctx, v.s.db, "reading what waits for Impact Assessment", `SELECT DISTINCT a.id, s.id, s.name, COALESCE(p.name, ''), a.actual_delivery_date::timestamptz FROM partner_assignment h JOIN activity a ON a.id = h.scheduled_activity_id AND a.deleted_at IS NULL JOIN school s ON s.id = a.school_id LEFT JOIN partner p ON p.id = a.assigned_partner_id
 WHERE h.project_id = ANY($1) AND a.status = 'awaiting_ia_verification' ORDER BY 5, 1`, projectsOf(watched))
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(work))
	for i, w := range work {
		ids[i] = w.ID
	}
	flags, err := flagsOf(v.ctx, v.s.db, ids)
	if err != nil || len(flags) == 0 {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, w := range work {
		if of := flags[w.ID]; len(of) > 0 {
			rows = append(rows, regional.RowOf(regional.Link(w.Name, schoolPage(w.School)), regional.Cell(w.Partner), regional.Cell(regional.When(w.On)), regional.Cell(strings.Join(of, " "))))
		}
	}
	t := regional.Paged("Partners' work to look at", "", cols("School", "Partner", "Delivered", "What looks wrong"), rows, v.query, "flags_page")
	t.GetTable().Footnote = "Impact Assessment sees the same before it confirms the work. Nothing is stopped."
	return t, nil
}

// deviceReports is what partners found at the school. A school nobody
// reported on is said to be that, never to have none.
func (v *view) deviceReports(s school) (*screensv1.PageBlock, error) {
	type report struct {
		Kind                                   string
		OnLoan                                 bool
		Listed, Found, Working, InUse, Damaged int
		Status, Partner                        string
		On                                     time.Time
	}
	list, err := rowsOf[report](v.ctx, v.s.db, "reading the devices partners found", `SELECT r.kind, r.on_loan, r.listed, r.found, r.working, r.in_use, r.damaged, r.status, COALESCE(p.name, ''), COALESCE(a.actual_delivery_date::timestamptz, r.sent_at) FROM edtech.device_report r JOIN activity a ON a.id = r.activity_id LEFT JOIN partner p ON p.id = a.assigned_partner_id
 WHERE r.school_id = $1 AND r.status IN ('sent', 'confirmed', 'returned') ORDER BY 10 DESC, r.activity_id, r.on_loan DESC, r.kind`, s.ID)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	states := map[string][2]string{"sent": {"Waiting for Impact Assessment", "info"}, "confirmed": {"Confirmed", "success"}, "returned": {"Returned", "warning"}}
	for _, r := range list {
		d := device{Kind: r.Kind, OnLoan: r.OnLoan, Listed: r.Listed, Found: r.Found}
		count := regional.Cell(regional.Count(r.Found))
		if d.differs() {
			count = regional.Badge(regional.Count(r.Found), "warning")
		}
		rows = append(rows, regional.RowOf(regional.Cell(dayWords(r.On)), regional.Cell(r.Partner), regional.Cell(d.name()), regional.Cell(regional.Count(r.Listed)), count, regional.Cell(regional.Count(r.Working)), regional.Cell(regional.Count(r.InUse)), regional.Cell(regional.Count(r.Damaged)), regional.Badge(states[r.Status][0], states[r.Status][1])))
	}
	return regional.Paged("Devices partners found", "Not reported. No partner has counted the devices here yet.", cols("Day", "Partner", "Devices", "#In the records", "#Found", "#Working", "#In use", "#Damaged or missing", "Standing"), rows, v.query, "devices_page"), nil
}

// ── The partner's own part ──────────────────────────────────────────────────

// PartnerSchools are a partner's schools in the programs and its room in
// each, for its own page, and the hand-overs shown there
// (partnerassigned.Programs). schools, when set, are the only ones the reader
// works at.
func (s *Service) PartnerSchools(ctx context.Context, partners, schools []string, canReturn bool, query url.Values) ([]*screensv1.PageBlock, []string, error) {
	type held struct {
		ID, School, Code, District, Program, Work string
		Online                                    bool
		Contact                                   string
		Quarter                                   int
		FY                                        string
	}
	list, err := rowsOf[held](ctx, s.db, "reading a partner's schools", `SELECT h.id, s.name, s.school_id, COALESCE(d.name, ''), g.code, COALESCE(NULLIF(x.work, ''), CASE h.purpose_of_visit WHEN 'in_school_training' THEN 'training' WHEN 'training_follow_up' THEN 'observe' ELSE 'check' END), COALESCE(x.online, false),
  COALESCE(u.name, ''), COALESCE(x.quarter, 0), COALESCE(x.fy, '')
 FROM partner_assignment h JOIN edtech.program g ON g.project_id = h.project_id JOIN school s ON s.id = h.school_id LEFT JOIN district d ON d.id = s.district_id LEFT JOIN edtech.assignment x ON x.assignment_id = h.id
 LEFT JOIN staff_profile sp ON sp.id = s.account_owner_id LEFT JOIN "user" u ON u.id = COALESCE(sp.user_id, s.account_owner_id)
 WHERE h.partner_id = ANY($1) AND h.status IN ('assigned', 'pending_scheduling') AND h.scheduled_activity_id IS NULL AND ($2::text[] IS NULL OR h.school_id = ANY($2)) ORDER BY x.fy NULLS LAST, x.quarter, s.name, h.id`, partners, schools)
	if err != nil {
		return nil, nil, err
	}
	rows, shown := []*screensv1.PageRow{}, []string{}
	for _, x := range list {
		asked := workOf(x.Work).Title
		if x.Online {
			asked += ", online"
		}
		when := "Not said"
		if x.Quarter > 0 {
			when = fmt.Sprintf("Quarter %d, FY%s", x.Quarter, x.FY)
		}
		open := "/partner/assignments/" + x.ID
		row := regional.RowOf(regional.Link(x.School, open), regional.Cell(x.Code), regional.Cell(regional.OrNone(x.District)), regional.Cell(kindOf(x.Program).Title), regional.Cell(asked), regional.Cell(regional.OrNone(x.Contact)), regional.Cell(when))
		buttons := []*screensv1.PageAction{desk.Menu("Schedule", open+"/schedule-drawer")}
		if canReturn {
			buttons = append(buttons, desk.Menu("Return", open+"/return-drawer"))
		}
		desk.Act(row, buttons...)
		rows, shown = append(rows, row), append(shown, x.ID)
	}
	out := []*screensv1.PageBlock{}
	if len(rows) > 0 {
		out = append(out, regional.Paged("EdTech program schools", "", cols("School", "School ID", "District", "Program", "What is required", "Edify contact", "Planned quarter"), rows, query, "programs_page"))
	}
	all, err := rowsOf[running](ctx, s.db, "reading the programs", `SELECT g.project_id, g.code, g.country_id::text, j.name, true FROM edtech.program g JOIN project j ON j.id = g.project_id WHERE g.ended_at IS NULL ORDER BY g.code, g.country_id`)
	if err != nil {
		return nil, nil, err
	}
	fy := fiscal(s.region.Today())
	rows = nil
	for _, partner := range partners {
		rooms, err := roomsOf(ctx, s.db, projectsOf(all), fy, partner)
		if err != nil {
			return nil, nil, err
		}
		for _, r := range rooms {
			p := all[slices.IndexFunc(all, func(p running) bool { return p.Project == r.Project })]
			rows = append(rows, regional.RowOf(append([]*screensv1.PageCell{regional.Cell(p.kind().Title)}, r.cells()...)...))
		}
	}
	if len(rows) > 0 {
		out = append(out, regional.Table("Your EdTech programs in FY"+fy, "", cols(append([]string{"Program"}, roomLabels...)...), rows))
	}
	return out, shown, nil
}
