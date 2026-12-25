package programmedesk

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrforms"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// ── Health and safety ───────────────────────────────────────────────────────

var (
	incidentStatuses = desk.Choices{{"reported", "Reported"}, {"investigating", "Investigating"}, {"action", "Corrective action in progress"}, {statusClosed, "Closed"}}
	// incidentFlow is _INCIDENT_FLOW.
	incidentFlow = map[string][]string{"reported": {"investigating", statusClosed}, "investigating": {"action", statusClosed}, "action": {statusClosed}}
)

type incident struct {
	ID, Category, Country, Place, Severity, Description, Immediate, Corrective, Status string
	On                                                                                 *time.Time
	Lost                                                                               int
	Person                                                                             *string
}

func incidentOf(c *desk.Call) (*incident, error) {
	where, args, err := inCountry(c, "i.country")
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[incident](c, `SELECT i.id, i.category, i.country, i.location, i.severity, i.description, i.immediate_action, i.corrective_action, i.status, i.incident_date, i.days_lost,
  (SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = i.affected_staff_id)
FROM hr_safety_incident i WHERE i.id = $1 AND `+where+lock(c, "i"), args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Incident not found.")
	}
	return &rows[0], nil
}

func (s *Service) incidentDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	i, err := incidentOf(c)
	if err != nil {
		return nil, err
	}
	what, status := choices(hrforms.IncidentCategories).Label(i.Category), incidentStatuses.Label(i.Status)
	facts := desk.Facts("What happened", what, "Date", iso(i.On), "Employee affected", text(i.Person), "Country", i.Country, "Where", i.Place,
		"Severity", choices(hrforms.Severities).Label(i.Severity), "Days lost", strconv.Itoa(i.Lost), "Description", i.Description,
		"Immediate action", i.Immediate, "Corrective action", i.Corrective, "Status", status)
	next := onward(incidentStatuses, incidentFlow[i.Status])
	switch {
	case len(next) == 0:
		return desk.Informs(what, i.Country+" · Closed", facts, desk.Note("This incident is closed.", "info")), nil
	case !manages(c):
		return desk.Informs(what, i.Country+" · "+status, facts, desk.Note("HR records what happens next.", "info")), nil
	}
	return desk.Form(what, i.Country+" · "+status, "Record", facts,
		desk.Select("to_status", "Move to", next[0][0], true, next.Options("")),
		desk.Field(&desk.F{Name: "corrective_action", Label: "Corrective action", Kind: "textarea", Help: "Required before an incident moves to action or closes."})), nil
}

