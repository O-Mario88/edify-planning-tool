package edtech

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The follow-up after a program's training
// (docs/migration/196-edtech-follow-up-and-online.md). Each program has a
// first look within 90 days of the training, and a second within 180 for core
// schools. A look is met by a record Impact Assessment confirmed, never by a
// visit alone. It can be made at a visit planned for something else.

const followTab = "followup"

const followPage = programsPage + "?tab=" + followTab

// The standings of a look, the ones that need the coordinator first.
const (
	lookLate = iota + 1
	lookSaid
	lookDue
	lookWaiting
	lookLater
	lookDone
)

// dueSoon is how many days before its last day a look is due.
const dueSoon = 30

// look is one follow-up of a school in a program.
type look struct {
	Code, Project string
	Round         int
	Trained, Due  time.Time
	State         int
	// DoneOn is the day of the record that met it, or waits to; At the visit
	// it was made at, and Shared whether that visit was made for something
	// else as well.
	DoneOn *time.Time
	At     string
	Shared bool
	// Told is the visit whose visitor said what they saw, not yet recorded.
	Told *told
}

func (l look) kind() kind { return kindOf(l.Code) }

// question is what the look answers.
func (l look) question() string {
	return map[string][2]string{
		"eft": {"Can teachers use the basics?", "Is the school ready for Integration training?"},
		"eit": {"Is technology used in a lesson?", "Is it still used after 180 days?"},
		"eic": {"Is there a student project under way?", "Is it ready for the competition?"},
		"olp": {"Are accounts active?", "Are learners active each month?"},
	}[l.Code][l.Round-1]
}

// record is which record meets it; the online program's monthly figures do
// for the platform.
func (l look) record() string {
	switch {
	case l.Code == "olp":
		return "online"
	case l.Code == "eic":
		return "projects"
	case l.Code == "eft" && l.Round == 2:
		return "readiness"
	}
	return "observations"
}

// open is whether it still waits for somebody at the school.
func (l look) open() bool { return l.State <= lookDue }

func (l look) name() string {
	return l.kind().Short + ", " + []string{"first look", "second look"}[l.Round-1]
}

func (l look) standing() (string, string) {
	switch l.State {
	case lookLate:
		return "Late", "danger"
	case lookSaid:
		return "Seen, to be recorded", "warning"
	case lookDue:
		return "Due", "warning"
	case lookWaiting:
		return "Waiting for Impact Assessment", "info"
	case lookDone:
		return "Done", "success"
	}
	return "Not due yet", "neutral"
}

var lookStandings = desk.Choices{{"open", "Late or due"}, {strconv.Itoa(lookLate), "Late"}, {strconv.Itoa(lookSaid), "Seen, to be recorded"}, {strconv.Itoa(lookDue), "Due"}, {strconv.Itoa(lookWaiting), "Waiting for Impact Assessment"},
	{strconv.Itoa(lookLater), "Not due yet"}, {strconv.Itoa(lookDone), "Done"}}

// told is what a visitor or a partner said they saw.
type told struct {
	Project, School, Activity, Who string
	Day                            time.Time
	Body                           []byte
}

func (t *told) answers() map[string]string {
	out := map[string]string{}
	if t != nil {
		_ = json.Unmarshal(t.Body, &out)
	}
	return out
}

// partnerFollowUp is a partner's hand-over for a program that is a follow-up
// itself, on x and h as visitSQL names them.
const followUpWork = `(COALESCE(x.work, '') IN ('observe', 'coach', 'mentor', 'platform') OR COALESCE(h.purpose_of_visit, '') = 'training_follow_up')`

const toldSQL = `SELECT f.project_id, f.school_id, f.activity_id, COALESCE(u.name, ''), COALESCE(a.actual_delivery_date, a.planned_date, f.said_at::date)::timestamptz, f.answers
  FROM edtech.follow_up f JOIN activity a ON a.id = f.activity_id AND a.deleted_at IS NULL LEFT JOIN "user" u ON u.id = f.said_by WHERE f.dropped_at IS NULL AND f.said_at IS NOT NULL AND f.school_id = ANY($1)
 UNION ALL SELECT f.project_id, f.school_id, f.activity_id, COALESCE(p.name, ''), COALESCE(a.actual_delivery_date, a.planned_date, w.sent_at::date)::timestamptz, w.answers
  FROM edtech.follow_up f JOIN edtech.answer w ON w.activity_id = f.activity_id AND w.status = 'confirmed' AND w.project_id <> f.project_id JOIN activity a ON a.id = f.activity_id AND a.deleted_at IS NULL LEFT JOIN partner p ON p.id = a.assigned_partner_id WHERE f.dropped_at IS NULL AND f.school_id = ANY($1)
 UNION ALL SELECT w.project_id, w.school_id, w.activity_id, COALESCE(p.name, ''), COALESCE(a.actual_delivery_date, a.planned_date, w.sent_at::date)::timestamptz, w.answers
  FROM edtech.answer w JOIN activity a ON a.id = w.activity_id AND a.deleted_at IS NULL LEFT JOIN partner p ON p.id = a.assigned_partner_id WHERE w.status = 'confirmed' AND w.work IN ('observe', 'coach', 'mentor') AND w.answers ?| ARRAY['p_observed', 'p_project'] AND w.school_id = ANY($1)
 ORDER BY 5, 3, 1`

