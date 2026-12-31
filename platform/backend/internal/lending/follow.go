package lending

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btpages"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/btportfolio"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// askPath asks the officers of one school, or of every school in a list, for
// the next step. Each officer gets one assignment that names their schools.
const askPath = "/business-transformation/ask"

func asking(about, school, district, show string) string {
	q := url.Values{"about": {about}}
	for k, v := range map[string]string{"school": school, "district": district, "show": show} {
		if v != "" {
			q.Set(k, v)
		}
	}
	return askPath + "?" + q.Encode()
}

// target is a school that something is asked about, and who is asked.
type target struct{ ID, Code, Name, Officer, OfficerName, Role, Country string }

// question is what is asked, and about which schools.
type question struct {
	About, Requirement, Label string
	Schools                   []target
	Alone                     []string // schools with no officer to ask
}

func (s *Service) question(c *desk.Call) (question, error) {
	q := question{About: c.Query.Get("about")}
	school, district := c.Query.Get("school"), c.Query.Get("district")
	on := today(c.Now)
	reach, err := s.schoolsOf(c, c.Person)
	if err != nil {
		return q, err
	}
	ids := []string{}
	switch q.About {
	case aboutFinance:
		q.Label = "Help with school finances"
		list, err := s.finances(c, reach, on)
		if err != nil {
			return q, err
		}
		tab := map[string]func(finance) bool{"falling": finance.falling, "weak": finance.weak}[c.Query.Get("show")]
		for _, x := range list {
			if x.idle() && (school == x.ID || school == "" && (district == "" || district == x.District) && (tab == nil || tab(x))) {
				ids = append(ids, x.ID)
			}
		}
	case aboutRequirement:
		of, err := s.requirements(c)
		if err != nil {
			return q, err
		}
		i := slices.IndexFunc(of, func(r requirement) bool { return r.ID == c.Query.Get("requirement") })
		if i < 0 {
			return q, desk.Refuse("Choose the requirement first.")
		}
		q.Requirement, q.Label = of[i].ID, of[i].Label
		list, err := s.papersOf(c, reach, of[i:i+1], on)
		if err != nil {
			return q, err
		}
		for _, x := range list {
			if x.unasked() != "" && (school == x.ID || school == "" && (district == "" || district == x.District)) {
				ids = append(ids, x.ID)
			}
		}
	case aboutEdTech:
		q.Label = "EdTech training"
		loans, err := Read(c, s.pool, c.Person, c.Now, func(a *btportfolio.Args) string { return " AND l.school_id = " + a.Add(school) })
		if err != nil {
			return q, err
		}
		if slices.ContainsFunc(loans, func(l Loan) bool { return l.EdTech && l.PaidOut() }) {
			var open bool
			if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM org_structure.school_ask k JOIN hr_extra_assignment x ON x.id = k.task_id WHERE k.school_id = $1 AND k.about = 'edtech' AND k.requirement_id IN ('', 'untrained', 'unused') AND `+openTask+`)`, []any{school}, &open); err != nil {
				return q, err
			}
			if !open {
				ids = append(ids, school)
			}
		}
	default:
		return q, desk.Refuse(desk.NoPage)
	}
	list, err := desk.Rows[target](c, `SELECT s.id, COALESCE(s.school_id, ''), COALESCE(s.name, ''), COALESCE(u.id, ''), COALESCE(u.name, ''), COALESCE(u.active_role, ''), COALESCE(sp.country, '')
FROM school s LEFT JOIN staff_profile sp ON sp.id = s.account_owner_id AND sp.deleted_at IS NULL LEFT JOIN "user" u ON u.id = sp.user_id AND u.is_active AND u.deleted_at IS NULL
WHERE s.id = ANY($1) ORDER BY u.name, s.name, s.id`, ids)
	if err != nil {
		return q, err
	}
	for _, x := range list {
		if x.Officer == "" {
			q.Alone = append(q.Alone, x.Name)
		} else {
			q.Schools = append(q.Schools, x)
		}
	}
	switch {
	case len(list) == 0:
		return q, desk.Refuse("Nothing is left to ask here. Somebody was asked already, or help is planned.")
	case len(q.Schools) == 0:
		return q, desk.Refuse("%s has no officer yet. The Program Lead gives a school its officer.", q.Alone[0])
	}
	return q, nil
}

// officers are the people asked, each with their schools.
func (q question) officers() [][]target {
	out := [][]target{}
	for _, x := range q.Schools {
		if n := len(out); n == 0 || out[n-1][0].Officer != x.Officer {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], x)
	}
	return out
}

func (q question) words() string {
	switch q.About {
	case aboutFinance:
		return "Please plan a financial health training or visit at each school, and check what it needs."
	case aboutEdTech:
		return "The school bought technology with a loan and has had no EdTech training since. Please plan one."
	}
	return "Please help each school with this, and record how it stands when you have seen the paper."
}

func (s *Service) askDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	q, err := s.question(c)
	if err != nil {
		return nil, err
	}
	who, at := q.officers(), plural(len(q.Schools), "school", "schools")
	if len(q.Schools) == 1 {
		at = q.Schools[0].Name
	}
	to := who[0][0].OfficerName
	if len(who) > 1 {
		to = plural(len(who), "officer", "officers")
	}
	items := []*desk.Item{desk.Area("words", "What you ask", q.words(), true, 1000, "")}
	if len(q.Alone) > 0 {
		items = append(items, desk.Note(plural(len(q.Alone), "school has", "schools have")+" no officer yet, so nobody is asked about "+map[bool]string{true: "it", false: "them"}[len(q.Alone) == 1]+".", "warning"))
	}
	items = append(items, desk.Day("due", "Done by", today(c.Now).AddDate(0, 0, 30).Format(time.DateOnly), true, ""))
	return desk.Form(q.Label+": "+at, "It goes to "+to+", on their To-Do list", "Ask", items...), nil
}

func (s *Service) saveAsk(c *desk.Call) (desk.Answer, error) {
	q, err := s.question(c)
	if err != nil {
		return desk.Answer{}, err
	}
	words := c.Values.Text("words")
	due, ok := desk.ISODay(c.Values.Text("due"))
	switch {
	case words == "":
		return desk.Answer{}, desk.Refuse("Say what you ask.")
	case !ok || due.Before(today(c.Now)):
		return desk.Answer{}, desk.Refuse("Give a day from today on.")
	}
	who := q.officers()
	for _, mine := range who {
		names := []string{}
		for _, x := range mine {
			names = append(names, x.Name+" ("+x.Code+")")
		}
		title := q.Label + ": " + mine[0].Name
		if len(mine) > 1 {
			title = q.Label + ": " + plural(len(mine), "school", "schools")
		}
		if r := []rune(title); len(r) > 200 {
			title = string(r[:200])
		}
		id := cuid.New()
		if _, err := c.Exec(`INSERT INTO hr_extra_assignment (id, created_at, updated_at, fy, title, instruction, reason, category, linked_priority_id, linked_milestone_id, linked_activity_id, assigner_id, assigner_role,
  assignee_id, assignee_role, supervising_pl_id, country, due_date, expected_output, output_unit, evidence_required, reviewer_id, complexity, urgency, status, outcome, evidence_note, evidence_uri, return_reason, return_count, verified_by, cancel_reason)
VALUES ($1, $2, $2, $3, $4, $5, 'Business Transformation', 'leadership', NULL, NULL, '', $6, $7, $8, $9, '', $10, $11, 'Done, with a note of what was found', '', false, $6, 'medium', 'normal', 'assigned', '', '', '', '', 0, '', '')`,
			id, c.Now, schooldirectory.FYOfDay(due), title, words+"\n\n"+strings.Join(names, "\n"), c.Person.UserID, c.Person.ActiveRole, mine[0].Officer, mine[0].Role, mine[0].Country, due); err != nil {
			return desk.Answer{}, err
		}
		for _, x := range mine {
			if _, err := c.Exec(`INSERT INTO org_structure.school_ask (task_id, school_id, about, requirement_id, created_at) VALUES ($1, $2, $3, $4, $5)`, id, x.ID, q.About, q.Requirement, c.Now); err != nil {
				return desk.Answer{}, err
			}
		}
		if err := c.Audit("bt.school.asked", "ExtraAssignment", id, map[string]any{"about": q.About, "requirement": q.Requirement, "schools": len(mine), "assignee": mine[0].Officer, "due_date": due.Format(time.DateOnly)}); err != nil {
			return desk.Answer{}, err
		}
		event := "bt.school.asked"
		if q.About == aboutRequirement {
			event = "bt.requirement.asked" // It opens the page where the officer records the paper.
		}
		if err := c.Trigger(desk.Notice{Event: event, Category: "extra_work", Priority: "normal", Kind: "extra_assignment", ID: id, Sender: c.Person.UserID, Title: title, Body: words + " By " + day(&due) + "."}, mine[0].Officer); err != nil {
			return desk.Answer{}, err
		}
	}
	to := who[0][0].OfficerName
	if len(who) > 1 {
		to = plural(len(who), "officer", "officers")
	}
	return desk.Answer{Message: "Asked " + to + " about " + plural(len(q.Schools), "school", "schools") + "."}, nil
}

// ── recording and confirming a requirement ──────────────────────────────────

// paper is the school in the address, with its requirements.
func (s *Service) paper(c *desk.Call) (papers, error) {
	of, err := s.requirements(c)
	if err != nil {
		return papers{}, err
	}
	reach, err := s.schoolsOf(c, c.Person)
	if err != nil {
		return papers{}, err
	}
	list, err := s.papersOf(c, func(a *btportfolio.Args) string { return reach(a) + " AND s.id = " + a.Add(c.Query.Get("school")) }, of, today(c.Now))
	if err != nil {
		return papers{}, err
	}
	if len(list) == 0 || len(of) == 0 {
		return papers{}, desk.Refuse(desk.NoPage)
	}
	return list[0], nil
}

func (s *Service) recordDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := s.paper(c)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	for _, r := range x.of {
		a := x.has[r.ID]
		now := a.Status
		switch {
		case slices.Contains([]string{"not_started", "expired"}, now):
			now = "action_required"
		case !standings.Has(now):
			now = ""
		}
		items = append(items, desk.Heading(r.Label), desk.Select("is_"+r.ID, "How it stands", now, false, standings.Options("Not checked")),
			desk.Input("text", "number_"+r.ID, "Number on the paper", a.Number, false), desk.Day("until_"+r.ID, "Valid until", isoDay(a.Expires), false, ""))
	}
	return desk.Form("What the authorities ask", x.Name, "Save", append(items, desk.Line("Impact Assessment confirms what you record. Leave out what you did not see."))...), nil
}

func isoDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

// caseOf is the school's open case, made when there is none: an assessment
// belongs to one.
func caseOf(c *desk.Call, school string) (string, error) {
	var id string
	if found, err := c.One(`SELECT id FROM bt_case WHERE school_id = $1 AND deleted_at IS NULL AND status <> 'closed' ORDER BY created_at DESC LIMIT 1`, []any{school}, &id); err != nil || found {
		return id, err
	}
	id = cuid.New()
	_, err := c.Exec(`INSERT INTO bt_case (id, created_at, updated_at, source, environment, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id)
VALUES ($1, $2, $2, 'manual_upload', 'production', 'monitoring', $3, '', '', '', $4)`, id, c.Now, schooldirectory.OperationalFY(c.Now), school)
	return id, err
}

func (s *Service) record(c *desk.Call) (desk.Answer, error) {
	x, err := s.paper(c)
	if err != nil {
		return desk.Answer{}, err
	}
	in, saved := "", []string{}
	for _, r := range x.of {
		a, is, number := x.has[r.ID], c.Values.Text("is_"+r.ID), c.Values.Text("number_"+r.ID)
		if is == "" {
			if number != "" || c.Values.Text("until_"+r.ID) != "" {
				return desk.Answer{}, desk.Refuse("%s: choose how it stands.", r.Label)
			}
			continue
		}
		if !standings.Has(is) || len([]rune(number)) > 128 {
			return desk.Answer{}, desk.Refuse("%s: choose how it stands, and give the number as it is on the paper.", r.Label)
		}
		var until *time.Time
		if raw := c.Values.Text("until_" + r.ID); raw != "" {
			d, ok := desk.ISODay(raw)
			if !ok {
				return desk.Answer{}, desk.Refuse("%s: give the day the paper is valid until.", r.Label)
			}
			until = &d
		}
		if is == "compliant" && until != nil && until.Before(x.on) {
			return desk.Answer{}, desk.Refuse("%s: the paper ran out on %s, so it is not met.", r.Label, day(until))
		}
		if is == "compliant" && until == nil && r.Months != nil {
			return desk.Answer{}, desk.Refuse("%s runs out. Give the day the paper is valid until.", r.Label)
		}
		if a.Status == is && a.Number == number && isoDay(a.Expires) == isoDay(until) && a.Checked != "returned" {
			continue
		}
		if in == "" {
			if in, err = caseOf(c, x.ID); err != nil {
				return desk.Answer{}, err
			}
		}
		// What was confirmed was the old standing: a new one waits again.
		id := cuid.New()
		if _, err := c.One(`INSERT INTO bt_school_compliance_assessment (id, created_at, updated_at, status, registration_number, expiry_date, evidence_reference, follow_up_action, responsible_person, assessed_by, assessed_at, ia_status, ia_note, case_id, requirement_id)
VALUES ($1, $2, $2, $3, $4, $5::date, '', '', '', $6, $2, 'pending', '', $7, $8)
ON CONFLICT (case_id, requirement_id) DO UPDATE SET status = EXCLUDED.status, registration_number = EXCLUDED.registration_number, expiry_date = EXCLUDED.expiry_date, assessed_by = EXCLUDED.assessed_by, assessed_at = EXCLUDED.assessed_at,
  ia_status = 'pending', ia_note = '', ia_verified_by = NULL, ia_verified_at = NULL, updated_at = EXCLUDED.updated_at RETURNING id`, []any{id, c.Now, is, number, until, c.Person.UserID, in, r.ID}, &id); err != nil {
			return desk.Answer{}, err
		}
		if err := c.Audit("bt.compliance.assessment_recorded", "SchoolComplianceAssessment", id, map[string]any{"caseId": in, "requirement": r.Label, "status": is, "expiryDate": isoDay(until)}); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_extra_assignment SET status = 'in_progress', started_at = COALESCE(started_at, $3), updated_at = $3 WHERE status IN ('assigned', 'acknowledged')
  AND id IN (SELECT task_id FROM org_structure.school_ask WHERE school_id = $1 AND requirement_id = $2)`, x.ID, r.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		saved = append(saved, r.Label)
	}
	if len(saved) == 0 {
		return desk.Answer{}, desk.Refuse("Nothing is different from what was recorded.")
	}
	to, err := c.RoleRecipients(roleIA, c.Person.UserID, homecountry.Name)
	if err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "bt.compliance.recorded", Category: btCategory, Priority: "normal", Kind: "School", ID: x.ID, Sender: c.Person.UserID, Title: "Requirements to confirm at " + x.Name, Body: strings.Join(saved, ", ") + "."}, to...)
	return desk.Answer{Message: "Saved. Impact Assessment confirms it next."}, nil
}

