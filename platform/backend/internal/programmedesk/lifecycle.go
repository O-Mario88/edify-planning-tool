package programmedesk

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

const (
	onboardingKind = "onboarding_plan"
	// asked is a plan whose supervisor was asked, readyNow one confirmed.
	asked, readyNow = "supervisor_review", "ready_for_activation"
	// extension is how long a probation is extended when no length is given.
	extension = 30
	longest   = 365
)

var (
	onboardingStatuses = desk.Choices{{"not_started", "Not started"}, {"in_progress", "In progress"}, {asked, "Awaiting supervisor confirmation"},
		{readyNow, "Ready for activation"}, {statusClosed, "Closed"}}
	probationDecisions = desk.Choices{{"confirmed", "Confirm employment"}, {"extended", "Extend probation"}, {"ended", "End employment"}}
)

// ── Onboarding and probation ────────────────────────────────────────────────

type onboarding struct {
	ID, Status, Staff, User, Name, Country, State string
	Start, Review                                 *time.Time
}

type task struct {
	ID, Name, Category, Owner string
	Due                       *time.Time
	Done                      bool
}

// early is whether the task is a check-in whose day has not come: nobody
// held it yet, so nobody can say they did.
func (t task) early(today time.Time) bool {
	return !t.Done && t.Category == "milestone" && strings.HasSuffix(t.Name, "held") && t.Due != nil && t.Due.After(today)
}

// managersOwn are the checklist items the direct supervisor does.
const managersOwn = "manager"

// supervisor is whom the new employee reports to, when they can open the
// onboarding page themselves.
type supervisor struct{ Staff, User, Name string }

func supervisors(c *desk.Call, staff string) ([]supervisor, error) {
	return desk.Rows[supervisor](c, `SELECT s.id, su.id, su.name FROM staff_supervisor_assignment l JOIN staff_profile s ON s.id = l.supervisor_id JOIN "user" su ON su.id = s.user_id
WHERE l.supervisee_id = $1 AND s.id <> $1 AND s.deleted_at IS NULL AND su.deleted_at IS NULL AND su.is_active AND su.active_role = ANY($2) ORDER BY su.name, s.id`, staff, Supervising)
}

// Supervising are the roles whose holders confirm that someone who reports
// to them is ready.
var Supervising = []string{rbac.ProgramLead, countryDirector, "RegionalVicePresident"}

// started is whether the first working day has come.
func (o *onboarding) started(today time.Time) bool { return o.Start == nil || !o.Start.After(today) }

func (o *onboarding) supervised(c *desk.Call, by []supervisor) bool {
	return o.User != c.Person.UserID && slices.ContainsFunc(by, func(s supervisor) bool { return s.User == c.Person.UserID })
}

func usersOf(by []supervisor) []string {
	out := []string{}
	for _, s := range by {
		out = append(out, s.User)
	}
	return out
}

func onboardingOf(c *desk.Call) (*onboarding, []task, error) {
	where, args, err := ofPerson(c)
	if err != nil {
		return nil, nil, err
	}
	rows, err := desk.Rows[onboarding](c, `SELECT p.id, p.status, sp.id, sp.user_id, u.name, COALESCE(sp.country, ''), COALESCE(sp.onboarding_state, ''), p.start_date, p.probation_review_date
FROM hr_onboarding_plan p JOIN staff_profile sp ON sp.id = p.staff_id JOIN "user" u ON u.id = sp.user_id WHERE p.id = $1 AND `+where+lock(c, "p"), args...)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, desk.Refuse("Onboarding plan not found.")
	}
	tasks, err := desk.Rows[task](c, `SELECT id, name, category, owner_role, due_date, is_completed FROM hr_onboarding_task WHERE plan_id = $1 ORDER BY due_date, name`, rows[0].ID)
	return &rows[0], tasks, err
}

// probation is _open_probation: the review still to decide, or none.
func probation(c *desk.Call, staff string) (id string, due time.Time, err error) {
	_, err = c.One(`SELECT id, due_date FROM hr_performance_review WHERE staff_id = $1 AND review_type = 'probation' AND stage <> 'closed' ORDER BY due_date LIMIT 1`+lock(c, "hr_performance_review"),
		[]any{staff}, &id, &due)
	return id, due, err
}

