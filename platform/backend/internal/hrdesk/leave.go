package hrdesk

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/calendarpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/leaveapprovals"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationjobs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targetdesk"
)

// Leave (apps.hr.leave_services): asking for it, the cover's answer, and the
// reporting line's decision.

const (
	leavePage     = "/personal-time-off"
	approvalsPage = leaveapprovals.Path
	coveragePage  = "/leave/coverage"

	leaveKind       = "Leave"
	attachments     = "leave_attachments"
	awaitingCover   = "Awaiting Acceptance"
	noCoverNeeded   = "Not Required"
	coverDeclined   = "Declined"
	hoursPerDay     = 8
	noLeave         = "Leave request not found."
	notTheirs       = "You are not authorized to modify this leave request."
	countryDirector = "CountryDirector"
)

func leaveRoutes(s *Service) []desk.Route {
	return []desk.Route{
		{Path: leavePage + "/request", Gate: leavePage, Drawer: s.requestDrawer, Save: s.request},
		{Path: leavePage + "/([^/]+)/cancel", Gate: leavePage, Drawer: s.cancelDrawer, Save: s.cancel},
		{Path: coveragePage + "/([^/]+)/(accept|decline)", Gate: leavePage, Drawer: s.coverDrawer, Save: s.answerCover},
		{Path: approvalsPage + "/([^/]+)/(approve|reject|return|reassign|escalate)", Gate: approvalsPage, Drawer: s.decisionDrawer, Save: s.decide},
		{Path: coveragePage + "/([^/]+)/revoke", Gate: coveragePage, Drawer: s.revokeDrawer, Save: s.revoke},
	}
}

// leave is a leave row with the people around it.
type leave struct {
	ID, Staff, User, Name, Role                      string
	Kind, Start, End, Status, CoverState, CoverNotes string
	Cover, CoverUser, CoverName                      string
	Supervisor                                       string
	Days                                             int
}

func (l *leave) spokenKind() string { return strings.ReplaceAll(l.Kind, "_", " ") }

func leaveOf(c *desk.Call, id string, lock bool) (*leave, error) {
	sql := `SELECT l.id, l.staff_id, sp.user_id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), l.type, l.start_date, l.end_date, l.status, l.coverage_status,
  COALESCE(l.coverage_notes, ''), COALESCE(l.covering_staff_id, ''), COALESCE(cs.user_id, ''), COALESCE(cu.name, ''),
  COALESCE((SELECT b.user_id FROM staff_supervisor_assignment a JOIN staff_profile b ON b.id = a.supervisor_id WHERE a.supervisee_id = l.staff_id ORDER BY a.id LIMIT 1), ''), l.days
 FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id JOIN "user" u ON u.id = sp.user_id
 LEFT JOIN staff_profile cs ON cs.id = l.covering_staff_id LEFT JOIN "user" cu ON cu.id = cs.user_id WHERE l.id = $1`
	if lock {
		sql += " FOR UPDATE OF l"
	}
	rows, err := desk.Rows[leave](c, sql, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse(noLeave)
	}
	return &rows[0], nil
}

func (l *leave) audit(c *desk.Call, action, reason string) error {
	return c.AuditRow(desk.Row{Action: action, Kind: leaveKind, ID: l.ID, Reason: reason, Payload: map[string]any{
		"staffId": l.Staff, "staffName": l.Name, "type": l.Kind, "startDate": l.Start, "endDate": l.End, "days": l.Days, "status": l.Status}})
}

func (l *leave) tell(c *desk.Call, event, priority, title, body string, to ...string) error {
	return c.Trigger(desk.Notice{Event: event, Category: "leave", Priority: priority, Title: title, Body: body, Kind: leaveKind, ID: l.ID}, to...)
}

// ── Policies and balances ───────────────────────────────────────────────────

func policies(c *desk.Call) ([]leaveapprovals.Policy, error) {
	rows, err := desk.Rows[leaveapprovals.Policy](c, `SELECT leave_type, label, annual_entitlement, requires_attachment, approver_role, weekends_count, public_holidays_count
 FROM leave_type_policy ORDER BY label`)
	if err == nil && len(rows) == 0 {
		rows = leaveapprovals.DefaultPolicies()
	}
	return rows, err
}

