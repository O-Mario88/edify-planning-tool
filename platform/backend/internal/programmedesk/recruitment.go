package programmedesk

import (
	"context"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// ── Vacancies ───────────────────────────────────────────────────────────────

// declined is how a vacancy leadership turned down is kept: the status the
// record always had for one that never opened.
const declined = "cancelled"

var (
	vacancyStatuses = desk.Choices{{"draft", "Draft"}, {"pending_approval", "Pending approval"}, {"approved", "Approved"}, {"open", "Open"},
		{"closed", "Closed"}, {declined, "Declined"}}
	vacancyTypes = desk.Choices{{"replacement", "Replacement"}, {"new_role", "New role"}}
	// approvers are _VACANCY_APPROVER_ROLES: never whoever requested it.
	approvers = []string{countryDirector, "RegionalVicePresident", rbac.Admin}
)

type vacancy struct {
	ID, Role, Department, Country, Kind, Employment, Status string
	Start                                                   *time.Time
	Band, Reason, RequestedBy, Decided                      *string
}

func vacancyOf(c *desk.Call) (*vacancy, error) {
	where, args, err := inCountry(c, "v.country")
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[vacancy](c, `SELECT v.id, v.role, v.department, v.country, v.replacement_or_new_role, v.employment_type, v.status, v.target_start_date,
  v.approved_salary_band, v.reason_for_vacancy, v.requested_by_id, v.decision_reason
FROM hr_vacancy v WHERE v.id = $1 AND `+where+lock(c, "v"), args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Vacancy not found.")
	}
	return &rows[0], nil
}

// decisions are what the reader may decide about it.
func (v *vacancy) decisions(c *desk.Call) desk.Choices {
	out := desk.Choices{}
	if v.Status == "pending_approval" && c.Is(approvers...) && text(v.RequestedBy) != c.Person.UserID {
		out = append(out, [2]string{"approve", "Approve and open for applications"}, [2]string{"decline", "Decline (give the reason)"})
	}
	if desk.Among(v.Status, "pending_approval", "open") && manages(c) {
		out = append(out, [2]string{"close", "Close the vacancy"})
	}
	return out
}

// waits says why the reader has nothing to decide.
func (v *vacancy) waits(c *desk.Call) string {
	switch {
	case v.Status == "pending_approval" && text(v.RequestedBy) == c.Person.UserID:
		return "You requested this vacancy, so someone else approves it."
	case v.Status == "pending_approval":
		return "Country leadership approves this vacancy."
	case v.Status == "open":
		return "This vacancy is open. HR closes it."
	case v.Status == declined:
		return "This vacancy was declined, so it did not open. HR can request it again."
	}
	return "This vacancy is no longer open."
}

func (s *Service) vacancyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	v, err := vacancyOf(c)
	if err != nil {
		return nil, err
	}
	title, under := v.Role+" vacancy", v.Country+" · "+vacancyStatuses.Label(v.Status)
	facts := desk.Facts("Role", v.Role, "Department", v.Department, "Country", v.Country, "Type", vacancyTypes.Label(v.Kind), "Employment", v.Employment,
		"Target start", iso(v.Start), "Salary band", text(v.Band), "Why it is needed", text(v.Reason), "Status", vacancyStatuses.Label(v.Status), "Reason for the decision", text(v.Decided))
	open := v.decisions(c)
	if len(open) == 0 {
		return desk.Informs(title, under, facts, desk.Note(v.waits(c), "info")), nil
	}
	most := int32(shortNote)
	return desk.Form(title, under, "Record decision", facts,
		desk.Select("decision", "Decision", open[0][0], true, open.Options("")),
		desk.Field(&desk.F{Name: "reason", Label: "Reason", Kind: "textarea", MaxLength: &most, Help: "Required to decline."})), nil
}

// decided tells whoever asked for the vacancy what leadership decided.
func (v *vacancy) decided(c *desk.Call, title, body string) {
	if asker := text(v.RequestedBy); asker != "" && asker != c.Person.UserID {
		c.Tells(desk.Notice{Event: "hr.vacancy_decided", Category: "hr", Priority: "high", Title: title, Body: body, Kind: "vacancy", ID: v.ID, Sender: c.Person.UserID}, asker)
	}
}

