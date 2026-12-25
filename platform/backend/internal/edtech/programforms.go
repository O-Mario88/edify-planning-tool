package edtech

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// The forms of the EdTech programs: a CCEO or Program Lead puts schools
// forward, the Project Coordinator answers, sets the programs up and gives
// each person their places.

const (
	programsPage = Root + "/programs"
	limitsPage   = programsPage + "?tab=limits"
)

func programForms() []act {
	return []act{
		{"/programs/add", addForm, saveAdd},
		{"/programs/accept", answerRequests("accept"), saveAccept},
		{"/programs/return", answerRequests("return"), saveReturn},
		{"/programs/move", answerRequests("move"), saveMove},
		{"/programs/withdraw", answerRequests("withdraw"), saveWithdraw},
		{"/programs/members/" + key + "/withdraw", leaveForm, saveLeave},
		{"/programs/new", programForm, saveProgram},
		{"/programs/sort", sortForm, saveSort},
		{"/programs/limits/set", limitForm, saveLimit},
		{"/programs/limits/ask", placesForm, savePlaces},
		{"/programs/asks/" + ref + "/decline", declineForm, saveDecline},
	}
}

// enrolment is the projects' own way in and out, read through the save's
// transaction: a save that asked the pool for another connection while it
// holds a program would wait for the very saves that wait for it.
func (c *call) enrolment() *projectcapacity.Service {
	return projectcapacity.NewService(c.Q, func() time.Time { return c.Now })
}

// openPrograms are the country's programs that take schools.
func (c *call) openPrograms(country string) ([]running, error) {
	list, err := readPrograms(c, c.Q, []string{country})
	return slices.DeleteFunc(list, func(p running) bool { return !p.Open }), err
}

// hold keeps the programs to this save, so that two people adding at once
// cannot both take the last place.
func (c *call) hold(projects []string) error {
	list, err := desk.Column[string](c.Call, `SELECT project_id FROM edtech.program WHERE project_id = ANY($1) AND ended_at IS NULL ORDER BY project_id FOR UPDATE`, projects)
	if err == nil && len(list) != len(projects) {
		return desk.Refuse("One of these programs has been closed. Open the form again.")
	}
	return err
}

func (c *call) schoolsOf(where string, args ...any) ([]school, error) {
	return desk.Rows[school](c.Call, schoolSQL+where+` ORDER BY s.name, s.id`, args...)
}

// ── Adding schools ──────────────────────────────────────────────────────────

type adding struct {
	country  place
	programs []running
	// schools are those chosen before the form, else those it lists; typed
	// is whether School IDs are written in instead.
	schools       []school
	chosen, typed bool
	mine          []string
}

// addable is whether the school may be put forward by this person.
func (a adding) addable(c *call, s school) bool {
	return s.Country == a.country.ID && !s.Closed && (c.who.plans(a.country.ID) || slices.Contains(a.mine, s.ID))
}

func addForm(c *call) (*sheet, error) {
	home := c.who.home
	if home.ID == "" || !c.who.adds(home.ID) {
		return nil, closed()
	}
	a := adding{country: home}
	var err error
	if a.programs, err = c.openPrograms(home.ID); err != nil {
		return nil, err
	}
	if len(a.programs) == 0 {
		return nil, desk.Refuse("No EdTech program is set up in %s yet. The Project Coordinator sets them up on the EdTech Programs page.", home.Name)
	}
	if !c.who.plans(home.ID) {
		if a.mine, err = c.who.own(c, c.Now); err != nil {
			return nil, err
		}
	}
	keys := projectcapacity.TickedCodes(c.Query["school_ids"])
	f := &sheet{title: "Add to EdTech Program", submit: "Send to Project Coordinator"}
	if c.who.plans(home.ID) {
		f.submit = "Add schools"
	}
	var schoolField []in
	switch {
	case len(keys) > 0:
		a.chosen = true
		found, err := c.schoolsOf(`(s.id = ANY($1) OR s.school_id = ANY($1))`, keys)
		if err != nil {
			return nil, err
		}
		a.schools = slices.DeleteFunc(found, func(s school) bool { return !a.addable(c, s) })
		if len(a.schools) == 0 {
			return nil, desk.Refuse("None of these schools can be added from here. A CCEO or Program Lead adds their own schools, and a closed school joins nothing.")
		}
		if n := len(keys) - len(a.schools); n > 0 {
			f.above = append(f.above, desk.Note(regional.Plural(n, "school", "schools")+" left out: closed, or not among yours.", "warning"))
		}
	case c.who.plans(home.ID) || len(a.mine) > mostAtOnce*2:
		a.typed = true
		schoolField = []in{{name: "codes", label: "School IDs", kind: "textarea", must: true, help: "Separate them with commas or new lines."}}
	default:
		if a.schools, err = c.schoolsOf(`s.id = ANY($1)`, a.mine); err != nil {
			return nil, err
		}
		a.schools = slices.DeleteFunc(a.schools, func(s school) bool { return !a.addable(c, s) })
		if len(a.schools) == 0 {
			return nil, desk.Refuse("You have no open school to add.")
		}
		pick := desk.Choices{}
		for _, s := range a.schools {
			pick = append(pick, [2]string{s.ID, fmt.Sprintf("%s (%s, %s)", s.Name, s.Code, regional.OrNone(s.Type))})
		}
		schoolField = []in{{name: "schools", label: "Schools", kind: "checklist", must: true, pick: pick}}
	}
	places, err := quotasOf(c, c.Q, projectsOf(a.programs), fiscal(c.Today()))
	if err != nil {
		return nil, err
	}
	pick := desk.Choices{}
	for _, p := range a.programs {
		words := p.kind().Title
		if !c.who.plans(home.ID) {
			if left, free := places.left(p.Project, c.Person.StaffProfileID); !free {
				words += " (" + regional.Plural(left, "place", "places") + " left)"
			}
		}
		pick = append(pick, [2]string{p.Project, words})
	}
	value := ""
	extra := []in{}
	if len(a.schools) == 1 && a.chosen {
		s := a.schools[0]
		f.sub = s.Name
		if c.saving {
			extra = impressions
		} else if above, next, asked, err := c.about(s, a.programs); err != nil {
			return nil, err
		} else {
			f.above, value, extra = append(f.above, above...), next, asked
		}
	} else if a.chosen {
		f.sub = regional.Plural(len(a.schools), "school", "schools")
		names := []string{}
		for _, s := range a.schools[:min(len(a.schools), 12)] {
			names = append(names, s.Name+" ("+s.Code+")")
		}
		if n := len(a.schools) - len(names); n > 0 {
			names = append(names, "and "+strconv.Itoa(n)+" more")
		}
		f.above = append(f.above, desk.Line(strings.Join(names, ", ")+"."))
	}
	if len(a.schools) > mostAtOnce && a.chosen {
		return nil, desk.Refuse("Add at most %d schools at a time.", mostAtOnce)
	}
	f.in = append(schoolField, in{name: "programs", label: "Programs", kind: "checklist", must: true, pick: pick, value: value},
		in{name: "reason", label: "Why", kind: "select", must: true, pick: reasons, blank: "Choose"}, in{name: "note", label: "Note", kind: "textarea", long: 1000, help: "Needed when the reason is Other."})
	f.in = append(f.in, extra...)
	f.about = a
	return f, nil
}