// seedPolicies files the starting leave types on a platform with none.
func seedPolicies(c *desk.Call) error {
	var some bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM leave_type_policy)`, nil, &some); err != nil || some {
		return err
	}
	for _, p := range leaveapprovals.DefaultPolicies() {
		if _, err := c.Exec(`INSERT INTO leave_type_policy (id, created_at, updated_at, leave_type, label, annual_entitlement, requires_attachment, approver_role, weekends_count, public_holidays_count)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (leave_type) DO NOTHING`,
			cuid.New(), c.Now, p.Kind, p.Label, p.Entitlement, p.NeedsDocument, p.Approver, p.CountsWeekends, p.CountsHolidays); err != nil {
			return err
		}
	}
	return nil
}

// openBalances gives a person the year's balance of every leave type.
func openBalances(c *desk.Call, staff string, year int) error {
	if err := seedPolicies(c); err != nil {
		return err
	}
	kinds, err := policies(c)
	if err != nil {
		return err
	}
	for _, p := range kinds {
		if _, err := c.Exec(`INSERT INTO leave_balance (id, created_at, updated_at, staff_id, leave_type, year, entitlement, remaining, used, pending, approved, expired)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $6, 0, 0, 0, 0) ON CONFLICT (staff_id, leave_type, year) DO NOTHING`,
			cuid.New(), c.Now, staff, p.Kind, year, p.Entitlement); err != nil {
			return err
		}
	}
	return nil
}

// recount is recalculate_balances: the year's balances from its leave.
func recount(c *desk.Call, staff string, year int) error {
	var some bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM leave_balance WHERE staff_id = $1 AND year = $2)`, []any{staff, year}, &some); err != nil {
		return err
	}
	if !some {
		if err := openBalances(c, staff, year); err != nil {
			return err
		}
	}
	_, err := c.Exec(`UPDATE leave_balance b SET approved = t.approved, used = t.approved, pending = t.pending, remaining = b.entitlement - t.approved - t.pending
 FROM (SELECT x.id, COALESCE(SUM(COALESCE(l.days_charged, l.days)) FILTER (WHERE l.status = 'approved'), 0)::int AS approved,
   COALESCE(SUM(COALESCE(l.days_charged, l.days)) FILTER (WHERE l.status = 'pending'), 0)::int AS pending
  FROM leave_balance x LEFT JOIN leave l ON l.staff_id = x.staff_id AND l.type = x.leave_type AND l.start_date LIKE $3 WHERE x.staff_id = $1 AND x.year = $2 GROUP BY x.id) t
 WHERE b.id = t.id`, staff, year, strconv.Itoa(year)+"%")
	return err
}

func (l *leave) recount(c *desk.Call) error {
	year, err := strconv.Atoi(l.Start[:min(4, len(l.Start))])
	if err != nil {
		return fmt.Errorf("hrdesk: leave %s has an unreadable start: %w", l.ID, err)
	}
	return recount(c, l.Staff, year)
}

// charged counts the days a leave takes from its balance.
func charged(c *desk.Call, p leaveapprovals.Policy, start, end time.Time) (int, error) {
	holidays := map[string]bool{}
	if !p.CountsHolidays {
		days, err := calendarpage.PublicHolidayDays(c, c.Q, start, end)
		if err != nil {
			return 0, err
		}
		for d := range days {
			holidays[d] = true
		}
	}
	n := 0
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		weekend := d.Weekday() == time.Saturday || d.Weekday() == time.Sunday
		if (p.CountsWeekends || !weekend) && !holidays[d.Format(time.DateOnly)] {
			n++
		}
	}
	return n, nil
}

// ── Asking for leave ────────────────────────────────────────────────────────

const noProfile = "Your account has no staff profile yet, so leave cannot be recorded. Ask Human Resources to add one."

func (s *Service) requestDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if c.Person.StaffProfileID == "" {
		return nil, desk.Refuse(noProfile)
	}
	kinds, err := policies(c)
	if err != nil {
		return nil, err
	}
	held, err := c.Pairs(`SELECT leave_type, remaining::text FROM leave_balance WHERE staff_id = $1 AND year = $2`, c.Person.StaffProfileID, c.Today().Year())
	if err != nil {
		return nil, err
	}
	options, documents := desk.Choices{}, []string{}
	for _, p := range kinds {
		label := fmt.Sprintf("%s (%d days/yr)", p.Label, p.Entitlement)
		if held.Has(p.Kind) {
			label = fmt.Sprintf("%s (%s of %d days left this year)", p.Label, held.Label(p.Kind), p.Entitlement)
		}
		options = append(options, [2]string{p.Kind, label})
		if p.NeedsDocument {
			documents = append(documents, p.Label)
		}
	}
	tomorrow := c.Today().AddDate(0, 0, 1).Format(time.DateOnly)
	people, err := leaveapprovals.Cover(c, c.Q, c.Person.StaffProfileID, c.Person.ActiveRole, tomorrow, tomorrow)
	if err != nil {
		return nil, err
	}
	help := "PDF, JPG or PNG."
	if len(documents) > 0 {
		help = "PDF, JPG or PNG. Needed for " + strings.Join(documents, " and ") + "."
	}
	return desk.Form("Request leave", "Only working days are charged: weekends and public holidays are skipped unless the leave type counts them.", "Submit request",
		desk.Select("type", "Leave category", options[0][0], true, options.Options("")),
		desk.Day("start_date", "Start date", "", true, ""), desk.Day("end_date", "End date", "", true, ""),
		desk.Select("covering_staff", "Temporary coverage person", "", len(people) > 0, desk.Choices(people).Options("Choose an eligible team member")),
		desk.Area("coverage_notes", "Handover and coverage notes", "", true, 4000, "What the person covering needs to know"),
		desk.Area("urgent_activities", "Urgent activities during leave (optional)", "", false, 4000, ""),
		desk.Input("text", "emergency_contact", "Emergency contact", "", true),
		desk.Field(&desk.F{Kind: "file", Name: "attachment", Label: "Supporting attachment", Help: help, FilePurpose: "document"}),
		desk.Area("reason", "Comments for the reviewer (optional)", "", false, 4000, "")), nil
}

