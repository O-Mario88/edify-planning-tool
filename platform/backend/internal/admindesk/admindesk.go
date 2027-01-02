// Package admindesk saves what an Admin does on the platform's own pages:
// support tickets, incidents, the Admin's work items, data repairs
// and the Activity Catalogue (apps.admin_ops.services, apps.admin_ops.repair
// and apps.activity_catalogue.authoring).
package admindesk

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminops"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	adminOnly = "Platform operations are Admin-only."
	critical  = "critical"
	// noteLength is the longest reason an audit row's column keeps.
	noteLength = 255
	mostText   = 4000
)

// Service saves the Admin's platform work.
type Service struct {
	Tickets  Tickets
	Accounts Accounts
	Teams    Teams
}

// routeOf makes one of the Admin's routes.
type routeOf func(path, gate string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route

// Routes are its actions.
func (s *Service) Routes() []desk.Route {
	of := func(path, gate string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		return desk.Route{Path: path, Gate: gate, Roles: []string{rbac.Admin}, Denied: adminOnly, Drawer: drawer, Save: save}
	}
	const ticket, item, incident = "/admin-ops/tickets/([^/]+)", "/admin-ops/work-items/([^/]+)", adminops.IncidentsPath + "/([^/]+)"
	routes := append(s.ownRoutes(), []desk.Route{
		of(ticket+"/triage", adminops.SupportPath, s.triageDrawer, s.triage),
		of(ticket+"/resolve", adminops.SupportPath, s.resolveTicketDrawer, s.resolveTicket),
		of(item+"/schedule", adminops.PlanningPath, s.scheduleDrawer, s.schedule),
		of(item+"/start", adminops.MyPlanPath, s.startDrawer, s.start),
		of(item+"/complete", adminops.MyPlanPath, s.completeDrawer, s.complete),
		of(incident+"/acknowledge", adminops.IncidentsPath, s.acknowledgeDrawer, s.acknowledge),
		of(incident+"/resolve", adminops.IncidentsPath, s.resolveIncidentDrawer, s.resolveIncident),
		of(adminops.RepairPath+"/([a-z_]+)/apply", adminops.RepairPath, s.repairDrawer, s.repair),
	}...)

	routes = append(append(routes, s.peopleRoutes(of)...), geographyRoutes()...)
	return append(routes, catalogueRoutes(s)...)
}

// Draw adds an incident's response to its own page.
func (s *Service) Draw(d *desk.Desk) {
	drawGeography(d)
	d.Draw(adminops.IncidentsPath+"/([^/]+)", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if !c.Is(rbac.Admin) || page.Header == nil {
			return nil
		}
		in, err := incidentOf(c)
		if err != nil {
			return err
		}
		at := adminops.IncidentsPath + "/" + in.ID
		switch {
		case in.Status == "open":
			page.Header.Actions = append(page.Header.Actions, desk.Button("Acknowledge Incident", at+"/acknowledge", true))
		case desk.Among(in.Status, "acknowledged", "mitigated"):
			page.Header.Actions = append(page.Header.Actions, desk.Button("Resolve", at+"/resolve", true))
		}
		return nil
	})
}

// admins opens every Admin's screens again (push_live).
func admins(c *desk.Call) error {
	people, err := desk.Column[string](c, `SELECT id FROM "user" WHERE active_role = 'Admin' AND is_active AND deleted_at IS NULL`)
	if err == nil {
		c.Reached(people...)
	}
	return err
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func audit(c *desk.Call, action, kind, id, reason string, payload map[string]any) error {
	return c.AuditRow(desk.Row{Action: action, Kind: kind, ID: id, Actor: c.Person.UserID, Role: rbac.Admin, Reason: reason, Payload: payload})
}

// ── Work items ──────────────────────────────────────────────────────────────

type workItem struct{ ID, Reference, Title, Status, Scheduled string }

func workItemOf(c *desk.Call) (workItem, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE"
	}
	rows, err := desk.Rows[workItem](c, `SELECT id, reference, title, status, COALESCE(scheduled_date::text, '') FROM admin_ops_work_item WHERE id = $1`+lock, c.Args[0])
	if err != nil {
		return workItem{}, err
	}
	if len(rows) == 0 {
		return workItem{}, desk.Refuse(desk.NoPage)
	}
	return rows[0], nil
}

// work is a new item: what AdminWorkItemService.create records.
type work struct {
	title, category, severity, description, route, next string
	ticket                                              *string
	on                                                  *time.Time
}