// about is what is known of one school, the program its records point to,
// and the questions nobody has answered yet.
func (c *call) about(s school, list []running) ([]*desk.Item, string, []in, error) {
	j, err := c.s.journey(c, s, c.Today())
	if err != nil {
		return nil, "", nil, err
	}
	marks, err := marksOf(c, c.Q, s.ID)
	if err != nil {
		return nil, "", nil, err
	}
	joined, names := map[string]bool{}, []string{}
	members, err := membersOf(c, c.Q, projectsOf(list), s.ID)
	if err != nil {
		return nil, "", nil, err
	}
	for _, m := range members {
		for _, p := range list {
			if p.Project == m.Project {
				joined[p.Code] = true
				names = append(names, p.kind().Short)
			}
		}
	}
	before, err := readRequests(c, c.Q, `r.school_id = $1 ORDER BY r.added_at DESC, r.id LIMIT 20`, s.ID)
	if err != nil {
		return nil, "", nil, err
	}
	said := map[string]string{}
	for i := len(before) - 1; i >= 0; i-- {
		if before[i].Status == "waiting" {
			joined[before[i].Program] = true
			names = append(names, kindOf(before[i].Program).Short+" (waiting)")
		}
		_ = json.Unmarshal(before[i].Answers, &said)
	}
	results, err := desk.Column[string](c.Call, `SELECT 'FY' || fy || ': ' || COALESCE(round(average_score::numeric, 1)::text, 'no score') FROM ssa_record WHERE school_id = $1 AND deleted_at IS NULL AND verification_status = 'confirmed' ORDER BY date_of_ssa DESC, id LIMIT 2`, s.ID)
	if err != nil {
		return nil, "", nil, err
	}
	var officer string
	if _, err := c.One(`SELECT COALESCE(u.name, '') FROM school s JOIN staff_profile o ON o.id = s.account_owner_id JOIN "user" u ON u.id = o.user_id WHERE s.id = $1`, []any{s.ID}, &officer); err != nil {
		return nil, "", nil, err
	}
	above := []*desk.Item{desk.Facts("School ID", s.Code, "Type", upperFirst(regional.OrNone(s.Type)), "District", s.District, "Enrollment", regional.Count(s.Learners), "CCEO", officer, "SSA", strings.Join(results, ", "), "EdTech programs", strings.Join(names, ", "))}
	code, why := suggested(j, marks, joined)
	value := ""
	if i := slices.IndexFunc(list, func(p running) bool { return p.Code == code }); i >= 0 {
		value, why = list[i].Project, "Suggested: "+list[i].kind().Title+". "+why
	}
	above = append(above, desk.Note(why, "info"))
	asked := []in{}
	for _, i := range impressions {
		known := j.AssessedOn != nil && slices.Contains([]string{"power", "internet", "teachers"}, i.name) || i.name == "devices" && j.Units > 0 || i.name == "past" && j.TrainedOn != nil
		if !known {
			i.value = said[i.name]
			asked = append(asked, i)
		}
	}
	return above, value, asked, nil
}

