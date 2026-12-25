// Package pddesk saves Professional Development: the Staff Development Fund
// request form with its attachments, every signature it needs, the course's
// own steps through to HR's sign-off, and what CPD Learning sends and sets
// (apps.professional_development).
package pddesk

import (
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationjobs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/privatestore"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workflowmsg"
)

const (
	page     = "/my-professional-development"
	form     = page + "/request"
	learning = "/cpd-learning"

	admin      = "Admin"
	hr         = "HumanResources"
	director   = "CountryDirector"
	regional   = "RegionalVicePresident"
	accountant = "Accountant"

	namespace = "professional_development"
	kind      = "pd_request"
	category  = "professional_development"
)

// The request's states (PDStatus).
const (
	draft            = "draft"
	toSupervisor     = "submitted_to_supervisor"
	fromSupervisor   = "returned_by_supervisor"
	toHR             = "submitted_to_hr"
	fromHR           = "returned_by_hr"
	exception        = "pending_exception"
	toDirector       = "submitted_to_cd"
	rejected         = "rejected"
	cancelled        = "cancelled"
	pendingFunding   = "approved_pending_funding"
	unfunded         = "approved_unfunded"
	disbursed        = "disbursed"
	enrolPending     = "enrollment_pending"
	enrolled         = "enrollment_confirmed"
	inProgress       = "in_progress"
	ended            = "ended"
	markedComplete   = "marked_complete"
	certificateSent  = "certificate_uploaded"
	bambooConfirmed  = "bamboohr_confirmed"
	accountabilityIn = "accountability_submitted"
	awaitingSignOff  = "awaiting_hr_signoff"
	closed           = "completed_closed"
	deferred         = "deferred"
	withdrawn        = "withdrawn"
)

// Service makes the saves; Files is where private uploads are kept.
type Service struct{ Files privatestore.Store }

// Routes are the paths it saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: form, Gate: page, Drawer: s.drawer, Save: s.save},
		{Path: form + `/([^/]+)/action`, Gate: page, Save: s.act},
		{Path: form + `/([^/]+)/evidence`, Gate: page, Save: s.attach},
		{Path: form + `/([^/]+)/certificate`, Gate: page, Save: s.certificate},
		{Path: page + `/fund/([^/]+)/action`, Gate: page, Save: s.fund},
		{Path: learning + `/action`, Gate: learning, Drawer: learningDrawer, Save: s.learn},
		{Path: learning + `/return`, Gate: learning, Drawer: returnDrawer, Save: s.learn},
		{Path: learning + `/adjust-allocation`, Gate: learning, Roles: []string{hr, admin},
			Denied: "Only HR may adjust Professional Development allocations.", Drawer: allocationDrawer, Save: adjust},
	}
}

// request is one pd_request.
type request struct {
	ID, FY, Staff, Name, Position, Country, Supervisor, Purpose, Duration, Course, Category, Relevance string
	Start, End                                                                                         time.Time
	Total, Requested                                                                                   int64
	Funding, Currency, LocalCurrency                                                                   string
	Local                                                                                              *int64
	Recipient, Details                                                                                 *string
	Exception                                                                                          bool
	Status, SupervisorBy, SupervisorNote, HRBy, HRNote, CDBy, CDNote, Conflict, ConflictDetail         string
	SupervisorAt, HRAt, CDAt, MarkedAt, SignedAt, FinanceAt                                            *time.Time
	Independent, Bamboo                                                                                bool
	Accounted, Returned                                                                                *int64
	NetSuite, Variance, Skills, Reason, Institution, Owner                                             string
}

const requestColumns = `SELECT r.id, r.fy, r.staff_id, COALESCE(r.staff_name, ''), COALESCE(r.position, ''), COALESCE(r.country, ''),
  COALESCE(r.supervisor_name, ''), COALESCE(r.purpose, ''), COALESCE(r.duration, ''), r.course_name, COALESCE(r.course_category, ''),
  COALESCE(r.relevance_to_role, ''), r.start_date, r.end_date, r.total_cost_cents, r.requested_amount_cents, r.funding_type, r.currency,
  COALESCE(r.requested_local_currency, ''), r.requested_local_amount_cents, r.payment_recipient, r.payment_details, r.is_exception, r.status,
  COALESCE(r.supervisor_reviewed_by, ''), COALESCE(r.supervisor_note, ''), COALESCE(r.hr_reviewed_by, ''), COALESCE(r.hr_note, ''),
  COALESCE(r.cd_reviewed_by, ''), COALESCE(r.cd_note, ''), COALESCE(r.conflict_status, ''), COALESCE(r.conflict_detail, ''),
  r.supervisor_reviewed_at, r.hr_reviewed_at, r.cd_reviewed_at, r.marked_complete_at, r.signed_off_at, r.accountability_reviewed_at,
  r.hr_is_independent_reviewer, r.bamboohr_uploaded, r.accounted_amount, r.returned_amount, COALESCE(r.accountability_netsuite_id, ''),
  COALESCE(r.accountability_variance_note, ''), COALESCE(r.skills_gained, ''), COALESCE(r.deferred_withdrawn_reason, ''),
  COALESCE(r.institution, ''), COALESCE((SELECT sp.user_id FROM staff_profile sp WHERE sp.id = r.staff_id), '')
  FROM pd_request r WHERE r.id = $1`