// decideVacancy is vacancy_decide with approve_vacancy and close_vacancy, and
// a decline, which the existing application has no step for.
func (s *Service) decideVacancy(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	v, err := vacancyOf(c)
	if err != nil {
		return none, err
	}
	decision, reason := c.Values.Text("decision"), c.Values.Text("reason")
	switch decision {
	case "approve", "decline":
		switch {
		case !c.Is(approvers...):
			return none, desk.Refuse("Only country leadership may %s a vacancy.", decision)
		case text(v.RequestedBy) == c.Person.UserID:
			return none, desk.Refuse("You cannot %s a vacancy you requested.", decision)
		case v.Status != "pending_approval":
			return none, desk.Refuse("This vacancy is not awaiting approval.")
		case decision == "decline" && reason == "":
			return none, desk.Refuse("Say why the vacancy is declined.")
		}
		if decision == "decline" {
			if _, err := c.Exec(`UPDATE hr_vacancy SET status = $2, closed_at = $3, decision_reason = $4, updated_at = $3 WHERE id = $1`, v.ID, declined, c.Now, reason); err != nil {
				return none, err
			}
			v.decided(c, v.Role+" vacancy declined", "The request for a "+v.Role+" in "+v.Country+" was declined: "+reason)
			return desk.Answer{Message: v.Role + " vacancy declined.", Redirect: hrforms.RecruitmentPath},
				c.Audit("hr.vacancy_declined", "vacancy", v.ID, map[string]any{"reason": reason})
		}
		if _, err := c.Exec(`UPDATE hr_vacancy SET status = 'open', approved_by_id = $2, approved_at = $3, decision_reason = $4, updated_at = $3 WHERE id = $1`,
			v.ID, c.Person.UserID, c.Now, reason); err != nil {
			return none, err
		}
		v.decided(c, v.Role+" vacancy approved", "The vacancy for a "+v.Role+" in "+v.Country+" is approved and open for applications.")
		return desk.Answer{Message: v.Role + " vacancy approved and open.", Redirect: hrforms.RecruitmentPath},
			c.Audit("hr.vacancy_approved", "vacancy", v.ID, map[string]any{"reason": reason})
	case "close":
		switch {
		case !manages(c):
			return none, desk.Refuse("Only HR may manage recruitment.")
		case !desk.Among(v.Status, "pending_approval", "open"):
			return none, desk.Refuse("This vacancy is no longer open.")
		}
		if _, err := c.Exec(`UPDATE hr_vacancy SET status = 'closed', closed_at = $2, decision_reason = COALESCE(NULLIF($3::text, ''), decision_reason), updated_at = $2 WHERE id = $1`,
			v.ID, c.Now, reason); err != nil {
			return none, err
		}
		return desk.Answer{Message: v.Role + " vacancy closed.", Redirect: hrforms.RecruitmentPath},
			c.Audit("hr.vacancy_closed", "vacancy", v.ID, map[string]any{"reason": reason})
	}
	return none, desk.Refuse("Choose a decision.")
}

// ── Candidates ──────────────────────────────────────────────────────────────

const (
	stageOffer    = "offer"
	stageAccepted = "accepted"
	stageRejected = "rejected"
)

var (
	stages = desk.Choices{{"applied", "Applied"}, {"screening", "Screening"}, {"interview", "Interview"}, {"assessment", "Assessment"},
		{"reference_check", "Reference check"}, {stageOffer, "Offer"}, {stageAccepted, "Offer accepted"}, {"hired", "Hired"}, {stageRejected, "Rejected"}, {"withdrawn", "Withdrawn"}}
	// stageFlow is _STAGE_FLOW. An accepted offer is hired by its own save.
	stageFlow = map[string][]string{
		"applied":         {"screening", stageRejected},
		"screening":       {"interview", stageRejected},
		"interview":       {"assessment", "reference_check", stageRejected},
		"assessment":      {"reference_check", stageRejected},
		"reference_check": {stageOffer, stageRejected},
		stageOffer:        {stageAccepted, stageRejected, "withdrawn"},
	}
	// firstTasks is DEFAULT_TASKS: the checklist an onboarding starts with.
	firstTasks = []struct {
		name, category, owner string
		days                  int
	}{
		{"Welcome pack and role expectations shared", "orientation", "hr", 3},
		{"System accounts and access provisioned", "systems", "admin", 3},
		{"Required policies read and acknowledged", "policy", "employee", 7},
		{"Employment documents submitted", "documents", "employee", 7},
		{"Equipment issued", "equipment", "admin", 7},
		{"Supervisor introduction and first-week plan agreed", "orientation", "manager", 7},
		{"Role training started", "training", "manager", 30},
		{"30-day check-in held", "milestone", "manager", 30},
		{"60-day check-in held", "milestone", "manager", 60},
		{"90-day review scheduled", "milestone", "manager", 90},
	}
)

