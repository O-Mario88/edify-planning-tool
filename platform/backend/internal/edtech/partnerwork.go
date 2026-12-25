package edtech

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pricing"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The partners' part of a program (docs/migration/195-edtech-partner-work.md):
// the Project Coordinator hands accepted schools to a partner, within the
// number of schools it may hold, and takes back what it has not dated.

// work is what a hand-over asks of the partner. Its purpose is the
// platform's own; what is asked is kept beside the hand-over.
type work struct{ Code, Title, Purpose string }

var works = []work{
	{"training", "In-school Training", activities.ProgramTraining},
	{"observe", "Follow-up: observe teachers", activities.ProgramFollowUp},
	{"coach", "Follow-up: coach teachers", activities.ProgramFollowUp},
	{"mentor", "Follow-up: mentor teachers", activities.ProgramFollowUp},
	{"platform", "Follow-up: use of the learning platform", activities.ProgramFollowUp},
	{"assess", "Equipment visit: assess the technology", activities.ProgramEquipment},
	{"install", "Equipment visit: install", activities.ProgramEquipment},
	{"support", "Equipment visit: technical support", activities.ProgramEquipment},
	{"check", "Equipment visit: check the devices", activities.ProgramEquipment},
}

func workOf(code string) work {
	i := slices.IndexFunc(works, func(w work) bool { return w.Code == code })
	if i < 0 {
		return work{Code: code, Title: "Not said"}
	}
	return works[i]
}

func workChoices() desk.Choices {
	out := desk.Choices{}
	for _, w := range works {
		out = append(out, [2]string{w.Code, w.Title})
	}
	return out
}

const assignPath = programsPage + "/assign"

func partnerWorkForms() []act {
	return []act{
		{"/programs/assign", assignForm, saveAssign},
		{"/programs/partners/limit", partnerLimitForm, savePartnerLimit},
		{"/programs/members/" + key + "/ask-back", askBackForm, saveAskBack},
		{"/programs/members/" + key + "/take-back", takeBackForm, saveTakeBack},
		{"/programs/back/" + ref + "/decline", declineBackForm, saveDeclineBack},
	}
}

// ── A partner's room ────────────────────────────────────────────────────────

// partnerRoom is a partner in a program for a year. A school counts once,
// however much is asked for it.
type partnerRoom struct {
	Project, Partner, Name       string
	Most                         *int
	Schools, Scheduled, Verified int
	Quarters                     []int
}

func (r partnerRoom) left() (n int, free bool) {
	if r.Most == nil {
		return 0, true
	}
	return max(*r.Most-r.Schools, 0), false
}

// leftWords is the room as a person reads it.
func (r partnerRoom) leftWords() string {
	n, free := r.left()
	switch {
	case free:
		return "no limit set"
	case n == 0:
		return "full, " + strconv.Itoa(r.Schools) + " of " + strconv.Itoa(*r.Most)
	}
	return regional.Plural(n, "place", "places") + " left"
}

func (r partnerRoom) quarters() string {
	out := []string{}
	for i, n := range r.Quarters {
		if n > 0 {
			out = append(out, fmt.Sprintf("Q%d: %d", i+1, n))
		}
	}
	return regional.OrNone(strings.Join(out, ", "))
}

// roomsOf are the partners that hold schools in some programs in a year, or
// have a number for them; partner narrows them to one.
func roomsOf(ctx context.Context, q orgstructure.Querier, projects []string, fy, partner string) ([]partnerRoom, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	return rowsOf[partnerRoom](ctx, q, "reading the partners' room", `WITH held AS (SELECT k.*, k.activity_status IS NOT NULL AS dated, COALESCE(k.activity_status = ANY($5::text[]), false) AS checked FROM (`+programroom.Held+`) k WHERE k.fy = $3 AND ($4 = '' OR k.partner_id = $4)),
 counted AS (SELECT project_id, partner_id, count(DISTINCT school_id)::int AS schools, count(DISTINCT school_id) FILTER (WHERE dated)::int AS dated, count(DISTINCT school_id) FILTER (WHERE checked)::int AS checked,
   ARRAY[count(DISTINCT school_id) FILTER (WHERE quarter = 1), count(DISTINCT school_id) FILTER (WHERE quarter = 2), count(DISTINCT school_id) FILTER (WHERE quarter = 3), count(DISTINCT school_id) FILTER (WHERE quarter = 4)]::int[] AS quarters FROM held GROUP BY 1, 2),
 limited AS (SELECT DISTINCT ON (project_id, partner_id) project_id, partner_id, most FROM edtech.partner_limit WHERE project_id = ANY($1) AND fy <= $3 AND ($4 = '' OR partner_id = $4) ORDER BY project_id, partner_id, fy DESC)
 SELECT COALESCE(c.project_id, l.project_id), p.id, p.name, l.most, COALESCE(c.schools, 0), COALESCE(c.dated, 0), COALESCE(c.checked, 0), COALESCE(c.quarters, ARRAY[0, 0, 0, 0])
 FROM counted c FULL JOIN limited l ON l.project_id = c.project_id AND l.partner_id = c.partner_id JOIN partner p ON p.id = COALESCE(c.partner_id, l.partner_id) ORDER BY p.name, p.id, 1`,
		projects, programroom.NotHeld, fy, partner, regional.VerifiedStatuses())
}