func (s *Service) request(c *desk.Call) (desk.Answer, error) {
	none, staff := desk.Answer{}, c.Person.StaffProfileID
	if staff == "" {
		return none, desk.Refuse(noProfile)
	}
	if err := seedPolicies(c); err != nil {
		return none, err
	}
	kinds, err := policies(c)
	if err != nil {
		return none, err
	}
	kind := c.Values.Text("type")
	at := slices.IndexFunc(kinds, func(p leaveapprovals.Policy) bool { return p.Kind == kind })
	if at < 0 {
		names := []string{}
		for _, p := range kinds {
			names = append(names, p.Label)
		}
		return none, desk.Refuse("'%s' is not a leave type HR has defined. Available: %s.", kind, strings.Join(names, ", "))
	}
	p, sent := kinds[at], c.Values.Text("attachment")
	if p.NeedsDocument && sent == "" {
		return none, desk.Refuse("%s requires a supporting attachment to be submitted.", p.Label)
	}
	start, ok := desk.ISODay(c.Values.Text("start_date"))
	end, ok2 := desk.ISODay(c.Values.Text("end_date"))
	switch {
	case !ok || !ok2:
		return none, desk.Refuse("Invalid date format. Expected YYYY-MM-DD.")
	case end.Before(start):
		return none, desk.Refuse("End date cannot be before start date.")
	case end.After(start.AddDate(1, 0, 0)):
		return none, desk.Refuse("One request can cover a year at most.")
	}
	days, err := charged(c, p, start, end)
	if err != nil {
		return none, err
	}
	// Two requests sent at once are read one after the other.
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('leave:' || $1, 0))`, staff); err != nil {
		return none, err
	}
	left := func() (n int, found bool, err error) {
		found, err = c.One(`SELECT remaining FROM leave_balance WHERE staff_id = $1 AND leave_type = $2 AND year = $3`, []any{staff, p.Kind, start.Year()}, &n)
		return n, found, err
	}
	remaining, found, err := left()
	if err == nil && !found {
		if err = openBalances(c, staff, start.Year()); err == nil {
			remaining, _, err = left()
		}
	}
	if err != nil {
		return none, err
	}
	if remaining < days {
		return none, desk.Refuse("Insufficient balance for %s. Required: %d working days, Remaining: %d days.", p.Label, days, remaining)
	}
	first, last := start.Format(time.DateOnly), end.Format(time.DateOnly)
	var status, from, to string
	if found, err := c.One(`SELECT status, start_date, end_date FROM leave WHERE staff_id = $1 AND status NOT IN ('rejected', 'returned', 'cancelled')
 AND start_date <= $2 AND end_date >= $3 ORDER BY id LIMIT 1`, []any{staff, last, first}, &status, &from, &to); err != nil {
		return none, err
	} else if found {
		return none, desk.Refuse("You already have %s leave from %s to %s. Cancel or amend it before requesting these dates.", status, from, to)
	}
	cover, state := c.Values.Text("covering_staff"), noCoverNeeded
	if cover != "" {
		if _, err := mayCover(c, staff, c.Person.ActiveRole, first, last, cover); err != nil {
			return none, err
		}
		state = awaitingCover
	}
	stored := ""
	if sent != "" {
		file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
		var gone *evidence.Refusal
		if errors.As(err, &gone) {
			return none, desk.Refuse("%s", gone.Message)
		}
		if err != nil {
			return none, err
		}
		if err := desk.KeepFile(c, s.Files, evidence.Namespace, attachments, file.Stored, file.MIME); err != nil {
			return none, err
		}
		stored = attachments + "/" + file.Stored
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO leave (id, created_at, updated_at, staff_id, type, start_date, end_date, days, days_charged, hours_covered, status, coverage_status,
  reason, covering_staff_id, coverage_notes, emergency_contact, handover_notes, urgent_activities, attachment)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', $10, $11, NULLIF($12, ''), $13, $14, NULLIF($15, ''), $16, $17)`,
		id, c.Now, staff, p.Kind, first, last, int(end.Sub(start).Hours()/24)+1, days, days*hoursPerDay, state, c.Values.Text("reason"), cover,
		c.Values.Text("coverage_notes"), c.Values.Text("emergency_contact"), c.Values.Text("handover_notes"), c.Values.Text("urgent_activities"), stored); err != nil {
		return none, err
	}
	if err := recount(c, staff, start.Year()); err != nil {
		return none, err
	}
	l, err := leaveOf(c, id, false)
	if err != nil {
		return none, err
	}
	deciders, err := l.deciders(c)
	if err != nil {
		return none, err
	}
	if err := l.tell(c, "leave_requested", "high", "Leave Request Needs Approval", fmt.Sprintf(
		"%s has requested %s from %s to %s (%d working days). Please review and approve or reject this request.", l.Name, l.spokenKind(), first, last, days), deciders...); err != nil {
		return none, err
	}
	if err := l.propose(c); err != nil {
		return none, err
	}
	said := fmt.Sprintf("Leave request for %d working days submitted successfully.", days)
	clashes, err := leaveapprovals.Conflicts(c, c.Q, staff, first, last, cover)
	if err != nil {
		return none, err
	}
	if clashes > 0 {
		warned := fmt.Sprintf("%d scheduling conflicts detected for your requested leave period. Please reschedule them.", clashes)
		if err := l.tell(c, "conflict_detected", "normal", "Schedule Conflict Detected", warned, c.Person.UserID); err != nil {
			return none, err
		}
		said += " " + warned
	}
	return desk.Answer{Message: said, Redirect: leavePage}, nil
}