// onboardingDays is how long an onboarding, and a probation, run.
const onboardingDays = 90

type application struct {
	ID, Stage, Candidate, Name, Email                   string
	Phone                                               *string
	Vacancy, Role, Department, Country                  string
	Start                                               *time.Time
	Panel, Assessment, References, Decided, Provisioned *string
}

func applicationOf(c *desk.Call) (*application, error) {
	where, args, err := inCountry(c, "v.country")
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[application](c, `SELECT a.id, a.stage, n.id, n.name, n.email, n.phone, v.id, v.role, v.department, v.country, v.target_start_date, a.interview_panel,
  a.assessment_result, a.reference_check_note, a.decision_reason, a.provisioned_user_id
FROM hr_application a JOIN hr_candidate n ON n.id = a.candidate_id JOIN hr_vacancy v ON v.id = a.vacancy_id WHERE a.id = $1 AND `+where+lock(c, "a"), args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Application not found.")
	}
	return &rows[0], nil
}

// hiredAs are the roles a new employee may be given.
func hiredAs() desk.Choices {
	out := desk.Choices{}
	for _, r := range rbac.Roles() {
		if r != rbac.Admin {
			out = append(out, [2]string{r, r})
		}
	}
	return out
}

func (s *Service) applicationDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := applicationOf(c)
	if err != nil {
		return nil, err
	}
	job, stage := a.Role+" · "+a.Country, stages.Label(a.Stage)
	facts := desk.Facts("Candidate", a.Name, "Email", a.Email, "Vacancy", job, "Stage", stage, "Interview panel", text(a.Panel),
		"Assessment", text(a.Assessment), "References", text(a.References), "Last decision", text(a.Decided))
	next := onward(stages, stageFlow[a.Stage])
	switch {
	case !manages(c):
		return desk.Informs(a.Name, a.Role+" · "+stage, facts, desk.Note("HR moves this application on.", "info")), nil
	case a.Stage == stageAccepted:
		people, err := s.Forms.PeopleOptions(c, c.Person)
		if err != nil {
			return nil, err
		}
		roles, role := hiredAs(), a.Role
		if !roles.Has(role) {
			role = rbac.CCEO
		}
		start := c.Today()
		if a.Start != nil && a.Start.After(start) {
			start = *a.Start
		}
		return desk.Form("Hire "+a.Name, job, "Hire and invite", facts,
			desk.Note("Hiring creates the employee's account from the candidate's details, sends them an invitation to set their own password, and opens their onboarding plan.", "info"),
			desk.Select("role", "Platform role", role, true, roles.Options("")),
			desk.Day("start_date", "First working day", iso(&start), true, "The onboarding checklist, the check-ins and the probation are dated from this day."),
			desk.Select("supervisor_staff_id", "Reports to", "", false, choices(people).Options("Assign later"))), nil
	case len(next) == 0:
		return desk.Informs(a.Name, a.Role+" · "+stage, facts, desk.Note("This application has reached the end of the pipeline.", "info")), nil
	}
	return desk.Form(a.Name, a.Role+" · "+stage, "Move application", facts,
		desk.Select("to_stage", "Move to", next[0][0], true, next.Options("")),
		desk.Field(&desk.F{Name: "reason", Label: "Reason", Kind: "textarea", Help: "Required to reject a candidate or make an offer."}),
		desk.Area("interview_panel", "Interview panel", "", false, 500, ""),
		desk.Area("assessment_result", "Assessment result", "", false, 0, ""),
		desk.Area("reference_check_note", "Reference check note", "", false, 0, "")), nil
}

// moveApplication is application_advance, and application_hire for an
// accepted offer.
func (s *Service) moveApplication(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, err := applicationOf(c)
	if err != nil {
		return none, err
	}
	if !manages(c) {
		return none, desk.Refuse("Only HR may manage recruitment.")
	}
	if a.Stage == stageAccepted {
		return s.hire(c, a)
	}
	to, reason := c.Values.Text("to_stage"), c.Values.Text("reason")
	if !slices.Contains(stageFlow[a.Stage], to) {
		return none, desk.Refuse("An application at '%s' cannot move to '%s'.", stages.Label(a.Stage), stages.Label(to))
	}
	if desk.Among(to, stageRejected, stageOffer) && reason == "" {
		return none, desk.Refuse("A reason is required for this decision.")
	}
	if _, err := c.Exec(`UPDATE hr_application SET stage = $2::varchar, decision_reason = COALESCE(NULLIF($3::text, ''), decision_reason),
  interview_panel = COALESCE(NULLIF($4::text, ''), interview_panel), assessment_result = COALESCE(NULLIF($5::text, ''), assessment_result),
  reference_check_note = COALESCE(NULLIF($6::text, ''), reference_check_note),
  offer_approved_by_id = CASE WHEN $2::text = 'offer' THEN $7 ELSE offer_approved_by_id END,
  offer_accepted_at = CASE WHEN $2::text = 'accepted' THEN $8 ELSE offer_accepted_at END, updated_at = $8 WHERE id = $1`,
		a.ID, to, reason, c.Values.Text("interview_panel"), c.Values.Text("assessment_result"), c.Values.Text("reference_check_note"), c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: a.Name + " moved to " + strings.ToLower(stages.Label(to)) + ".", Redirect: hrforms.PipelinePath},
		c.Audit("hr.application_"+to, "application", a.ID, map[string]any{"reason": reason, "candidateId": a.Candidate})
}