// looksOf puts the looks on the members. A client school outside the sample
// has none, and neither has a school no verified training was given at.
func looksOf(ctx context.Context, q orgstructure.Querier, members []member, today time.Time) error {
	if len(members) == 0 {
		return nil
	}
	is, err := readRules(ctx, q)
	if err != nil {
		return err
	}
	projects, schools := []string{}, []string{}
	for _, m := range members {
		if !slices.Contains(projects, m.Project) {
			projects = append(projects, m.Project)
		}
		schools = append(schools, m.School)
	}
	type trained struct {
		Project, School string
		Day             time.Time
	}
	days, err := rowsOf[trained](ctx, q, "reading when the schools were trained", `SELECT a.project_id, u.school, min(COALESCE(a.actual_delivery_date, a.planned_date))::timestamptz FROM activity a
  CROSS JOIN LATERAL (SELECT a.school_id AS school WHERE a.school_id IS NOT NULL UNION SELECT unnest(a.attended_school_ids)) u
 WHERE a.project_id = ANY($1) AND a.deleted_at IS NULL AND a.status = ANY($2::text[]) AND a.activity_type = ANY($3::text[]) AND COALESCE(a.actual_delivery_date, a.planned_date) IS NOT NULL AND u.school = ANY($4) GROUP BY 1, 2`,
		projects, regional.VerifiedStatuses(), regional.TrainingTypes(), schools)
	if err != nil {
		return err
	}
	at := map[string]time.Time{}
	for _, d := range days {
		at[d.Project+"|"+d.School] = d.Day
	}
	// A record made at a visit of the program's own follow-up is that
	// follow-up's; at any other visit it was combined.
	type seen struct {
		Kind, School, Status, Activity, Of string
		FollowUp                           bool
		Day                                time.Time
	}
	records, err := rowsOf[seen](ctx, q, "reading what was seen after the training", `SELECT k.kind, k.school, k.status, k.activity, COALESCE(h.project_id, a.project_id, ''), COALESCE(a.activity_type = 'training_follow_up_visit', false), k.day::timestamptz FROM (
   SELECT 'observations' AS kind, school_id AS school, status, activity_id AS activity, observed_on AS day FROM edtech.observation UNION ALL SELECT 'readiness', school_id, status, activity_id, assessed_on FROM edtech.readiness
   UNION ALL SELECT 'projects', school_id, status, activity_id, seen_on FROM edtech.project_look) k LEFT JOIN activity a ON a.id = k.activity AND k.activity <> ''
  LEFT JOIN LATERAL (SELECT p.project_id FROM partner_assignment p WHERE p.scheduled_activity_id = a.id ORDER BY p.created_at DESC, p.id LIMIT 1) h ON true
 WHERE k.school = ANY($1) AND k.status <> 'returned' ORDER BY k.day, k.status, k.activity`, schools)
	if err != nil {
		return err
	}
	found, err := rowsOf[told](ctx, q, "reading what visitors saw", toldSQL, schools)
	if err != nil {
		return err
	}
	figures, err := figuresOf(ctx, q, projects)
	if err != nil {
		return err
	}
	for i := range members {
		m := &members[i]
		if m.Program == "olp" {
			m.Online = onlineStep(*m, figures[m.Project+"|"+m.School], today)
		}
		on, ok := at[m.Project+"|"+m.School]
		if !ok {
			continue
		}
		core := m.Type == "core"
		if !core && (!is["sample"].On || !sampled(m.School, is["sample"].Amount)) {
			m.Unsampled = true
			continue
		}
		// next is the look the records of one kind meet from a day on.
		next := func(l look, from time.Time) look {
			if l.Code == "olp" {
				l.metByFigures(figures[m.Project+"|"+m.School], today)
			} else {
				for _, status := range []string{"confirmed", "pending"} {
					j := slices.IndexFunc(records, func(x seen) bool {
						return x.Kind == l.record() && x.School == m.School && x.Status == status && !x.Day.Before(from)
					})
					if j < 0 {
						continue
					}
					x := records[j]
					l.DoneOn, l.At = &x.Day, x.Activity
					l.Shared = x.Activity != "" && (!x.FollowUp || x.Of != m.Project)
					l.State = map[string]int{"confirmed": lookDone, "pending": lookWaiting}[status]
					break
				}
			}
			if l.State != 0 {
				return l
			}
			for j := range found {
				if x := &found[j]; x.Project == m.Project && x.School == m.School && !x.Day.Before(from) && !slices.ContainsFunc(records, func(k seen) bool { return k.Activity == x.Activity && (k.Kind == l.record() || l.Round == 2) }) {
					l.State, l.Told = lookSaid, x
				}
			}
			switch {
			case l.State != 0:
			case today.After(l.Due):
				l.State = lookLate
			case !today.Before(l.Due.AddDate(0, 0, -dueSoon)):
				l.State = lookDue
			default:
				l.State = lookLater
			}
			return l
		}
		first := next(look{Code: m.Program, Project: m.Project, Round: 1, Trained: on, Due: on.AddDate(0, 0, is["unobserved"].Amount)}, on)
		m.Looks = []look{first}
		if core {
			second := look{Code: m.Program, Project: m.Project, Round: 2, Trained: on, Due: on.AddDate(0, 0, secondLook)}
			if first.State == lookDone {
				second = next(second, first.DoneOn.AddDate(0, 0, 1))
			} else {
				second.State = lookLater
			}
			m.Looks = append(m.Looks, second)
		}
	}
	return nil
}

// followed is the day the first look was met.
func (m member) followed() *time.Time {
	if len(m.Looks) > 0 && m.Looks[0].State == lookDone {
		return m.Looks[0].DoneOn
	}
	return nil
}

// lookCell is one of the school's looks in a table.
func (m member) lookCell(round int) *screensv1.PageCell {
	switch {
	case len(m.Looks) >= round:
		l := m.Looks[round-1]
		words, tone := l.standing()
		if l.State == lookDone {
			words = dayWords(*l.DoneOn)
		} else if l.State != lookWaiting && l.State != lookSaid {
			words += ", by " + dayWords(l.Due)
		}
		return regional.Badge(words, tone)
	case m.Unsampled || round == 2 && len(m.Looks) > 0:
		return regional.Cell("Not needed")
	}
	return regional.Cell("After the training")
}

// lookNext is what the looks ask for next, in words; empty when they ask for
// nothing.
func (m member) lookNext() string {
	for _, l := range m.Looks {
		switch l.State {
		case lookDone:
			continue
		case lookWaiting:
			return "Impact Assessment confirms the " + strings.TrimPrefix(l.name(), l.kind().Short+", ")
		case lookSaid:
			return "Record what " + l.Told.Who + " saw"
		}
		return strings.TrimSuffix(l.question(), "?") + "? Look by " + dayWords(l.Due)
	}
	return ""
}

