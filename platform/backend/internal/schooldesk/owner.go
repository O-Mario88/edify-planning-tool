package schooldesk

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	mayTransfer         = "school.ownershipTransfer"
	mayTransferDistrict = "district.portfolioTransfer"
	mayTransferWork     = "activity.ownershipTransfer"
	onlyIA              = "Only an Admin or Impact Assessment can reassign school ownership."
	bulkMost            = 200
)

var openWork = []string{"planned", "scheduled", "assigned_to_partner", "partner_scheduled", "in_progress", "completion_started",
	"evidence_uploaded", "evidence_accepted", "salesforce_id_required", "returned", "returned_by_pl", "returned_by_ia", "rescheduled"}

var settledWork = []string{"submitted_to_pl", "awaiting_ia_verification", "ia_verified", "accountant_confirmed", "completed", "closed"}

// newOwners are the people a portfolio may move to (_eligible_owners).
func newOwners(c *desk.Call, except string) ([]member, error) {
	return desk.Rows[member](c, membersSQL+` AND u.is_active AND u.status = 'active' AND sp.id <> $1 ORDER BY u.name`, except)
}

// person is resolve_staff: a staff member by either id.
type person struct {
	ID, User, Name, Role, Status string
	Active                       bool
	Roles                        []string
}

func staff(c *desk.Call, id string) (*person, error) {
	if id == "" {
		return nil, nil
	}
	rows, err := desk.Rows[person](c, `SELECT sp.id, u.id, COALESCE(u.name, ''), COALESCE(u.active_role, ''), COALESCE(u.status, ''), u.is_active,
  COALESCE(u.roles, '{}')::text[] FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND (sp.id = $1 OR sp.user_id = $1) ORDER BY sp.id LIMIT 1`, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func mayHold(p *person) error {
	if p == nil {
		return desk.Refuse("Choose the staff member who will own the school.")
	}
	if !p.Active || p.Status != "active" {
		return desk.Refuse("%s is not active.", p.Name)
	}
	for _, r := range append(slices.Clone(p.Roles), p.Role) {
		if r == "CCEO" || r == "Program Lead" {
			return nil
		}
	}
	return desk.Refuse("%s is not a field officer or Programme Lead, so they cannot hold a school portfolio.", p.Name)
}

// decision is what a transfer form asked for.
type decision struct {
	to        *person
	reason    string
	effective time.Time
	carry     bool
	batch     string
}

func (d decision) open() string {
	if d.carry {
		return "transfer"
	}
	return "keep"
}

func effectiveDay(c *desk.Call) (time.Time, error) {
	raw := c.Values.Text("effective_date")
	if raw == "" {
		return c.Today(), nil
	}
	day, ok := desk.ISODay(raw)
	if !ok {
		return day, desk.Refuse("Enter the effective date as a calendar date.")
	}
	return day, nil
}

func (s *Service) asked(c *desk.Call) (d decision, err error) {
	if d.to, err = staff(c, c.Values.Text("new_owner_id")); err != nil {
		return d, err
	}
	d.reason, d.carry = c.Values.Text("reason"), c.Values.Text("open_activity_decision") == "transfer"
	return d, nil
}

const allocationsFrom = ` FROM hr_milestone_allocation a JOIN hr_priority_milestone m ON m.id = a.milestone_id
 JOIN hr_strategic_priority p ON p.id = m.priority_id JOIN hr_strategic_priority_cycle y ON y.id = p.cycle_id WHERE a.employee_id = $1 AND a.status IN ('approved', 'confirmed', 'locked') AND y.financial_year = $2`

func allocations(c *desk.Call, staffID string) (n int64, err error) {
	if staffID == "" {
		return 0, nil
	}
	_, err = c.One(`SELECT count(*)`+allocationsFrom, []any{staffID, schooldirectory.OperationalFY(c.Now)}, &n)
	return n, err
}

// move is transfer_school_owner: one school to its new holder, with what
// was asked of its open work. It answers the work that moved and whether a
// target must be reconciled.
func (s *Service) move(c *desk.Call, key string, d decision) (sc *school, moved []string, reconcile bool, err error) {
	if sc, err = read(c, key); err != nil {
		return nil, nil, false, err
	}
	if sc == nil {
		return nil, nil, false, desk.Refuse("School not found.")
	}
	if err = mayHold(d.to); err != nil {
		return sc, nil, false, err
	}
	from, err := staff(c, sc.Owner)
	if err != nil {
		return sc, nil, false, err
	}
	if from != nil && from.ID == d.to.ID {
		return sc, nil, false, desk.Refuse("%s already belongs to %s.", sc.Name, d.to.Name)
	}
	if utf8.RuneCountInString(d.reason) < 5 {
		return sc, nil, false, desk.Refuse("Give the reason for the transfer.")
	}
	if d.effective.IsZero() {
		if d.effective, err = effectiveDay(c); err != nil {
			return sc, nil, false, err
		}
	}
	if d.carry && !c.May(mayTransferWork) {
		return sc, nil, false, desk.Refuse("You may not transfer open activities with the school.")
	}
	fromID, fromIDs := "", []string{}
	if from != nil {
		fromID, fromIDs = from.ID, []string{from.ID, from.User}
	}
	counted, err := allocations(c, fromID)
	if err != nil {
		return sc, nil, false, err
	}
	if _, err = c.Exec(`SELECT gateway_desk.save_school($1, $2, false, $3)`, sc.ID, map[string]any{"account_owner_id": d.to.ID,
		"account_owner_name_raw": d.to.Name, "account_owner_status": "matched"}, c.Now); err != nil {
		return sc, nil, false, err
	}
	if err = hold(c, d.to.ID, sc.ID); err != nil {
		return sc, nil, false, err
	}
	moved = []string{}
	if d.carry {
		if moved, err = desk.Column[string](c, `SELECT gateway_desk.move_work($1, $2, $3, $4, $5)`, sc.ID, fromIDs, openWork, d.to.ID, c.Now); err != nil {
			return sc, nil, false, err
		}
		for _, id := range moved {
			c.AfterCommit(func(ctx context.Context) { s.visits.RepriceSession(ctx, id) })
		}
	}
	kept, err := desk.Column[string](c, `SELECT id FROM activity WHERE school_id = $1 AND deleted_at IS NULL AND status = ANY ($2) AND NOT (id = ANY ($3))
 ORDER BY created_at DESC`, sc.ID, openWork, moved)
	if err != nil {
		return sc, nil, false, err
	}
	state, note := "not_required", ""
	if reconcile = counted > 0; reconcile {
		state = "required"
		note = say("%d approved FY%s allocation(s) counted this portfolio. Reconcile through the amendment workflow.", counted, schooldirectory.OperationalFY(c.Now))
	}
	record := cuid.New()
	if _, err = c.Exec(`INSERT INTO school_ownership_transfer (id, created_at, updated_at, effective_date, reason, open_activity_decision,
  transferred_activity_ids, kept_activity_ids, actor_id, actor_role, correlation_id, target_reconciliation_status, target_reconciliation_note,
  target_reconciliation_resolved_by, batch_id, from_staff_id, school_id, to_staff_id)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, '', NULLIF($13, ''), NULLIF($14, ''), $15, $16)`, record, c.Now, d.effective, d.reason,
		d.open(), moved, kept, c.Person.UserID, c.Person.ActiveRole, c.Origin.CorrelationID, state, note, d.batch, fromID, sc.ID, d.to.ID); err != nil {
		return sc, nil, false, err
	}
	if err = c.AuditRow(desk.Row{Action: "school.owner_transferred", Kind: "school", ID: sc.ID, Reason: d.reason, Payload: map[string]any{
		"previous": map[string]any{"ownerStaffId": orNull(fromID), "ownerName": orNull(sc.OwnerName), "districtId": orNull(sc.District)},
		"new":      map[string]any{"ownerStaffId": d.to.ID, "ownerName": d.to.Name, "districtId": orNull(sc.District)}, "effectiveDate": d.effective.Format(time.DateOnly),
		"openActivityDecision": d.open(), "transferredActivityIds": moved, "targetReconciliation": state}}); err != nil {
		return sc, nil, false, err
	}
	if len(moved) > 0 {
		if err = c.AuditRow(desk.Row{Action: "activity.ownership_transferred", Kind: "school", ID: sc.ID, Reason: d.reason, Payload: map[string]any{
			"previous": map[string]any{"ownerStaffId": orNull(fromID)}, "new": map[string]any{"ownerStaffId": d.to.ID}, "activityIds": moved}}); err != nil {
			return sc, nil, false, err
		}
	}
	c.BeforeCommit(func() { s.announce(c, sc, from, d, record, note) })
	return sc, moved, reconcile, nil
}

// bothSides are both holders and their leads, without the person who acted.
func bothSides(c *desk.Call, from, to *person) ([]string, error) {
	users, staffIDs := []string{}, []string{to.ID}
	if from != nil {
		staffIDs = []string{from.ID, to.ID}
		if from.User != c.Person.UserID {
			users = append(users, from.User)
		}
	}
	if to.User != c.Person.UserID {
		users = append(users, to.User)
	}
	leads, err := desk.Column[string](c, `SELECT sp.user_id FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisor_id
 WHERE a.supervisee_id = ANY ($1) AND COALESCE(sp.user_id, '') NOT IN ('', $2)`, staffIDs, c.Person.UserID)
	return append(users, leads...), err
}

func (s *Service) announce(c *desk.Call, sc *school, from *person, d decision, record, note string) {
	people, err := bothSides(c, from, d.to)
	if err != nil {
		c.Logger().WarnContext(c, "who to tell of the transfer", "school", sc.ID, "error", err.Error())
		return
	}
	body := sc.Name + " moved to " + d.to.Name
	if from != nil {
		body += " from " + from.Name
	}
	c.Tells(desk.Notice{Event: "school_ownership_transferred", Category: "portfolio", Priority: "high", Title: "School ownership transferred",
		Body: body + ". " + d.reason, Kind: "School", ID: sc.ID}, people...)
	if note == "" {
		return
	}
	both := []string{}
	for _, role := range []string{"ImpactAssessment", "Program Lead"} {
		ids, err := c.RoleRecipients(role, "", "")
		if err != nil {
			return
		}
		both = append(both, ids...)
	}
	c.Tells(desk.Notice{Event: "target_reconciliation_required", Category: "targets", Priority: "high", Title: "Target Reconciliation Required",
		Body: say("%s moved to %s. %s", sc.Name, d.to.Name, note), Kind: "school_ownership_transfer", ID: record}, both...)
}

// hold is hold_schools: the schools' one holder.
func hold(c *desk.Call, staffID string, schools ...string) error {
	ids := make([]string, len(schools))
	for i := range ids {
		ids[i] = cuid.New()
	}
	_, err := c.Exec(`SELECT gateway_desk.hold_schools($1, $2, $3, $4)`, schools, ids, staffID, c.Now)
	return err
}

// counts are a transfer's preview figures over a set of schools.
type counts struct{ Open, Scheduled, Settled, Partners, Projects, Actions int64 }

func preview(c *desk.Call, schools []string) (n counts, err error) {
	_, err = c.One(`SELECT count(*) FILTER (WHERE a.status = ANY ($2)), count(*) FILTER (WHERE a.status IN ('scheduled', 'rescheduled', 'partner_scheduled')),
  count(*) FILTER (WHERE a.status = ANY ($3)),
  (SELECT count(*) FROM partner_assignment p WHERE p.school_id = ANY ($1) AND p.status NOT IN ('returned_to_staff', 'returned', 'cancelled', 'completed')),
  (SELECT count(*) FROM project_school_assignment p WHERE p.school_id = ANY ($1)),
  (SELECT count(*) FROM team_action t WHERE t.school_id = ANY ($1) AND t.state IN ('open', 'acknowledged', 'in_progress', 'blocked', 'overdue', 'escalated'))
 FROM activity a WHERE a.school_id = ANY ($1) AND a.deleted_at IS NULL`, []any{schools, openWork, settledWork}, &n.Open, &n.Scheduled, &n.Settled,
		&n.Partners, &n.Projects, &n.Actions)
	return n, err
}

func (n counts) items() []*desk.Item {
	of := func(v int64, one, many string) string { return strconv.FormatInt(v, 10) + " " + plural(v, one, many) }
	return []*desk.Item{desk.Heading("What moves"),
		desk.Line(of(n.Open, "open activity", "open activities") + say(" (%d scheduled) · %d settled", n.Scheduled, n.Settled)),
		desk.Line(of(n.Partners, "live partner assignment", "live partner assignments")),
		desk.Line(of(n.Projects, "project membership", "project memberships")),
		desk.Line(of(n.Actions, "open team action", "open team actions"))}
}

func transferFields(c *desk.Call, list []member, confirm string) []*desk.Item {
	work := desk.Choices{{"keep", "Keep with their current owner"}}
	if c.May(mayTransferWork) {
		work = append(work, [2]string{"transfer", "Transfer eligible open activities"})
	}
	open := desk.Select("open_activity_decision", "Open activities", "keep", false, work.Options(""))
	open.GetField().Help = "Verified, confirmed and closed activities never move."
	tick := desk.Tick("confirm", confirm, false, "")
	tick.GetField().Required = true
	return []*desk.Item{
		desk.Select("new_owner_id", "New owner", "", true, append([]*screensv1.DrawerOption{{Label: "Select a field officer or Programme Lead"}}, options(list, " · ")...)),
		desk.Day("effective_date", "Effective date", c.Today().Format(time.DateOnly), true, ""), open,
		desk.Area("reason", "Reason", "", true, 0, ""), tick}
}

func (s *Service) transferDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May(mayTransfer) {
		return nil, desk.Refuse(onlyIA)
	}
	sc, err := read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if sc == nil {
		return nil, desk.Refuse("School not found.")
	}
	owner, err := staff(c, sc.Owner)
	if err != nil {
		return nil, err
	}
	now, id := "Unassigned", ""
	if owner != nil {
		now, id = owner.Name, owner.ID
	}
	list, err := newOwners(c, id)
	if err != nil {
		return nil, err
	}
	n, err := preview(c, []string{sc.ID})
	if err != nil {
		return nil, err
	}
	counted, err := allocations(c, id)
	if err != nil {
		return nil, err
	}
	items := append([]*desk.Item{desk.Line("Current owner: " + now + ". District and location are unchanged by this transfer.")}, n.items()...)
	if counted > 0 {
		items = append(items, desk.Note("Approved target allocations depend on this portfolio. They are not rewritten: the transfer is flagged for reconciliation.", "warning"))
	}
	place := sc.DistrictName
	if place == "" {
		place = "No district"
	}
	return desk.Form("Reassign owner of "+sc.Name, sc.Code+" · "+place, "Reassign owner",
		append(items, transferFields(c, list, "I confirm this school moves to the chosen owner on the effective date.")...)...), nil
}

func (s *Service) transfer(c *desk.Call) (desk.Answer, error) {
	if !c.May(mayTransfer) {
		return desk.Answer{}, desk.Refuse(onlyIA)
	}
	if !c.Values.On("confirm") {
		return desk.Answer{}, desk.Refuse("Review what moves, then confirm the transfer.")
	}
	d, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	sc, moved, _, err := s.move(c, c.Args[0], d)
	if err != nil {
		return desk.Answer{}, err
	}
	said := say("%s now belongs to %s", sc.Name, d.to.Name)
	if n := len(moved); n > 0 {
		said += say("; %d open %s moved with it.", n, plural(int64(n), "activity", "activities"))
	} else {
		said += "; open activities kept their current owner."
	}
	return desk.Answer{Message: said, Redirect: "/schools/" + sc.Code}, nil
}

func (s *Service) bulkTransferDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.May(mayTransfer) {
		return nil, desk.Refuse(onlyIA)
	}
	ids := desk.Values{"ids": c.Query.Get("school_ids")}.List("ids")
	if len(ids) == 0 {
		return nil, desk.Refuse("Tick the schools whose owner changes.")
	}
	list, err := newOwners(c, "")
	if err != nil {
		return nil, err
	}
	n, err := preview(c, ids)
	if err != nil {
		return nil, err
	}
	title := say("Reassign the owner of %d %s", len(ids), plural(int64(len(ids)), "school", "schools"))
	return desk.Form(title, "District and location are unchanged", "Reassign owner",
		append(n.items(), transferFields(c, list, "I confirm these schools move to the chosen owner on the effective date.")...)...), nil
}