// ── Assigning ───────────────────────────────────────────────────────────────

// candidate is a partner as the drawer lists it.
type candidate struct {
	ID, Name                 string
	Approved, Near           bool
	Due, Done                int
	Room                     partnerRoom
	Codes, Covers, WorksHere []string
}

// candidates are the partners who may take new work, best first: approved
// for the program, already in the district, with room, and with the better
// record. Any of them can be chosen.
func (c *call) candidates(p running, fy string, districts []string) ([]candidate, error) {
	type found struct {
		ID, Name      string
		Codes, Covers []string
		Works         []string
		Due, Done     int
	}
	list, err := desk.Rows[found](c.Call, `SELECT p.id, p.name, p.activity_codes, p.coverage_districts,
  ARRAY(SELECT DISTINCT d.name::text FROM partner_assignment h JOIN school s ON s.id = h.school_id JOIN district d ON d.id = s.district_id WHERE h.partner_id = p.id AND h.status NOT IN ('returned_to_staff', 'returned', 'cancelled') AND d.name = ANY($1)),
  COALESCE(k.due, 0), COALESCE(k.done, 0)
 FROM partner p LEFT JOIN LATERAL (SELECT count(*)::int AS due, count(*) FILTER (WHERE a.status = ANY($3::text[]))::int AS done FROM activity a
   WHERE a.assigned_partner_id = p.id AND a.deleted_at IS NULL AND NOT a.status = ANY($4::text[]) AND a.planned_date < $2::date AND a.planned_date >= $2::date - 730) k ON true
 WHERE p.deleted_at IS NULL AND p.active_status AND p.partner_role <> 'loan' AND NOT EXISTS (SELECT 1 FROM partner_hold h WHERE h.partner_id = p.id AND h.lifted_at IS NULL) ORDER BY p.name, p.id`,
		districts, c.Today(), regional.DeliveredStatuses(), regional.NotInPlanStatuses())
	if err != nil {
		return nil, err
	}
	rooms, err := roomsOf(c, c.Q, []string{p.Project}, fy, "")
	if err != nil {
		return nil, err
	}
	out := make([]candidate, len(list))
	for i, x := range list {
		k := candidate{ID: x.ID, Name: x.Name, Due: x.Due, Done: x.Done, Approved: len(x.Codes) == 0 || slices.Contains(x.Codes, p.kind().course()), Near: len(x.Works) > 0, Room: partnerRoom{Project: p.Project, Partner: x.ID, Name: x.Name}}
		k.Near = k.Near || slices.ContainsFunc(districts, func(d string) bool {
			return slices.ContainsFunc(x.Covers, func(y string) bool { return strings.EqualFold(y, d) })
		})
		if j := slices.IndexFunc(rooms, func(r partnerRoom) bool { return r.Partner == x.ID }); j >= 0 {
			k.Room = rooms[j]
		}
		out[i] = k
	}
	slices.SortStableFunc(out, func(a, b candidate) int {
		for _, pair := range [][2]bool{{a.Approved, b.Approved}, {a.Near, b.Near}, {a.roomy(), b.roomy()}} {
			if pair[0] != pair[1] {
				if pair[0] {
					return -1
				}
				return 1
			}
		}
		// Shares compared without dividing; nothing due yet stands between
		// a full record and a missed one.
		return b.share() - a.share()
	})
	return out, nil
}

func (k candidate) roomy() bool { n, free := k.Room.left(); return free || n > 0 }

func (k candidate) share() int {
	if k.Due == 0 {
		return 50
	}
	return 100 * k.Done / k.Due
}

func (k candidate) label() string {
	about := []string{}
	if !k.Approved {
		about = append(about, "not approved for this program")
	}
	if k.Near {
		about = append(about, "in the district")
	}
	about = append(about, k.Room.leftWords())
	if k.Due > 0 {
		about = append(about, fmt.Sprintf("%d of %d done", k.Done, k.Due))
	}
	return k.Name + " (" + strings.Join(about, ", ") + ")"
}

type assigning struct {
	program  running
	members  []member
	partners []candidate
}

// inProgram are the ticked members of one program the person runs.
func (c *call) inProgram(ids []string) (running, []member, error) {
	if len(ids) == 0 {
		return running{}, nil, desk.Refuse("Tick the schools first.")
	}
	if len(ids) > mostAtOnce {
		return running{}, nil, desk.Refuse("Assign at most %d schools at a time.", mostAtOnce)
	}
	home := c.who.home.ID
	if home == "" || !c.who.plans(home) {
		return running{}, nil, closed()
	}
	projects, err := desk.Column[string](c.Call, `SELECT DISTINCT project_id FROM project_school_assignment WHERE id = ANY($1)`, ids)
	if err != nil {
		return running{}, nil, err
	}
	list, err := c.openPrograms(home)
	if err != nil {
		return running{}, nil, err
	}
	i := slices.IndexFunc(list, func(p running) bool { return slices.Contains(projects, p.Project) })
	if len(projects) != 1 || i < 0 {
		return running{}, nil, closed()
	}
	members, err := membersOf(c, c.Q, projects, "")
	if err != nil {
		return running{}, nil, err
	}
	members = slices.DeleteFunc(members, func(m member) bool { return !slices.Contains(ids, m.ID) })
	if len(members) == 0 {
		return running{}, nil, closed()
	}
	return list[i], members, nil
}