func newItem(c *desk.Call, w work) (string, error) {
	// Two items made at once would take the same reference.
	if _, err := c.Exec(`SELECT pg_advisory_xact_lock(hashtext('admin_ops_work_item.reference'))`); err != nil {
		return "", err
	}
	var next int
	if _, err := c.One(`SELECT GREATEST(count(*), COALESCE(max(substring(reference FROM '^OPS-([0-9]{1,9})$')::int), 0)) + 1 FROM admin_ops_work_item`, nil, &next); err != nil {
		return "", err
	}
	id, reference, status := cuid.New(), fmt.Sprintf("OPS-%06d", next), "backlog"
	if w.on != nil {
		status = "scheduled"
	}
	if _, err := c.Exec(`INSERT INTO admin_ops_work_item (id, created_at, updated_at, reference, title, category, description, severity, status, owner_id, due_date, scheduled_date,
  next_action, resolution_criteria, verification_note, affected_module, affected_route, ticket_id)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, NULL, $10, $11, '', '', '', $12, $13)`,
		id, c.Now, reference, cut(w.title, noteLength), w.category, w.description, w.severity, status, c.Person.UserID, w.on, w.next, cut(w.route, noteLength), w.ticket); err != nil {
		return "", err
	}
	return reference, audit(c, "admin_ops.work_item.created", "admin_work_item", id, "", map[string]any{"reference": reference, "category": w.category, "scheduled": w.on != nil})
}

func (s *Service) scheduleDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := workItemOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Schedule "+w.Reference, w.Title, "Schedule",
		desk.Day("scheduled_date", "Schedule for", w.Scheduled, true, "The work moves into Admin My Plan on this day.")), nil
}

func (s *Service) schedule(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	w, err := workItemOf(c)
	if err != nil {
		return none, err
	}
	on, ok := desk.ISODay(c.Values.Text("scheduled_date"))
	if !ok {
		return none, desk.Refuse("Choose a valid date to schedule this work.")
	}
	if !desk.Among(w.Status, "backlog", "scheduled") {
		return none, desk.Refuse("A %s work item cannot be (re)scheduled.", w.Status)
	}
	if err := c.OpenDay(on); err != nil {
		return none, err
	}
	if _, err := c.Exec(`UPDATE admin_ops_work_item SET scheduled_date = $2, status = 'scheduled', owner_id = COALESCE(NULLIF(owner_id, ''), $3), updated_at = $4 WHERE id = $1`,
		w.ID, on, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	if err := admins(c); err != nil {
		return none, err
	}
	return desk.Answer{Message: w.Reference + " scheduled for " + on.Format("02 Jan") + " — now in Admin My Plan.", Redirect: adminops.MyPlanPath},
		audit(c, "admin_ops.work_item.scheduled", "admin_work_item", w.ID, "", map[string]any{"scheduled_date": on.Format(time.DateOnly)})
}

func (s *Service) startDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := workItemOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Start "+w.Reference, w.Title, "Start work", desk.Line("The work moves to In Progress until you complete and verify it.")), nil
}

func (s *Service) start(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	w, err := workItemOf(c)
	if err != nil {
		return none, err
	}
	if w.Status != "scheduled" {
		return none, desk.Refuse("Only scheduled work can be started.")
	}
	if _, err := c.Exec(`UPDATE admin_ops_work_item SET status = 'in_progress', next_action = 'Complete and verify', updated_at = $2 WHERE id = $1`, w.ID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: w.Reference + " started.", Redirect: adminops.MyPlanPath}, audit(c, "admin_ops.work_item.started", "admin_work_item", w.ID, "", nil)
}

func (s *Service) completeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := workItemOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Complete "+w.Reference, w.Title, "Complete",
		desk.Area("verification_note", "How was this verified?", "", true, mostText, "What you checked, and what it showed")), nil
}

func (s *Service) complete(c *desk.Call) (desk.Answer, error) {
	none, note := desk.Answer{}, c.Values.Text("verification_note")
	if note == "" {
		return none, desk.Refuse("Completion requires a verification note.")
	}
	w, err := workItemOf(c)
	if err != nil {
		return none, err
	}
	if !desk.Among(w.Status, "in_progress", "monitoring") {
		return none, desk.Refuse("Only in-progress or monitoring work can be completed.")
	}
	if _, err := c.Exec(`UPDATE admin_ops_work_item SET status = 'done', verification_note = $2, completed_at = $3, next_action = '', updated_at = $3 WHERE id = $1`,
		w.ID, note, c.Now); err != nil {
		return none, err
	}
	if err := admins(c); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Work verified and closed.", Redirect: adminops.MyPlanPath},
		audit(c, "admin_ops.work_item.completed", "admin_work_item", w.ID, cut(note, noteLength), nil)
}