func saveAdd(c *call, f *sheet) (desk.Answer, error) {
	a := f.about.(adding)
	if c.text("reason") == "other" && c.text("note") == "" {
		return desk.Answer{}, desk.Refuse("Say why in the note.")
	}
	list := a.schools
	switch {
	case a.typed:
		codes := projectcapacity.TickedCodes(strings.FieldsFunc(c.text("codes"), func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ';' }))
		found, err := c.schoolsOf(`s.school_id = ANY($1)`, codes)
		if err != nil {
			return desk.Answer{}, err
		}
		unknown := slices.DeleteFunc(slices.Clone(codes), func(x string) bool {
			return slices.ContainsFunc(found, func(s school) bool { return s.Code == x && a.addable(c, s) })
		})
		if len(unknown) > 0 {
			return desk.Answer{}, desk.Refuse("Not found among the schools you can add: %s.", strings.Join(unknown[:min(len(unknown), 10)], ", "))
		}
		list = found
	case !a.chosen:
		ticked := c.Values.List("schools")
		list = slices.DeleteFunc(slices.Clone(list), func(s school) bool { return !slices.Contains(ticked, s.ID) })
	}
	if len(list) > mostAtOnce {
		return desk.Answer{}, desk.Refuse("Add at most %d schools at a time.", mostAtOnce)
	}
	chosen := slices.DeleteFunc(slices.Clone(a.programs), func(p running) bool { return !slices.Contains(c.Values.List("programs"), p.Project) })
	projects, ids := projectsOf(chosen), make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	if err := c.hold(projects); err != nil {
		return desk.Answer{}, err
	}
	taken, err := desk.Column[string](c.Call, `SELECT project_id || '|' || school_id FROM project_school_assignment WHERE project_id = ANY($1) AND school_id = ANY($2)
 UNION SELECT project_id || '|' || school_id FROM edtech.request WHERE project_id = ANY($1) AND school_id = ANY($2) AND status = 'waiting'`, projects, ids)
	if err != nil {
		return desk.Answer{}, err
	}
	fy := fiscal(c.Today())
	places, err := quotasOf(c, c.Q, projects, fy)
	if err != nil {
		return desk.Answer{}, err
	}
	officers, err := c.enrolment().Officers(c, ids)
	if err != nil {
		return desk.Answer{}, err
	}
	said := map[string]string{}
	for _, i := range f.in {
		if slices.ContainsFunc(impressions, func(x in) bool { return x.name == i.name }) && c.text(i.name) != "" {
			said[i.name] = c.text(i.name)
		}
	}
	answers, err := json.Marshal(said)
	if err != nil {
		return desk.Answer{}, err
	}
	accepted, me := c.who.plans(a.country.ID), c.Person.StaffProfileID
	var first bool
	if _, err := c.One(`SELECT NOT EXISTS (SELECT 1 FROM edtech.request r JOIN edtech.program g ON g.project_id = r.project_id WHERE g.country_id = $1::uuid AND r.status = 'waiting' AND r.added_at >= $2)`, []any{a.country.ID, c.Now.Add(-24 * time.Hour)}, &first); err != nil {
		return desk.Answer{}, err
	}
	sent, there, refused, total := []string{}, 0, []string{}, 0
	for _, p := range chosen {
		type fresh struct {
			school
			holder string
		}
		use, news := map[string]int{}, []fresh{}
		for _, s := range list {
			if slices.Contains(taken, p.Project+"|"+s.ID) {
				there++
				continue
			}
			why, err := c.enrolment().ProgramRefusal(c, p.Project, s.ID)
			if err != nil {
				return desk.Answer{}, err
			}
			if why != "" {
				refused = append(refused, s.Name+": "+strings.TrimSuffix(why, "."))
				continue
			}
			holder := ""
			if !accepted {
				// A Program Lead adding a team member's school uses that
				// officer's place, when the officer has places.
				holder = me
				if !slices.Contains(officers[s.ID], me) {
					for _, o := range officers[s.ID] {
						if places.of(p.Project, o).Most != nil {
							holder = o
							break
						}
					}
				}
				use[holder]++
			}
			news = append(news, fresh{s, holder})
		}
		for holder, n := range use {
			left, free := places.left(p.Project, holder)
			if free || n <= left {
				continue
			}
			return desk.Answer{}, c.tooMany(places, p, holder, n, left)
		}
		for _, s := range news {
			status, by, at := "waiting", "", any(nil)
			if accepted {
				why, err := c.enrolment().EnrolIn(c, c.Tx(), p.Project, s.ID, "", c.Person.UserID, reasonWords(c.text("reason"), c.text("note")))
				if err != nil {
					return desk.Answer{}, err
				}
				if why != "" {
					return desk.Answer{}, desk.Refuse("%s", why)
				}
				status, by, at = "accepted", c.Person.UserID, c.Now
			}
			var id string
			if _, err := c.One(`INSERT INTO edtech.request (project_id, school_id, fy, reason, note, answers, staff_id, added_by, added_at, status, decided_by, decided_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''), $12) RETURNING id::text`,
				[]any{p.Project, s.ID, fy, c.text("reason"), c.text("note"), answers, s.holder, c.Person.UserID, c.Now, status, by, at}, &id); err != nil {
				return desk.Answer{}, err
			}
			if err := c.Audit("edtech.school_"+map[bool]string{true: "accepted", false: "added"}[accepted], "School", s.ID, map[string]any{"program": p.Code, "project": p.Project, "request": id, "reason": c.text("reason"), "staff": s.holder}); err != nil {
				return desk.Answer{}, err
			}
		}
		if len(news) > 0 {
			sent = append(sent, fmt.Sprintf("%d for %s", len(news), p.kind().Short))
			total += len(news)
		}
	}
	more := ""
	if there > 0 {
		more += fmt.Sprintf(" Already there: %d.", there)
	}
	if len(refused) > 0 {
		more += " Not added: " + strings.Join(refused[:min(len(refused), 3)], "; ") + "."
		if n := len(refused) - 3; n > 0 {
			more += fmt.Sprintf(" And %d more.", n)
		}
	}
	if total == 0 {
		return desk.Answer{}, desk.Refuse("Nothing was added.%s", more)
	}
	if accepted {
		return done("Added: " + strings.Join(sent, ", ") + "." + more), nil
	}
	if first {
		// One message a day: the To-Do list always has the whole count.
		if err := c.tell(office{officeCoordinator, a.country.ID}, "", "programs", "", "Schools are waiting for an EdTech program", c.Person.Name+" added "+strings.Join(sent, ", ")+". Accept, move or return them.", "normal"); err != nil {
			return desk.Answer{}, err
		}
	}
	return done("Sent to the Project Coordinator: " + strings.Join(sent, ", ") + "." + more), nil
}

// tooMany says which limit a choice of schools goes over.
func (c *call) tooMany(places quotas, p running, holder string, n, left int) error {
	who, have := "You", "have"
	if holder != c.Person.StaffProfileID {
		has, err := desk.Column[string](c.Call, `SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1`, holder)
		if err != nil {
			return err
		}
		who, have = strings.Join(has, ""), "has"
	}
	if places.of(p.Project, holder).Most == nil {
		return desk.Refuse("%s %s no places in %s. Ask the Project Coordinator for them on the EdTech Programs page, under Limits.", who, have, p.kind().Title)
	}
	return desk.Refuse("%s %s %s left in %s, and %d chosen. Untick some, or ask for more on the EdTech Programs page, under Limits.", who, have, regional.Plural(left, "place", "places"), p.kind().Title, n)
}

// ── The Project Coordinator's answer ────────────────────────────────────────

type answering struct {
	list []request
	to   []running
}

