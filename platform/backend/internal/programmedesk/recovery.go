package programmedesk

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfconversation"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	planKind    = "PerformanceImprovementPlan"
	formal      = "formal"
	draft       = "draft"
	shortDay    = "2 Jan"
	checkInNote = 4000
)

var (
	planTypes    = desk.Choices{{"informal", "Informal recovery plan"}, {formal, "Formal performance improvement plan"}}
	planStatuses = desk.Choices{{draft, "Draft"}, {"active", "Active"}, {"progress_review", "Progress review"}, {"completed", "Successfully completed"}, {"extended", "Extended"},
		{"escalated", "Escalated to a conduct case"}, {statusClosed, "Closed"}}
	// planDecisions are what Human Resources decides about a recommended plan.
	planDecisions = desk.Choices{{"authorise", "Authorise the plan"}, {"refuse", "Do not start this plan"}}
	livePlans     = []string{"active", "progress_review", "extended"}
)

type plan struct {
	ID, Type, Status, Cause          string
	Evidence, Support                *string
	Agreed                           string
	Start, End                       time.Time
	Staff, User, Name, Role, Country string
	Case, CaseStatus, Recommended    *string
}

type milestone struct {
	ID, Name string
	Due      *time.Time
	Done     bool
}

func (m milestone) due() string {
	if m.Due == nil {
		return m.Name
	}
	return m.Name + " (due " + m.Due.Format(shortDay) + ")"
}

// planOf is _visible_recovery_plan: a Programme Lead's are of the people
// they review, never their own.
func (s *Service) planOf(c *desk.Call) (*plan, []milestone, error) {
	where, args, err := ofPerson(c)
	if err != nil {
		return nil, nil, err
	}
	rows, err := desk.Rows[plan](c, `SELECT p.id, p.plan_type, p.status, p.cause, p.cause_evidence, p.support_offered, p.action_plan, p.start_date, p.end_date, sp.id, sp.user_id, u.name,
  COALESCE(u.active_role, ''), COALESCE(sp.country, ''), p.escalated_case_id, (SELECT x.status FROM hr_relations_case x WHERE x.id = p.escalated_case_id), p.recommended_by_id
FROM hr_pip_plan p JOIN staff_profile sp ON sp.id = p.staff_id JOIN "user" u ON u.id = sp.user_id WHERE p.id = $1 AND `+where+lock(c, "p"), args...)
	if err != nil {
		return nil, nil, err
	}
	found := len(rows) > 0
	if found && c.Is(rbac.ProgramLead) {
		mine, err := s.Forms.RecoveryPeople(c, c.Person)
		if err != nil {
			return nil, nil, err
		}
		found = slices.ContainsFunc(mine, func(o hrforms.Choice) bool { return o.Value == rows[0].Staff })
	}
	if !found {
		return nil, nil, desk.Refuse("Recovery plan not found.")
	}
	steps, err := desk.Rows[milestone](c, `SELECT id, description, due_date, is_complete FROM hr_recovery_milestone WHERE plan_id = $1 ORDER BY due_date, created_at`, rows[0].ID)
	return &rows[0], steps, err
}

func (p *plan) live() bool { return slices.Contains(livePlans, p.Status) }

// reviewed is is_reviewer_of: whether the reader reviews the employee.
func (p *plan) reviewed(c *desk.Call) (bool, error) {
	me := c.Person.StaffProfileID
	if me == "" {
		if _, err := c.One(`SELECT id FROM staff_profile WHERE user_id = $1 ORDER BY deleted_at NULLS FIRST LIMIT 1`, []any{c.Person.UserID}, &me); err != nil {
			return false, err
		}
	}
	return perfconversation.Reviews(c, c.Q, p.Staff, p.Role, me, c.Now)
}