func (s *Service) bulkTransfer(c *desk.Call) (desk.Answer, error) {
	if !c.May(mayTransfer) {
		return desk.Answer{}, desk.Refuse(onlyIA)
	}
	raw := c.Values.List("school_ids")
	if len(raw) == 0 {
		raw = desk.Values{"ids": c.Query.Get("school_ids")}.List("ids")
	}
	ids := []string{}
	for _, id := range raw {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return desk.Answer{}, desk.Refuse("Tick the schools whose owner changes.")
	}
	if len(ids) > bulkMost {
		return desk.Answer{}, desk.Refuse("Reassign at most %d schools at a time. For a whole portfolio in one district, use the district transfer.", bulkMost)
	}
	d, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	n, skipped, reasons, reconcile := 0, []string{}, []string{}, false
	for _, id := range ids {
		var flagged bool
		var sc *school
		err := c.Try(func() (err error) {
			sc, _, flagged, err = s.move(c, id, d)
			return err
		})
		var no *desk.Refused
		switch {
		case errors.As(err, &no):
			name := id
			if sc != nil {
				name = sc.Name
			}
			skipped, reasons = append(skipped, name+": "+no.Message), append(reasons, no.Message)
		case err != nil:
			return desk.Answer{}, err
		default:
			n++
			reconcile = reconcile || flagged
		}
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("No school moved. %s", strings.Join(reasons[:min(3, len(reasons))], " "))
	}
	lines := append([]string{say("%d %s to %s.", n, plural(int64(n), "school now belongs", "schools now belong"), d.to.Name)}, skipped...)
	if reconcile {
		lines = append(lines, "An approved target depends on a portfolio that moved. Impact Assessment and the Programme Lead have been asked to reconcile it.")
	}
	return desk.Answer{Message: strings.Join(lines, " "), Redirect: "/schools"}, nil
}