func (s *Service) onboardingDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, tasks, err := onboardingOf(c)
	if err != nil {
		return nil, err
	}
	review, _, err := probation(c, p.Staff)
	if err != nil {
		return nil, err
	}
	title, status := "Onboarding · "+p.Name, onboardingStatuses.Label(p.Status)
	items := []*desk.Item{desk.Facts("Employee", p.Name, "Country", p.Country, "Start date", iso(p.Start), "Status", status)}
	by, err := supervisors(c, p.Staff)
	if err != nil {
		return nil, err
	}
	hr, theirs := manages(c), p.supervised(c, by)
	list, waiting, later := []string{}, []task{}, 0
	for _, t := range tasks {
		state := "Open"
		if t.Done {
			state = "Done"
		} else if t.early(c.Today()) {
			later++
		} else if hr || theirs && t.Owner == managersOwn {
			waiting = append(waiting, t)
		}
		if t.Due != nil {
			state += " (due " + iso(t.Due) + ")"
		}
		list = append(list, t.Name, state)
	}
	if len(list) > 0 {
		items = append(items, desk.Heading("Checklist"), desk.Lines(list...))
	}
	records := desk.Choices{}
	open := p.Status != statusClosed
	switch {
	case !open || p.Status == readyNow || !p.started(c.Today()):
	case theirs:
		records = append(records, [2]string{"confirm_readiness", "Confirm that " + p.Name + " is ready"})
		if p.Status == asked {
			records = append(records, [2]string{"not_ready", "Not ready yet (say why)"})
		}
	case hr && len(by) == 0:
		records = append(records, [2]string{"confirm_readiness", "Confirm the employee is ready"})
	case hr && p.Status != asked:
		records = append(records, [2]string{"ask_supervisor", "Ask " + by[0].Name + " to confirm the employee is ready"})
	}
	if open && len(waiting) > 0 {
		done := desk.Choices{{"complete_tasks", "Mark checklist items done"}}
		if theirs && p.Status == asked {
			// The answer they were asked for comes first.
			records = append(records, done...)
		} else {
			records = append(done, records...)
		}
	}
	if hr {
		if open {
			records = append(records, [2]string{"close", "Close onboarding and activate"})
		}
		if !open && len(waiting) > 0 {
			records = append(records, [2]string{"complete_tasks", "Mark checklist items done"})
		}
		if review != "" {
			records = append(records, [2]string{"probation", "Decide probation"})
		}
	}
	if hr && p.Status == asked && len(by) > 0 {
		items = append(items, desk.Note("Waiting for "+by[0].Name+" to confirm that "+p.Name+" is ready.", "info"))
	}
	if later > 0 && (hr || theirs) {
		items = append(items, desk.Note("A check-in can be marked as held from the day it is due.", "info"))
	}
	if len(records) == 0 {
		note := "HR and the direct supervisor record this onboarding."
		if p.Status == statusClosed {
			note = "This onboarding is closed."
		}
		return desk.Informs(title, status, append(items, desk.Note(note, "info"))...), nil
	}
	items = append(items, desk.Select("action", "What to record", records[0][0], true, records.Options("")))
	for _, t := range waiting {
		items = append(items, desk.Tick("task_"+t.ID, t.Name, false, t.Category))
	}
	if hr && review != "" {
		items = append(items, desk.Select("decision", "Probation decision", "", false, probationDecisions.Options("Only for a probation decision")),
			desk.Input("number", "extend_days", "Extend by (days)", "", false))
	}
	help := "Required for a probation decision."
	if theirs {
		help = "Required when the employee is not ready yet."
	}
	items = append(items, desk.Field(&desk.F{Name: "reason", Label: "Reason or note", Kind: "textarea", Help: help}))
	if hr && open {
		items = append(items, desk.Tick("force", "Close even though something above is not finished", false, ""))
	}
	return desk.Form(title, status, "Record", items...), nil
}