// quartersAhead are the quarters work can still be planned in.
func quartersAhead(today time.Time) desk.Choices {
	fy := fiscal(today)
	out := desk.Choices{}
	for i := quarterOf(today); i <= 4; i++ {
		out = append(out, [2]string{fmt.Sprintf("%s-%d", fy, i), fmt.Sprintf("Quarter %d, FY%s", i, fy)})
	}
	for i := 1; i <= 4; i++ {
		out = append(out, [2]string{fmt.Sprintf("%s-%d", nextYear(fy), i), fmt.Sprintf("Quarter %d, FY%s", i, nextYear(fy))})
	}
	return out
}

func quarterOf(day time.Time) int { return (int(day.Month())+2)%12/3 + 1 }

// plannedQuarter is the next quarter the approved plan has training in for
// the program, as a choice and in words; empty when it has none.
func (c *call) plannedQuarter(p running) (string, string, error) {
	var fy string
	var quarter, schools int
	found, err := c.One(`SELECT d.fy, l.quarter, sum(l.schools)::int FROM edtech.document d JOIN edtech.plan_line l ON l.document_id = d.id AND l.removed_at IS NULL
 WHERE d.kind = 'plan' AND d.status = 'approved' AND d.country_id::text = $1 AND l.priority = $2 AND l.work = 'train' AND (d.fy, l.quarter) >= ($3, $4) GROUP BY 1, 2 ORDER BY 1, 2 LIMIT 1`,
		[]any{p.Country, p.kind().Priority, fiscal(c.Today()), quarterOf(c.Today())}, &fy, &quarter, &schools)
	if err != nil || !found {
		return "", "Not in an approved plan", err
	}
	words := fmt.Sprintf("Quarter %d, FY%s", quarter, fy)
	if schools > 0 {
		words += " (" + regional.Plural(schools, "school", "schools") + ")"
	}
	return fmt.Sprintf("%s-%d", fy, quarter), words, nil
}

// costs are what each kind of work costs for one school at the approved
// rates, as label and amount.
func (c *call) costs(p running) ([]string, error) {
	money, err := c.currencies(p.Country)
	if err != nil {
		return nil, err
	}
	type standard struct{ Kind, ID, Profile string }
	items, err := desk.Rows[standard](c.Call, `SELECT workflow_kind, id, COALESCE(costing_profile, '') FROM activity_catalogue_item WHERE stable_code IN ('STANDARD_IN_SCHOOL_TRAINING', 'STANDARD_TRAINING_FOLLOW_UP_VISIT', 'STANDARD_SCHOOL_VISIT')`)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, x := range [][2]string{{"in_school_training", "In-school Training"}, {"training_follow_up_visit", "Follow-up"}, {"school_visit", "Equipment visit"}} {
		i := slices.IndexFunc(items, func(s standard) bool { return s.Kind == x[0] })
		if i < 0 {
			continue
		}
		priced, err := pricing.PreviewPartnerWork(c, c.Q, items[i].Kind, items[i].ID, items[i].Profile)
		if err != nil {
			return nil, err
		}
		words := "No approved rate yet"
		if priced != nil && !priced.Missing && priced.Amount > 0 {
			words = money[0][0] + " " + regional.Count(int(priced.Amount))
		}
		out = append(out, x[1], words)
	}
	return append(out, "Training online", "Free"), nil
}

var deliveries = desk.Choices{{"in_person", "In person"}, {"online", "Online (training only)"}}