func (s *Service) transferDistrict(c *desk.Call) (desk.Answer, error) {
	if !c.Values.On("confirm") {
		return desk.Answer{}, desk.Refuse("Review the preview below, then tick the confirmation.")
	}
	if !c.May(mayTransferDistrict) {
		return desk.Answer{}, desk.Refuse("Only an Admin or Impact Assessment can transfer a district portfolio.")
	}
	var district, name string
	if found, err := c.One(`SELECT id, name FROM district WHERE id = $1`, []any{c.Values.Text("district_id")}, &district, &name); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("District not found.")
	}
	from, err := staff(c, c.Values.Text("from_staff_id"))
	if err != nil {
		return desk.Answer{}, err
	}
	d, err := s.asked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := mayHold(d.to); err != nil {
		return desk.Answer{}, err
	}
	switch {
	case from == nil:
		return desk.Answer{}, desk.Refuse("Choose the staff member whose district portfolio moves.")
	case from.ID == d.to.ID:
		return desk.Answer{}, desk.Refuse("Choose a different staff member to receive the portfolio.")
	case utf8.RuneCountInString(d.reason) < 5:
		return desk.Answer{}, desk.Refuse("Give the reason for the transfer.")
	}
	if d.effective, err = effectiveDay(c); err != nil {
		return desk.Answer{}, err
	}
	schools, err := desk.Column[string](c, `SELECT id FROM school WHERE district_id = $1 AND deleted_at IS NULL AND account_owner_id = ANY ($2) ORDER BY name`,
		district, []string{from.ID, from.User})
	if err != nil {
		return desk.Answer{}, err
	}
	if len(schools) == 0 {
		return desk.Answer{}, desk.Refuse("%s holds no school in %s.", from.Name, name)
	}
	n, err := preview(c, schools)
	if err != nil {
		return desk.Answer{}, err
	}
	counted, err := allocations(c, from.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	warnings := []string{}
	if counted > 0 {
		warnings = append(warnings, "Approved target allocations counted this portfolio. They are not rewritten: the transfer is flagged for reconciliation.")
	}
	d.batch = cuid.New()
	if _, err := c.Exec(`INSERT INTO district_portfolio_transfer (id, created_at, updated_at, effective_date, reason, open_activity_decision, school_count,
  activities_transferred, actor_id, actor_role, correlation_id, target_reconciliation_status, preview, district_id, from_staff_id, to_staff_id)
 VALUES ($1, $2, $2, $3, $4, $5, $6, 0, $7, $8, $9, 'not_required', $10, $11, $12, $13)`, d.batch, c.Now, d.effective, d.reason, d.open(), len(schools),
		c.Person.UserID, c.Person.ActiveRole, c.Origin.CorrelationID, map[string]any{"school_id": "", "school_name": "", "district_id": district,
			"district_name": name, "current_owner_id": from.ID, "current_owner_name": from.Name, "new_owner_id": d.to.ID, "new_owner_name": d.to.Name,
			"school_count": len(schools), "open_activities": n.Open, "scheduled_activities": n.Scheduled, "settled_activities": n.Settled,
			"open_team_actions": n.Actions, "partner_assignments": n.Partners, "project_memberships": n.Projects, "target_allocations": counted,
			"leave_conflicts": 0, "warnings": warnings}, district, from.ID, d.to.ID); err != nil {
		return desk.Answer{}, err
	}
	carried, state := 0, "not_required"
	for _, id := range schools {
		_, moved, reconcile, err := s.move(c, id, d)
		if err != nil {
			return desk.Answer{}, err
		}
		carried += len(moved)
		if reconcile {
			state = "required"
		}
	}
	if _, err := c.Exec(`UPDATE district_portfolio_transfer SET activities_transferred = $2, target_reconciliation_status = $3, updated_at = $4 WHERE id = $1`,
		d.batch, carried, state, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.AuditRow(desk.Row{Action: "district.portfolio_transferred", Kind: "district", ID: district, Reason: d.reason, Payload: map[string]any{
		"previous": map[string]any{"ownerStaffId": from.ID, "ownerName": from.Name}, "new": map[string]any{"ownerStaffId": d.to.ID, "ownerName": d.to.Name},
		"schools": len(schools), "activitiesTransferred": carried, "effectiveDate": d.effective.Format(time.DateOnly)}}); err != nil {
		return desk.Answer{}, err
	}
	c.BeforeCommit(func() {
		if people, err := bothSides(c, from, d.to); err == nil {
			c.Tells(desk.Notice{Event: "district_portfolio_transferred", Category: "portfolio", Priority: "high", Title: "District portfolio transferred",
				Body: say("%d school(s) in %s moved to %s. %s", len(schools), name, d.to.Name, d.reason), Kind: "district", ID: district}, people...)
		}
	})
	return desk.Answer{Message: say("%d school(s) in %s moved to %s.", len(schools), name, d.to.Name)}, nil
}

func (s *Service) resolveTargets(c *desk.Call) (desk.Answer, error) {
	if !c.May("milestones.allocate") {
		return desk.Answer{}, desk.Refuse("Only the roles that allocate targets can reconcile them.")
	}
	note, id := c.Values.Text("note"), c.Values.Text("transfer_id")
	if note == "" {
		return desk.Answer{}, desk.Refuse("Say how the targets were reconciled.")
	}
	var schoolID string
	found, err := c.One(`UPDATE school_ownership_transfer SET target_reconciliation_status = 'resolved', target_reconciliation_note = $2,
  target_reconciliation_resolved_by = $3, target_reconciliation_resolved_at = $4, updated_at = $4 WHERE id = $1 RETURNING school_id`,
		[]any{id, note, c.Person.UserID, c.Now}, &schoolID)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("Transfer not found.")
	}
	if err := c.AuditRow(desk.Row{Action: "targets.reconciliation_resolved", Kind: "school_ownership_transfer", ID: id, Reason: note, Payload: map[string]any{
		"previous": map[string]any{"status": "required"}, "new": map[string]any{"status": "resolved"}, "schoolId": schoolID}}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Target reconciliation recorded."}, c.Settle("target_reconciliation_required", "school_ownership_transfer", id)
}

func (s *Service) matchStaff(c *desk.Call) (desk.Answer, error) {
	ids, staffID := c.Values.List("school_ids"), c.Values.Text("staff_id")
	if len(ids) == 0 || staffID == "" {
		return desk.Answer{}, desk.Refuse("Failed to match staff: missing fields.")
	}
	to, err := staff(c, staffID)
	if err != nil {
		return desk.Answer{}, err
	}
	if to == nil || to.ID != staffID {
		return desk.Answer{}, desk.Refuse("Staff member not found.")
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	args := []any{ids}
	mine, err := desk.Column[string](c, `SELECT s.id FROM school s WHERE s.id = ANY ($1) AND s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') AND `+
		schooldirectory.DirectPortfolio(scope, func(v any) string { args = append(args, v); return "$" + strconv.Itoa(len(args)) }), args...)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, id := range mine {
		if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, true, $3)`, id, map[string]any{"account_owner_id": to.ID, "account_owner_name_raw": to.Name,
			"account_owner_status": "active"}, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	if len(mine) > 0 {
		if err := hold(c, to.ID, mine...); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: say("Successfully matched %d schools to CCEO '%s'.", len(mine), to.Name)}, nil
}