// propose asks the person named as cover to accept or decline.
func (l *leave) propose(c *desk.Call) error {
	if l.Cover == "" {
		return nil
	}
	return l.tell(c, "leave_coverage_proposed", "normal", "Leave Coverage Assignment Proposed", fmt.Sprintf(
		"You have been proposed by %s to cover their role during their leave from %s to %s. Please accept or decline the request.", l.Name, l.Start, l.End), l.Cover)
}

// cancellable is the reader's own request, still waiting for a decision.
func cancellable(c *desk.Call, lock bool) (*leave, error) {
	l, err := leaveOf(c, c.Args[0], lock)
	if err != nil {
		return nil, err
	}
	if l.User != c.Person.UserID {
		return nil, desk.Refuse("Only the person who asked for this leave can cancel the request.")
	}
	return l, l.open()
}

func (s *Service) cancelDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := cancellable(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Confirm("Cancel this leave request", l.spokenKind()+", "+l.Start+" to "+l.End,
		"Nobody decides it any more, and the days go back to your balance. You can ask for the same dates again.", "Cancel request")(c)
}

func (s *Service) cancel(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	l, err := cancellable(c, true)
	if err != nil {
		return none, err
	}
	l.Status = "cancelled"
	if _, err := c.Exec(`UPDATE leave SET status = $2, coverage_status = 'Cancelled', updated_at = $3 WHERE id = $1`, l.ID, l.Status, c.Now); err != nil {
		return none, err
	}
	if err := l.recount(c); err != nil {
		return none, err
	}
	if err := l.audit(c, "leave.cancelled", ""); err != nil {
		return none, err
	}
	for _, event := range []string{"leave_requested", "leave_coverage_proposed", "leave_escalated_to_hr"} {
		if err := c.Settle(event, leaveKind, l.ID); err != nil {
			return none, err
		}
	}
	return desk.Answer{Message: "Leave request cancelled.", Redirect: leavePage}, nil
}

// deciders are told of a new request: the supervisor, Human Resources and,
// for a Program Lead's, their country's Directors.
func (l *leave) deciders(c *desk.Call) ([]string, error) {
	out := []string{}
	if l.Supervisor != "" {
		out = append(out, l.Supervisor)
	}
	people, err := c.RoleRecipients(humanResources, "", "")
	if err != nil {
		return nil, err
	}
	out = append(out, people...)
	if l.Role == rbac.ProgramLead {
		directors, err := desk.Column[string](c, `SELECT u.id FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id
 WHERE u.active_role = $1 AND u.deleted_at IS NULL AND COALESCE(sp.country, '') IN ('', COALESCE((SELECT NULLIF(country, '') FROM staff_profile WHERE id = $2), COALESCE(sp.country, '')))
 ORDER BY u.created_at DESC`, countryDirector, l.Staff)
		if err != nil {
			return nil, err
		}
		out = append(out, directors...)
	}
	return out, nil
}