func assignForm(c *call) (*sheet, error) {
	program, members, err := c.inProgram(projectcapacity.TickedCodes(c.Query["assignments"]))
	if err != nil {
		return nil, err
	}
	districts, pick, ticked := []string{}, desk.Choices{}, []string{}
	for _, m := range members {
		if m.District != "" && !slices.Contains(districts, m.District) {
			districts = append(districts, m.District)
		}
		pick = append(pick, [2]string{m.ID, fmt.Sprintf("%s (%s, %s)", m.Name, m.Code, lower1(memberSteps[m.Step()]))})
		ticked = append(ticked, m.ID)
	}
	partners, err := c.candidates(program, fiscal(c.Today()), districts)
	if err != nil {
		return nil, err
	}
	if len(partners) == 0 {
		return nil, desk.Refuse("No active partner may take new work now.")
	}
	choices := desk.Choices{}
	for _, p := range partners {
		choices = append(choices, [2]string{p.ID, p.label()})
	}
	f := &sheet{title: "Assign to a partner", sub: program.kind().Title, submit: "Assign", about: assigning{program, members, partners}}
	quarter := ""
	if !c.saving {
		planned, words, err := c.plannedQuarter(program)
		if err != nil {
			return nil, err
		}
		if quarter = planned; quarter == "" {
			quarter = fmt.Sprintf("%s-%d", fiscal(c.Today()), quarterOf(c.Today()))
		}
		costs, err := c.costs(program)
		if err != nil {
			return nil, err
		}
		f.above = []*desk.Item{desk.Facts("In the approved plan", words), desk.Heading("Cost for each school, at the approved rates"), desk.Facts(costs...)}
	}
	value := ""
	if !slices.ContainsFunc(members, func(m member) bool { return m.Step() >= stepDelivered }) {
		value = "training"
	}
	f.in = []in{
		{name: "schools", label: "Schools", kind: "checklist", must: true, pick: pick, value: strings.Join(ticked, ",")},
		{name: "partner", label: "Partner", kind: "select", must: true, pick: choices, blank: "Choose", help: "The best match is first: approved for the program, in the district, with room, and with the better record. Any partner can be chosen."},
		{name: "work", label: "What is required", kind: "select", must: true, pick: workChoices(), blank: "Choose", value: value},
		{name: "how", label: "In person or online", kind: "select", must: true, pick: deliveries, value: "in_person"},
		{name: "quarter", label: "Planned quarter", kind: "select", must: true, pick: quartersAhead(c.Today()), value: quarter, help: "The partner chooses the day."},
		{name: "follow_ups", label: "Follow-up visits expected after it", kind: "number", most: 12, value: "0"},
		{name: "evidence", label: "Evidence needed", kind: "textarea", long: 500, help: "Beside what the tool always asks for."},
		{name: "instructions", label: "Instructions", kind: "textarea", long: 1000}}
	if c.saving {
		f.in = append(f.in, raiseFields(0)...)
	}
	return f, nil
}

// raiseFields let the coordinator lift a full partner's limit in the drawer.
func raiseFields(least int) []in {
	return []in{{name: "raise", label: "Raise the limit to", kind: "number", must: least > 0, least: float64(least), most: 5000}, {name: "why", label: "Why raise it", kind: "textarea", must: least > 0, long: 500, help: "This is kept with the change."}}
}