// ── Support tickets ─────────────────────────────────────────────────────────

type ticket struct{ ID, Reference, Title, Description, Status, Route, Reporter string }

func ticketOf(c *desk.Call) (ticket, error) {
	rows, err := desk.Rows[ticket](c, `SELECT id, reference, title, description, status, route, reporter_id FROM admin_support_ticket WHERE id = $1`, c.Args[0])
	if err != nil {
		return ticket{}, err
	}
	if len(rows) == 0 {
		return ticket{}, desk.Refuse(desk.NoPage)
	}
	return rows[0], nil
}

// moves are the statuses a ticket may go to from each (_TICKET_TRANSITIONS),
// as far as these actions move one.
var moves = map[string][]string{
	"submitted":    {"triaged"},
	"triaged":      {"planned", "in_progress"},
	"planned":      {"in_progress"},
	"in_progress":  {"fix_ready"},
	"fix_ready":    {"verification"},
	"verification": {"resolved"},
}

func move(c *desk.Call, id, to, note string) error {
	var reference, from string
	found, err := c.One(`SELECT reference, from_status FROM gateway_support.transition_ticket($1, $2, $3, $4, $5)`, []any{id, to, c.Person.UserID, note, c.Now}, &reference, &from)
	if err != nil {
		return err
	}
	if !found {
		return desk.Refuse(desk.NoPage)
	}
	if !desk.Among(to, moves[from]...) {
		return desk.Refuse("A ticket in '%s' cannot move to '%s'.", from, to)
	}
	return audit(c, "admin_ops.ticket."+to, "support_ticket", id, note, map[string]any{"from": from, "to": to})
}

func (s *Service) triageDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := ticketOf(c)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	if t.Description != "" {
		items = append(items, desk.Line(t.Description))
	}
	return desk.Form("Triage "+t.Reference, t.Title, "Triage", append(items,
		desk.Select("severity", "Severity", "medium", true, desk.Choices(adminops.Severities()).Options("")),
		desk.Day("scheduled_date", "Schedule for", "", false, "Critical work is scheduled for today when no day is chosen. Anything else without a day waits in Admin Planning."))...), nil
}

func (s *Service) triage(c *desk.Call) (desk.Answer, error) {
	none, severity, day := desk.Answer{}, c.Values.Text("severity"), c.Values.Text("scheduled_date")
	if severity == "" {
		severity = "medium"
	}
	if !desk.Choices(adminops.Severities()).Has(severity) {
		return none, desk.Refuse("Choose how severe the problem is.")
	}
	var on *time.Time
	if day != "" {
		d, ok := desk.ISODay(day)
		if !ok {
			return none, desk.Refuse("Choose a valid date to schedule this work.")
		}
		if err := c.OpenDay(d); err != nil {
			return none, err
		}
		on = &d
	} else if severity == critical {
		d := c.Today()
		on = &d
	}
	t, err := ticketOf(c)
	if err != nil {
		return none, err
	}
	if err := move(c, t.ID, "triaged", ""); err != nil {
		return none, err
	}
	reference, err := newItem(c, work{title: "[" + t.Reference + "] " + t.Title, category: "support", severity: severity, description: t.Description,
		route: t.Route, next: "Triage", ticket: &t.ID, on: on})
	if err != nil {
		return none, err
	}
	to, page := "planned", adminops.PlanningPath
	if on != nil {
		to, page = "in_progress", adminops.MyPlanPath
	}
	if err := move(c, t.ID, to, ""); err != nil {
		return none, err
	}
	return desk.Answer{Message: reference + " created from the ticket.", Redirect: page}, admins(c)
}

func (s *Service) resolveTicketDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := ticketOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Resolve "+t.Reference, t.Title, "Resolve",
		desk.Area("resolution", "What was fixed?", "", false, mostText, "The person who reported it reads this")), nil
}