// mayCover checks the person named can stand in on those dates.
func mayCover(c *desk.Call, staff, role, start, end, cover string) (string, error) {
	people, err := leaveapprovals.Cover(c, c.Q, staff, role, start, end)
	if err != nil {
		return "", err
	}
	if !desk.Choices(people).Has(cover) {
		return "", desk.Refuse("That person cannot cover those dates. Choose someone else.")
	}
	var name string
	_, err = c.One(`SELECT COALESCE(u.name, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1`, []any{cover}, &name)
	return name, err
}

// ── The cover's answer ──────────────────────────────────────────────────────

func (s *Service) coverDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	l, err := leaveOf(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	when := l.Name + ", " + l.Start + " to " + l.End
	if c.Args[1] == "accept" {
		return desk.Confirm("Accept this coverage", when, "Once the leave is approved, their work is yours to follow up for those dates.", "Accept")(c)
	}
	return desk.Confirm("Decline this coverage", when, "The leave cannot be approved until someone else is named, or the cover is cleared.", "Decline")(c)
}

func (s *Service) answerCover(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	l, err := leaveOf(c, c.Args[0], true)
	if err != nil {
		return none, err
	}
	if l.Cover == "" || l.Cover != c.Person.StaffProfileID {
		return none, desk.Refuse("You are not the designated covering employee for this leave request.")
	}
	accepted := c.Args[1] == "accept"
	state, action, reason := "Accepted", "leave.coverage_accepted", ""
	priority, title := "normal", "Leave Coverage Accepted"
	body := fmt.Sprintf("%s accepted covering for %s from %s to %s.", l.CoverName, l.Name, l.Start, l.End)
	said := "You have accepted the coverage assignment. The supervisor is notified."
	if !accepted {
		state, action, reason = coverDeclined, "leave.coverage_declined", "Declined by the designated cover"
		priority, title = "high", "Leave Coverage Declined"
		body = fmt.Sprintf("%s declined to cover for %s from %s to %s. Assign a different covering employee, or clear the cover, before approving this request.",
			l.CoverName, l.Name, l.Start, l.End)
		said = "You have declined the coverage assignment. The request has been updated."
	}
	if _, err := c.Exec(`UPDATE leave SET coverage_status = $2, updated_at = $3 WHERE id = $1`, l.ID, state, c.Now); err != nil {
		return none, err
	}
	if !accepted {
		if err := l.endCover(c); err != nil {
			return none, err
		}
	}
	if err := l.audit(c, action, reason); err != nil {
		return none, err
	}
	if err := c.Settle("leave_coverage_proposed", leaveKind, l.ID); err != nil {
		return none, err
	}
	if l.Supervisor != "" {
		if err := l.tell(c, "leave_coverage_decided", priority, title, body, l.Supervisor); err != nil {
			return none, err
		}
	}
	return desk.Answer{Message: said, Redirect: leavePage}, nil
}

// endCover revokes the access a leave's cover holds.
func (l *leave) endCover(c *desk.Call) error {
	_, err := c.Exec(`UPDATE temporary_coverage_assignment SET status = 'revoked', revoked_at = $2, revoked_by_user_id = $3, updated_at = $2
 WHERE leave_request_id = $1 AND status = 'active'`, l.ID, c.Now, c.Person.UserID)
	return err
}

// startCover gives the cover the person's work for the leave's working hours.
func (l *leave) startCover(c *desk.Call, cover string) (string, error) {
	start, ok := desk.ISODay(l.Start)
	end, ok2 := desk.ISODay(l.End)
	if !ok || !ok2 {
		return "", fmt.Errorf("hrdesk: leave %s has unreadable dates", l.ID)
	}
	at := func(d time.Time, hour int) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, c.Zone)
	}
	id := cuid.New()
	_, err := c.Exec(`INSERT INTO temporary_coverage_assignment (id, created_at, updated_at, leave_request_id, original_staff_id, covering_staff_id, start_datetime, end_datetime,
  scope, status, created_by_user_id) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, 'operational_work', 'active', $8)`,
		id, c.Now, l.ID, l.Staff, cover, at(start, 8), at(end, 17), c.Person.UserID)
	return id, err
}

// ── Deciding ────────────────────────────────────────────────────────────────

// theirs refuses a reader who does not decide this leave.
func theirs(c *desk.Call, id, step string) error {
	may, found, err := leaveapprovals.MayDecide(c, c.Q, c.Person, c.Now, id)
	switch {
	case err != nil:
		return err
	case !found:
		return desk.Refuse(noLeave)
	case may:
		return nil
	case step == "approve" && c.Is(rbac.ProgramLead) && !c.Person.InActingAppointment:
		return desk.Refuse("You can only approve leave for your own team members.")
	case desk.Among(step, "approve", "reject", "return"):
		return desk.Refuse("You are not authorized to %s this leave request.", step)
	}
	return desk.Refuse(notTheirs)
}