// answerRequests is the form that answers the schools named in its address.
func answerRequests(how string) func(*call) (*sheet, error) {
	return func(c *call) (*sheet, error) {
		ids := projectcapacity.TickedCodes(c.Query["ids"])
		if len(ids) == 0 {
			return nil, desk.Refuse("Tick the schools first.")
		}
		if len(ids) > mostAtOnce {
			return nil, desk.Refuse("Answer at most %d schools at a time.", mostAtOnce)
		}
		found, err := readRequests(c, c.Q, `r.id::text = ANY($1) ORDER BY s.name, r.id`+c.lock("r"), ids)
		if err != nil {
			return nil, err
		}
		x := answering{}
		for _, r := range found {
			may := c.who.plans(r.Country)
			if how == "withdraw" {
				may = r.By == c.Person.UserID || r.Staff != "" && r.Staff == c.Person.StaffProfileID
			}
			if !may {
				return nil, closed()
			}
			if r.Status == "waiting" {
				x.list = append(x.list, r)
			}
		}
		if len(x.list) == 0 {
			return nil, desk.Refuse("These were answered already. Open the page again to see the answers.")
		}
		f := &sheet{about: x}
		if n := len(x.list); n == 1 {
			r := x.list[0]
			f.sub = r.Name
			f.above = append(f.above, desk.Facts(append([]string{"School ID", r.Code, "Type", upperFirst(regional.OrNone(r.Type)), "District", r.District, "Enrollment", regional.Count(r.Learners), "Program asked for", kindOf(r.Program).Title, "Why", reasonWords(r.Reason, r.Note), "Added by", r.ByName + ", " + dayWords(r.At)}, r.impression()...)...))
		} else {
			f.sub = regional.Plural(n, "school", "schools")
			names := []string{}
			for _, r := range x.list[:min(n, 12)] {
				names = append(names, r.Name+" ("+kindOf(r.Program).Short+")")
			}
			if n > 12 {
				names = append(names, "and "+strconv.Itoa(n-12)+" more")
			}
			f.above = append(f.above, desk.Line(strings.Join(names, ", ")+"."))
		}
		switch how {
		case "accept":
			f.title, f.submit = "Accept into the program", "Accept"
		case "return":
			f.title, f.submit = "Return", "Return"
			f.in = []in{{name: "note", label: "Why, and what to do instead", kind: "textarea", must: true, long: 1000, help: "The person who added it reads this. The place is free again."}}
		case "withdraw":
			f.title, f.submit = "Withdraw", "Withdraw"
			f.above = append(f.above, desk.Line("It is no longer put forward, and the place is free again."))
		case "move":
			f.title, f.submit = "Move to another program", "Move and accept"
			if x.to, err = c.openPrograms(x.list[0].Country); err != nil {
				return nil, err
			}
			x.to = slices.DeleteFunc(x.to, func(p running) bool {
				return !slices.ContainsFunc(x.list, func(r request) bool { return r.Project != p.Project })
			})
			if len(x.to) == 0 {
				return nil, desk.Refuse("No other program is set up yet.")
			}
			pick := desk.Choices{}
			for _, p := range x.to {
				pick = append(pick, [2]string{p.Project, p.kind().Title})
			}
			f.about = x
			f.in = []in{{name: "to", label: "Program", kind: "select", must: true, pick: pick, blank: "Choose"}, {name: "note", label: "Why", kind: "textarea", must: true, long: 1000, help: "The person who added it reads this."}}
		}
		return f, nil
	}
}

func (c *call) settle(r request, status, note string) error {
	if _, err := c.Exec(`UPDATE edtech.request SET status = $2, decided_by = $3, decided_at = $4, decision_note = $5 WHERE id = $1::uuid`, r.ID, status, c.Person.UserID, c.Now, note); err != nil {
		return err
	}
	return c.Audit("edtech.school_"+status, "School", r.School, map[string]any{"program": r.Program, "project": r.Project, "request": r.ID, "note": note})
}

// answered tells each person who added schools, once, what became of them.
func (c *call) answered(list []request, title, words, priority string) {
	by := map[string][]string{}
	order := []string{}
	for _, r := range list {
		if by[r.By] == nil {
			order = append(order, r.By)
		}
		by[r.By] = append(by[r.By], r.Name+" ("+kindOf(r.Program).Short+")")
	}
	for _, who := range order {
		names := by[who]
		text := strings.Join(names[:min(len(names), 5)], ", ")
		if n := len(names) - 5; n > 0 {
			text += " and " + strconv.Itoa(n) + " more"
		}
		c.says("programs", "", title, text+". "+words, priority, who)
	}
}

func saveAccept(c *call, f *sheet) (desk.Answer, error) {
	joined, refused := []request{}, []string{}
	for _, r := range f.about.(answering).list {
		why, err := c.enrolment().ProgramRefusal(c, r.Project, r.School)
		if err != nil {
			return desk.Answer{}, err
		}
		if why == "" {
			if why, err = c.join(r, r.Project); err != nil {
				return desk.Answer{}, err
			}
		}
		if why != "" {
			refused = append(refused, r.Name+": "+strings.TrimSuffix(why, "."))
			continue
		}
		if err := c.settle(r, "accepted", ""); err != nil {
			return desk.Answer{}, err
		}
		joined = append(joined, r)
	}
	more := ""
	if len(refused) > 0 {
		more = " Not accepted: " + strings.Join(refused[:min(len(refused), 3)], "; ") + "."
	}
	if len(joined) == 0 {
		return desk.Answer{}, desk.Refuse("Nothing was accepted.%s", more)
	}
	c.answered(joined, "Schools accepted into EdTech", "", "low")
	return done(regional.Plural(len(joined), "school", "schools") + " accepted." + more), nil
}

