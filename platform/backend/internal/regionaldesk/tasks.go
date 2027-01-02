package regionaldesk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/extrawork"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const tasksPage = root + "/tasks"

func (s *Service) taskRoutes() []desk.Route {
	at := tasksPage + "/" + id
	return []desk.Route{
		{Path: tasksPage + "/assign", Drawer: assignForm, Save: s.saveTask},
		{Path: tasksPage + "/follow-up", Drawer: followForm, Save: s.saveTask},
		{Path: tasksPage + "/raise", Drawer: s.raiseForm, Save: s.saveRaise},
		{Path: at + "/close", Drawer: closeGapForm, Save: s.saveClose},
		{Path: at + "/follow-up", Drawer: followForm, Save: s.saveTask},
		{Path: at + "/acknowledge", Drawer: s.plain("Acknowledge", "You have read it and will do it.", "Acknowledge"), Save: s.moves("acknowledge", "Acknowledged.")},
		{Path: at + "/start", Drawer: s.plain("Start", "You are working on it now.", "Start"), Save: s.moves("start", "Started.")},
		{Path: at + "/progress", Drawer: progressForm, Save: saveProgress},
		{Path: at + "/submit", Drawer: submitForm, Save: s.submitGap},
		{Path: at + "/return", Drawer: returnForm, Save: s.moves("return", "Returned for correction.")},
		{Path: at + "/accept", Drawer: s.acceptForm, Save: s.acceptGap},
		{Path: at + "/cancel", Drawer: cancelForm, Save: s.moves("cancel", "Cancelled.")},
		{Path: at + "/remind", Drawer: remindForm("Send reminder", "Send reminder"), Save: saveNudge("reminder")},
		{Path: at + "/request-progress", Drawer: remindForm("Request progress", "Request progress"), Save: saveNudge("progress_request")},
	}
}

var urgencies = desk.Choices{{"normal", "Normal"}, {"high", "High"}, {"urgent", "Urgent"}}

// reports are a region's direct reports who can be given a task.
func reports(c *desk.Call, a *orgstructure.Access, r orgstructure.Region) []orgstructure.Appointment {
	return slices.DeleteFunc(a.Structure.Reports(r.ID), func(x orgstructure.Appointment) bool { return !x.Working || x.UserID == c.Person.UserID })
}

func reportChoices(list []orgstructure.Appointment) desk.Choices {
	out := desk.Choices{}
	for _, x := range list {
		if !out.Has(x.UserID) {
			out = append(out, [2]string{x.UserID, x.Name + " (" + x.Position.Title + ", " + x.Scope() + ")"})
		}
	}
	return out
}

// strategic are the year's published strategic priorities, which a task or a
// regional priority may belong to.
func strategic(c *desk.Call) (desk.Choices, error) {
	type line struct{ ID, Title string }
	list, err := desk.Rows[line](c, `SELECT id, title FROM hr_strategic_priority WHERE fy = $1 AND status = 'published' ORDER BY sequence, title, id`, year(c))
	out := desk.Choices{}
	for _, x := range list {
		out = append(out, [2]string{x.ID, x.Title})
	}
	return out, err
}

func assignForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	return taskForm(c, "Assign task", "Assign task", "", "")
}

func followForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	title, person := "", c.Query.Get("person")
	if len(c.Args) > 0 {
		t, err := readTask(c, c.Args[0], false)
		if err != nil {
			return nil, err
		}
		if t.Assigner != c.Person.UserID && !t.leads {
			return nil, desk.Refuse(desk.NoPage)
		}
		c.Query.Set("region", t.Region)
		title, person = "Follow up: "+t.Title, t.Assignee
	}
	return taskForm(c, "Follow up", "Send follow-up", title, person)
}