// hire is recruitment_service.hire: the account made from the candidate's own
// details, their supervisor and their onboarding, all or none; the invitation
// goes once it stands.
func (s *Service) hire(c *desk.Call, a *application) (desk.Answer, error) {
	none := desk.Answer{}
	if a.Provisioned != nil {
		return none, desk.Refuse("This candidate has already been provisioned.")
	}
	role := c.Values.Text("role")
	if role == "" {
		role = a.Role
	}
	if !hiredAs().Has(role) {
		return none, desk.Refuse("Choose the platform role from the list.")
	}
	first, err := date(c.Values.Text("start_date"))
	if err != nil {
		return none, err
	}
	today := c.Today()
	switch {
	case first == nil:
		return none, desk.Refuse("Choose the first working day.")
	case first.Before(today.AddDate(0, 0, -onboardingDays)) || first.After(today.AddDate(1, 0, 0)):
		return none, desk.Refuse("The first working day is within the last %d days or the coming year.", onboardingDays)
	}
	user, invitation, err := s.Accounts.CreateInTx(c, c.Tx(), c.Person, accounts.NewAccount{Name: a.Name, Email: a.Email, Phone: text(a.Phone), Role: role,
		Country: a.Country, Department: a.Department})
	if err != nil {
		return none, said(err)
	}
	if supervisor := c.Values.Text("supervisor_staff_id"); supervisor != "" {
		if _, err := s.Teams.AssignSupervisorInTx(c, c.Tx(), c.Person, user, supervisor, c.Now); err != nil {
			return none, said(err)
		}
	}
	if _, err := c.Exec(`UPDATE hr_application SET provisioned_user_id = $2, provisioned_at = $3, stage = 'hired', updated_at = $3 WHERE id = $1`, a.ID, user, c.Now); err != nil {
		return none, err
	}
	var staff string
	if _, err := c.One(`SELECT id FROM staff_profile WHERE user_id = $1 AND deleted_at IS NULL`, []any{user}, &staff); err != nil {
		return none, err
	}
	plan, start := cuid.New(), *first
	due := start.AddDate(0, 0, onboardingDays)
	if _, err := c.Exec(`INSERT INTO hr_onboarding_plan (id, created_at, updated_at, staff_id, status, start_date, target_completion_date, probation_review_date, source_application_id)
VALUES ($1, $2, $2, $3, 'in_progress', $4, $5, $5, $6)`, plan, c.Now, staff, start, due, a.ID); err != nil {
		return none, err
	}
	for _, t := range firstTasks {
		if _, err := c.Exec(`INSERT INTO hr_onboarding_task (id, created_at, updated_at, plan_id, name, category, owner_role, due_date, is_completed)
VALUES ($1, $2, $2, $3, $4, $5, $6, $7, FALSE)`, cuid.New(), c.Now, plan, t.name, t.category, t.owner, start.AddDate(0, 0, t.days)); err != nil {
			return none, err
		}
	}
	if err := c.Audit("hr.onboarding_opened", onboardingKind, plan, map[string]any{"staffId": staff, "taskCount": len(firstTasks)}); err != nil {
		return none, err
	}
	c.AfterCommit(func(context.Context) {
		s.Accounts.StaffChanged()
		s.Accounts.NotifyCreated(c.Person, a.Name, a.Email, invitation)
	})
	return desk.Answer{Message: a.Name + " hired: their invitation is sent and onboarding has started.", Redirect: onboardingPage},
		c.Audit("hr.candidate_hired", "application", a.ID, map[string]any{"candidateId": a.Candidate, "vacancyId": a.Vacancy, "userId": user, "onboardingPlanId": plan})
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