// join enrols a school put forward, unless it is in the project already.
func (c *call) join(r request, project string) (string, error) {
	var in bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM project_school_assignment WHERE project_id = $1 AND school_id = $2)`, []any{project, r.School}, &in); err != nil || in {
		return "", err
	}
	return c.enrolment().EnrolIn(c, c.Tx(), project, r.School, r.Staff, r.By, reasonWords(r.Reason, r.Note))
}

func saveReturn(c *call, f *sheet) (desk.Answer, error) {
	list := f.about.(answering).list
	for _, r := range list {
		if err := c.settle(r, "returned", c.text("note")); err != nil {
			return desk.Answer{}, err
		}
	}
	c.answered(list, "Schools returned from EdTech", c.text("note"), "high")
	return done(regional.Plural(len(list), "school", "schools") + " returned."), nil
}

func saveWithdraw(c *call, f *sheet) (desk.Answer, error) {
	list := f.about.(answering).list
	for _, r := range list {
		if err := c.settle(r, "withdrawn", ""); err != nil {
			return desk.Answer{}, err
		}
	}
	return done(regional.Plural(len(list), "school", "schools") + " withdrawn."), nil
}

// saveMove answers with another program: the school joins that one at once,
// since the Project Coordinator has decided it.
func saveMove(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(answering)
	to := x.to[slices.IndexFunc(x.to, func(p running) bool { return p.Project == c.text("to") })]
	if err := c.hold([]string{to.Project}); err != nil {
		return desk.Answer{}, err
	}
	for _, r := range x.list {
		if r.Project == to.Project {
			return desk.Answer{}, desk.Refuse("%s was put forward for this program already. Accept it instead.", r.Name)
		}
		var there bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM project_school_assignment WHERE project_id = $1 AND school_id = $2) OR EXISTS (SELECT 1 FROM edtech.request WHERE project_id = $1 AND school_id = $2 AND status = 'waiting')`, []any{to.Project, r.School}, &there); err != nil {
			return desk.Answer{}, err
		}
		if there {
			return desk.Answer{}, desk.Refuse("%s is in %s already, or waits for it. Return this one instead.", r.Name, to.kind().Title)
		}
		why, err := c.enrolment().ProgramRefusal(c, to.Project, r.School)
		if err != nil {
			return desk.Answer{}, err
		}
		if why == "" {
			if why, err = c.join(r, to.Project); err != nil {
				return desk.Answer{}, err
			}
		}
		if why != "" {
			return desk.Answer{}, desk.Refuse("%s: %s", r.Name, why)
		}
		if err := c.settle(r, "moved", "To "+to.kind().Title+". "+c.text("note")); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`INSERT INTO edtech.request (project_id, school_id, fy, reason, note, answers, staff_id, added_by, added_at, status, decided_by, decided_at, decision_note)
 SELECT $2, school_id, fy, reason, note, answers, staff_id, added_by, added_at, 'accepted', $3, $4, $5 FROM edtech.request WHERE id = $1::uuid`, r.ID, to.Project, c.Person.UserID, c.Now, c.text("note")); err != nil {
			return desk.Answer{}, err
		}
	}
	c.answered(x.list, "Schools moved to "+to.kind().Title, c.text("note"), "normal")
	return done(regional.Plural(len(x.list), "school", "schools") + " moved to " + to.kind().Title + " and accepted."), nil
}

// ── Leaving a program ───────────────────────────────────────────────────────

func (c *call) theMember(id string) (member, error) {
	var project, school, country string
	found, err := c.One(`SELECT a.project_id, a.school_id, g.country_id::text FROM project_school_assignment a JOIN edtech.program g ON g.project_id = a.project_id AND g.ended_at IS NULL WHERE a.id = $1`, []any{id}, &project, &school, &country)
	if err != nil {
		return member{}, err
	}
	if !found {
		return member{}, closed()
	}
	list, err := membersOf(c, c.Q, []string{project}, school)
	if err != nil {
		return member{}, err
	}
	if len(list) != 1 || !c.who.plans(country) && !c.who.placed(list[0]) {
		return member{}, closed()
	}
	return list[0], nil
}

// placed is whether the school is in a program by this person's doing.
func (r *reader) placed(m member) bool {
	return m.By == r.p.UserID || m.Staff != "" && m.Staff == r.p.StaffProfileID
}

func leaveForm(c *call) (*sheet, error) {
	m, err := c.theMember(c.Args[0])
	if err != nil {
		return nil, err
	}
	why, err := projectcapacity.BlockIn(c, c.Q, m.Project, m.School)
	if err != nil {
		return nil, err
	}
	if why != "" {
		return nil, desk.Refuse("%s", why)
	}
	pick := desk.Choices{}
	for _, x := range projectcapacity.WithdrawalReasons() {
		pick = append(pick, x)
	}
	return &sheet{title: "Withdraw from the program", sub: m.Name, submit: "Withdraw", about: m, above: []*desk.Item{desk.Line("Nothing is planned for it yet, so it can leave. The place is free again.")},
		in: []in{{name: "reason", label: "Why", kind: "select", must: true, pick: pick, blank: "Choose"}, {name: "note", label: "Note", kind: "textarea", long: 1000, help: "Needed when the reason is Other."}}}, nil
}