// ── The visits a follow-up can be added to ──────────────────────────────────

// outing is a visit in the plan of a school.
type outing struct {
	ID, School, Type string
	On               time.Time
	Project          string
	User, Name       string
	Partner, Account string
	Program, Staff   bool
	FollowUp         bool
	Added            []string
}

func (p outing) who() string { return cmp.Or(p.Partner, p.Name, "Nobody yet") }

// takes is whether a follow-up can be added: a partner's visit only when it
// is a program's work, since only that asks the partner what it saw.
func (p outing) takes() bool { return p.Partner != "" && p.Program || p.Partner == "" && p.Staff }

// serves is whether the visit is a look's own, or has it added.
func (p outing) serves(project string) bool {
	return slices.Contains(p.Added, project) || p.FollowUp && p.Project == project
}

func plannedVisits(ctx context.Context, q orgstructure.Querier, schools []string, from time.Time) ([]outing, error) {
	return rowsOf[outing](ctx, q, "reading the visits planned", `SELECT a.id, a.school_id, a.activity_type, a.planned_date::timestamptz, COALESCE(h.project_id, a.project_id, ''), COALESCE(u.id, ''), COALESCE(u.name, ''), COALESCE(p.name, ''), COALESCE(p.user_id, ''),
  EXISTS (SELECT 1 FROM edtech.program g WHERE g.project_id = COALESCE(h.project_id, a.project_id)), COALESCE(u.roles && ARRAY['CCEO', 'Program Lead', 'ProjectCoordinator']::varchar[], false),
  a.activity_type = 'training_follow_up_visit' OR `+followUpWork+`, ARRAY(SELECT f.project_id::text FROM edtech.follow_up f WHERE f.activity_id = a.id AND f.dropped_at IS NULL)
 FROM activity a LEFT JOIN staff_profile sp ON sp.id = a.responsible_staff_id LEFT JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL AND a.delivery_type <> 'partner' LEFT JOIN partner p ON p.id = a.assigned_partner_id AND a.delivery_type = 'partner'
 LEFT JOIN LATERAL (SELECT y.id, y.project_id, y.purpose_of_visit FROM partner_assignment y WHERE y.scheduled_activity_id = a.id ORDER BY y.created_at DESC, y.id LIMIT 1) h ON true LEFT JOIN edtech.assignment x ON x.assignment_id = h.id
 WHERE a.school_id = ANY($1) AND a.deleted_at IS NULL AND a.planned_date >= $2::date AND a.status = ANY($3::text[]) AND a.status <> 'assigned_to_partner' AND (a.activity_type = ANY($4::text[]) OR a.delivery_type = 'partner')
 ORDER BY a.planned_date, a.id`, schools, from, regional.NotStartedStatuses(), regional.VisitTypes())
}

func followForms() []act {
	return []act{
		{"/programs/looks/" + key + "/add", addLookForm, saveAddLook},
		{"/programs/looks/" + key + "/drop", dropLookForm, saveDropLook},
		{"/programs/visits/" + key + "/say", sayForm, saySeen},
		{"/schools/" + key + "/project", seenProjectForm, saveSeenProject},
	}
}

type joining struct {
	of     school
	looks  []look
	visits []outing
}

// theLooks are a school's open looks in the programs the person runs.
func (c *call) theLooks(id string) (school, []member, error) {
	s, err := c.recordable(id)
	if err != nil {
		return s, nil, err
	}
	list, err := readPrograms(c, c.Q, []string{s.Country})
	if err != nil {
		return s, nil, err
	}
	members, err := membersOf(c, c.Q, projectsOf(list), s.ID)
	if err != nil {
		return s, nil, err
	}
	return s, members, looksOf(c, c.Q, members, c.Today())
}

func addLookForm(c *call) (*sheet, error) {
	s, members, err := c.theLooks(c.Args[0])
	if err != nil {
		return nil, err
	}
	visits, err := plannedVisits(c, c.Q, []string{s.ID}, c.Today())
	if err != nil {
		return nil, err
	}
	visits = slices.DeleteFunc(visits, func(p outing) bool { return !p.takes() })
	x := joining{of: s, visits: visits}
	what := desk.Choices{}
	ticked := []string{}
	for _, m := range members {
		for _, l := range m.Looks {
			if l.Code == "olp" || !l.open() || slices.ContainsFunc(visits, func(p outing) bool { return p.serves(l.Project) }) {
				continue
			}
			x.looks = append(x.looks, l)
			what = append(what, [2]string{l.Project, l.name() + ": " + l.question() + " By " + dayWords(l.Due)})
			ticked = append(ticked, l.Project)
		}
	}
	if len(x.looks) == 0 {
		return nil, desk.Refuse("No follow-up is due at %s that is not on a visit already.", s.Name)
	}
	pick := desk.Choices{}
	for _, p := range visits {
		pick = append(pick, [2]string{p.ID, fmt.Sprintf("%s, %s, %s", dayWords(p.On), p.who(), lower1(typeWords(p.Type)))})
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("No visit that can take it is planned at %s. Assign the follow-up to a partner, or plan a visit.", s.Name)
	}
	return &sheet{title: "Add to a planned visit", sub: s.Name, submit: "Add", about: x, above: []*desk.Item{desk.Line("One visit then serves both purposes and counts once. Whoever makes it is told, and says here what they saw.")}, in: []in{
		{name: "visit", label: "Visit", kind: "select", must: true, pick: pick, value: pick[0][0]},
		{name: "looks", label: "What to look at", kind: "checklist", must: true, pick: what, value: strings.Join(ticked, ",")}}}, nil
}

func typeWords(code string) string { return upperFirst(strings.ReplaceAll(code, "_", " ")) }