func taskForm(c *desk.Call, heading, submit, title, person string) (*screensv1.PageDrawer, error) {
	a, r, err := region(c, orgstructure.TasksAssign)
	if err != nil {
		return nil, err
	}
	if person == "" {
		person = c.Query.Get("person")
	}
	goals, err := strategic(c)
	if err != nil {
		return nil, err
	}
	if n := []rune(title); len(n) > 200 {
		title = string(n[:200])
	}
	return desk.Form(heading, r.Name, submit, desk.Select("person", "Responsible employee", person, true, reportChoices(reports(c, a, r)).Options("Choose a direct report")),
		desk.Input("text", "title", "Title", title, true), desk.Area("description", "Description", "", true, 4000, ""), desk.Input("text", "deliverable", "Expected deliverable", "", true),
		desk.Checks("countries", "Countries", nil, countryChoices(a.Countries(r.ID, orgstructure.TasksAssign)).Options("")), desk.Line("Leave the countries empty for the person's whole scope."),
		desk.Select("priority", "Related priority", "", false, goals.Options("None")), desk.Day("due_date", "Due date", "", true, ""), desk.Select("urgency", "Urgency", "normal", true, urgencies.Options("")),
		desk.Tick("evidence", "Evidence is required to submit", true, ""), pickFile("attachment", "Attachment", "Optional. A document, sheet, presentation or photo.")), nil
}

func (s *Service) saveTask(c *desk.Call) (desk.Answer, error) {
	_, out, err := s.create(c, "", "")
	return out, err
}