func saveLeave(c *call, f *sheet) (desk.Answer, error) {
	m := f.about.(member)
	_, _, why, err := c.enrolment().WithdrawIn(c, c.Tx(), c.Person, m.ID, c.text("reason"), c.text("note"), c.Origin)
	if err != nil {
		return desk.Answer{}, err
	}
	if why != "" {
		return desk.Answer{}, desk.Refuse("%s", why)
	}
	if _, err := c.Exec(`UPDATE edtech.request SET status = 'withdrawn', decided_by = $3, decided_at = $4, decision_note = $5 WHERE project_id = $1 AND school_id = $2 AND status = 'accepted'`, m.Project, m.School, c.Person.UserID, c.Now, c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	c.says("programs", "", "A school left an EdTech program", m.Name+" was withdrawn. "+c.text("note"), "normal", m.By)
	return done(m.Name + " withdrawn."), nil
}

// ── Setting a program up ────────────────────────────────────────────────────

type founding struct {
	country place
	older   []running
}

func programForm(c *call) (*sheet, error) {
	home := c.who.home
	if home.ID == "" || !c.who.is(home.ID, roleCoordinator) || c.Person.StaffProfileID == "" {
		return nil, closed()
	}
	list, err := readPrograms(c, c.Q, []string{home.ID})
	if err != nil {
		return nil, err
	}
	pick := desk.Choices{}
	for _, k := range programs {
		if !slices.ContainsFunc(list, func(p running) bool { return p.Code == k.Code && p.Open }) {
			pick = append(pick, [2]string{k.Code, k.Title})
		}
	}
	if len(pick) == 0 {
		return nil, desk.Refuse("All four programs are set up in %s.", home.Name)
	}
	projects, err := c.Pairs(`SELECT j.id, j.name FROM project j WHERE j.deleted_at IS NULL AND j.manager_staff_id = $1 AND j.status NOT IN ('closed', 'cancelled', 'archived', 'paused') AND `+regional.EdTechProject+`
 AND NOT EXISTS (SELECT 1 FROM edtech.program g WHERE g.project_id = j.id AND g.ended_at IS NULL) AND NOT EXISTS (SELECT 1 FROM project_staff_capacity k WHERE k.project_id = j.id) ORDER BY j.name, j.id`, c.Person.StaffProfileID)
	if err != nil {
		return nil, err
	}
	return &sheet{title: "Set up a program", sub: home.Name, submit: "Set up", about: founding{home, list}, above: []*desk.Item{desk.Line("Each program is a project of its own, with its own schools and limits. You run it.")}, in: []in{
		{name: "code", label: "Program", kind: "select", must: true, pick: pick, blank: "Choose"},
		{name: "project", label: "Project", kind: "select", pick: projects, blank: "Make a new project", help: "Choose a project only when it is already about this program alone."},
		{name: "name", label: "Name of the new project", long: 120, help: "Leave empty to use the program's name."}}}, nil
}

func saveProgram(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(founding)
	k, id := kindOf(c.text("code")), c.text("project")
	for _, p := range x.older {
		if p.Code == k.Code {
			// Its project was closed: what waited there goes back.
			if _, err := c.Exec(`UPDATE edtech.program SET ended_at = $2 WHERE project_id = $1`, p.Project, c.Now); err != nil {
				return desk.Answer{}, err
			}
			if _, err := c.Exec(`UPDATE edtech.request SET status = 'returned', decided_by = $2, decided_at = $3, decision_note = 'The program was closed.' WHERE project_id = $1 AND status = 'waiting'`, p.Project, c.Person.UserID, c.Now); err != nil {
				return desk.Answer{}, err
			}
		}
	}
	if id == "" {
		item, err := desk.Column[string](c.Call, `SELECT id FROM activity_catalogue_item WHERE stable_code = $1 AND status = 'active' AND project_delivery_allowed`, k.course())
		if err != nil {
			return desk.Answer{}, err
		}
		if len(item) != 1 {
			return desk.Answer{}, desk.Refuse("The Activity Catalogue has no course a project may deliver for %s. Ask an administrator to open it first.", k.Title)
		}
		name := c.text("name")
		if name == "" {
			name = k.Title
		}
		code := "EDTECH-" + strings.ToUpper(k.Code) + "-" + x.country.Code
		var before int
		if _, err := c.One(`SELECT count(*)::int FROM project WHERE code = $1 OR code LIKE $1 || '-%'`, []any{code}, &before); err != nil {
			return desk.Answer{}, err
		}
		if before > 0 {
			code += "-" + strconv.Itoa(before+1)
		}
		id = cuid.New()
		// EdTech courses belong to the SSA's Learning Environment.
		if _, err := c.Exec(`SELECT gateway_desk.create_project($1, $2, $3, 'intervention_specific', '["learning_environment"]', NULL, NULL, $4, NULL, 'all', $5, $6, '{}', '{}', $7)`,
			id, name, code, c.Person.StaffProfileID, []string{cuid.New()}, item, c.Now); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return desk.Answer{}, desk.Refuse("A project with the code %s exists already. Choose it from the list, or ask an administrator.", code)
			}
			return desk.Answer{}, err
		}
		if err := c.Audit("project_create", "Project", id, map[string]any{"name": name, "edtechProgram": k.Code}); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`INSERT INTO edtech.project (project_id, is_edtech, set_by, set_at) VALUES ($1, true, $2, $3) ON CONFLICT (project_id) DO UPDATE SET is_edtech = true, set_by = excluded.set_by, set_at = excluded.set_at`, id, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO edtech.program (project_id, code, country_id, set_by, set_at) VALUES ($1, $2, $3::uuid, $4, $5) ON CONFLICT (project_id) DO UPDATE SET code = excluded.code, country_id = excluded.country_id, set_by = excluded.set_by, set_at = excluded.set_at, ended_at = NULL`,
		id, k.Code, x.country.ID, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return done(k.Title+" is set up.", programsPage+"?tab="+k.Code), c.Audit("edtech.program_set_up", "Project", id, map[string]any{"program": k.Code, "country": x.country.Code})
}

// ── Sorting an older EdTech project's schools into the programs ─────────────

// unsorted are the schools of the country's EdTech projects that are in no
// program, each with the program that matches the last EdTech course it had
// or is planned for; Foundations when there is none. $1 is the country, $2
// the states of an activity that is off.
const unsorted = `SELECT j.id AS project, j.name AS name, s.id AS school, s.name AS school_name, COALESCE(s.school_id, '') AS code, COALESCE(a.assigned_staff_id, '') AS staff, COALESCE(a.assigned_by, '') AS added_by, COALESCE((
   SELECT CASE i.stable_code WHEN 'EDTECH_INTEGRATION' THEN 'eit' WHEN 'TECH_SKILLS_EMPLOYABLE_FUTURE' THEN 'eic' WHEN 'LEARNER_CENTERED_APPROACHES' THEN 'olp' ELSE 'eft' END
    FROM activity w JOIN activity_catalogue_item i ON i.id = w.catalogue_item_id WHERE w.school_id = a.school_id AND w.project_id = a.project_id AND w.deleted_at IS NULL AND NOT w.status = ANY($2::text[])
     AND i.stable_code IN ('EDTECH_FOUNDATIONS', 'EDTECH_INTEGRATION', 'TECH_SKILLS_EMPLOYABLE_FUTURE', 'LEARNER_CENTERED_APPROACHES') ORDER BY w.planned_date DESC NULLS LAST, w.id LIMIT 1), 'eft') AS suits
  FROM project_school_assignment a JOIN project j ON j.id = a.project_id AND j.deleted_at IS NULL AND ` + regional.EdTechProject + ` JOIN school s ON s.id = a.school_id AND s.deleted_at IS NULL AND s.closed_at IS NULL
  JOIN staff_profile m ON m.id = j.manager_staff_id JOIN country_registry.country_alias al ON al.alias = m.country AND al.country_id::text = $1
  WHERE NOT EXISTS (SELECT 1 FROM edtech.program g WHERE g.project_id = j.id AND g.ended_at IS NULL)
   AND NOT EXISTS (SELECT 1 FROM project_school_assignment b JOIN edtech.program g ON g.project_id = b.project_id AND g.ended_at IS NULL WHERE b.school_id = a.school_id)`

type older struct{ Project, Name, School, SchoolName, Code, Staff, By, Suits string }

type sorting struct {
	list []older
	to   []running
}

func sortForm(c *call) (*sheet, error) {
	home := c.who.home
	if home.ID == "" || !c.who.plans(home.ID) {
		return nil, closed()
	}
	to, err := c.openPrograms(home.ID)
	if err != nil {
		return nil, err
	}
	if len(to) == 0 {
		return nil, desk.Refuse("Set up the programs first.")
	}
	list, err := desk.Rows[older](c.Call, `SELECT * FROM (`+unsorted+`) x WHERE x.project = $3 AND ($4 = '' OR x.suits = $4) ORDER BY x.school_name, x.school LIMIT $5`, home.ID, regional.NotInPlanStatuses(), c.Query.Get("from"), c.Query.Get("suits"), mostAtOnce)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("Every school of this project is in a program.")
	}
	pick, on, schools, all := desk.Choices{}, "", desk.Choices{}, []string{}
	for _, p := range to {
		pick = append(pick, [2]string{p.Project, p.kind().Title})
		if p.Code == c.Query.Get("suits") {
			on = p.Project
		}
	}
	for _, x := range list {
		schools, all = append(schools, [2]string{x.School, x.SchoolName + " (" + x.Code + ")"}), append(all, x.School)
	}
	f := &sheet{title: "Move schools to a program", sub: list[0].Name, submit: "Move", about: sorting{list, to}, above: []*desk.Item{desk.Line("The old project keeps its record of what was done. From now on the schools are planned in the program.")}, in: []in{
		{name: "to", label: "Program", kind: "select", must: true, pick: pick, blank: "Choose", value: on}, {name: "schools", label: "Schools", kind: "checklist", must: true, pick: schools, value: strings.Join(all, ",")}}}
	if len(list) == mostAtOnce {
		f.above = append(f.above, desk.Note(fmt.Sprintf("These are the first %d. Open the form again for the rest.", mostAtOnce), "info"))
	}
	return f, nil
}

func saveSort(c *call, f *sheet) (desk.Answer, error) {
	x := f.about.(sorting)
	to := x.to[slices.IndexFunc(x.to, func(p running) bool { return p.Project == c.text("to") })]
	if err := c.hold([]string{to.Project}); err != nil {
		return desk.Answer{}, err
	}
	moved, refused, fy := 0, []string{}, fiscal(c.Today())
	for _, s := range x.list {
		if !slices.Contains(c.Values.List("schools"), s.School) {
			continue
		}
		why, err := c.enrolment().ProgramRefusal(c, to.Project, s.School)
		if err != nil {
			return desk.Answer{}, err
		}
		by := s.By
		if by == "" {
			by = c.Person.UserID
		}
		if why == "" {
			if why, err = c.enrolment().EnrolIn(c, c.Tx(), to.Project, s.School, s.Staff, by, reasonWords(sortedIn, s.Name)); err != nil {
				return desk.Answer{}, err
			}
		}
		if why != "" {
			refused = append(refused, s.SchoolName+": "+strings.TrimSuffix(why, "."))
			continue
		}
		if _, err := c.Exec(`INSERT INTO edtech.request (project_id, school_id, fy, reason, note, staff_id, added_by, added_at, status, decided_by, decided_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'accepted', $9, $8)`,
			to.Project, s.School, fy, sortedIn, s.Name, s.Staff, by, c.Now, c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
		if err := c.Audit("edtech.school_sorted", "School", s.School, map[string]any{"from": s.Project, "project": to.Project, "program": to.Code}); err != nil {
			return desk.Answer{}, err
		}
		moved++
	}
	more := ""
	if len(refused) > 0 {
		more = " Not moved: " + strings.Join(refused[:min(len(refused), 3)], "; ") + "."
	}
	if moved == 0 {
		return desk.Answer{}, desk.Refuse("Nothing was moved.%s", more)
	}
	return done(regional.Plural(moved, "school", "schools") + " moved to " + to.kind().Title + "." + more), nil
}

// ── Limits ──────────────────────────────────────────────────────────────────

func limitForm(c *call) (*sheet, error) {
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
	people, err := c.enrolment().Eligible(c, list[0].Project)
	if err != nil {
		return nil, err
	}
	staff := desk.Choices{}
	for _, x := range people {
		staff = append(staff, [2]string{x.Value, x.Label})
	}
	fy := fiscal(c.Today())
	f := &sheet{title: "Give places for the year", sub: home.Name, submit: "Save", about: list, above: []*desk.Item{desk.Line("How many schools each person may put in a program in the year. Once one person has a number, everybody else needs one too. The last number stands until a new one is given.")}, in: []in{
		{name: "project", label: "Program", kind: "select", must: true, pick: pick, blank: "Choose", value: c.Query.Get("project")},
		{name: "staff", label: "CCEOs and Program Leads", kind: "checklist", must: true, pick: staff, value: c.Query.Get("staff")},
		{name: "fy", label: "Year", kind: "select", must: true, pick: desk.Choices{{fy, "FY" + fy}, {nextYear(fy), "FY" + nextYear(fy)}}, value: fy},
		{name: "most", label: "Schools each", kind: "number", must: true, most: 5000, value: c.Query.Get("most")}}}
	return f, nil
}

func saveLimit(c *call, f *sheet) (desk.Answer, error) {
	list, project, fy, most := f.about.([]running), c.text("project"), c.text("fy"), int(c.whole("most"))
	p := list[slices.IndexFunc(list, func(p running) bool { return p.Project == project })]
	if err := c.hold([]string{project}); err != nil {
		return desk.Answer{}, err
	}
	now := fiscal(c.Today())
	places, err := quotasOf(c, c.Q, []string{project}, now)
	if err != nil {
		return desk.Answer{}, err
	}
	staff := c.Values.List("staff")
	for _, id := range staff {
		if used := places.of(project, id).used(); fy == now && most < used {
			return desk.Answer{}, desk.Refuse("%s has %s waiting or accepted already. Give at least that many places.", f.in[1].pick.Label(id), regional.Plural(used, "school", "schools"))
		}
	}
	for _, id := range staff {
		if _, err := c.Exec(`INSERT INTO edtech.staff_limit (project_id, staff_id, fy, most, set_by, set_at) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (project_id, staff_id, fy) DO UPDATE SET most = excluded.most, set_by = excluded.set_by, set_at = excluded.set_at`,
			project, id, fy, most, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE edtech.place_ask SET status = 'given', decided_by = $3, decided_at = $4 WHERE project_id = $1 AND staff_id = $2 AND status = 'open'`, project, id, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	users, err := desk.Column[string](c.Call, `SELECT u.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = ANY($1)`, staff)
	if err != nil {
		return desk.Answer{}, err
	}
	c.says("limits", "", "Your places in "+p.kind().Title, fmt.Sprintf("You may put %s in it in FY%s.", regional.Plural(most, "school", "schools"), fy), "normal", users...)
	return done("Saved for "+regional.Plural(len(staff), "person", "people")+".", limitsPage), c.Audit("edtech.limit_set", "Project", project, map[string]any{"program": p.Code, "staff": anysOf(staff), "fy": fy, "most": most})
}