// find reads a request; lock holds it for the save's decision.
func find(c *desk.Call, id string, lock bool) (request, error) {
	sql := requestColumns
	if lock {
		sql += " FOR UPDATE OF r"
	}
	list, err := desk.Rows[request](c, sql, id)
	if err != nil || len(list) == 0 {
		return request{}, errors.Join(err, notFound(err))
	}
	return list[0], nil
}

func notFound(err error) error {
	if err != nil {
		return nil
	}
	return desk.Refuse("Request not found.")
}

// put changes a request's columns: sets names them from $3 on.
func (r *request) put(c *desk.Call, sets string, args ...any) error {
	_, err := c.Exec(`UPDATE pd_request SET updated_at = $2, `+sets+` WHERE id = $1`, append([]any{r.ID, c.Now}, args...)...)
	return err
}

func (r *request) mine(c *desk.Call) bool {
	return c.Person.StaffProfileID != "" && r.Staff == c.Person.StaffProfileID
}

func (r *request) funded() bool {
	return r.Funding == "fully_funded" || r.Funding == "partially_funded"
}

// owned is _assert_owner.
func (r *request) owned(c *desk.Call) error {
	if r.Staff != c.Person.StaffProfileID {
		return desk.Refuse("You may only act on your own Professional Development record.")
	}
	return nil
}

// audit is _audit_decision.
func (r *request) audit(c *desk.Call, action, reason string, more map[string]any) error {
	payload := map[string]any{"requestId": r.ID, "staffId": r.Staff, "staffName": r.Name, "course": r.Course, "status": r.Status,
		"amountCents": r.Requested}
	for k, v := range more {
		payload[k] = v
	}
	return c.AuditRow(desk.Row{Action: action, Kind: "ProfessionalDevelopmentRequest", ID: r.ID, Reason: reason, Payload: payload})
}

// tell is _notify: best effort, never undoing the decision.
func (r *request) tell(c *desk.Call, event, title, body string, to ...string) {
	people := []string{}
	for _, id := range to {
		if id != "" {
			people = append(people, id)
		}
	}
	if len(people) > 0 {
		c.Tells(desk.Notice{Event: event, Category: category, Priority: "high", Title: title, Body: body, Kind: kind, ID: r.ID}, people...)
	}
}

const actionRequired = "pd_action_required"

// fromHRDesk is _message_from_hr: the employee's "Messages from HR".
func (r *request) fromHRDesk(c *desk.Call, subject, body string) {
	if r.Owner == "" {
		return
	}
	c.Message(workflowmsg.Message{ContextType: category, ContextID: r.ID, Label: workflowmsg.FallbackLabel(category, r.ID), Subject: subject,
		Body: body, Recipients: []string{r.Owner}, Category: category, Priority: "high", Sender: c.Person.UserID})
}

// ── Who decides ─────────────────────────────────────────────────────────────

// supervisors are acting_supervisor_ids: the person the reporting line
// names, and whoever covers for them now.
func supervisors(c *desk.Call, staff string) ([]string, error) {
	profile, user, err := notificationjobs.PDSupervisorOf(c, c.Q, staff)
	if err != nil || profile == "" {
		return nil, err
	}
	cover, err := desk.Column[string](c, `SELECT sp.user_id FROM temporary_coverage_assignment t JOIN staff_profile sp ON sp.id = t.covering_staff_id
 WHERE t.original_staff_id = $1 AND t.start_datetime <= $2 AND t.end_datetime >= $2 AND t.status = 'active' AND sp.user_id IS NOT NULL`, profile, c.Now)
	if user != "" {
		cover = append(cover, user)
	}
	return cover, err
}