// recordOnboarding is onboarding_record with onboarding_service.
func (s *Service) recordOnboarding(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	p, tasks, err := onboardingOf(c)
	if err != nil {
		return none, err
	}
	by, err := supervisors(c, p.Staff)
	if err != nil {
		return none, err
	}
	hr, theirs, action := manages(c), p.supervised(c, by), c.Values.Text("action")
	if !hr && !(theirs && desk.Among(action, "complete_tasks", "confirm_readiness", "not_ready")) {
		if theirs {
			return none, desk.Refuse("HR records that.")
		}
		return none, desk.Refuse("Only HR and the direct supervisor may record this onboarding.")
	}
	if desk.Among(action, "ask_supervisor", "confirm_readiness") && !p.started(c.Today()) {
		return none, desk.Refuse("%s starts on %s, so nobody can confirm that they are ready yet.", p.Name, desk.DayText(p.Start))
	}
	answer := desk.Answer{Redirect: onboardingPage}
	tell := func(event, title, body string, who ...string) {
		c.Tells(desk.Notice{Event: "hr.onboarding." + event, Category: "hr", Priority: "high", Title: title, Body: body, Kind: onboardingKind, ID: p.ID, Sender: c.Person.UserID}, who...)
	}
	tellHR := func(event, title, body string) error {
		who, err := c.RoleRecipients(humanResources, c.Person.UserID, "")
		if err == nil {
			tell(event, title, body, who...)
		}
		return err
	}
	switch action {
	case "complete_tasks":
		done := 0
		for _, t := range tasks {
			if t.Done || !c.Values.On("task_"+t.ID) {
				continue
			}
			if t.early(c.Today()) {
				return none, desk.Refuse("“%s” is due on %s, so it cannot be marked as held yet.", t.Name, desk.DayText(t.Due))
			}
			if !hr && t.Owner != managersOwn {
				return none, desk.Refuse("HR marks “%s” done.", t.Name)
			}
			if _, err := c.Exec(`UPDATE hr_onboarding_task SET is_completed = TRUE, completed_at = $2, completed_by_id = $3, updated_at = $2 WHERE id = $1`, t.ID, c.Now, c.Person.UserID); err != nil {
				return none, err
			}
			done++
		}
		if done == 0 {
			return none, desk.Refuse("Tick the checklist items that are done.")
		}
		ending := "s"
		if done == 1 {
			ending = ""
		}
		answer.Message = fmt.Sprintf("%d checklist item%s marked done.", done, ending)
		return answer, nil
	case "ask_supervisor":
		switch {
		case desk.Among(p.Status, statusClosed, readyNow, asked):
			return none, desk.Refuse("This onboarding is at “%s”, so there is nothing to ask.", onboardingStatuses.Label(p.Status))
		case len(by) == 0:
			return none, desk.Refuse("%s has no direct supervisor who can confirm. Confirm it yourself.", p.Name)
		}
		if _, err := c.Exec(`UPDATE hr_onboarding_plan SET status = $3, updated_at = $2 WHERE id = $1`, p.ID, c.Now, asked); err != nil {
			return none, err
		}
		tell("asked", "Is "+p.Name+" ready to work alone?", "Human Resources asks you to confirm that "+p.Name+" has finished onboarding, or to say what is still missing.", usersOf(by)...)
		answer.Message = by[0].Name + " is asked to confirm."
		return answer, c.Audit("hr.onboarding_confirmation_asked", onboardingKind, p.ID, map[string]any{"staffId": p.Staff})
	case "not_ready":
		reason := c.Values.Text("reason")
		switch {
		case p.Status != asked:
			return none, desk.Refuse("Nobody is waiting for this answer.")
		case !theirs:
			return none, desk.Refuse("Only the direct supervisor answers this.")
		case reason == "":
			return none, desk.Refuse("Say what is still missing.")
		}
		if _, err := c.Exec(`UPDATE hr_onboarding_plan SET status = 'in_progress', updated_at = $2 WHERE id = $1`, p.ID, c.Now); err != nil {
			return none, err
		}
		if err := tellHR("not_ready", p.Name+" is not ready yet", c.Person.Name+" says: "+reason); err != nil {
			return none, err
		}
		answer.Message = "Human Resources is told."
		return answer, c.Audit("hr.onboarding_not_ready", onboardingKind, p.ID, map[string]any{"staffId": p.Staff, "reason": reason})
	case "confirm_readiness":
		switch {
		case p.Status == statusClosed:
			return none, desk.Refuse("This onboarding is already closed.")
		case p.Status == readyNow:
			return none, desk.Refuse("Readiness is confirmed already.")
		case !theirs && len(by) > 0:
			return none, desk.Refuse("%s, the direct supervisor, confirms this. Ask them first.", by[0].Name)
		case p.User == c.Person.UserID:
			return none, desk.Refuse("You cannot confirm your own readiness.")
		}
		if _, err := c.Exec(`UPDATE hr_onboarding_plan SET supervisor_confirmed_at = $2, status = 'ready_for_activation', updated_at = $2 WHERE id = $1`, p.ID, c.Now); err != nil {
			return none, err
		}
		if !hr {
			if err := tellHR("ready", p.Name+" is ready", c.Person.Name+" confirmed that "+p.Name+" is ready. You can close the onboarding."); err != nil {
				return none, err
			}
		}
		answer.Message = "Readiness confirmed."
		return answer, c.Audit("hr.onboarding_readiness_confirmed", onboardingKind, p.ID, map[string]any{"staffId": p.Staff})
	case "close":
		answer.Message = "Onboarding closed and the employee activated."
		return answer, closeOnboarding(c, p, tasks, by)
	case "probation":
		answer.Message = "Probation decision recorded."
		return answer, decideProbation(c, p)
	}
	return none, desk.Refuse("Choose what to record.")
}