// resolveTicket takes a triaged ticket through the steps it has left. The
// existing pages offer no way from In Progress to Verification, so a ticket
// raised there could never be resolved.
func (s *Service) resolveTicket(c *desk.Call) (desk.Answer, error) {
	none, note := desk.Answer{}, c.Values.Text("resolution")
	t, err := ticketOf(c)
	if err != nil {
		return none, err
	}
	steps := []string{"planned", "in_progress", "fix_ready", "verification", "resolved"}
	from := -1
	for i, step := range steps[:len(steps)-1] {
		if step == t.Status {
			from = i
		}
	}
	if from < 0 {
		return none, desk.Refuse("A ticket in '%s' cannot move to 'resolved'.", t.Status)
	}
	for _, to := range steps[from+1:] {
		said := ""
		if to == "resolved" {
			said = note
		}
		if err := move(c, t.ID, to, said); err != nil {
			return none, err
		}
	}
	if err := admins(c); err != nil {
		return none, err
	}
	body := note
	if body == "" {
		if _, err := c.One(`SELECT resolution FROM admin_support_ticket WHERE id = $1`, []any{t.ID}, &body); err != nil {
			return none, err
		}
	}
	if body == "" {
		body = "The reported problem has been fixed."
	}
	if err := c.Trigger(desk.Notice{Event: "admin_ops.ticket.resolved", Category: "support", Priority: "normal",
		Title: "Your support ticket " + t.Reference + " is resolved", Body: body, Kind: "support_ticket_reporter", ID: t.ID}, t.Reporter); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Ticket resolved — the reporter has been notified.", Redirect: adminops.SupportPath},
		c.Settle("admin_ops.ticket.created", "support_ticket", t.ID)
}

// ── Incidents ───────────────────────────────────────────────────────────────

type incident struct{ ID, Reference, Title, Status string }

func incidentOf(c *desk.Call) (incident, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE"
	}
	rows, err := desk.Rows[incident](c, `SELECT id, reference, title, status FROM admin_system_incident WHERE id = $1`+lock, c.Args[0])
	if err != nil {
		return incident{}, err
	}
	if len(rows) == 0 {
		return incident{}, desk.Refuse(desk.NoPage)
	}
	return rows[0], nil
}

func (s *Service) acknowledgeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	in, err := incidentOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Acknowledge "+in.Reference, in.Title, "Acknowledge Incident", desk.Line("You take it on, unless someone already owns it.")), nil
}

func (s *Service) acknowledge(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	in, err := incidentOf(c)
	if err != nil {
		return none, err
	}
	if in.Status != "open" {
		return none, desk.Refuse("Only an open incident can be acknowledged.")
	}
	if _, err := c.Exec(`UPDATE admin_system_incident SET status = 'acknowledged', acknowledged_at = $2, owner_id = COALESCE(NULLIF(owner_id, ''), $3), updated_at = $2 WHERE id = $1`,
		in.ID, c.Now, c.Person.UserID); err != nil {
		return none, err
	}
	return desk.Answer{Message: in.Reference + " acknowledged.", Redirect: adminops.IncidentsPath + "/" + in.ID},
		audit(c, "admin_ops.incident.acknowledged", "system_incident", in.ID, "", nil)
}

func (s *Service) resolveIncidentDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	in, err := incidentOf(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Resolve "+in.Reference, in.Title, "Resolve",
		desk.Area("note", "What resolved it?", "", false, noteLength, "Kept in the incident's audit history")), nil
}

func (s *Service) resolveIncident(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	in, err := incidentOf(c)
	if err != nil {
		return none, err
	}
	if !desk.Among(in.Status, "acknowledged", "mitigated") {
		return none, desk.Refuse("Acknowledge an incident before resolving it.")
	}
	if _, err := c.Exec(`UPDATE admin_system_incident SET status = 'resolved', resolved_at = $2, updated_at = $2 WHERE id = $1`, in.ID, c.Now); err != nil {
		return none, err
	}
	if err := audit(c, "admin_ops.incident.resolved", "system_incident", in.ID, c.Values.Text("note"), nil); err != nil {
		return none, err
	}
	if err := admins(c); err != nil {
		return none, err
	}
	return desk.Answer{Message: in.Reference + " resolved.", Redirect: adminops.IncidentsPath + "/" + in.ID},
		c.Settle("admin_ops.incident.detected", "system_incident", in.ID)
}

// ── Data repair ─────────────────────────────────────────────────────────────

const (
	repairShown    = 50
	uncostedAtOnce = 200
	longResolved   = 30
)

// find lists the records a repair matches now, each with the words that
// name it; do repairs them, and is empty for one that is referred.
type repair struct{ find, do string }