// hrStage is _may_review_hr_stage: HR in the countries they oversee; for
// HR's own request, the leadership of the requester's country; Admin.
func (r *request) hrStage(c *desk.Call) (bool, error) {
	switch {
	case c.Is(admin):
		return r.Staff != c.Person.StaffProfileID, nil
	case c.Is(hr):
		if r.Country == "" {
			return false, nil
		}
		return hrregister.PeopleReachAllowsCountry(c, c.Q, c.Person, r.Country)
	case !c.Is(director, regional):
		return false, nil
	}
	var ok bool
	_, err := c.One(`SELECT EXISTS (SELECT 1 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1 AND u.active_role = $2)
  AND $3 <> '' AND EXISTS (SELECT 1 FROM staff_profile me WHERE me.id = $4 AND me.country = $3)`,
		[]any{r.Staff, hr, r.Country, c.Person.StaffProfileID}, &ok)
	return ok, err
}

func (r *request) byDirector(c *desk.Call) (bool, error) {
	var ok bool
	_, err := c.One(`SELECT EXISTS (SELECT 1 FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1
  AND (u.active_role = $2 OR u.roles @> ARRAY[$2::varchar]))`, []any{r.Staff, director}, &ok)
	return ok, err
}

// directorStage is _may_review_cd_stage.
func (r *request) directorStage(c *desk.Call) (bool, error) {
	if r.Staff == c.Person.StaffProfileID {
		return false, nil
	}
	if c.Is(admin) {
		return true, nil
	}
	own, err := r.byDirector(c)
	if err != nil {
		return false, err
	}
	if own {
		return c.Is(regional), nil
	}
	if !c.Is(director) {
		return false, nil
	}
	var ok bool
	_, err = c.One(`SELECT $1 <> '' AND EXISTS (SELECT 1 FROM staff_profile WHERE id = $2 AND country = $1)`, []any{r.Country, c.Person.StaffProfileID}, &ok)
	return ok, err
}

// reviews is whether this person decides the request's present step
// (can_review of the approval, the fund and the sign-off).
func (r *request) reviews(c *desk.Call) (bool, error) {
	if r.Staff == c.Person.StaffProfileID {
		return false, nil
	}
	switch r.Status {
	case toSupervisor:
		who, err := supervisors(c, r.Staff)
		return desk.Among(c.Person.UserID, who...), err
	case toHR, exception:
		return r.hrStage(c)
	case toDirector:
		return r.directorStage(c)
	case pendingFunding, accountabilityIn:
		return c.Is(accountant, admin), nil
	case awaitingSignOff:
		return c.Is(hr, director, regional, admin), nil
	}
	return false, nil
}

// pick is _pick_approver: the role's first active holder but the requester.
func pick(c *desk.Call, role, except string) (string, error) {
	var id string
	found, err := c.One(`SELECT id FROM "user" WHERE roles @> ARRAY[$1::varchar] AND status = 'active' AND deleted_at IS NULL AND id <> $2
 ORDER BY name LIMIT 1`, []any{role, except}, &id)
	if err != nil || found || role != hr {
		return id, err
	}
	for _, instead := range []string{director, regional} {
		if found, err = c.One(`SELECT id FROM "user" WHERE roles @> ARRAY[$1::varchar] AND status = 'active' AND id <> $2 ORDER BY id LIMIT 1`,
			[]any{instead, except}, &id); err != nil || found {
			return id, err
		}
	}
	return "", nil
}

// ── Files ───────────────────────────────────────────────────────────────────

// keep moves a sent file into the Professional Development store.
func (s *Service) keep(c *desk.Call, staged string) (evidence.Taken, error) {
	if staged == "" {
		return evidence.Taken{}, desk.Refuse("A file is required.")
	}
	file, err := evidence.Take(c, c.Tx(), staged, c.Person.UserID, c.Now)
	if err != nil {
		var gone *evidence.Refusal
		if errors.As(err, &gone) {
			return file, desk.Refuse("%s", gone.Message)
		}
		return file, err
	}
	return file, desk.KeepFile(c, s.Files, evidence.Namespace, namespace, file.Stored, file.MIME)
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func value(c *desk.Call, name string) string {
	if v, ok := c.Values[name]; ok {
		return strings.TrimSpace(v)
	}
	return strings.TrimSpace(c.Query.Get(name))
}

// remind closes the reminders a step answers (_close_pd_reminders).
func (r *request) remind(c *desk.Call, events ...string) {
	for _, e := range events {
		if err := c.Try(func() error { return c.Settle(e, kind, r.ID) }); err != nil {
			c.Logger().WarnContext(c, "a course reminder was not closed", slog.String("request", r.ID), slog.String("error", err.Error()))
		}
	}
}

var reminders = []string{"pd_course_starting", "pd_course_in_progress", "pd_completion_overdue"}