func (s *Service) planDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, steps, err := s.planOf(c)
	if err != nil {
		return nil, err
	}
	held, err := desk.Rows[struct {
		On   time.Time
		Note string
	}](c, `SELECT held_on, note FROM hr_recovery_check_in WHERE plan_id = $1 ORDER BY held_on DESC, created_at DESC LIMIT 3`, p.ID)
	if err != nil {
		return nil, err
	}
	shown, open := []string{}, desk.Choices{}
	for _, m := range steps {
		if !m.Done {
			open = append(open, [2]string{m.ID, m.due()})
		}
		if m.Due != nil {
			line := m.Name + " (" + m.Due.Format(shortDay)
			if m.Done {
				line += ", done"
			}
			shown = append(shown, line+")")
		}
	}
	facts := []string{"Cause", choices(hrforms.RecoveryCauses).Label(p.Cause), "Evidence", text(p.Evidence), "Action plan", p.Agreed, "Support offered", text(p.Support),
		"Review window", desk.DayText(&p.Start) + " to " + desk.DayText(&p.End), "Milestones", strings.Join(shown, "; ")}
	if len(held) == 0 {
		facts = append(facts, "Check-ins", "None recorded yet")
	}
	for _, h := range held {
		facts = append(facts, "Check-in "+desk.DayText(&h.On), h.Note)
	}
	if p.Case != nil {
		facts = append(facts, "Conduct case", caseStatuses.Label(text(p.CaseStatus)))
	}
	under, items := planTypes.Label(p.Type)+" · "+planStatuses.Label(p.Status), []*desk.Item{desk.Facts(facts...)}
	if !manages(c) {
		mine := false
		if p.live() {
			if mine, err = p.reviewed(c); err != nil {
				return nil, err
			}
		}
		switch {
		case mine:
			most := int32(checkInNote)
			today := c.Today()
			items = append(items, desk.Day("held_on", "Held on", iso(&today), true, ""),
				desk.Field(&desk.F{Name: "note", Label: "What the check-in found", Kind: "textarea", Required: true, MaxLength: &most, Placeholder: "Progress against the action plan, support given, what happens next"}))
			if len(open) > 0 {
				items = append(items, desk.Field(&desk.F{Name: "milestone_id", Label: "Milestone reached", Kind: "select", Options: open.Options("None reached at this check-in"),
					Help: "Marks the milestone complete with this check-in."}))
			}
			return desk.Form(p.Name, under, "Record the check-in", items...), nil
		case p.Status == draft:
			items = append(items, desk.Note("HR authorises this plan before anything is shared with the employee.", "info"))
		case p.live():
			items = append(items, desk.Note("HR records the outcome at the review date.", "info"))
		}
		return desk.Informs(p.Name, under, items...), nil
	}
	switch {
	case p.Status == draft && p.Type == formal:
		agreed := p.Agreed
		if strings.HasPrefix(agreed, "(") {
			agreed = ""
		}
		return desk.Form(p.Name, under, "Record decision", append(items, desk.Note("Authorising starts a 90-day plan with 30, 60 and 90-day reviews.", "info"),
			desk.Select("decision", "Decision", "authorise", true, planDecisions.Options("")),
			desk.Field(&desk.F{Name: "action_plan", Label: "Agreed action plan", Kind: "textarea", Value: agreed, Help: "Required to authorise. The employee reads it."}),
			desk.Field(&desk.F{Name: "note", Label: "Why it does not start", Kind: "textarea", Help: "Required when the plan does not start. Only the person who recommended it is told."}))...), nil
	case p.live():
		return desk.Form(p.Name, under, "Record the outcome", append(items, desk.Select("outcome", "Outcome", "", true, p.outcomes().Options("Choose the outcome")),
			desk.Area("note", "Decision note", "", true, 0, "What the review found and what happens next"))...), nil
	}
	return desk.Informs(p.Name, under, items...), nil
}

func (p *plan) outcomes() desk.Choices {
	out := desk.Choices{{"completed", "Successfully completed"}, {"extended", "Extend"}}
	if p.Type == formal && p.Case == nil {
		out = append(out, [2]string{"escalated", "Escalate to a conduct case"})
	}
	return out
}

// recordPlan is recovery_activate, recovery_outcome or recovery_check_in: the
// one the plan and the reader are at.
func (s *Service) recordPlan(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	p, steps, err := s.planOf(c)
	if err != nil {
		return none, err
	}
	answer := desk.Answer{Redirect: hrforms.RecoveryPath}
	switch {
	case !manages(c):
		answer.Message = "Check-in recorded for " + p.Name + "."
		return answer, p.checkIn(c, steps)
	case p.Status == draft && p.Type == formal && c.Values.Text("decision") == "refuse":
		answer.Message = "The plan for " + p.Name + " does not start."
		return answer, p.refuse(c)
	case p.Status == draft && p.Type == formal:
		answer.Message = "Improvement plan authorised for " + p.Name + "."
		return answer, p.authorise(c)
	case p.live():
		answer.Message = "Outcome recorded for " + p.Name + "."
		return answer, p.conclude(c)
	}
	return none, desk.Refuse("This plan is %s, so there is nothing to record.", strings.ToLower(planStatuses.Label(p.Status)))
}