// moveIncident is incident_advance with advance_incident.
func (s *Service) moveIncident(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	i, err := incidentOf(c)
	if err != nil {
		return none, err
	}
	to, corrective := c.Values.Text("to_status"), c.Values.Text("corrective_action")
	switch {
	case !manages(c):
		return none, desk.Refuse(hrOnly)
	case !slices.Contains(incidentFlow[i.Status], to):
		return none, desk.Refuse("The incident cannot move to that state.")
	case desk.Among(to, "action", statusClosed) && corrective == "" && i.Corrective == "":
		return none, desk.Refuse("Record the corrective action before closing or acting.")
	case !desk.Among(to, "action", statusClosed):
		corrective = ""
	}
	if _, err := c.Exec(`UPDATE hr_safety_incident SET status = $2::varchar, corrective_action = COALESCE(NULLIF($3::text, ''), corrective_action),
  closed_at = CASE WHEN $2::text = 'closed' THEN $4 ELSE closed_at END, updated_at = $4 WHERE id = $1`, i.ID, to, corrective, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Incident moved to " + strings.ToLower(incidentStatuses.Label(to)) + ".", Redirect: hrforms.SafetyPath},
		c.Audit("hr.safety_incident_"+to, "safety_incident", i.ID, map[string]any{})
}

// ── Employee relations ──────────────────────────────────────────────────────

const (
	caseKind          = "employee_relations_case"
	investigation     = "investigation"
	disciplinary      = "disciplinary"
	mostInvestigators = 200
)

var (
	caseStatuses = desk.Choices{{"submitted", "Submitted"}, {"triage", "Restricted triage"}, {investigation, "Investigation"}, {"findings", "Findings recorded"},
		{"action", "Action decided"}, {"appeal", "Under appeal"}, {"resolved", "Resolved"}, {statusClosed, "Closed"}}
	sanctions = desk.Choices{{"no_action", "No further action"}, {"counselling", "Counselling"}, {"verbal_warning", "Verbal warning"}, {"written_warning", "Written warning"},
		{"final_warning", "Final written warning"}, {"suspension", "Suspension"}, {"dismissal", "Dismissal"}}
	// caseFlow is _CASE_FLOW.
	caseFlow = map[string][]string{
		"submitted": {"triage", statusClosed}, "triage": {investigation, statusClosed}, investigation: {"findings"}, "findings": {"action"},
		"action": {"appeal", "resolved"}, "appeal": {"resolved"}, "resolved": {statusClosed},
	}
)

type relationsCase struct {
	ID, Type, Country, Severity, Status, Description       string
	Findings, Action, Appeal                               *string
	Sanction                                               string
	Opened, Hearing                                        *time.Time
	Subject, SubjectUser, Complainant, Owner, Investigator *string
}

// caseOf is _visible_case: HR's cases in reach, a confidential one only for
// whoever owns or investigates it; the Admin's, all.
func caseOf(c *desk.Call) (*relationsCase, error) {
	where, args, err := inCountry(c, "x.country")
	if err != nil {
		return nil, err
	}
	switch {
	case c.Is(rbac.Admin):
		where = "TRUE"
		args = args[:1]
	case !manages(c):
		return nil, desk.Refuse("Case not found.")
	default:
		args = append(args, c.Person.UserID)
		me := "$" + strconv.Itoa(len(args))
		where += " AND (NOT x.is_confidential OR x.case_owner_id = " + me + " OR x.investigator_id = " + me + ")"
	}
	rows, err := desk.Rows[relationsCase](c, `SELECT x.id, x.case_type, x.country, x.severity, x.status, x.description, x.findings, x.action_taken, x.appeal_note, x.sanction, x.opened_at, x.hearing_date,
  (SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = x.subject_staff_id), (SELECT sp.user_id FROM staff_profile sp WHERE sp.id = x.subject_staff_id),
  (SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = x.complainant_staff_id),
  (SELECT u.name FROM "user" u WHERE u.id = x.case_owner_id), (SELECT u.name FROM "user" u WHERE u.id = x.investigator_id)
FROM hr_relations_case x WHERE x.id = $1 AND `+where+lock(c, "x"), args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Case not found.")
	}
	return &rows[0], nil
}

// opened records that a restricted case was read (record_access).
func opened(c *desk.Call, id string) error {
	return c.Audit("hr.er_accessed", caseKind, id, map[string]any{"view": "case_detail"})
}

// investigators are _user_options: HR colleagues in reach.
func investigators(c *desk.Call) (desk.Choices, error) {
	where, args, _, err := hrregister.PeopleReachUsers(c, c.Q, c.Person, []any{[]string{humanResources, countryDirector, rbac.Admin}, mostInvestigators})
	if err != nil {
		return nil, err
	}
	return c.Pairs(`SELECT u.id, u.name FROM "user" u WHERE u.deleted_at IS NULL AND u.is_active AND u.roles && $1 AND `+where+` ORDER BY u.name, u.id LIMIT $2`, args...)
}

func (s *Service) caseDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	var x *relationsCase
	err := c.InTx(func() (err error) {
		if x, err = caseOf(c); err != nil {
			return err
		}
		return opened(c, x.ID)
	})
	if err != nil {
		return nil, err
	}
	kind, status := choices(hrforms.CaseTypes).Label(x.Type)+" case", caseStatuses.Label(x.Status)
	concerns, on := "No named individual", ""
	if x.Subject != nil {
		concerns = *x.Subject
	}
	if x.Opened != nil {
		on = x.Opened.UTC().Format(time.DateOnly)
	}
	items := []*desk.Item{desk.Facts("Case type", choices(hrforms.CaseTypes).Label(x.Type), "Concerns", concerns, "Complainant", text(x.Complainant), "Country", x.Country,
		"Severity", choices(hrforms.Severities).Label(x.Severity), "Status", status, "Case owner", text(x.Owner), "Investigator", text(x.Investigator), "Opened", on,
		"Hearing date", iso(x.Hearing), "Reported", x.Description, "Findings", text(x.Findings), "Action taken", text(x.Action),
		"Sanction", sanctions.Label(x.Sanction), "Appeal", text(x.Appeal))}
	next := onward(caseStatuses, caseFlow[x.Status])
	if len(next) == 0 {
		return desk.Informs(kind, x.Country+" · "+status, append(items, desk.Note("This case is closed. Its record is kept for the retention period.", "info"))...), nil
	}
	if x.SubjectUser != nil && *x.SubjectUser == c.Person.UserID {
		return desk.Informs(kind, x.Country+" · "+status, append(items, desk.Note("You cannot act on a case concerning yourself.", "info"))...), nil
	}
	items = append(items, desk.Select("to_status", "Move the case to", next[0][0], true, next.Options("")))
	if next.Has(investigation) {
		people, err := investigators(c)
		if err != nil {
			return nil, err
		}
		items = append(items, desk.Field(&desk.F{Name: "investigator_id", Label: "Investigator", Kind: "select", Options: people.Options("Name the investigator"),
			Help: "Required when an investigation starts."}))
	}
	most := int32(noteLength)
	items = append(items, desk.Field(&desk.F{Name: "note", Label: "Findings, action taken or appeal note", Kind: "textarea", MaxLength: &most,
		Help: "Required when recording findings or the action decided."}))
	if x.Type == disciplinary && next.Has("action") {
		items = append(items, desk.Select("sanction", "Sanction decided", "", false, sanctions.Options("Choose the sanction")))
	}
	return desk.Form(kind, x.Country+" · "+status, "Record next step", append(items, desk.Day("hearing_date", "Hearing or meeting date", "", false, ""))...), nil
}