// create gives a task and answers with its id. follows is the earlier task it
// comes from, and heading what the person is told; both may be empty.
func (s *Service) create(c *desk.Call, follows, heading string) (string, desk.Answer, error) {
	none := desk.Answer{}
	if len(c.Args) > 0 {
		t, err := readTask(c, c.Args[0], false)
		if err != nil {
			return "", none, err
		}
		if t.Assigner != c.Person.UserID && !t.leads {
			return "", none, desk.Refuse(desk.NoPage)
		}
		follows = t.ID
		c.Query.Set("region", t.Region)
	}
	a, r, err := region(c, orgstructure.TasksAssign)
	if err != nil {
		return "", none, err
	}
	list := reports(c, a, r)
	i := slices.IndexFunc(list, func(x orgstructure.Appointment) bool { return x.UserID == c.Values.Text("person") })
	if i < 0 {
		return "", none, desk.Refuse("Choose one of the region's direct reports.")
	}
	who := list[i]
	title, err := must(c, "title", "Give the task a title.", 200)
	if err != nil {
		return "", none, err
	}
	what, err := must(c, "description", "Say what is asked.", 4000)
	if err != nil {
		return "", none, err
	}
	deliverable, err := must(c, "deliverable", "Say what should be delivered.", 255)
	if err != nil {
		return "", none, err
	}
	countries, err := chosen(c, "countries", a.Countries(r.ID, orgstructure.TasksAssign))
	if err != nil {
		return "", none, err
	}
	for _, x := range countries {
		if !slices.Contains(who.Countries, x) {
			return "", none, desk.Refuse("%s does not work in %s. Choose countries in their scope.", who.Name, x.Name)
		}
	}
	due, err := day(c, "due_date", "Set a due date.")
	if err != nil {
		return "", none, err
	}
	if due.Before(c.Today()) {
		return "", none, desk.Refuse("Set a due date from today on.")
	}
	urgency := c.Values.Text("urgency")
	if !urgencies.Has(urgency) {
		return "", none, desk.Refuse("Choose how urgent it is.")
	}
	priority := c.Values.Text("priority")
	if priority != "" {
		goals, err := strategic(c)
		if err != nil {
			return "", none, err
		}
		if !goals.Has(priority) {
			return "", none, desk.Refuse("Choose a priority from the list.")
		}
	}
	// The assignment's country is the existing column's: the person's own.
	made, in, reason := cuid.New(), "", ""
	if _, err := c.One(`SELECT country FROM staff_profile WHERE user_id = $1 AND deleted_at IS NULL ORDER BY id LIMIT 1`, []any{who.UserID}, &in); err != nil {
		return "", none, err
	}
	if follows != "" {
		reason = "Follow-up on an earlier task"
	}
	if _, err := c.Exec(`INSERT INTO hr_extra_assignment (id, created_at, updated_at, fy, title, instruction, reason, category, linked_priority_id, linked_milestone_id, linked_activity_id, assigner_id, assigner_role,
  assignee_id, assignee_role, supervising_pl_id, country, due_date, expected_output, output_unit, evidence_required, reviewer_id, complexity, urgency, status, outcome, evidence_note, evidence_uri, return_reason, return_count, verified_by, cancel_reason)
VALUES ($1, $2, $2, $3, $4, $5, $6, 'leadership', NULLIF($7, ''), NULL, '', $8, $9, $10, $11, '', $12, $13, $14, '', $15, $8, 'medium', $16, 'assigned', '', '', '', '', 0, '', '')`,
		made, c.Now, schooldirectory.FYOfDay(due), title, what, reason, priority, c.Person.UserID, c.Person.ActiveRole, who.UserID, who.Position.Role, in, due, deliverable, c.Values.On("evidence"), urgency); err != nil {
		return "", none, err
	}
	if _, err := c.Exec(`INSERT INTO org_structure.task (task_id, region_id, follows_task_id, created_by, created_at) VALUES ($1, $2::uuid, NULLIF($3, ''), $4, $5)`, made, r.ID, follows, c.Person.UserID, c.Now); err != nil {
		return "", none, err
	}
	for _, x := range countries {
		if _, err := c.Exec(`INSERT INTO org_structure.task_country (task_id, country_id) VALUES ($1, $2::uuid)`, made, x.ID); err != nil {
			return "", none, err
		}
	}
	if err := event(c, made, "assigned", ""); err != nil {
		return "", none, err
	}
	if follows != "" {
		if err := event(c, follows, "follow_up", title); err != nil {
			return "", none, err
		}
	}
	if err := s.attach(c, made, "attachment", "brief"); err != nil {
		return "", none, err
	}
	level := "normal"
	if urgency != "normal" {
		level = "high"
	}
	if heading == "" {
		heading = "Task from the Regional Vice President"
	}
	if follows != "" && heading == "Task from the Regional Vice President" {
		heading = "Follow-up from the Regional Vice President"
	}
	if err := c.Trigger(desk.Notice{Event: "regional_task.assigned", Category: "extra_work", Priority: level, Title: heading,
		Body: title + ". Due " + dayWords(due) + ".", Kind: "extra_assignment", ID: made, Sender: c.Person.UserID}, who.UserID); err != nil {
		return "", none, err
	}
	return made, desk.Answer{Message: "Task assigned to " + who.Name + ".", Redirect: tasksPage + "/" + made}, c.Audit("regional_task.assigned", "ExtraAssignment", made, map[string]any{"title": title, "assignee": who.UserID, "position": who.Position.Key,
		"region": r.Name, "countries": orgstructure.IDs(countries), "due_date": due.Format(time.DateOnly), "follows": follows})
}

func event(c *desk.Call, task, kind, body string) error {
	_, err := c.Exec(`INSERT INTO org_structure.task_event (task_id, kind, body, by_user_id, at) VALUES ($1, $2, $3, $4, $5)`, task, kind, body, c.Person.UserID, c.Now)
	return err
}