// authorise is activate_pip.
func (p *plan) authorise(c *desk.Call) error {
	agreed := c.Values.Text("action_plan")
	if agreed == "" {
		return desk.Refuse("Record the agreed action plan before authorising.")
	}
	if p.User == c.Person.UserID {
		return desk.Refuse("You cannot authorise a performance plan about yourself.")
	}
	if _, err := c.Exec(`UPDATE hr_pip_plan SET status = 'active', authorized_by_id = $2, authorized_at = $3, action_plan = $4, end_date = $5, updated_at = $3 WHERE id = $1`,
		p.ID, c.Person.UserID, c.Now, agreed, p.Start.AddDate(0, 0, 90)); err != nil {
		return err
	}
	for _, m := range []struct {
		days int
		name string
	}{{30, "30-day review"}, {60, "60-day review"}, {90, "90-day review"}} {
		if _, err := c.Exec(`INSERT INTO hr_recovery_milestone (id, created_at, updated_at, plan_id, description, due_date, is_complete) VALUES ($1, $2, $2, $3, $4, $5, FALSE)`,
			cuid.New(), c.Now, p.ID, m.name, p.Start.AddDate(0, 0, m.days)); err != nil {
			return err
		}
	}
	day := func(days int) string { return p.Start.AddDate(0, 0, days).Format("2 January 2006") }
	c.Tells(desk.Notice{Event: "hr.own_plan", Category: "hr", Priority: "high", Kind: planKind, ID: p.ID, Sender: c.Person.UserID, Title: "You have an improvement plan",
		Body: "Human Resources and your manager agreed a plan to support your work. Read it on your performance conversation page. Reviews are due on " + day(30) + ", " + day(60) + " and " + day(90) + "."}, p.User)
	if err := p.tellsManagers(c, "The improvement plan for "+p.Name+" has started", "Reviews are due on "+day(30)+", "+day(60)+" and "+day(90)+". "+p.Name+" has been told."); err != nil {
		return err
	}
	return c.Audit("hr.pip_activated", planKind, p.ID, map[string]any{})
}

// refuse keeps a recommended plan from starting; the employee is not told,
// because they never knew of it.
func (p *plan) refuse(c *desk.Call) error {
	note := c.Values.Text("note")
	switch {
	case note == "":
		return desk.Refuse("Say why the plan does not start.")
	case p.User == c.Person.UserID:
		return desk.Refuse("You cannot decide a performance plan about yourself.")
	}
	if _, err := c.Exec(`UPDATE hr_pip_plan SET status = $2, outcome_note = $3, closed_at = $4, updated_at = $4 WHERE id = $1`, p.ID, statusClosed, note, c.Now); err != nil {
		return err
	}
	if by := text(p.Recommended); by != "" && by != c.Person.UserID {
		c.Tells(p.toManager(c, "The improvement plan for "+p.Name+" does not start", "Human Resources decided not to start it: "+note), by)
	}
	return c.Audit("hr.pip_not_started", planKind, p.ID, map[string]any{"reason": note})
}

// toManager is a notice about the plan for someone who reviews the employee.
func (p *plan) toManager(c *desk.Call, title, body string) desk.Notice {
	return desk.Notice{Event: "hr.team_plan", Category: "hr", Priority: "high", Kind: "staff", ID: p.Staff, Sender: c.Person.UserID, Title: title, Body: body}
}

// tellsManagers tells the employee's reviewers, and nobody else.
func (p *plan) tellsManagers(c *desk.Call, title, body string) error {
	who, err := perfconversation.Reviewers(c, c.Q, p.Staff, p.Role)
	if err != nil {
		return err
	}
	c.Tells(p.toManager(c, title, body), who...)
	return nil
}