func (l *leave) open() error {
	if l.Status != "pending" && l.Status != "hr_review" {
		return desk.Refuse("This leave request is already %s.", l.Status)
	}
	return nil
}

func (s *Service) decisionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	id, step := c.Args[0], c.Args[1]
	if err := theirs(c, id, step); err != nil {
		return nil, err
	}
	l, err := leaveOf(c, id, false)
	if err != nil {
		return nil, err
	}
	when := l.Name + ", " + l.spokenKind() + ", " + l.Start + " to " + l.End
	if step == "reassign" {
		people, err := leaveapprovals.Cover(c, c.Q, l.Staff, l.Role, l.Start, l.End)
		if err != nil {
			return nil, err
		}
		now := ""
		if desk.Choices(people).Has(l.Cover) {
			now = l.Cover
		}
		return desk.Form("Reassign coverage", when, "Save assignment",
			desk.Select("covering_staff", "Coverage candidate", now, false, desk.Choices(people).Options("No coverage / Clear coverage"))), nil
	}
	if step != "escalate" || l.Status != "pending" {
		if err := l.open(); err != nil {
			return nil, err
		}
	}
	switch step {
	case "approve":
		text := "Their balance is charged and Human Resources is told."
		if l.Cover != "" {
			text = l.CoverName + " takes over their work for those dates. Their balance is charged and Human Resources is told."
		}
		return desk.Confirm("Approve this leave", when, text, "Approve leave")(c)
	case "escalate":
		return desk.Confirm("Escalate to HR", when, "Human Resources decides it instead of you.", "Escalate to HR")(c)
	case "return":
		return desk.Form("Return for clarification", when, "Send back",
			desk.Area("reason", "Feedback / reason", "", true, 2000, "Describe what handover details or dates are required...")), nil
	}
	return desk.Form("Reject leave request", when, "Reject request",
		desk.Area("reason", "Rejection reason", "", true, 2000, "Describe conflict reasons, capacity shortages, etc...")), nil
}

func (s *Service) decide(c *desk.Call) (desk.Answer, error) {
	none, id, step := desk.Answer{}, c.Args[0], c.Args[1]
	reason := c.Values.Text("reason")
	if step == "return" && reason == "" {
		return none, desk.Refuse("Feedback reason is required to return a request.")
	}
	if err := theirs(c, id, step); err != nil {
		return none, err
	}
	l, err := leaveOf(c, id, true)
	if err != nil {
		return none, err
	}
	switch step {
	case "reassign":
		return l.reassign(c)
	case "escalate":
		return l.escalate(c)
	}
	if err := l.open(); err != nil {
		return none, err
	}
	if step == "approve" {
		return l.approve(c)
	}
	return l.turnDown(c, step, reason)
}