func saveAssign(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(assigning)
	ticked, w := c.Values.List("schools"), workOf(c.text("work"))
	chosen := slices.DeleteFunc(slices.Clone(x.members), func(m member) bool { return !slices.Contains(ticked, m.ID) })
	partner := x.partners[slices.IndexFunc(x.partners, func(p candidate) bool { return p.ID == c.text("partner") })]
	online := c.text("how") == "online"
	if online && w.Code != "training" {
		return desk.Answer{}, desk.Refuse("Only a training can be given online. Choose in person for this work.")
	}
	fy, q, _ := strings.Cut(c.text("quarter"), "-")
	quarter, _ := strconv.Atoi(q)
	if err := c.hold([]string{x.program.Project}); err != nil {
		return desk.Answer{}, err
	}
	schools := make([]string, len(chosen))
	for i, m := range chosen {
		schools[i] = m.School
	}
	if w.Code == "training" {
		// Two partners sent to give the same training is a waste of both.
		busy, err := desk.Column[string](c.Call, `SELECT s.name || ' (' || p.name || ')' FROM partner_assignment h JOIN school s ON s.id = h.school_id JOIN partner p ON p.id = h.partner_id LEFT JOIN activity a ON a.id = h.scheduled_activity_id
 WHERE h.project_id = $1 AND h.school_id = ANY($2) AND h.purpose_of_visit = $3 AND h.status NOT IN ('returned_to_staff', 'returned', 'cancelled') AND (a.id IS NULL OR a.deleted_at IS NULL AND a.status = ANY($4::text[])) ORDER BY 1`,
			x.program.Project, schools, w.Purpose, regional.NotStartedStatuses())
		if err != nil {
			return desk.Answer{}, err
		}
		if len(busy) > 0 {
			return desk.Answer{}, desk.Refuse("This training is with a partner already: %s. Untick them, or take them back first.", strings.Join(busy[:min(len(busy), 5)], ", "))
		}
	}
	if err := c.makeRoom(x.program, partner, fy, schools, f); err != nil {
		return desk.Answer{}, err
	}
	if c.s.Plans == nil {
		return desk.Answer{}, desk.Refuse("Partners cannot be assigned here yet.")
	}
	notes := x.program.kind().Title + ": " + w.Title + "."
	if online {
		notes += " Online."
	}
	for _, t := range [][2]string{{"Evidence needed", c.text("evidence")}, {"Instructions", c.text("instructions")}} {
		if t[1] != "" {
			notes += "\n" + t[0] + ": " + t[1]
		}
	}
	req := activities.ProgramHandOver{Project: x.program.Project, Partner: partner.ID, Purpose: w.Purpose, Schools: schools, Notes: notes}
	if w.Code == "training" {
		req.Course = x.program.kind().course()
	}
	made, err := c.s.Plans.HandOverProgram(c, c.Tx(), c.Person, req)
	if why, no := activities.IsRefusal(err); no {
		return desk.Answer{}, desk.Refuse("%s", why)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	for _, id := range made.IDs() {
		if _, err := c.Exec(`INSERT INTO edtech.assignment (assignment_id, project_id, work, online, fy, quarter, follow_ups, evidence, instructions, made_by, made_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			id, x.program.Project, w.Code, online, fy, quarter, c.whole("follow_ups"), c.text("evidence"), c.text("instructions"), c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	c.says("assigned", "", "Schools assigned to you", fmt.Sprintf("%s for %s: %s, quarter %d of FY%s. Set a day for each, or return it.", regional.Plural(len(chosen), "school", "schools"), x.program.kind().Title, w.Title, quarter, fy), "high", made.User)
	person, origin := c.Person, c.Origin
	c.AfterCommit(func(ctx context.Context) { c.s.Plans.AnnounceProgram(ctx, made, origin) })
	return done(regional.Plural(len(chosen), "school", "schools")+" assigned to "+partner.Name+".", programsPage+"?tab="+x.program.Code),
		c.Audit("edtech.partner_assigned", "Project", x.program.Project, map[string]any{"program": x.program.Code, "partner": partner.ID, "work": w.Code, "online": online, "fy": fy, "quarter": quarter, "schools": len(chosen), "by": person.UserID})
}

// makeRoom stops at a full partner, and gives the drawer back with the
// fields that raise its limit; with those filled in, it raises it.
func (c *call) makeRoom(p running, partner candidate, fy string, schools []string, f *sheet) error {
	room, err := programroom.Of(c, c.Q, p.Project, partner.ID, fy)
	if err != nil {
		return err
	}
	ok, more := room.Takes(schools)
	if ok {
		return nil
	}
	need := len(room.Held) + more
	words := fmt.Sprintf("%s is full in %s for FY%s: it has %d of %d schools, and this adds %d.", partner.Name, p.kind().Title, fy, len(room.Held), *room.Most, more)
	to := c.maybe("raise")
	if to == nil || c.text("why") == "" || int(*to) < need {
		again := *f
		again.in = append(slices.DeleteFunc(slices.Clone(f.in), func(i in) bool { return i.name == "raise" || i.name == "why" }), raiseFields(need)...)
		for i := range again.in {
			again.in[i].value = c.Values.Text(again.in[i].name)
		}
		again.above = []*desk.Item{desk.Note(words+" Raise its limit below with a reason, untick schools, or choose another partner.", "danger")}
		if to != nil && int(*to) < need {
			words += fmt.Sprintf(" Raise the limit to %d or more.", need)
		} else {
			words += " To go on, raise its limit and say why."
		}
		return &desk.Refused{Message: words, Drawer: again.drawer(c.Values.Text(formKey))}
	}
	return c.limitPartner(p, partner.ID, fy, room.Most, int(*to), c.text("why"))
}

func (c *call) limitPartner(p running, partner, fy string, before *int, after int, why string) error {
	if _, err := c.Exec(`INSERT INTO edtech.partner_limit (project_id, partner_id, fy, most, set_by, set_at) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (project_id, partner_id, fy) DO UPDATE SET most = excluded.most, set_by = excluded.set_by, set_at = excluded.set_at`,
		p.Project, partner, fy, after, c.Person.UserID, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`INSERT INTO edtech.partner_raise (project_id, partner_id, fy, before, after, why, by_user_id, at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, p.Project, partner, fy, before, after, why, c.Person.UserID, c.Now); err != nil {
		return err
	}
	was := any(nil)
	if before != nil {
		was = *before
	}
	return c.Audit("edtech.partner_limit_set", "Partner", partner, map[string]any{"program": p.Code, "project": p.Project, "fy": fy, "before": was, "after": after, "why": why})
}

// ── Setting a limit ─────────────────────────────────────────────────────────

func partnerLimitForm(c *call) (*sheet, error) {
	home := c.who.home
	if home.ID == "" || !c.who.plans(home.ID) {
		return nil, closed()
	}
	list, err := c.openPrograms(home.ID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("Set up the programs first.")
	}
	pick := desk.Choices{}
	for _, p := range list {
		pick = append(pick, [2]string{p.Project, p.kind().Title})
	}
	partners, err := c.Pairs(`SELECT id, name FROM partner WHERE deleted_at IS NULL AND active_status AND partner_role <> 'loan' ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	fy := fiscal(c.Today())
	return &sheet{title: "Limit a partner", sub: home.Name, submit: "Save", about: list, above: []*desk.Item{desk.Line("How many schools a partner may hold in a program in the year. A partner with no number has no limit. The last number stands until a new one is given.")}, in: []in{
		{name: "project", label: "Program", kind: "select", must: true, pick: pick, blank: "Choose", value: c.Query.Get("project")},
		{name: "partners", label: "Partners", kind: "checklist", must: true, pick: partners, value: c.Query.Get("partner")},
		{name: "fy", label: "Year", kind: "select", must: true, pick: desk.Choices{{fy, "FY" + fy}, {nextYear(fy), "FY" + nextYear(fy)}}, value: fy},
		{name: "most", label: "Schools each", kind: "number", must: true, most: 5000, value: c.Query.Get("most")},
		{name: "why", label: "Why", kind: "textarea", long: 500, help: "Needed when it changes a number given before."}}}, nil
}

func savePartnerLimit(c *call, f *sheet) (desk.Answer, error) {
	list, fy, most := f.about.([]running), c.text("fy"), int(c.whole("most"))
	p := list[slices.IndexFunc(list, func(p running) bool { return p.Project == c.text("project") })]
	if err := c.hold([]string{p.Project}); err != nil {
		return desk.Answer{}, err
	}
	partners := c.Values.List("partners")
	for _, id := range partners {
		room, err := programroom.Of(c, c.Q, p.Project, id, fy)
		if err != nil {
			return desk.Answer{}, err
		}
		if most < len(room.Held) {
			return desk.Answer{}, desk.Refuse("%s has %s in it already. Give at least that many.", f.in[1].pick.Label(id), regional.Plural(len(room.Held), "school", "schools"))
		}
		if room.Most != nil && *room.Most != most && c.text("why") == "" {
			return desk.Answer{}, desk.Refuse("%s has a limit of %d now. Say why it changes.", f.in[1].pick.Label(id), *room.Most)
		}
		if err := c.limitPartner(p, id, fy, room.Most, most, c.text("why")); err != nil {
			return desk.Answer{}, err
		}
	}
	users, err := desk.Column[string](c.Call, `SELECT user_id FROM partner WHERE id = ANY($1) AND user_id IS NOT NULL ORDER BY 1`, partners)
	if err != nil {
		return desk.Answer{}, err
	}
	c.says("assigned", "", "Your limit in "+p.kind().Title, fmt.Sprintf("You may hold up to %s in it in FY%s.", regional.Plural(most, "school", "schools"), fy), "normal", users...)
	return done("Saved for "+regional.Plural(len(partners), "partner", "partners")+".", limitsPage), nil
}

// ── Taking a school back ────────────────────────────────────────────────────

type handBack struct {
	member
	ask *backAsk
}

type backAsk struct {
	ID, Assignment, Project, School, SchoolName, Country, By, ByName, Why string
	At                                                                    time.Time
}

const backSQL = `SELECT k.id::text, k.assignment_id, k.project_id, k.school_id, s.name, g.country_id::text, k.asked_by, COALESCE(u.name, ''), k.why, k.asked_at
 FROM edtech.take_back k JOIN edtech.program g ON g.project_id = k.project_id JOIN school s ON s.id = k.school_id JOIN partner_assignment h ON h.id = k.assignment_id LEFT JOIN "user" u ON u.id = k.asked_by
 WHERE k.status = 'open' AND h.status IN ('assigned', 'pending_scheduling') AND `

// undated is the member whose hand-over no day has been set for.
func (c *call) undated() (handBack, error) {
	m, err := c.theMember(c.Args[0])
	if err != nil {
		return handBack{}, err
	}
	if m.Undated == "" {
		return handBack{}, desk.Refuse("No partner holds this school without a day. Once a day is set, the work stays with the partner.")
	}
	x := handBack{member: m}
	list, err := desk.Rows[backAsk](c.Call, backSQL+`k.assignment_id = $1`+c.lock("k"), m.Undated)
	if err == nil && len(list) == 1 {
		x.ask = &list[0]
	}
	return x, err
}

func askBackForm(c *call) (*sheet, error) {
	x, err := c.undated()
	if err != nil {
		return nil, err
	}
	if c.who.plans(x.Country) {
		return nil, desk.Refuse("You can take it back yourself.")
	}
	if x.ask != nil {
		return nil, desk.Refuse("This was asked for already. The Project Coordinator has it.")
	}
	return &sheet{title: "Ask to take it back", sub: x.Name, submit: "Ask", about: x, above: []*desk.Item{desk.Line(x.Partner + " holds it and has set no day yet. The Project Coordinator takes it back.")},
		in: []in{{name: "why", label: "Why", kind: "textarea", must: true, long: 500}}}, nil
}

func saveAskBack(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(handBack)
	n, err := c.Exec(`INSERT INTO edtech.take_back (assignment_id, project_id, school_id, asked_by, why, asked_at) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (assignment_id) WHERE status = 'open' DO NOTHING`, x.Undated, x.Project, x.School, c.Person.UserID, c.text("why"), c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("This was asked for already. The Project Coordinator has it.")
	}
	if err := c.tell(office{officeCoordinator, x.Country}, "", "limits", "", "A school is asked back from a partner", fmt.Sprintf("%s asks for %s back from %s: %s", c.Person.Name, x.Name, x.Partner, c.text("why")), "high"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent to the Project Coordinator."), c.Audit("edtech.take_back_asked", "PartnerAssignment", x.Undated, map[string]any{"project": x.Project, "school": x.School})
}

var afterwards = desk.Choices{{"keep", "Keep it in the program"}, {"leave", "Withdraw it from the program"}}

func takeBackForm(c *call) (*sheet, error) {
	x, err := c.undated()
	if err != nil {
		return nil, err
	}
	if !c.who.plans(x.Country) {
		return nil, closed()
	}
	f := &sheet{title: "Take it back", sub: x.Name, submit: "Take it back", about: x, above: []*desk.Item{desk.Facts("Partner", x.Partner, "Assigned", regional.When(x.HeldSince))}}
	value, why := "keep", ""
	if x.ask != nil {
		value, why = "leave", x.ask.Why
		f.above = append(f.above, desk.Facts("Asked by", x.ask.ByName+", "+dayWords(x.ask.At), "Why", x.ask.Why))
	}
	f.in = []in{{name: "then", label: "The school after that", kind: "select", must: true, pick: afterwards, value: value}, {name: "why", label: "Why", kind: "textarea", must: true, long: 500, value: why, help: "The partner and the person who added the school read this."}}
	return f, nil
}

func saveTakeBack(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(handBack)
	if c.s.Plans == nil || c.s.Partners == nil {
		return desk.Answer{}, desk.Refuse("Schools cannot be taken back here yet.")
	}
	if err := c.hold([]string{x.Project}); err != nil {
		return desk.Answer{}, err
	}
	back, err := partneroversight.TakeBack(c, c.Tx(), c.s.Plans, c.Person, x.Undated, x.Name, x.Name+" was taken back by the Project Coordinator. "+c.text("why"), c.Now)
	var no *partneroversight.SendError
	if errors.As(err, &no) {
		return desk.Answer{}, desk.Refuse("%s", no.Message)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	person := c.Person
	c.AfterCommit(func(ctx context.Context) {
		c.s.Partners.AfterClosure(ctx, c.Pool, c.s.Notices, c.Logger(), c.s.Plans, person, back, c.Now)
	})
	if err := c.closeAsk(x.Undated, "done", c.text("why")); err != nil {
		return desk.Answer{}, err
	}
	words := x.Name + " was taken back from " + x.Partner + "."
	if c.text("then") == "leave" {
		if _, _, why, err := c.enrolment().WithdrawIn(c, c.Tx(), c.Person, x.ID, "other", c.text("why"), c.Origin); err != nil {
			return desk.Answer{}, err
		} else if why != "" {
			return desk.Answer{}, desk.Refuse("%s Keep it in the program instead.", why)
		}
		if _, err := c.Exec(`UPDATE edtech.request SET status = 'withdrawn', decided_by = $3, decided_at = $4, decision_note = $5 WHERE project_id = $1 AND school_id = $2 AND status = 'accepted'`, x.Project, x.School, c.Person.UserID, c.Now, c.text("why")); err != nil {
			return desk.Answer{}, err
		}
		words += " It left the program."
	}
	to := []string{x.By}
	if x.ask != nil {
		to = append(to, x.ask.By)
	}
	officer, err := c.officerOf(x.School)
	if err != nil {
		return desk.Answer{}, err
	}
	c.says("programs", "", "A school was taken back from a partner", words+" "+c.text("why"), "normal", slices.Compact(slices.Sorted(slices.Values(append(to, officer...))))...)
	return done(words), c.Audit("edtech.taken_back", "PartnerAssignment", x.Undated, map[string]any{"project": x.Project, "school": x.School, "then": c.text("then")})
}

func (c *call) closeAsk(assignment, status, note string) error {
	_, err := c.Exec(`UPDATE edtech.take_back SET status = $2, decided_by = $3, decided_at = $4, note = $5 WHERE assignment_id = $1 AND status = 'open'`, assignment, status, c.Person.UserID, c.Now, note)
	return err
}

// officerOf is the account of the CCEO who holds a school.
func (c *call) officerOf(school string) ([]string, error) {
	return desk.Column[string](c.Call, `SELECT o.user_id FROM school s JOIN staff_profile o ON o.id = s.account_owner_id JOIN "user" u ON u.id = o.user_id AND u.is_active WHERE s.id = $1`, school)
}

func declineBackForm(c *call) (*sheet, error) {
	list, err := desk.Rows[backAsk](c.Call, backSQL+`k.id::text = $1`+c.lock("k"), c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !c.who.plans(list[0].Country) {
		return nil, closed()
	}
	a := list[0]
	return &sheet{title: "Leave it with the partner", sub: a.SchoolName, submit: "Leave it", about: a, above: []*desk.Item{desk.Facts("Asked by", a.ByName, "Why", a.Why)}, in: []in{{name: "note", label: "Why it stays", kind: "textarea", must: true, long: 500}}}, nil
}

func saveDeclineBack(c *call, f *sheet) (desk.Answer, error) {
	a := f.about.(backAsk)
	if err := c.closeAsk(a.Assignment, "declined", c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	c.says("programs", "", "A school stays with its partner", a.SchoolName+": "+c.text("note"), "normal", a.By)
	return done("It stays with the partner.", limitsPage), c.Audit("edtech.take_back_declined", "PartnerAssignment", a.Assignment, map[string]any{"project": a.Project})
}

// ── The tab ─────────────────────────────────────────────────────────────────

// partnerLimits are the partners of the programs, what is asked back from
// them, and every change to their limits.
func (v *view) partnerLimits(list []running, runs bool) ([]*screensv1.PageBlock, error) {
	watched := slices.DeleteFunc(slices.Clone(list), func(p running) bool { return !v.watches(p.Country) })
	if len(watched) == 0 {
		return nil, nil
	}
	of := map[string]running{}
	for _, p := range watched {
		of[p.Project] = p
	}
	rooms, err := roomsOf(v.ctx, v.s.db, projectsOf(watched), v.fy, "")
	if err != nil {
		return nil, err
	}
	where := func(p running) string {
		if len(v.countries) > 1 {
			return p.of(v.nameOfCountry(p.Country))
		}
		return p.of("")
	}
	out := []*screensv1.PageBlock{}
	if runs {
		asks, err := rowsOf[backAsk](v.ctx, v.s.db, "reading what is asked back", backSQL+`g.country_id::text = $1 ORDER BY k.asked_at, k.id`, v.home.ID)
		if err != nil {
			return nil, err
		}
		rows := []*screensv1.PageRow{}
		for _, a := range asks {
			var member string
			if err := v.s.db.QueryRow(v.ctx, `SELECT COALESCE((SELECT id FROM project_school_assignment WHERE project_id = $1 AND school_id = $2 LIMIT 1), '')`, a.Project, a.School).Scan(&member); err != nil {
				return nil, fail("reading a school's place", err)
			}
			row := regional.RowOf(regional.Link(a.SchoolName, schoolPage(a.School)), regional.Cell(where(of[a.Project])), regional.Cell(a.ByName), regional.Cell(a.Why), regional.Cell(dayWords(a.At)))
			desk.Act(row, desk.Menu("Take it back", programsPage+"/members/"+member+"/take-back"), desk.Menu("Leave it with the partner", programsPage+"/back/"+a.ID+"/decline"))
			rows = append(rows, row)
		}
		if len(rows) > 0 {
			out = append(out, regional.Table("Schools asked back from a partner", "", cols("School", "Program", "Asked by", "Why", "Asked"), rows))
		}
	}
	rows := []*screensv1.PageRow{}
	for _, r := range rooms {
		p := of[r.Project]
		row := regional.RowOf(append([]*screensv1.PageCell{regional.Cell(r.Name), regional.Cell(where(p))}, r.cells()...)...)
		if runs && p.Country == v.home.ID && p.Open {
			q := url.Values{"project": {r.Project}, "partner": {r.Partner}}
			if r.Most != nil {
				q.Set("most", strconv.Itoa(*r.Most))
			}
			desk.Act(row, desk.Menu("Change the limit", programsPage+"/partners/limit?"+q.Encode()))
		}
		rows = append(rows, row)
	}
	t := regional.Paged("Partners in FY"+v.fy, "No partner holds a school in a program this year.", cols(append([]string{"Partner", "Program"}, roomLabels...)...), rows, v.query, "partners_page")
	t.GetTable().Footnote = "A school counts once for a partner, however much work is asked for it. One that is returned or taken back frees its place. A full partner takes no more until its limit is raised, with a reason."
	out = append(out, t)
	type change struct {
		Project, Partner, FY string
		Before               *int
		After                int
		Why, By              string
		At                   time.Time
	}
	changes, err := rowsOf[change](v.ctx, v.s.db, "reading the changes to the limits", `SELECT r.project_id, p.name, r.fy, r.before, r.after, r.why, COALESCE(u.name, ''), r.at FROM edtech.partner_raise r JOIN partner p ON p.id = r.partner_id LEFT JOIN "user" u ON u.id = r.by_user_id WHERE r.project_id = ANY($1) AND r.fy = $2 ORDER BY r.at DESC, r.id`, projectsOf(watched), v.fy)
	if err != nil {
		return nil, err
	}
	rows = nil
	for _, x := range changes {
		was := "No limit"
		if x.Before != nil {
			was = regional.Count(*x.Before)
		}
		rows = append(rows, regional.RowOf(regional.Cell(dayWords(x.At)), regional.Cell(x.Partner), regional.Cell(where(of[x.Project])), regional.Cell(was), regional.Cell(regional.Count(x.After)), regional.Cell(regional.OrNone(x.Why)), regional.Cell(x.By)))
	}
	if len(rows) > 0 {
		out = append(out, regional.Paged("Changes to partner limits", "", cols("Day", "Partner", "Program", "#From", "#To", "Why", "By"), rows, v.query, "changes_page"))
	}
	return out, nil
}

var roomLabels = []string{"#Limit", "#Assigned", "#Scheduled", "#Verified", "Room left", "By quarter"}

func (r partnerRoom) cells() []*screensv1.PageCell {
	limit, left, tone := "No limit", "Any", "neutral"
	if n, free := r.left(); !free {
		limit, left, tone = regional.Count(*r.Most), regional.Count(n), "success"
		if n == 0 {
			left, tone = "Full", "danger"
		}
	}
	return []*screensv1.PageCell{regional.Cell(limit), regional.Cell(regional.Count(r.Schools)), regional.Cell(regional.Count(r.Scheduled)), regional.Cell(regional.Count(r.Verified)), regional.Badge(left, tone), regional.Cell(r.quarters())}
}