// conclude is pip_outcome: completed, extended, or escalated, which opens a
// conduct case.
func (p *plan) conclude(c *desk.Call) error {
	outcome, note := c.Values.Text("outcome"), c.Values.Text("note")
	switch {
	case note == "":
		return desk.Refuse("Record a decision note with the outcome.")
	case p.User == c.Person.UserID:
		return desk.Refuse("You cannot decide a performance plan about yourself.")
	case outcome == "escalated" && p.Type != formal:
		return desk.Refuse("Only a formal improvement plan may escalate to a conduct case.")
	case outcome == "escalated" && p.Case != nil:
		return desk.Refuse("This plan has already been escalated.")
	case !p.outcomes().Has(outcome):
		return desk.Refuse("Choose the outcome.")
	}
	var raised *string
	if outcome == "escalated" {
		if p.Country == "" {
			return desk.Refuse("A country is required to scope this case.")
		}
		id, err := openConductCase(c, p.Staff, p.Country, note)
		if err != nil {
			return err
		}
		if err := c.Audit("hr.recovery_escalated_to_conduct", "recovery_plan", p.ID, map[string]any{"caseId": id, "staffId": p.Staff}); err != nil {
			return err
		}
		raised = &id
	}
	if _, err := c.Exec(`UPDATE hr_pip_plan SET status = $2::varchar, outcome = $2::varchar, outcome_note = $3, escalated_case_id = COALESCE($4, escalated_case_id),
  closed_at = CASE WHEN $2::text = 'extended' THEN closed_at ELSE $5 END, updated_at = $5 WHERE id = $1`, p.ID, outcome, note, raised, c.Now); err != nil {
		return err
	}
	// An escalation opens a confidential case, which has its own steps.
	if said := map[string][2]string{"completed": {"Your improvement plan is complete", "Human Resources recorded that you completed your improvement plan."},
		"extended": {"Your improvement plan is extended", "Human Resources extended your improvement plan. Your manager will agree the next steps with you."}}[outcome]; said[0] != "" {
		c.Tells(desk.Notice{Event: "hr.own_plan", Category: "hr", Priority: "high", Kind: planKind, ID: p.ID, Sender: c.Person.UserID, Title: said[0], Body: said[1]}, p.User)
		if err := p.tellsManagers(c, "The improvement plan for "+p.Name+" is "+outcome, "Human Resources recorded the outcome. Note: "+note); err != nil {
			return err
		}
	}
	return c.Audit("hr.pip_outcome", planKind, p.ID, map[string]any{"outcome": outcome})
}

// checkIn is record_recovery_check_in.
func (p *plan) checkIn(c *desk.Call, steps []milestone) error {
	mine, err := p.reviewed(c)
	if err != nil {
		return err
	}
	on, err := date(c.Values.Text("held_on"))
	if err != nil {
		return err
	}
	note, reached := []rune(c.Values.Text("note")), c.Values.Text("milestone_id")
	switch {
	case !mine:
		return desk.Refuse("Only the employee's reviewer records a check-in.")
	case !p.live():
		return desk.Refuse("Check-ins are recorded while a plan is active; this one is %s.", strings.ToLower(planStatuses.Label(p.Status)))
	case len(note) == 0:
		return desk.Refuse("Record what the check-in found.")
	case on == nil:
		return desk.Refuse("Record the date the check-in was held.")
	case on.After(c.Today()):
		return desk.Refuse("A check-in cannot be dated in the future.")
	case on.Before(p.Start):
		return desk.Refuse("A check-in cannot be dated before the plan started.")
	}
	var done any
	if reached != "" {
		at := slices.IndexFunc(steps, func(m milestone) bool { return m.ID == reached })
		if at < 0 {
			return desk.Refuse("That milestone is not part of this plan.")
		}
		if steps[at].Done {
			return desk.Refuse("“%s” is already complete.", steps[at].Name)
		}
		if _, err := c.Exec(`UPDATE hr_recovery_milestone SET is_complete = TRUE, completed_at = $2, updated_at = $2 WHERE id = $1`, reached, c.Now); err != nil {
			return err
		}
		done = reached
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO hr_recovery_check_in (id, created_at, updated_at, plan_id, held_on, note, recorded_by_id) VALUES ($1, $2, $2, $3, $4, $5, $6)`,
		id, c.Now, p.ID, *on, string(note[:min(len(note), checkInNote)]), c.Person.UserID); err != nil {
		return err
	}
	return c.Audit("hr.recovery_check_in_recorded", planKind, p.ID, map[string]any{"checkInId": id, "heldOn": iso(on), "milestoneCompleted": done})
}