func saveAddLook(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(joining)
	p := x.visits[slices.IndexFunc(x.visits, func(p outing) bool { return p.ID == c.text("visit") })]
	names := []string{}
	for _, l := range x.looks {
		if !slices.Contains(c.Values.List("looks"), l.Project) {
			continue
		}
		n, err := c.Exec(`INSERT INTO edtech.follow_up (project_id, school_id, activity_id, added_by, added_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (activity_id, project_id) WHERE dropped_at IS NULL DO NOTHING`, l.Project, x.of.ID, p.ID, c.Person.UserID, c.Now)
		if err != nil {
			return desk.Answer{}, err
		}
		if n > 0 {
			names = append(names, l.question())
		}
	}
	if len(names) == 0 {
		return desk.Answer{}, desk.Refuse("It is on that visit already.")
	}
	body := fmt.Sprintf("At %s on %s, look at this too: %s Afterwards, say what you saw.", x.of.Name, dayWords(p.On), strings.Join(names, " "))
	if p.Partner != "" {
		c.says("assigned", "", "A follow-up was added to your visit", body+" The questions are on the form you submit.", "normal", p.Account)
	} else {
		c.says("followups", "", "A follow-up was added to your visit", body, "normal", p.User)
	}
	return done("Added to the visit on "+dayWords(p.On)+". "+p.who()+" has been told.", followPage), c.Audit("edtech.follow_up_added", "Activity", p.ID, map[string]any{"school": x.of.ID, "looks": len(names)})
}

func dropLookForm(c *call) (*sheet, error) {
	s, _, err := c.theLooks(c.Args[0])
	if err != nil {
		return nil, err
	}
	type added struct {
		ID, Code, Who, User string
		On                  time.Time
	}
	list, err := desk.Rows[added](c.Call, `SELECT f.id::text, g.code, COALESCE(p.name, u.name, ''), COALESCE(p.user_id, u.id, ''), a.planned_date::timestamptz FROM edtech.follow_up f JOIN edtech.program g ON g.project_id = f.project_id JOIN activity a ON a.id = f.activity_id
 LEFT JOIN partner p ON p.id = a.assigned_partner_id AND a.delivery_type = 'partner' LEFT JOIN staff_profile sp ON sp.id = a.responsible_staff_id LEFT JOIN "user" u ON u.id = sp.user_id
 WHERE f.school_id = $1 AND f.dropped_at IS NULL AND f.said_at IS NULL AND a.deleted_at IS NULL AND a.status = ANY($2::text[]) ORDER BY a.planned_date, f.id`, s.ID, regional.NotStartedStatuses())
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("No follow-up at %s waits on somebody's visit.", s.Name)
	}
	pick, to := desk.Choices{}, map[string]string{}
	for _, x := range list {
		pick = append(pick, [2]string{x.ID, fmt.Sprintf("%s, on %s's visit of %s", kindOf(x.Code).Short, x.Who, dayWords(x.On))})
		to[x.ID] = x.User
	}
	return &sheet{title: "Take a follow-up off a visit", sub: s.Name, submit: "Take off", about: dropping{s, to}, in: []in{{name: "which", label: "Follow-up", kind: "checklist", must: true, pick: pick}}}, nil
}

type dropping struct {
	of school
	to map[string]string
}