func (x papers) pending() []requirement {
	return slices.DeleteFunc(slices.Clone(x.of), func(r requirement) bool { a := x.has[r.ID]; return !a.known() || a.Checked != "pending" })
}

func (s *Service) checkDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := s.paper(c)
	if err != nil {
		return nil, err
	}
	facts := []string{}
	for _, r := range x.pending() {
		a := x.has[r.ID]
		words := standings.Label(a.Status)
		if words == "" {
			words = desk.Upper1(strings.ReplaceAll(a.Status, "_", " "))
		}
		if a.Number != "" {
			words += ", number " + a.Number
		}
		if a.Expires != nil {
			words += ", until " + day(a.Expires)
		}
		facts = append(facts, r.Label, words)
	}
	if len(facts) == 0 {
		return desk.Informs("Confirm requirements", x.Name, desk.Line("Nothing waits to be confirmed at this school.")), nil
	}
	return desk.Form("Confirm requirements", x.Name, "Save", desk.Facts(facts...), desk.Select("decision", "Is this right?", "", true, desk.Choices{{"verified", "Yes, confirm all of it"}, {"returned", "No, send it back"}}.Options("Choose")),
		desk.Area("note", "What to correct", "", false, 500, "Needed when you send it back")), nil
}

func (s *Service) check(c *desk.Call) (desk.Answer, error) {
	x, err := s.paper(c)
	if err != nil {
		return desk.Answer{}, err
	}
	is, note, wait := c.Values.Text("decision"), c.Values.Text("note"), x.pending()
	switch {
	case len(wait) == 0:
		return desk.Answer{}, desk.Refuse("Nothing waits to be confirmed at this school.")
	case is != "verified" && is != "returned":
		return desk.Answer{}, desk.Refuse("Say whether it is right.")
	case is == "returned" && note == "":
		return desk.Answer{}, desk.Refuse("Say what to correct.")
	}
	tell := []string{}
	for _, r := range wait {
		var by string
		if found, err := c.One(`UPDATE bt_school_compliance_assessment SET ia_status = $2, ia_note = $3, ia_verified_by = $4, ia_verified_at = $5, updated_at = $5 WHERE id = $1 AND ia_status = 'pending' AND assessed_at = $6 RETURNING assessed_by`,
			[]any{x.has[r.ID].ID, is, note, c.Person.UserID, c.Now, x.has[r.ID].At}, &by); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("This changed while you were reading it. Open it again.")
		}
		tell = append(tell, by)
		if err := c.Audit("bt.compliance.assessment_verified", "SchoolComplianceAssessment", x.has[r.ID].ID, map[string]any{"decision": is, "requirement": r.Label}); err != nil {
			return desk.Answer{}, err
		}
		if a := x.has[r.ID]; is == "verified" && !a.owes(x.on) && (a.Status == "compliant" || a.Status == "exempt") {
			// The follow-up ends by itself once every school in it is in order.
			if _, err := c.Exec(`UPDATE hr_extra_assignment x SET status = 'verified', outcome = $3, verified_at = $2, verified_by = $4, completion_date = $6::date, updated_at = $2
WHERE `+openTask+` AND x.id IN (SELECT task_id FROM org_structure.school_ask WHERE school_id = $1 AND requirement_id = $5)
  AND NOT EXISTS (SELECT 1 FROM org_structure.school_ask k WHERE k.task_id = x.id AND NOT EXISTS (SELECT 1 FROM bt_school_compliance_assessment a JOIN bt_case b ON b.id = a.case_id
    WHERE b.school_id = k.school_id AND a.requirement_id = k.requirement_id AND a.ia_status = 'verified' AND a.status IN ('compliant', 'exempt')))`, x.ID, c.Now, r.Label+" is in order, confirmed by Impact Assessment", c.Person.UserID, r.ID, x.on); err != nil {
				return desk.Answer{}, err
			}
		}
	}
	slices.Sort(tell)
	if is == "returned" {
		c.Tells(desk.Notice{Event: "bt.compliance.returned", Category: btCategory, Priority: "high", Kind: "School", ID: x.ID, Sender: c.Person.UserID, Title: "Requirements sent back: " + x.Name, Body: note}, slices.Compact(tell)...)
		return desk.Answer{Message: "Sent back."}, nil
	}
	return desk.Answer{Message: "Confirmed."}, nil
}