func (l *leave) approve(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	if l.Cover != "" && l.CoverState == coverDeclined {
		return none, desk.Refuse("%s declined to cover this leave. Assign a different covering employee, or clear the cover, before approving.", l.CoverName)
	}
	l.Status, l.CoverState = "approved", noCoverNeeded
	if l.Cover != "" {
		l.CoverState = "Approved"
	}
	if _, err := c.Exec(`UPDATE leave SET status = $2, coverage_status = $3, reviewed_by_user_id = $4, reviewed_at = $5, updated_at = $5 WHERE id = $1`,
		l.ID, l.Status, l.CoverState, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if err := l.recount(c); err != nil {
		return none, err
	}
	name := "None"
	to := []string{}
	if l.Cover != "" {
		name, to = l.CoverName, append(to, l.CoverUser)
		if err := l.endCover(c); err != nil {
			return none, err
		}
		held, err := l.startCover(c, l.Cover)
		if err != nil {
			return none, err
		}
		if err := c.Audit("hr.coverage_granted", "temporary_coverage_assignment", held, map[string]any{
			"originalStaffId": l.Staff, "coveringStaffId": l.Cover, "leaveId": l.ID}); err != nil {
			return none, err
		}
	}
	if err := l.audit(c, "leave.approved", ""); err != nil {
		return none, err
	}
	if err := c.Settle("leave_requested", leaveKind, l.ID); err != nil {
		return none, err
	}
	if l.Supervisor != "" {
		to = append(to, l.Supervisor)
	}
	people, err := c.RoleRecipients(humanResources, "", "")
	if err != nil {
		return none, err
	}
	if err := l.tell(c, "leave_approved", "normal", "Leave Coverage Activated", fmt.Sprintf(
		"%s will be on Personal Time Off from %s to %s. %s will cover their dashboard, planning, My Plan, and cluster follow-up during this period.",
		l.Name, l.Start, l.End, name), append(to, people...)...); err != nil {
		return none, err
	}
	// The existing application tells everyone but the person who asked.
	if l.User != c.Person.UserID && !slices.Contains(append(to, people...), l.User) {
		if err := l.tell(c, "leave_approved", "high", "Leave Request Approved", fmt.Sprintf(
			"Your request for %s from %s to %s is approved.", l.spokenKind(), l.Start, l.End), l.User); err != nil {
			return none, err
		}
	}
	years := []string{}
	for _, d := range []string{l.Start, l.End} {
		if day, ok := desk.ISODay(d); ok {
			if fy := schooldirectory.FYOfDay(day); !slices.Contains(years, fy) {
				years = append(years, fy)
			}
		}
	}
	// The leave stands even when the months ahead cannot be spread again.
	if err := c.Try(func() error { return targetdesk.Rephase(c, l.Staff, years...) }); err != nil {
		c.Logger().WarnContext(c, "the targets of a person on leave were not spread again", "error", err.Error())
	}
	return desk.Answer{Message: "Leave approved. Coverage notifications sent to the team.", Redirect: approvalsPage}, dayOffs(c, l.User)
}

// dayOffs tells the people with work planned on a day off, and closes the
// notices a removed day leaves behind. It never fails the save itself.
func dayOffs(c *desk.Call, person string) error {
	if err := c.Try(func() error {
		_, err := notificationjobs.SendDayOffAlertsTo(c, c.Tx(), person, c.Now, c.Zone, c.Push(), c.Logger())
		return err
	}); err != nil {
		c.Logger().WarnContext(c, "the day-off notices were not refreshed", "error", err.Error())
	}
	return nil
}

func (l *leave) turnDown(c *desk.Call, step, reason string) (desk.Answer, error) {
	none := desk.Answer{}
	word, event, title := "Rejected", "leave_rejected", "Leave Request Rejected"
	priority, said := "high", "Leave request rejected. Staff member notified."
	l.Status = "rejected"
	body := fmt.Sprintf("Your %s request (%s to %s) has been rejected by %s.", l.spokenKind(), l.Start, l.End, c.Person.Name)
	if step == "return" {
		word, event, title = "Returned", "leave_returned", "Leave Request Returned for Review"
		priority, said = "normal", "Leave request returned to submitter for changes. Staff member notified."
		l.Status = "returned"
		body = fmt.Sprintf("Your %s request (%s to %s) has been returned by %s for review. Please update and resubmit.", l.spokenKind(), l.Start, l.End, c.Person.Name)
	} else {
		l.CoverState = "Cancelled"
	}
	if reason != "" {
		label := " Reason: "
		if step == "return" {
			label = " Note: "
		}
		body += label + reason
		l.CoverNotes = strings.TrimSpace(l.CoverNotes + "\n" + word + " reason: " + reason)
	}
	if _, err := c.Exec(`UPDATE leave SET status = $2, coverage_status = $3, coverage_notes = CASE WHEN $4 = '' THEN coverage_notes ELSE $5 END, reviewed_by_user_id = $6,
  reviewed_at = $7, updated_at = $7 WHERE id = $1`, l.ID, l.Status, l.CoverState, reason, l.CoverNotes, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if err := l.recount(c); err != nil {
		return none, err
	}
	if err := l.audit(c, "leave."+l.Status, reason); err != nil {
		return none, err
	}
	if err := c.Settle("leave_requested", leaveKind, l.ID); err != nil {
		return none, err
	}
	return desk.Answer{Message: said, Redirect: approvalsPage}, l.tell(c, event, priority, title, body, l.User)
}

func (l *leave) reassign(c *desk.Call) (desk.Answer, error) {
	none, cover := desk.Answer{}, c.Values.Text("covering_staff")
	name, state := "None", noCoverNeeded
	var asked any
	if cover != "" {
		var err error
		if name, err = mayCover(c, l.Staff, l.Role, l.Start, l.End, cover); err != nil {
			return none, err
		}
		state, asked = awaitingCover, cover
	}
	if _, err := c.Exec(`UPDATE leave SET covering_staff_id = $2, coverage_status = $3, updated_at = $4 WHERE id = $1`, l.ID, asked, state, c.Now); err != nil {
		return none, err
	}
	if err := l.endCover(c); err != nil {
		return none, err
	}
	if cover != "" && l.Status == "approved" {
		if _, err := l.startCover(c, cover); err != nil {
			return none, err
		}
	}
	var before any
	if l.Cover != "" {
		before = l.Cover
	}
	if err := c.Audit("hr.coverage_reassigned", "leave", l.ID, map[string]any{"oldCoveringStaffId": before, "newCoveringStaffId": asked}); err != nil {
		return none, err
	}
	l.Cover = cover
	if err := l.propose(c); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Coverage reassigned to " + name + ".", Redirect: approvalsPage + "?id=" + url.QueryEscape(l.ID)}, nil
}

func (l *leave) escalate(c *desk.Call) (desk.Answer, error) {
	none, done := desk.Answer{}, desk.Answer{Message: "Leave request escalated to HR.", Redirect: approvalsPage}
	switch l.Status {
	case "hr_review":
		return done, nil
	case "pending":
	default:
		return none, desk.Refuse("Only a pending request can be escalated to HR — this one is already %s.", l.Status)
	}
	l.Status = "hr_review"
	if _, err := c.Exec(`UPDATE leave SET status = $2, updated_at = $3 WHERE id = $1`, l.ID, l.Status, c.Now); err != nil {
		return none, err
	}
	if err := l.audit(c, "leave.escalated_to_hr", ""); err != nil {
		return none, err
	}
	people, err := c.RoleRecipients(humanResources, l.User, "")
	if err != nil {
		return none, err
	}
	return done, l.tell(c, "leave_escalated_to_hr", "high", "Leave request escalated to HR", l.Name+"'s leave request needs an HR decision.", people...)
}

// ── Ending a cover early ────────────────────────────────────────────────────

type cover struct{ ID, Leave, Original, Covering, Name, Status string }

func coverOf(c *desk.Call, lock bool) (*cover, error) {
	sql := `SELECT t.id, t.leave_request_id, t.original_staff_id, t.covering_staff_id, COALESCE(u.name, ''), t.status FROM temporary_coverage_assignment t
 JOIN staff_profile sp ON sp.id = t.covering_staff_id JOIN "user" u ON u.id = sp.user_id WHERE t.id = $1`
	if lock {
		sql += " FOR UPDATE OF t"
	}
	rows, err := desk.Rows[cover](c, sql, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Coverage assignment not found.")
	}
	a := &rows[0]
	if !c.Is(humanResources) {
		may, _, err := leaveapprovals.MayDecide(c, c.Q, c.Person, c.Now, a.Leave)
		if err != nil {
			return nil, err
		}
		if !may {
			return nil, desk.Refuse("You are not authorized to revoke this coverage assignment.")
		}
	}
	if a.Status != "active" {
		return nil, desk.Refuse("This coverage assignment is already %s.", a.Status)
	}
	return a, nil
}

func (s *Service) revokeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := coverOf(c, false)
	if err != nil {
		return nil, err
	}
	return desk.Confirm("Revoke this delegated access?", a.Name, "It ends immediately. Anything the coverer has already done stays as it is, and they lose access to the work from now on.", "Revoke access")(c)
}

func (s *Service) revoke(c *desk.Call) (desk.Answer, error) {
	a, err := coverOf(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE temporary_coverage_assignment SET status = 'revoked', revoked_at = $2, revoked_by_user_id = $3, updated_at = $2 WHERE id = $1`,
		a.ID, c.Now, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Delegated access for " + a.Name + " has been revoked.", Redirect: coveragePage}, c.Audit("hr.coverage_revoked", "temporary_coverage_assignment", a.ID,
		map[string]any{"originalStaffId": a.Original, "coveringStaffId": a.Covering})
}

// ── The supporting document ─────────────────────────────────────────────────

var documentPath = regexp.MustCompile(`^/leave/([^/?]+)/attachment/?$`)

type fileRead = func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error)

// FileRoute answers a leave's supporting document (leave_attachment_view):
// the employee's, Human Resources' and their approver's to open.
func FileRoute(db schooldirectory.Querier, files desk.Files, now func() time.Time) func(string) (fileRead, bool) {
	return func(target string) (fileRead, bool) {
		m := documentPath.FindStringSubmatch(target)
		if m == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			var stored, owner string
			err := db.QueryRow(ctx, `SELECT COALESCE(l.attachment, ''), sp.user_id FROM leave l JOIN staff_profile sp ON sp.id = l.staff_id WHERE l.id = $1`, m[1]).Scan(&stored, &owner)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return "", nil, true, fmt.Errorf("hrdesk: reading a leave's document: %w", err)
			}
			if stored == "" {
				return "", nil, true, pagegate.ErrNotAvailable
			}
			if owner != p.UserID && p.ActiveRole != humanResources {
				may, _, err := leaveapprovals.MayDecide(ctx, db, p, now(), m[1])
				if err != nil {
					return "", nil, true, err
				}
				if !may {
					return "", nil, true, pagegate.ErrNotAvailable
				}
			}
			name := stored[strings.LastIndex(stored, "/")+1:]
			body, err := files.Get(ctx, attachments, name)
			if err != nil {
				return "", nil, true, fmt.Errorf("hrdesk: reading a leave's document: %w", err)
			}
			return name, body, true, nil
		}, true
	}
}