func (s *Service) attach(c *desk.Call, task, field, part string) error {
	file, err := s.takeFile(c, field)
	if err != nil || file.Stored == "" {
		return err
	}
	_, err = c.Exec(`INSERT INTO org_structure.task_file (task_id, file_name, stored_name, content_type, part, by_user_id, at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		task, file.Name, file.Stored, file.MIME, part, c.Person.UserID, c.Now)
	return err
}

type task struct {
	ID, Region, Title, Assigner, Assignee, Reviewer, Status string
	Due                                                     time.Time
	EvidenceRequired                                        bool
	// leads is whether the reader is the task's region's RVP.
	leads bool
}

// readTask is a regional task the reader is part of; anyone else is told
// nothing about it.
func readTask(c *desk.Call, ref string, lock bool) (task, error) {
	var t task
	sql := `SELECT x.id, t.region_id::text, x.title, x.assigner_id, x.assignee_id, x.reviewer_id, x.status, x.due_date, x.evidence_required
 FROM hr_extra_assignment x JOIN org_structure.task t ON t.task_id = x.id WHERE x.id = $1 AND NOT EXISTS (SELECT 1 FROM program_lead.follow_up f WHERE f.task_id = x.id)`
	if lock {
		sql += ` FOR UPDATE OF x`
	}
	found, err := c.One(sql, []any{ref}, &t.ID, &t.Region, &t.Title, &t.Assigner, &t.Assignee, &t.Reviewer, &t.Status, &t.Due, &t.EvidenceRequired)
	if err != nil {
		return t, err
	}
	if found {
		a, err := access(c)
		if err != nil {
			return t, err
		}
		t.leads = a.Leads(t.Region)
	}
	if !found || !t.leads && !desk.Among(c.Person.UserID, t.Assigner, t.Assignee, t.Reviewer) {
		return t, desk.Refuse("This task is not open to you.")
	}
	return t, nil
}

func (t task) open() bool { return t.Status != "verified" && t.Status != "cancelled" }

func (s *Service) plain(title, about, submit string) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		t, err := readTask(c, c.Args[0], false)
		if err != nil {
			return nil, err
		}
		return desk.Form(title, t.Title, submit, desk.Line(about)), nil
	}
}

func progressForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := readTask(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Update progress", t.Title, "Send update", desk.Area("note", "What is done and what is left", "", true, 2000, "")), nil
}

func saveProgress(c *desk.Call) (desk.Answer, error) {
	t, err := readTask(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if t.Assignee != c.Person.UserID {
		return desk.Answer{}, desk.Refuse("Only the person responsible reports progress.")
	}
	if !t.open() || t.Status == "submitted" {
		return desk.Answer{}, desk.Refuse("This task is not in progress.")
	}
	note, err := must(c, "note", "Say what is done and what is left.", 2000)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := event(c, t.ID, "progress_update", note); err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: "regional_task.progress", Category: "extra_work", Priority: "normal", Title: "Progress on a task", Body: t.Title + ": " + cut(note, 180), Kind: "extra_assignment", ID: t.ID, Sender: c.Person.UserID}, t.Assigner)
	return desk.Answer{Message: "Update sent."}, c.Audit("regional_task.progress", "ExtraAssignment", t.ID, map[string]any{"note": cut(note, 200)})
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func submitForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := readTask(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	if g, about, err := gapOf(c, t.ID); err != nil {
		return nil, err
	} else if about && g.Ask == "explain" {
		return explainForm(c, t), nil
	}
	help := "Optional."
	if t.EvidenceRequired {
		help = "This task needs evidence: a file, a link or a note."
	}
	return desk.Form("Submit", t.Title, "Submit for review", desk.Area("outcome", "What was delivered", "", true, 4000, ""), pickFile("evidence_file", "Evidence file", help),
		desk.Input("text", "evidence_uri", "Evidence link", "", false), desk.Area("evidence_note", "Evidence note", "", false, 2000, "")), nil
}

func returnForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := readTask(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Return for correction", t.Title, "Return", desk.Area("reason", "What to correct", "", true, 2000, "")), nil
}

func (s *Service) acceptForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := readTask(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	g, about, err := gapOf(c, t.ID)
	if err != nil {
		return nil, err
	}
	if about {
		now, better, err := s.look(c, t.ID)
		if err != nil {
			return nil, err
		}
		if now != nil {
			g.Latest = now
		}
		if better {
			return desk.Form("Accept", t.Title, "Accept", figures(g), desk.Note("The figure is right again. Accepting this closes it as solved.", "success"), desk.Area("note", "Comment", "", false, 1000, "")), nil
		}
		return desk.Form("Accept", t.Title, "Accept", figures(g), desk.Note("The figure is not right yet, so this closes the follow-up and not the problem. To ask for more, return it instead.", "warning"),
			desk.Select("end", "The problem", regional.Watching, true, endings.Options("")), desk.Area("note", "Comment", "", false, 1000, "")), nil
	}
	return desk.Form("Accept", t.Title, "Accept", desk.Area("note", "Comment", "", false, 1000, "")), nil
}

func cancelForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := readTask(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Cancel task", t.Title, "Cancel task", desk.Area("reason", "Reason", "", true, 1000, "")), nil
}

// moves is one transition of the existing engine, told in the region's words.
func (s *Service) moves(action, done string) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		none := desk.Answer{}
		t, err := readTask(c, c.Args[0], true)
		if err != nil {
			return none, err
		}
		values := map[string]string{}
		for k, v := range c.Values {
			values[k] = v
		}
		if action == "submit" {
			if u := c.Values.Text("evidence_uri"); u != "" && (!strings.HasPrefix(u, "https://") || len(u) > 500) {
				return none, desk.Refuse("Give the evidence link as an address that starts with https://.")
			}
			// A file is evidence as good as a note: the engine asks for one.
			if c.Values.Text("evidence_file") != "" && c.Values.Text("evidence_note") == "" {
				values["evidence_note"] = "See the attached file."
			}
		}
		if action == "cancel" && c.Values.Text("reason") == "" {
			return none, desk.Refuse("Say why it is cancelled.")
		}
		err = s.Work.Move(c, c.Tx(), c.Person.UserID, t.ID, action, values, c.Now)
		var refused *extrawork.Refusal
		if errors.As(err, &refused) {
			return none, desk.Refuse("%s", refused.Message)
		}
		if err != nil {
			return none, err
		}
		if action == "submit" {
			if err := s.attach(c, t.ID, "evidence_file", "evidence"); err != nil {
				return none, err
			}
		}
		tell := func(event, title, body, level string, to string) {
			c.Tells(desk.Notice{Event: "regional_task." + event, Category: "extra_work", Priority: level, Title: title, Body: body, Kind: "extra_assignment", ID: t.ID, Sender: c.Person.UserID}, to)
		}
		switch action {
		case "acknowledge":
			tell("acknowledged", "Task acknowledged", t.Title, "normal", t.Assigner)
		case "submit":
			tell("submitted", "Task submitted for your review", t.Title, "high", t.Reviewer)
		case "return":
			tell("returned", "Task returned for correction", t.Title+": "+cut(c.Values.Text("reason"), 180), "high", t.Assignee)
		case "verify":
			tell("accepted", "Task accepted", t.Title, "normal", t.Assignee)
		case "cancel":
			tell("cancelled", "Task cancelled", t.Title+": "+cut(c.Values.Text("reason"), 180), "normal", t.Assignee)
		}
		return desk.Answer{Message: done}, c.Audit("regional_task."+action, "ExtraAssignment", t.ID, map[string]any{"note": cut(c.Values.Text("reason")+c.Values.Text("outcome")+c.Values.Text("note"), 200)})
	}
}

func remindForm(title, submit string) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		t, err := readTask(c, c.Args[0], false)
		if err != nil {
			return nil, err
		}
		return desk.Form(title, t.Title, submit, desk.Area("note", "Message", "", false, 1000, "")), nil
	}
}

// saveNudge is a reminder or a request for progress: one each day at most.
func saveNudge(kind string) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		none := desk.Answer{}
		t, err := readTask(c, c.Args[0], true)
		if err != nil {
			return none, err
		}
		if t.Assigner != c.Person.UserID && !t.leads {
			return none, desk.Refuse("You did not assign this task.")
		}
		if !t.open() || t.Status == "submitted" {
			return none, desk.Refuse("Nothing is owed on this task now.")
		}
		if sent, err := c.One(`SELECT true FROM org_structure.task_event WHERE task_id = $1 AND kind = $2 AND at > $3 LIMIT 1`, []any{t.ID, kind, c.Now.Add(-12 * time.Hour)}, new(bool)); err != nil {
			return none, err
		} else if sent {
			return none, desk.Refuse("You sent this less than 12 hours ago.")
		}
		note := cut(c.Values.Text("note"), 1000)
		if err := event(c, t.ID, kind, note); err != nil {
			return none, err
		}
		title, done := "Reminder: "+t.Title, "Reminder sent."
		if kind == "progress_request" {
			title, done = "Progress asked for: "+t.Title, "Progress asked for."
		}
		if err := c.Trigger(desk.Notice{Event: "regional_task." + kind, Category: "extra_work", Priority: "high", Title: cut(title, 200), Body: strings.TrimSpace("Due " + dayWords(t.Due) + ". " + note), Kind: "extra_assignment", ID: t.ID, Sender: c.Person.UserID}, t.Assignee); err != nil {
			return none, err
		}
		return desk.Answer{Message: done}, c.Audit("regional_task."+kind, "ExtraAssignment", t.ID, map[string]any{"note": cut(note, 200)})
	}
}

// Sweep is the daily work no person starts: staff records follow an
// appointment that took effect, and a task that became overdue is said once
// to the person responsible and to who assigned it.
func Sweep(ctx context.Context, d *desk.Desk, figures *regional.Service) error {
	c := d.System(ctx)
	if err := watch(c, figures); err != nil {
		return err
	}
	c.Q = c.Pool
	if err := brief(c, figures); err != nil {
		return err
	}
	return c.InTx(func() error {
		if err := lock(c); err != nil {
			return err
		}
		if err := ReportingLines(c, c.Q, c.Today(), c.Now, func(l Line) error {
			return c.AuditRow(desk.Row{Action: "org.supervisor_set", Kind: "StaffProfile", ID: l.Staff, System: true, NoRole: true, Payload: map[string]any{"supervisor_id": l.Supervisor, "previous_supervisor_id": l.Before, "source": "regional structure"}})
		}); err != nil {
			return err
		}
		type late struct {
			ID, Title, Assigner, Assignee string
			Due                           time.Time
		}
		list, err := desk.Rows[late](c, `SELECT x.id, x.title, x.assigner_id, x.assignee_id, x.due_date FROM hr_extra_assignment x JOIN org_structure.task t ON t.task_id = x.id
 WHERE x.status NOT IN ('submitted', 'verified', 'cancelled') AND x.due_date < $1::date
   AND NOT EXISTS (SELECT 1 FROM program_lead.follow_up f WHERE f.task_id = x.id)
   AND NOT EXISTS (SELECT 1 FROM org_structure.task_event e WHERE e.task_id = x.id AND e.kind = 'reminder' AND e.at::date > x.due_date) ORDER BY x.due_date, x.id LIMIT 500`, c.Today())
		if err != nil {
			return err
		}
		for _, x := range list {
			if _, err := c.Exec(`INSERT INTO org_structure.task_event (task_id, kind, body, by_user_id, at) VALUES ($1, 'reminder', 'Overdue: sent by the platform', $2, $3)`, x.ID, x.Assigner, c.Now); err != nil {
				return err
			}
			if err := c.Trigger(desk.Notice{Event: "regional_task.overdue", Category: "extra_work", Priority: "high", Title: "Task overdue", Body: fmt.Sprintf("%s was due %s.", x.Title, dayWords(x.Due)), Kind: "extra_assignment", ID: x.ID}, x.Assignee, x.Assigner); err != nil {
				return err
			}
		}
		return nil
	})
}