// ── what a country asks of a school ─────────────────────────────────────────

func (s *Service) requirementDrawer(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Add requirement", "What the law in "+homecountry.Name+" asks of a school", "Add", desk.Input("text", "label", "Name", "", true), desk.Input("text", "authority", "Which authority asks for it", "", false),
		hint(desk.Input("number", "months", "How many months a paper is valid", "", false), "Leave empty when it does not run out")), nil
}

func (s *Service) addRequirement(c *desk.Call) (desk.Answer, error) {
	label, authority := c.Values.Text("label"), c.Values.Text("authority")
	if label == "" || len([]rune(label)) > 100 || len([]rune(authority)) > 200 {
		return desk.Answer{}, desk.Refuse("Give the requirement a short name.")
	}
	var months *int
	if raw := c.Values.Text("months"); raw != "" {
		n, err := whole(raw, "The months", 1, 600)
		if err != nil {
			return desk.Answer{}, err
		}
		months = &n
	}
	of, err := s.requirements(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if slices.ContainsFunc(of, func(r requirement) bool { return strings.EqualFold(r.Label, label) }) {
		return desk.Answer{}, desk.Refuse("%s is already listed.", label)
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO bt_compliance_requirement (id, created_at, updated_at, country_code, code, label, description, evidence_description, effective_from, active, applicability_rule, renewal_months, responsible_authority, school_type)
VALUES ($1, $2, $2, $3, $4, $5, '', '', $6::date, TRUE, '{}', $7, $8, '')`, id, c.Now, homecountry.Code, strings.ToUpper(fmt.Sprintf("R_%s", id)), label, today(c.Now), months, authority); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: label + " is added.", Redirect: btpages.GovernmentPath}, c.Audit("bt.compliance.requirement_added", "ComplianceRequirement", id, map[string]any{"label": label, "authority": authority})
}