// closeOnboarding is close_onboarding: the plan closed, the employee
// activated, their probation opened.
func closeOnboarding(c *desk.Call, p *onboarding, tasks []task, by []supervisor) error {
	if p.Status == statusClosed {
		return desk.Refuse("This onboarding is already closed.")
	}
	waiting := []string{}
	for _, t := range tasks {
		if !t.Done {
			waiting = append(waiting, t.Name)
		}
	}
	force := c.Values.On("force")
	if len(waiting) > 0 && !force {
		more := ""
		if len(waiting) > 3 {
			more = "…"
		}
		return desk.Refuse("%d onboarding task(s) are still open: %s%s", len(waiting), strings.Join(waiting[:min(3, len(waiting))], "; "), more)
	}
	if p.Status != readyNow && len(by) > 0 && !force {
		return desk.Refuse("%s has not confirmed that %s is ready. Ask them first, or tick the box to close anyway.", by[0].Name, p.Name)
	}
	if _, err := c.Exec(`UPDATE hr_onboarding_plan SET status = 'closed', closed_at = $2, updated_at = $2 WHERE id = $1`, p.ID, c.Now); err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE staff_profile SET onboarding_state = 'active', updated_at = $2 WHERE id = $1 AND onboarding_state = 'pending'`, p.Staff, c.Now); err != nil {
		return err
	}
	var review string
	found, err := c.One(`SELECT id FROM hr_performance_review WHERE staff_id = $1 AND review_type = 'probation' ORDER BY created_at LIMIT 1`, []any{p.Staff}, &review)
	if err != nil {
		return err
	}
	if !found {
		due := c.Today().AddDate(0, 0, onboardingDays)
		if p.Review != nil {
			due = *p.Review
		}
		review = cuid.New()
		if _, err := c.Exec(`INSERT INTO hr_performance_review (id, created_at, updated_at, staff_id, review_type, period, due_date, stage, status, score)
VALUES ($1, $2, $2, $3, 'probation', $4, $5, 'priorities_agreed', 'Probation in progress', 0)`, review, c.Now, p.Staff, "Probation to "+iso(&due), due); err != nil {
			return err
		}
	}
	return c.Audit("hr.onboarding_closed", onboardingKind, p.ID, map[string]any{"staffId": p.Staff, "forcedWithOpenTasks": len(waiting) > 0 && force, "supervisorConfirmed": p.Status == readyNow, "probationReviewId": review})
}

// decideProbation is decide_probation: confirmed, extended, or ended, which
// starts an offboarding.
func decideProbation(c *desk.Call, p *onboarding) error {
	review, due, err := probation(c, p.Staff)
	if err != nil {
		return err
	}
	decision, reason := c.Values.Text("decision"), c.Values.Text("reason")
	switch {
	case review == "":
		return desk.Refuse("There is no open probation review for this employee.")
	case !probationDecisions.Has(decision):
		return desk.Refuse("Choose the probation decision.")
	case reason == "":
		return desk.Refuse("A reason is required for a probation decision.")
	case p.User == c.Person.UserID:
		return desk.Refuse("You cannot decide your own probation.")
	}
	status, stage := "Confirmed", statusClosed
	switch decision {
	case "ended":
		status = "Ended"
	case "extended":
		days := extension
		if raw := c.Values.Text("extend_days"); raw != "" && raw != "0" {
			if days, err = strconv.Atoi(raw); err != nil || days < 1 || days > longest {
				return desk.Refuse("Extend a probation by 1 to %d days.", longest)
			}
		}
		status, stage, due = "Probation extended", "", due.AddDate(0, 0, days)
	}
	if _, err := c.Exec(`UPDATE hr_performance_review SET due_date = $2, status = $3, calibration_note = $4, stage = COALESCE(NULLIF($5::text, ''), stage),
  closed_at = CASE WHEN $5::text <> '' THEN $6 ELSE closed_at END, updated_at = $6 WHERE id = $1`, review, due, status, reason, stage, c.Now); err != nil {
		return err
	}
	if decision == "ended" {
		if _, err := c.Exec(`INSERT INTO hr_offboarding (id, created_at, updated_at, staff_id, status, last_working_day, clearance_completed, exit_note, exit_reason)
SELECT $1, $2, $2, $3::varchar, 'Initiated', $4, FALSE, '', '' WHERE NOT EXISTS (SELECT 1 FROM hr_offboarding WHERE staff_id = $3::varchar)`, cuid.New(), c.Now, p.Staff, c.Today()); err != nil {
			return err
		}
	}
	return c.Audit("hr.probation_"+decision, "performance_review", review, map[string]any{"staffId": p.Staff, "reason": reason})
}

// ── Offboarding ─────────────────────────────────────────────────────────────

const offboarded = "Closed"

type offboarding struct {
	ID, Status, Staff, User, Name, Country, Account, Reason, Note string
	Last                                                          *time.Time
	Owner                                                         *string
}

func offboardingOf(c *desk.Call) (*offboarding, error) {
	where, args, err := ofPerson(c)
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[offboarding](c, `SELECT p.id, p.status, sp.id, sp.user_id, u.name, COALESCE(sp.country, ''), COALESCE(u.status, ''), p.exit_reason, p.exit_note, p.last_working_day,
  (SELECT hu.name FROM staff_profile h JOIN "user" hu ON hu.id = h.user_id WHERE h.id = p.handover_owner_id)
FROM hr_offboarding p JOIN staff_profile sp ON sp.id = p.staff_id JOIN "user" u ON u.id = sp.user_id WHERE p.id = $1 AND `+where+lock(c, "p"), args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Offboarding plan not found.")
	}
	return &rows[0], nil
}

// attached is outstanding_work: what still points at the person.
type attached struct {
	kind  string
	count int
}

func (a attached) String() string {
	return strconv.Itoa(a.count) + " " + strings.ReplaceAll(a.kind, "_", " ")
}

func (o *offboarding) outstanding(c *desk.Call) ([]attached, error) {
	var schools, open, reports int
	if _, err := c.One(`SELECT (SELECT count(*) FROM school WHERE account_owner_id = ANY($1) AND deleted_at IS NULL),
  (SELECT count(*) FROM activity WHERE responsible_staff_id = ANY($1) AND deleted_at IS NULL AND `+workcount.Unfinished("")+`),
  (SELECT count(*) FROM staff_supervisor_assignment l JOIN staff_profile r ON r.id = l.supervisee_id WHERE l.supervisor_id = $2 AND r.deleted_at IS NULL)`,
		[]any{[]string{o.Staff, o.User}, o.Staff}, &schools, &open, &reports); err != nil {
		return nil, err
	}
	all := []attached{{"schools", schools}, {"open_activities", open}, {"direct_reports", reports}}
	return slices.DeleteFunc(all, func(a attached) bool { return a.count == 0 }), nil
}

func listed(work []attached) string {
	out := []string{}
	for _, w := range work {
		out = append(out, w.String())
	}
	return strings.Join(out, ", ")
}

func (s *Service) offboardingDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	o, err := offboardingOf(c)
	if err != nil {
		return nil, err
	}
	work, err := o.outstanding(c)
	if err != nil {
		return nil, err
	}
	still := listed(work)
	if still == "" {
		still = "None"
	}
	title := "Offboarding · " + o.Name
	facts := desk.Facts("Employee", o.Name, "Country", o.Country, "Last working day", iso(o.Last), "Reason", choices(hrforms.ExitReasons).Label(o.Reason), "Handover owner", text(o.Owner),
		"Exit note", o.Note, "Work still attached", still, "Status", o.Status)
	switch {
	case o.Status == offboarded:
		return desk.Informs(title, offboarded, facts, desk.Note("This offboarding is closed and the account is disabled.", "info")), nil
	case !manages(c):
		return desk.Informs(title, o.Status, facts, desk.Note("HR closes this offboarding.", "info")), nil
	case len(work) == 0:
		return desk.Form(title, o.Status, "Close offboarding", facts, desk.Note("Closing disables the account and marks the employee as exited.", "info")), nil
	}
	return desk.Form(title, o.Status, "Close offboarding", facts,
		desk.Note("Closing disables the account and marks the employee as exited. Work is still attached: reassign it first, or close anyway and the outstanding work is recorded in the audit log.", "warning"),
		desk.Tick("force", "Close even though work is still attached", false, "")), nil
}

// closeOffboarding is offboarding_close with complete_offboarding.
func (s *Service) closeOffboarding(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	o, err := offboardingOf(c)
	if err != nil {
		return none, err
	}
	switch {
	case !manages(c):
		return none, desk.Refuse("Only HR may complete an offboarding.")
	case o.Status == offboarded:
		return none, desk.Refuse("This offboarding is already closed.")
	case o.User == c.Person.UserID:
		return none, desk.Refuse("You cannot close your own offboarding.")
	}
	work, err := o.outstanding(c)
	if err != nil {
		return none, err
	}
	force := c.Values.On("force")
	if len(work) > 0 && !force {
		return none, desk.Refuse("Reassign this person's work before closing: %s. Use the school reassignment, supervisor reassignment and activity reassignment flows so each handover is recorded.", listed(work))
	}
	if o.Account != "disabled" {
		if err := s.Accounts.SetStatusInTx(c, c.Tx(), c.Person, o.User, "disabled"); err != nil {
			return none, said(err)
		}
	}
	if _, err := c.Exec(`UPDATE staff_profile SET onboarding_state = 'exited', updated_at = $2 WHERE id = $1`, o.Staff, c.Now); err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE hr_offboarding SET status = 'Closed', clearance_completed = TRUE, updated_at = $2 WHERE id = $1`, o.ID, c.Now); err != nil {
		return none, err
	}
	left := map[string]any{}
	for _, w := range work {
		left[w.kind] = w.count
	}
	return desk.Answer{Message: "Offboarding closed for " + o.Name + ".", Redirect: hrforms.OffboardingPath},
		c.Audit("hr.offboarding_completed", "offboarding_plan", o.ID, map[string]any{"staffId": o.Staff, "userId": o.User, "lastWorkingDay": iso(o.Last),
			"forcedWithOutstandingWork": len(work) > 0 && force, "outstanding": left})
}