func saveDropLook(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(dropping)
	for _, id := range c.Values.List("which") {
		if _, err := c.Exec(`UPDATE edtech.follow_up SET dropped_by = $2, dropped_at = $3 WHERE id = $1::uuid AND dropped_at IS NULL`, id, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		c.says("followups", "", "A follow-up was taken off your visit", "At "+x.of.Name+". The visit itself stays as planned.", "normal", x.to[id])
	}
	return done("Taken off. The follow-up is on your list again.", followPage), c.Audit("edtech.follow_up_dropped", "School", x.of.ID, map[string]any{"looks": len(c.Values.List("which"))})
}

// ── What the visitor saw ────────────────────────────────────────────────────

const askObserved, askApplying, askProject, askKind, askStage = "p_observed", "p_applying", "p_project", "p_kind", "p_stage"

// sawFields are what a visitor is asked for the programs' looks. They name
// no teacher and no learner.
func sawFields(codes []string) []in {
	out := []in{}
	lesson := slices.ContainsFunc(codes, func(c string) bool { return c == "eft" || c == "eit" })
	if lesson {
		seen, applying := askCount(askObserved, "Trained teachers you saw teach"), askCount(askApplying, "Of them, using what they learned")
		seen.least, seen.most, applying.most = 1, 1000, 1000
		out = append(out, seen, applying, askFor("p_lesson", "Class and subject you saw"))
	}
	if slices.Contains(codes, "eic") {
		out = append(out, in{name: askProject, label: "Title of the students' project", help: "Leave it empty while there is none."}, in{name: askKind, label: "Kind of project", kind: "select", pick: projectKinds, blank: "No project yet"},
			in{name: askStage, label: "Stage of the project", kind: "select", pick: projectStages, blank: "No project yet"})
	}
	return out
}

// sawRight checks the visitor's answers against each other.
func (c *call) sawRight() error {
	if c.whole(askApplying) > c.whole(askObserved) {
		return desk.Refuse("More teachers are using it than you saw teach. Check the two numbers.")
	}
	if (c.text(askProject) != "") != (c.text(askKind) != "") || (c.text(askProject) != "") != (c.text(askStage) != "") {
		return desk.Refuse("Give the project's title, kind and stage together, or none of them.")
	}
	return nil
}

type saying struct{ Activity, School, SchoolName string }

func sayForm(c *call) (*sheet, error) {
	type mine struct {
		School, Name string
		On           time.Time
		Codes        []string
		Body         []byte
		Recorded     bool
	}
	list, err := desk.Rows[mine](c.Call, `SELECT s.id, s.name, a.planned_date::timestamptz, array_agg(g.code::text ORDER BY g.code), (array_agg(f.answers ORDER BY f.id))[1],
  EXISTS (SELECT 1 FROM edtech.observation o WHERE o.activity_id = a.id AND o.status <> 'returned') OR EXISTS (SELECT 1 FROM edtech.project_look o WHERE o.activity_id = a.id AND o.status <> 'returned') OR EXISTS (SELECT 1 FROM edtech.readiness o WHERE o.activity_id = a.id AND o.status <> 'returned')
 FROM edtech.follow_up f JOIN edtech.program g ON g.project_id = f.project_id JOIN activity a ON a.id = f.activity_id AND a.deleted_at IS NULL AND a.delivery_type <> 'partner' JOIN staff_profile sp ON sp.id = a.responsible_staff_id AND sp.user_id = $2 JOIN school s ON s.id = f.school_id
 WHERE f.activity_id = $1 AND f.dropped_at IS NULL AND NOT a.status = ANY($3::text[]) GROUP BY s.id, s.name, a.id, a.planned_date`, c.Args[0], c.Person.UserID, regional.NotInPlanStatuses())
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || c.Person.InActingAppointment {
		return nil, closed()
	}
	x := list[0]
	if x.On.After(c.Today()) {
		return nil, desk.Refuse("This visit is on %s. Say what you saw after it.", dayWords(x.On))
	}
	if x.Recorded {
		return nil, desk.Refuse("The Project Coordinator has recorded this already.")
	}
	names := []string{}
	for _, code := range x.Codes {
		names = append(names, kindOf(code).Title)
	}
	f := &sheet{title: "Say what you saw", sub: x.Name + ", " + dayWords(x.On), submit: "Send", about: saying{c.Args[0], x.School, x.Name}, above: []*desk.Item{desk.Line("Follow-up of " + strings.Join(names, ", ") + ". The Project Coordinator records it. Do not name teachers or learners.")}}
	f.in = append(sawFields(x.Codes), askMuch("p_changed", "What changed since the training"), in{name: "p_support", label: "Support still needed", kind: "textarea", long: 2000})
	before := (&told{Body: x.Body}).answers()
	for i := range f.in {
		f.in[i].value = before[f.in[i].name]
	}
	return f, nil
}

func saySeen(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(saying)
	if err := c.sawRight(); err != nil {
		return desk.Answer{}, err
	}
	body, err := json.Marshal(c.sent)
	if err != nil {
		return desk.Answer{}, fail("keeping what was seen", err)
	}
	if _, err := c.Exec(`UPDATE edtech.follow_up SET answers = $2, said_by = $3, said_at = $4 WHERE activity_id = $1 AND dropped_at IS NULL`, x.Activity, body, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	s, found, err := readSchool(c, c.Q, x.School)
	if err != nil {
		return desk.Answer{}, err
	}
	if found {
		if err := c.tell(office{officeCoordinator, s.Country}, "", "followups", "", "A follow-up was made", c.Person.Name+" said what they saw at "+x.SchoolName+". Record it.", "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Sent to the Project Coordinator.", followPage), c.Audit("edtech.follow_up_said", "Activity", x.Activity, map[string]any{"school": x.School})
}

// ── Recording it ────────────────────────────────────────────────────────────

// lastVisitDays is how far back a record can name the visit it was made at.
const lastVisitDays = 60

// visitField lets a record say which visit it was made at, and gives what
// the visitor said of it.
func (c *call) visitField(s school) (in, map[string]string, time.Time, error) {
	on := c.Today()
	list, err := desk.Rows[outing](c.Call, `SELECT a.id, a.school_id, a.activity_type, COALESCE(a.actual_delivery_date, a.planned_date)::timestamptz, '', '', COALESCE(u.name, ''), COALESCE(p.name, ''), '', false, false, false, ARRAY[]::text[]
 FROM activity a LEFT JOIN staff_profile sp ON sp.id = a.responsible_staff_id LEFT JOIN "user" u ON u.id = sp.user_id LEFT JOIN partner p ON p.id = a.assigned_partner_id AND a.delivery_type = 'partner'
 WHERE a.school_id = $1 AND a.deleted_at IS NULL AND NOT a.status = ANY($2::text[]) AND COALESCE(a.actual_delivery_date, a.planned_date) BETWEEN $3::date - $4::int AND $3::date ORDER BY 4 DESC, a.id`, s.ID, regional.NotInPlanStatuses(), on, lastVisitDays)
	if err != nil {
		return in{}, nil, on, err
	}
	pick := desk.Choices{}
	for _, p := range list {
		pick = append(pick, [2]string{p.ID, fmt.Sprintf("%s, %s, %s", dayWords(p.On), p.who(), lower1(typeWords(p.Type)))})
	}
	seen, err := rowsOf[told](c, c.Q, "reading what visitors saw", toldSQL, []string{s.ID})
	if err != nil {
		return in{}, nil, on, err
	}
	f, chosen := in{name: "visit", label: "Visit it was seen at", kind: "select", pick: pick, blank: "None of these", help: "It shows how many follow-ups needed no visit of their own."}, c.Query.Get("visit")
	i := slices.IndexFunc(seen, func(t told) bool { return t.Activity == chosen })
	if !pick.Has(chosen) || i < 0 {
		return f, map[string]string{}, on, nil
	}
	f.value = chosen
	return f, seen[i].answers(), seen[i].Day, nil
}

// lookWords are what the visitor said beside the numbers.
func lookWords(said map[string]string) string {
	out := []string{}
	for _, k := range []string{"p_changed", "p_skills", "p_support"} {
		if said[k] != "" {
			out = append(out, strings.TrimSuffix(said[k], ".")+".")
		}
	}
	return strings.Join(out, " ")
}

// saidWhole is a number the visitor gave.
func saidWhole(said map[string]string, name string) int64 {
	n, _ := strconv.ParseInt(said[name], 10, 64)
	return n
}

type seenProject struct {
	of                       school
	ID                       string
	On                       time.Time
	Title, Kind, Stage, Note string
	Learners                 string
}

func projectFields(p seenProject) []in {
	return []in{
		{name: "on", label: "Seen on", kind: "date", value: p.On.Format(time.DateOnly), must: true, past: true},
		{name: "title", label: "Title of the project", value: p.Title, must: true},
		{name: "kind", label: "Kind of project", kind: "select", value: p.Kind, must: true, pick: projectKinds, blank: "Choose"},
		{name: "stage", label: "Stage", kind: "select", value: p.Stage, must: true, pick: projectStages, blank: "Choose"},
		{name: "learners", label: "Learners in it", kind: "number", value: p.Learners, must: true, most: 10000, help: "Only how many. Do not name them."},
		{name: "note", label: "What you saw, and what comes next", kind: "textarea", value: p.Note, long: 4000},
		{name: "photo", label: "Photo or document", kind: "file", help: "Optional. Do not show a child without the guardian's written consent."},
	}
}

func seenProjectForm(c *call) (*sheet, error) {
	s, members, err := c.theLooks(c.Args[0])
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(members, func(m member) bool { return m.Program == "eic" })
	if i < 0 || members[i].Step() < stepVerified {
		return nil, desk.Refuse("%s has had no verified training in %s yet.", s.Name, kindOf("eic").Title)
	}
	visit, said, on, err := c.visitField(s)
	if err != nil {
		return nil, err
	}
	p := seenProject{of: s, On: on, Title: said[askProject], Kind: said[askKind], Stage: said[askStage], Note: lookWords(said)}
	return &sheet{title: "Record a student project", sub: s.Name, submit: "Save", about: p, above: []*desk.Item{desk.Line(confirmLine)}, in: append(projectFields(p), visit)}, nil
}

func saveSeenProject(c *call, f *sheet) (desk.Answer, error) {
	s := f.about.(seenProject).of
	photo, _, err := c.keep("photo")
	if err != nil {
		return desk.Answer{}, err
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.project_look (school_id, country_id, seen_on, title, kind, stage, learners, note, photo, activity_id, recorded_by, recorded_at) VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING id::text`,
		[]any{s.ID, s.Country, c.day("on"), c.text("title"), c.text("kind"), c.text("stage"), c.whole("learners"), c.text("note"), photo, c.text("visit"), c.Person.UserID, c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	return c.recorded("projects", id, s, "recorded")
}

// ── The page ────────────────────────────────────────────────────────────────

// recordLink is the form that records a look, prefilled from what a visitor
// said.
func (l look) recordLink(school string) (string, string) {
	path, label := schoolPage(school)+"/observe", "Record a lesson observation"
	switch l.record() {
	case "projects":
		path, label = schoolPage(school)+"/project", "Record a student project"
	case "readiness":
		path, label = schoolPage(school)+"/assess", "Assess readiness"
	case "online":
		return onlinePath("month", l.Project, ""), "Enter monthly figures"
	}
	if l.Told != nil {
		path += "?visit=" + url.QueryEscape(l.Told.Activity)
	}
	return path, label
}

// followUps is the list of follow-ups, one line for each school whatever
// number of programs look at it, and what they cost in visits.
func (v *view) followUps(all []running, wanted, kind string) ([]*screensv1.PageBlock, error) {
	members, err := membersOf(v.ctx, v.s.db, projectsOf(all), "")
	if err != nil {
		return nil, err
	}
	if members, _, err = v.mine(members); err != nil {
		return nil, err
	}
	members = slices.DeleteFunc(members, func(m member) bool { return kind != "" && m.Type != kind })
	if err := looksOf(v.ctx, v.s.db, members, v.today); err != nil {
		return nil, err
	}
	schools := []string{}
	for _, m := range members {
		schools = append(schools, m.School)
	}
	visits, err := plannedVisits(v.ctx, v.s.db, schools, v.today)
	if err != nil {
		return nil, err
	}
	type line struct {
		of    member
		looks []look
		in    []member
	}
	at, lines := map[string]*line{}, []*line{}
	count := [lookDone + 1]int{}
	for _, m := range members {
		for _, l := range m.Looks {
			if l.State == lookDone && fiscal(*l.DoneOn) != v.fy {
				continue
			}
			count[l.State]++
			if wanted == "open" && !l.open() || wanted != "" && wanted != "open" && wanted != strconv.Itoa(l.State) {
				continue
			}
			x := at[m.School]
			if x == nil {
				x = &line{of: m}
				at[m.School] = x
				lines = append(lines, x)
			}
			x.looks, x.in = append(x.looks, l), append(x.in, m)
		}
	}
	for _, x := range lines {
		slices.SortStableFunc(x.looks, func(a, b look) int { return cmp.Or(a.State-b.State, a.Due.Compare(b.Due)) })
	}
	slices.SortStableFunc(lines, func(a, b *line) int {
		return cmp.Or(a.looks[0].State-b.looks[0].State, a.looks[0].Due.Compare(b.looks[0].Due))
	})
	rows := []*screensv1.PageRow{}
	for _, x := range lines {
		what, names := []string{}, []string{}
		top := x.looks[0]
		for _, l := range x.looks {
			// A look months away says nothing about this week's work.
			if l.State != lookLater || top.State == lookLater {
				what = append(what, l.name()+": "+l.question())
			}
		}
		words, tone := top.standing()
		mine := []outing{}
		for _, p := range visits {
			if p.School != x.of.School {
				continue
			}
			mine = append(mine, p)
			if slices.ContainsFunc(x.looks, func(l look) bool { return p.serves(l.Project) }) {
				names = append(names, dayWords(p.On)+", "+p.who())
			}
		}
		for _, l := range x.looks {
			if l.Told != nil {
				names = append(names, "Seen "+dayWords(l.Told.Day)+", "+l.Told.Who)
			}
		}
		visit := strings.Join(slices.Compact(names), "; ")
		if visit == "" && top.open() {
			visit = "None planned"
			if n := len(mine); n > 0 {
				visit = "Not on it yet: " + dayWords(mine[0].On) + ", " + mine[0].who()
			}
		}
		row := regional.RowOf(regional.Link(x.of.Name, schoolPage(x.of.School)), regional.Cell(x.of.Code), regional.Cell(upperFirst(regional.OrNone(x.of.Type))), regional.Badge(words, tone), regional.Cell(dayWords(top.Due)), regional.Cell(regional.OrNone(visit)), regional.Cell(dayWords(top.Trained)), regional.Cell(strings.Join(what, " ")))
		if v.plans(x.of.Country) {
			said := map[string]bool{}
			open, on := false, false
			for _, l := range x.looks {
				if !l.open() {
					continue
				}
				if path, label := l.recordLink(x.of.School); !said[label] {
					said[label] = true
					desk.Act(row, desk.Menu(label, path))
				}
				held := slices.ContainsFunc(mine, func(p outing) bool { return p.serves(l.Project) })
				open = open || l.Code != "olp" && !held && l.Told == nil
				on = on || slices.ContainsFunc(mine, func(p outing) bool { return slices.Contains(p.Added, l.Project) })
			}
			if open && slices.ContainsFunc(mine, outing.takes) {
				desk.Act(row, desk.Menu("Add to a planned visit", programsPage+"/looks/"+x.of.School+"/add"))
			}
			if open {
				i := slices.IndexFunc(x.looks, func(l look) bool { return l.open() && l.Code != "olp" })
				desk.Act(row, desk.Menu("Assign to partner", assignPath+"?assignments="+url.QueryEscape(x.in[slices.IndexFunc(x.in, func(m member) bool { return m.Project == x.looks[i].Project })].ID)))
			}
			if on {
				desk.Act(row, desk.Menu("Take off a visit", programsPage+"/looks/"+x.of.School+"/drop"))
			}
		}
		rows = append(rows, row)
	}
	out := []*screensv1.PageBlock{regional.Strip("", regional.MetricOf("Late", regional.Count(count[lookLate]), "Follow-ups", ""), regional.MetricOf("Due", regional.Count(count[lookDue]), "In the next "+strconv.Itoa(dueSoon)+" days", ""),
		regional.MetricOf("Seen, to be recorded", regional.Count(count[lookSaid]), "By a visitor or a partner", ""), regional.MetricOf("Waiting", regional.Count(count[lookWaiting]), "For Impact Assessment", ""), regional.MetricOf("Done", regional.Count(count[lookDone]), "FY"+v.fy, ""))}
	mine, err := v.toSay()
	if err != nil {
		return nil, err
	}
	if mine != nil {
		out = append(out, mine)
	}
	t := regional.Paged("Follow-up after training", "No follow-up here for these filters.", cols("School", "School ID", "Core or client", "Standing", "Look by", "Visit", "Trained", "What to look at"), rows, v.query, "looks_page")
	t.GetTable().Footnote = "The first look is due within 90 days of the verified training, and a core school's second within 180. One in five client schools is followed up once, always the same ones. A look counts when Impact Assessment confirms the record."
	out = append(out, t)
	if v.watchesAll() {
		out = append(out, v.workload(all, members)...)
	}
	return out, nil
}

// workload is what the follow-ups of the year take, so that the pilot can
// say how many a Project Coordinator manages.
func (v *view) workload(all []running, members []member) []*screensv1.PageBlock {
	type sums struct{ needed, done, early, late, shared, own int }
	of, total := map[string]*sums{}, sums{}
	trips := map[string]bool{}
	for _, p := range all {
		if of[p.Code] == nil {
			of[p.Code] = &sums{}
		}
	}
	for _, m := range members {
		for _, l := range m.Looks {
			s := of[l.Code]
			met := l.State == lookDone && fiscal(*l.DoneOn) == v.fy
			if !met && (l.State == lookDone || fiscal(l.Due) != v.fy && (l.State != lookLate || v.fy != fiscal(v.today))) {
				continue
			}
			trip := ""
			if met && l.Code != "olp" && !l.Shared {
				if trip = m.School + dayWords(*l.DoneOn); trips[trip] {
					trip = ""
				}
				trips[m.School+dayWords(*l.DoneOn)] = true
			}
			for _, x := range []*sums{s, &total} {
				x.needed++
				if met {
					x.done++
					if !l.DoneOn.After(l.Due) {
						x.early++
					}
					if l.Shared {
						x.shared++
					}
					if trip != "" {
						x.own++
					}
				}
				if l.State == lookLate {
					x.late++
				}
			}
		}
	}
	if total.needed == 0 {
		return nil
	}
	row := func(name string, x sums) *screensv1.PageRow {
		return regional.RowOf(regional.Cell(name), regional.Cell(regional.Count(x.needed)), regional.Cell(regional.Count(x.done)), regional.Cell(regional.Of(x.early, x.done)), regional.Cell(regional.Count(x.late)), regional.Cell(regional.Count(x.shared)), regional.Cell(regional.Count(x.own)))
	}
	rows := []*screensv1.PageRow{}
	for _, k := range programs {
		if x := of[k.Code]; x != nil {
			rows = append(rows, row(k.Title, *x))
		}
	}
	rows = append(rows, row("All", total))
	t := regional.Table("Workload in FY"+v.fy, "", cols("Program", "#Needed", "#Done", "#In time", "#Late now", "#Done on another visit", "#Visits of their own"), rows)
	first, last := regional.YearDays(v.fy)
	left := total.needed - total.done
	words := "Needed counts every look due this year and those still late from before. The online program is followed up from its monthly figures, without a visit."
	if !v.today.Before(first) && !v.today.After(last) && left > 0 {
		weeks := max(int(last.Sub(v.today).Hours()/24)/7, 1)
		pace := float64(left) / float64(weeks)
		words = fmt.Sprintf("%s still to do in %s, which is %s a week. ", regional.Plural(left, "look", "looks"), regional.Plural(weeks, "week", "weeks"), regional.Decimal(&pace)) + words
	}
	t.GetTable().Footnote = words
	return []*screensv1.PageBlock{t}
}

// saying is a visit of the person's own that a follow-up was added to.
type toSay struct {
	Activity, School, Name string
	Codes                  []string
	On                     time.Time
}

func toSayOf(ctx context.Context, q orgstructure.Querier, user string) ([]toSay, error) {
	return rowsOf[toSay](ctx, q, "reading the follow-ups on the person's visits", `SELECT a.id, s.id, s.name, array_agg(g.code::text ORDER BY g.code), a.planned_date::timestamptz FROM edtech.follow_up f JOIN edtech.program g ON g.project_id = f.project_id JOIN activity a ON a.id = f.activity_id AND a.deleted_at IS NULL AND a.delivery_type <> 'partner'
 JOIN staff_profile sp ON sp.id = a.responsible_staff_id AND sp.user_id = $1 JOIN school s ON s.id = f.school_id WHERE f.dropped_at IS NULL AND f.said_at IS NULL AND NOT a.status = ANY($2::text[]) GROUP BY a.id, a.planned_date, s.id, s.name ORDER BY a.planned_date, a.id`, user, regional.NotInPlanStatuses())
}

func (v *view) toSay() (*screensv1.PageBlock, error) {
	list, err := toSayOf(v.ctx, v.s.db, v.p.UserID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		names := []string{}
		for _, code := range x.Codes {
			names = append(names, look{Code: code, Round: 1}.question())
		}
		row := regional.RowOf(regional.Cell(x.Name), regional.Cell(dayWords(x.On)), regional.Cell(strings.Join(names, " ")))
		if !x.On.After(v.today) {
			desk.Act(row, desk.Menu("Say what you saw", programsPage+"/visits/"+x.Activity+"/say"))
		}
		rows = append(rows, row)
	}
	t := regional.Table("On your own visits", "", cols("School", "Visit", "Look at this too"), rows)
	t.GetTable().Footnote = "After the visit, say what you saw. The Project Coordinator records it."
	return t, nil
}

// ── What waits, and the weekly list ─────────────────────────────────────────

// looksWaiting is one line for the follow-ups to make, one for those to
// record, and one for each visit whose visitor has not said what they saw.
// done are the schools it speaks of.
func (s *Service) looksWaiting(ctx context.Context, r *reader) (out []Item, schools map[string]bool, err error) {
	schools = map[string]bool{}
	mine, err := toSayOf(ctx, s.db, r.p.UserID)
	if err != nil {
		return nil, nil, err
	}
	for _, x := range mine {
		if !x.On.After(r.today) {
			on := x.On
			out = append(out, Item{"esay-" + x.Activity, "Say what you saw of EdTech", x.Name, "Open", followPage, &on})
		}
	}
	home := r.home.ID
	if home == "" || !r.plans(home) {
		return out, schools, nil
	}
	list, err := readPrograms(ctx, s.db, []string{home})
	if err != nil {
		return nil, nil, err
	}
	members, err := membersOf(ctx, s.db, projectsOf(list), "")
	if err != nil {
		return nil, nil, err
	}
	if err := looksOf(ctx, s.db, members, r.today); err != nil {
		return nil, nil, err
	}
	due, late, said, oldest := tallyLooks(members)
	for _, m := range members {
		for _, l := range m.Looks {
			schools[m.School] = schools[m.School] || l.open() && l.Code != "olp"
		}
	}
	if due > 0 {
		about := regional.Plural(due, "school", "schools")
		if late > 0 {
			about += ", " + strconv.Itoa(late) + " late"
		}
		out = append(out, Item{"elok-" + home, "Follow up trained schools", about, "Open", followPage, oldest})
	}
	if said > 0 {
		out = append(out, Item{"elos-" + home, "Record what visitors saw", regional.Plural(said, "school", "schools"), "Open", followPage + "&look=" + strconv.Itoa(lookSaid), nil})
	}
	online, err := s.onlineWaiting(ctx, r, list, members)
	return append(out, online...), schools, err
}

// tallyLooks counts the schools with a look due or late, those late, and
// those whose visitor's words wait to be recorded.
func tallyLooks(members []member) (due, late, said int, oldest *time.Time) {
	open, over, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, m := range members {
		for _, l := range m.Looks {
			switch l.State {
			case lookLate, lookDue:
				open[m.School] = true
				if l.State == lookLate {
					over[m.School] = true
				}
				if day := l.Due; oldest == nil || day.Before(*oldest) {
					oldest = &day
				}
			case lookSaid:
				seen[m.School] = true
			}
		}
	}
	return len(open), len(over), len(seen), oldest
}

// weeklyLooks tells each coordinator once a week which follow-ups are due.
func (c *call) weeklyLooks(today time.Time) error {
	week := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	countries, err := desk.Column[string](c.Call, `SELECT DISTINCT g.country_id::text FROM edtech.program g WHERE g.ended_at IS NULL AND NOT EXISTS (SELECT 1 FROM edtech.weekly_list w WHERE w.country_id = g.country_id AND w.week = $1::date) ORDER BY 1`, week)
	if err != nil {
		return err
	}
	for _, country := range countries {
		list, err := readPrograms(c, c.Q, []string{country})
		if err != nil {
			return err
		}
		members, err := membersOf(c, c.Q, projectsOf(list), "")
		if err != nil {
			return err
		}
		if err := looksOf(c, c.Q, members, today); err != nil {
			return err
		}
		due, late, _, _ := tallyLooks(members)
		n, err := c.Exec(`INSERT INTO edtech.weekly_list (country_id, week, schools, at) VALUES ($1::uuid, $2, $3, $4) ON CONFLICT (country_id, week) DO NOTHING`, country, week, due, c.Now)
		if err != nil {
			return err
		}
		if n == 0 || due == 0 {
			continue
		}
		body := regional.Plural(due, "trained school needs", "trained schools need") + " a follow-up in the next 30 days"
		if late > 0 {
			body += ", and " + strconv.Itoa(late) + " of them " + map[bool]string{true: "is", false: "are"}[late == 1] + " late"
		}
		if err := c.tell(office{officeCoordinator, country}, "", "followups", "", "Follow-ups this week", body+". Add them to visits already planned where you can.", "normal"); err != nil {
			return err
		}
	}
	return nil
}