var repairs = map[string]repair{
	"stale_incident_notifications": {
		find: `SELECT n.id, n.title FROM notification n JOIN admin_system_incident i ON i.id = n.context_id
 WHERE i.status IN ('resolved', 'closed') AND n.source_event_type = 'admin_ops.incident.detected' AND n.status = 'unread' ORDER BY n.created_at DESC`,
		do: `UPDATE notification SET status = 'archived', read_at = $2, updated_at = $2 WHERE id = ANY ($1)`,
	},
	"long_resolved_incidents": {
		find: `SELECT id, reference || ': ' || title FROM admin_system_incident WHERE status = 'resolved' AND resolved_at < now() - interval '` + strconv.Itoa(longResolved) + ` days' ORDER BY resolved_at`,
		do:   `UPDATE admin_system_incident SET status = 'closed', updated_at = $2 WHERE id = ANY ($1)`,
	},
	"uncosted_scheduled_activities": {
		find: `SELECT a.id, concat_ws(' · ', COALESCE(NULLIF(a.activity_name_snapshot, ''), replace(a.activity_type, '_', ' ')), s.name, to_char(a.scheduled_date, 'DD Mon YYYY'))
 FROM activity a LEFT JOIN school s ON s.id = a.school_id WHERE a.deleted_at IS NULL AND a.status IN ('scheduled', 'rescheduled') AND a.cost_missing
 ORDER BY a.created_at DESC LIMIT ` + strconv.Itoa(uncostedAtOnce),
	},
}

func repairOf(c *desk.Call) (adminops.Repair, repair, desk.Choices, error) {
	r, known := repairs[c.Args[0]]
	spec, listed := adminops.RepairNamed(c.Args[0])
	if !known || !listed {
		return spec, r, nil, desk.Refuse("No such repair: %s", c.Args[0])
	}
	records, err := c.Pairs(r.find)
	return spec, r, records, err
}

func (s *Service) repairDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	spec, _, records, err := repairOf(c)
	if err != nil {
		return nil, err
	}
	if err := c.AuditAlone(desk.Row{Action: "admin_ops.repair.dry_run", Kind: "data_repair", ID: spec.Key, Actor: c.Person.UserID, Role: rbac.Admin,
		Payload: map[string]any{"affected": len(records)}}); err != nil {
		return nil, err
	}
	title, matched := "Impact Preview — "+spec.Title, strconv.Itoa(len(records))+" record(s) match. "+spec.Outcome
	if len(records) == 0 {
		return desk.Informs(title, matched, desk.Line("Nothing matches — there is nothing to repair.")), nil
	}
	items := []*desk.Item{}
	for _, r := range records[:min(len(records), repairShown)] {
		items = append(items, desk.Line(r[1]))
	}
	if len(records) > repairShown {
		items = append(items, desk.Note("Showing the first "+strconv.Itoa(repairShown)+".", ""))
	}
	if spec.Referral != "" {
		items = append(items, desk.Note(spec.Referral, "caution"))
	}
	submit := "Refer for Correction"
	if spec.Automatic {
		submit = "Apply Repair"
	}
	return desk.Form(title, matched, submit, append(items, desk.Input("text", "reason", "Why is this repair being made?", "", true))...), nil
}

func (s *Service) repair(c *desk.Call) (desk.Answer, error) {
	none, reason := desk.Answer{}, c.Values.Text("reason")
	if reason == "" {
		return none, desk.Refuse("A repair requires a reason — it is audit evidence.")
	}
	spec, r, records, err := repairOf(c)
	if err != nil {
		return none, err
	}
	if !spec.Automatic {
		today := c.Today()
		reference, err := newItem(c, work{title: fmt.Sprintf("Refer for correction: %s (%d record(s))", spec.Title, len(records)), category: "data_repair", severity: "medium",
			description: spec.Description + "\n\n" + spec.Referral, next: "Contact the owning role", on: &today})
		if err != nil {
			return none, err
		}
		return desk.Answer{Message: fmt.Sprintf("%d record(s) referred — %s is in Admin My Plan.", len(records), reference), Redirect: adminops.RepairPath},
			audit(c, "admin_ops.repair.referred", "data_repair", spec.Key, reason, map[string]any{"affected": len(records), "work_item": reference})
	}
	changed := int64(0)
	if len(records) > 0 {
		ids := []string{}
		for _, x := range records {
			ids = append(ids, x[0])
		}
		if changed, err = c.Exec(r.do, ids, c.Now); err != nil {
			return none, err
		}
	}
	left, err := c.Pairs(r.find)
	if err != nil {
		return none, err
	}
	said := fmt.Sprintf("Repaired %d record(s); verification found none left.", changed)
	if len(left) > 0 {
		said = fmt.Sprintf("Repaired %d record(s), but %d still match — investigate before re-running.", changed, len(left))
	}
	return desk.Answer{Message: said, Redirect: adminops.RepairPath},
		audit(c, "admin_ops.repair.applied", "data_repair", spec.Key, reason, map[string]any{"affected": len(records), "changed": changed, "remaining_after": len(left)})
}

func words(list ...string) string {
	kept := []string{}
	for _, w := range list {
		if w != "" {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " · ")
}