// moveCase is er_advance with advance_case.
func (s *Service) moveCase(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	x, err := caseOf(c)
	if err != nil {
		return none, err
	}
	if err := opened(c, x.ID); err != nil {
		return none, err
	}
	hearing, err := date(c.Values.Text("hearing_date"))
	if err != nil {
		return none, err
	}
	to, note, investigator, sanction := c.Values.Text("to_status"), c.Values.Text("note"), "", ""
	var findings, action, appeal *string
	switch {
	case x.SubjectUser != nil && *x.SubjectUser == c.Person.UserID:
		return none, desk.Refuse("You cannot act on a case concerning yourself.")
	case !slices.Contains(caseFlow[x.Status], to):
		return none, desk.Refuse("A case at '%s' cannot move to that state.", caseStatuses.Label(x.Status))
	}
	switch to {
	case investigation:
		if investigator = c.Values.Text("investigator_id"); investigator == "" {
			return none, desk.Refuse("An investigator must be named.")
		}
		people, err := investigators(c)
		if err != nil {
			return none, err
		}
		if !people.Has(investigator) {
			return none, desk.Refuse("Choose the investigator from the list.")
		}
	case "findings":
		if note == "" {
			return none, desk.Refuse("Findings are required.")
		}
		findings = &note
	case "action":
		if note == "" {
			return none, desk.Refuse("The action taken must be recorded.")
		}
		action = &note
		if x.Type == disciplinary {
			if sanction = c.Values.Text("sanction"); !sanctions.Has(sanction) {
				return none, desk.Refuse("Record the sanction decided for this disciplinary matter.")
			}
		}
	case "appeal":
		appeal = &note
	}
	if _, err := c.Exec(`UPDATE hr_relations_case SET status = $2::varchar, investigator_id = COALESCE($3, investigator_id), findings = COALESCE($4, findings),
  action_taken = COALESCE($5, action_taken), appeal_note = COALESCE($6, appeal_note), sanction = COALESCE($7, sanction), hearing_date = COALESCE($8, hearing_date),
  closed_at = CASE WHEN $2::text = 'closed' THEN $9 ELSE closed_at END, updated_at = $9 WHERE id = $1`,
		x.ID, to, orNull(investigator), findings, action, appeal, orNull(sanction), hearing, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Case moved to " + strings.ToLower(caseStatuses.Label(to)) + ".", Redirect: hrforms.CasesPath},
		c.Audit("hr.er_case_"+to, caseKind, x.ID, map[string]any{"caseType": x.Type, "status": to, "severity": x.Severity})
}

// openConductCase is open_case as an escalated recovery plan opens one:
// confidential, owned by whoever escalates.
func openConductCase(c *desk.Call, staff, country, reason string) (string, error) {
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO hr_relations_case (id, created_at, updated_at, case_type, severity, status, description, is_confidential, case_owner_id, raised_by_id, country, opened_at, subject_staff_id, sanction)
VALUES ($1, $2, $2, 'conduct', 'high', 'submitted', $3, TRUE, $4, $4, $5, $2, $6, '')`, id, c.Now, "Escalated from a formal performance improvement plan. "+reason, c.Person.UserID, country, staff); err != nil {
		return "", err
	}
	return id, c.Audit("hr.er_case_opened", caseKind, id, map[string]any{"caseType": "conduct", "status": "submitted", "severity": "high", "hasSubject": true})
}

// ── Pulse surveys ───────────────────────────────────────────────────────────

// fewest is PULSE_MIN_RESPONSES: under it no result is shown, so no one's
// answer can be inferred.
const fewest = 5

// statements are PULSE_QUESTIONS' keys, in the order of their words.
var statements = []string{"purpose", "support", "workload", "recognition", "growth"}

type survey struct {
	ID, Title, Status string
	Countries         []string
	Opens, Closes     time.Time
	Answers           []map[string]float64
}

func surveyOf(c *desk.Call) (*survey, error) {
	rows, err := desk.Rows[survey](c, `SELECT s.id, s.title, s.status, s.countries, s.opens_on, s.closes_on,
  COALESCE((SELECT jsonb_agg(r.scores) FROM hr_pulse_response r WHERE r.survey_id = s.id), '[]'::jsonb) FROM hr_pulse_survey s WHERE s.id = $1`+lock(c, "s"), c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Survey not found.")
	}
	for _, country := range rows[0].Countries {
		if ok, err := hrregister.PeopleReachAllowsCountry(c, c.Q, c.Person, country); err != nil {
			return nil, err
		} else if !ok {
			return nil, desk.Refuse("Survey not found.")
		}
	}
	return &rows[0], nil
}

func oneDecimal(v float64) float64 {
	n, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', 1, 64), 64)
	return n
}

// results is survey_results as the drawer words it.
func (v *survey) results() []string {
	if len(v.Answers) < fewest {
		return []string{"Results", "Shown once " + strconv.Itoa(fewest) + " people have answered, so no one's answer can be inferred."}
	}
	rows, total, scored := []string{}, 0.0, 0
	for i, key := range statements {
		sum, n, agree := 0.0, 0, 0
		for _, a := range v.Answers {
			if a[key] > 0 {
				sum, n = sum+a[key], n+1
				if a[key] >= 4 {
					agree++
				}
			}
		}
		if n == 0 {
			rows = append(rows, hrforms.PulseQuestions[i], "No answer yet")
			continue
		}
		average := oneDecimal(sum / float64(n))
		total, scored = total+average, scored+1
		rows = append(rows, hrforms.PulseQuestions[i], strconv.FormatFloat(average, 'f', 1, 64)+" of 5 · "+strconv.Itoa(int(math.RoundToEven(float64(agree*100)/float64(n))))+"% agree")
	}
	if scored == 0 {
		return rows
	}
	return append([]string{"Overall", strconv.FormatFloat(oneDecimal(total/float64(scored)), 'f', 1, 64) + " of 5"}, rows...)
}

func (s *Service) surveyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	v, err := surveyOf(c)
	if err != nil {
		return nil, err
	}
	const day = "02 Jan 2006"
	facts := desk.Facts(append([]string{"Countries", strings.Join(v.Countries, ", "), "Open", v.Opens.Format(day) + " to " + v.Closes.Format(day), "Responses", strconv.Itoa(len(v.Answers))}, v.results()...)...)
	switch {
	case v.Status != "open":
		return desk.Informs(v.Title, "Closed", facts, desk.Note("This survey is closed.", "info")), nil
	case !manages(c):
		return desk.Informs(v.Title, "Open", facts), nil
	}
	return desk.Form(v.Title, "Open", "Close the survey", facts), nil
}

// closeSurvey is pulse_close with close_pulse_survey.
func (s *Service) closeSurvey(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	v, err := surveyOf(c)
	if err != nil {
		return none, err
	}
	switch {
	case !manages(c):
		return none, desk.Refuse(hrOnly)
	case v.Status != "open":
		return none, desk.Refuse("This survey is closed.")
	}
	if _, err := c.Exec(`UPDATE hr_pulse_survey SET status = 'closed', updated_at = $2 WHERE id = $1`, v.ID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: v.Title + " closed.", Redirect: hrforms.PulsePath}, c.Audit("hr.pulse_survey_closed", "pulse_survey", v.ID, map[string]any{})
}