func anysOf(list []string) []any {
	out := make([]any, len(list))
	for i, x := range list {
		out[i] = x
	}
	return out
}

func placesForm(c *call) (*sheet, error) {
	home := c.who.home
	if home.ID == "" || !c.who.is(home.ID, roleCCEO, rolePL) || c.Person.StaffProfileID == "" {
		return nil, closed()
	}
	list, err := c.openPrograms(home.ID)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, desk.Refuse("No EdTech program is set up in %s yet.", home.Name)
	}
	pick := desk.Choices{}
	for _, p := range list {
		pick = append(pick, [2]string{p.Project, p.kind().Title})
	}
	return &sheet{title: "Ask for more places", submit: "Ask", about: home, in: []in{{name: "project", label: "Program", kind: "select", must: true, pick: pick, blank: "Choose", value: c.Query.Get("project")},
		{name: "more", label: "How many more schools", kind: "number", must: true, least: 1, most: 5000}, {name: "why", label: "Why", kind: "textarea", must: true, long: 1000}}}, nil
}

func savePlaces(c *call, f *sheet) (desk.Answer, error) {
	home := f.about.(place)
	project := c.text("project")
	var open bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM edtech.place_ask WHERE project_id = $1 AND staff_id = $2 AND status = 'open')`, []any{project, c.Person.StaffProfileID}, &open); err != nil {
		return desk.Answer{}, err
	}
	if open {
		return desk.Answer{}, desk.Refuse("You asked for this program already. The Project Coordinator has it.")
	}
	var id string
	if _, err := c.One(`INSERT INTO edtech.place_ask (project_id, staff_id, user_id, more, why, asked_at) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`, []any{project, c.Person.StaffProfileID, c.Person.UserID, c.whole("more"), c.text("why"), c.Now}, &id); err != nil {
		return desk.Answer{}, err
	}
	if err := c.tell(office{officeCoordinator, home.ID}, "", "limits", "", "More places are asked for", fmt.Sprintf("%s asks for %d more in %s: %s", c.Person.Name, c.whole("more"), f.in[0].pick.Label(project), c.text("why")), "normal"); err != nil {
		return desk.Answer{}, err
	}
	return done("Sent to the Project Coordinator."), c.Audit("edtech.places_asked", "Project", project, map[string]any{"ask": id, "more": c.whole("more")})
}

type ask struct {
	ID, Project, Code, Country, Staff, User, Name string
	More                                          int
	Why                                           string
	At                                            time.Time
}

const askSQL = `SELECT k.id::text, k.project_id, g.code, g.country_id::text, k.staff_id, k.user_id, COALESCE(u.name, ''), k.more, k.why, k.asked_at FROM edtech.place_ask k JOIN edtech.program g ON g.project_id = k.project_id AND g.ended_at IS NULL LEFT JOIN "user" u ON u.id = k.user_id WHERE k.status = 'open' AND `

func declineForm(c *call) (*sheet, error) {
	list, err := desk.Rows[ask](c.Call, askSQL+`k.id::text = $1`+c.lock("k"), c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !c.who.plans(list[0].Country) {
		return nil, closed()
	}
	a := list[0]
	return &sheet{title: "Decline more places", sub: a.Name, submit: "Decline", about: a, above: []*desk.Item{desk.Facts("Program", kindOf(a.Code).Title, "Asked for", strconv.Itoa(a.More)+" more", "Why", a.Why)}, in: []in{{name: "note", label: "Why not", kind: "textarea", must: true, long: 1000}}}, nil
}

func saveDecline(c *call, f *sheet) (desk.Answer, error) {
	a := f.about.(ask)
	if _, err := c.Exec(`UPDATE edtech.place_ask SET status = 'declined', decided_by = $2, decided_at = $3, note = $4 WHERE id = $1::uuid`, a.ID, c.Person.UserID, c.Now, c.text("note")); err != nil {
		return desk.Answer{}, err
	}
	c.says("limits", "", "No more places in "+kindOf(a.Code).Title, c.text("note"), "normal", a.User)
	return done("Declined.", limitsPage), c.Audit("edtech.places_declined", "Project", a.Project, map[string]any{"ask": a.ID})
}
