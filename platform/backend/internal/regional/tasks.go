package regional

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
)

// Task is a regional task: the existing assignment (hr_extra_assignment)
// and where it applies.
type Task struct {
	ID, RegionID, FY, Title, Instruction, Expected, Urgency, Status string
	Assigner, AssignerName, Assignee, AssigneeName, Reviewer        string
	Due                                                             time.Time
	EvidenceRequired                                                bool
	Outcome, Evidence, EvidenceURI, ReturnReason                    string
	Goal, Follows                                                   string
	Submitted, Verified                                             *time.Time
	Created                                                         time.Time
	Countries                                                       []string
}

const taskSQL = `SELECT x.id, t.region_id::text, x.fy, x.title, x.instruction, x.expected_output, x.urgency, x.status, x.assigner_id, COALESCE(au.name, ''),
  x.assignee_id, COALESCE(eu.name, ''), x.reviewer_id, x.due_date, x.evidence_required, x.outcome, x.evidence_note, x.evidence_uri, x.return_reason,
  COALESCE(sp.title, ''), COALESCE(t.follows_task_id, ''), x.submitted_at, x.verified_at, x.created_at,
  ARRAY(SELECT c.name FROM org_structure.task_country tc JOIN country_registry.country c ON c.id = tc.country_id WHERE tc.task_id = x.id ORDER BY c.name)::text[]
 FROM hr_extra_assignment x JOIN org_structure.task t ON t.task_id = x.id LEFT JOIN "user" au ON au.id = x.assigner_id LEFT JOIN "user" eu ON eu.id = x.assignee_id
 LEFT JOIN hr_strategic_priority sp ON sp.id = x.linked_priority_id WHERE NOT EXISTS (SELECT 1 FROM program_lead.follow_up f WHERE f.task_id = x.id) AND `

func (v *view) readTasks(where string, args ...any) ([]Task, error) {
	rows, err := v.s.db.Query(v.ctx, taskSQL+where, args...)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the tasks: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Task])
}

var taskStates = map[string][2]string{"assigned": {"Assigned", "info"}, "acknowledged": {"Acknowledged", "info"}, "in_progress": {"In progress", "info"},
	"submitted": {"Waiting for review", "warning"}, "returned": {"Returned", "danger"}, "verified": {"Accepted", "success"}, "cancelled": {"Cancelled", "neutral"}}

var urgencies = desk.Choices{{"normal", "Normal"}, {"high", "High"}, {"urgent", "Urgent"}}

func (t Task) open() bool { return t.Status != "verified" && t.Status != "cancelled" }

// overdue is work still owed by the holder after its day.
func (t Task) overdue(today time.Time) bool {
	return t.open() && t.Status != "submitted" && t.Due.Before(today)
}

func (t Task) state(today time.Time) *screensv1.PageCell {
	if t.overdue(today) {
		return badge("Overdue", "danger")
	}
	s, ok := taskStates[t.Status]
	if !ok {
		return badge(t.Status, "neutral")
	}
	return badge(s[0], s[1])
}

func (t Task) scope(region string) string {
	if len(t.Countries) == 0 {
		return region
	}
	return strings.Join(t.Countries, ", ")
}

// concerns is whether a person may read the task: the two it is between, the
// reviewer, and the region's RVP.
func (v *view) concerns(t Task) bool {
	return v.Leads(t.RegionID) || slices.Contains([]string{t.Assigner, t.Assignee, t.Reviewer}, v.Person.UserID)
}

// tasks is the region's tasks for the RVP, and a holder's own for the rest.
func (v *view) tasks(args []string) (*screensv1.GetPageResponse, error) {
	if len(args) == 1 && args[0] != "" {
		return v.task(args[0])
	}
	if len(args) > 1 {
		return nil, pagegate.ErrNotAvailable
	}
	where, about := "t.region_id = $1::uuid AND x.fy = $2 AND x.assignee_id = $3", "What the Regional Vice President asked of you, and where each stands."
	params := []any{v.region.ID, v.fy, v.Person.UserID}
	if v.leads() {
		where, params = "t.region_id = $1::uuid AND x.fy = $2", params[:2]
		about = "What you asked of your direct reports, and where each stands."
	}
	list, err := v.readTasks(where+" ORDER BY x.status IN ('verified', 'cancelled'), x.due_date, x.created_at, x.id", params...)
	if err != nil {
		return nil, err
	}
	gaps, err := v.gapsOf(list)
	if err != nil {
		return nil, err
	}
	var waiting, late, open, watched, solved int
	for _, t := range list {
		switch gaps[t.ID].Outcome {
		case Watching:
			watched++
		case Solved:
			solved++
		}
		if t.open() {
			open++
		}
		if t.overdue(v.today) {
			late++
		}
		if t.Status == "submitted" {
			waiting++
		}
	}
	shown := list[:0:0]
	state := v.query.Get("state")
	for _, t := range list {
		if state == "" || state == "open" && t.open() || state == "overdue" && t.overdue(v.today) || state == t.Status || state != "" && state == gaps[t.ID].Outcome {
			if who := v.query.Get("person"); who == "" || who == t.Assignee {
				shown = append(shown, t)
			}
		}
	}
	h := v.header("Follow-ups", about)
	if v.may(orgstructure.TasksAssign) {
		h.Actions = append(h.Actions, desk.Button("Follow up", v.at(Root+"/tasks/follow-up"), false))
		h.Actions = append(h.Actions, desk.Button("Assign task", v.at(Root+"/tasks/assign"), true))
	}
	filter := &screensv1.PageFilter{Name: "state", Label: "State", Value: state, Options: []*screensv1.PageFilterOption{{Label: "Every state"}, {Value: "open", Label: "Open"},
		{Value: "overdue", Label: "Overdue"}, {Value: "submitted", Label: "Waiting for review"}, {Value: "returned", Label: "Returned"}, {Value: "verified", Label: "Accepted"}, {Value: Watching, Label: "Closed, still watched"}, {Value: Solved, Label: "Solved"}, {Value: Closed, Label: "Closed by decision"}, {Value: "cancelled", Label: "Cancelled"}}}
	return v.answer(h, v.filters(false, filter), strip("",
		metric("Open", count(open), "Asked and not yet accepted", v.at(v.path, "state", "open")),
		metric("Overdue", count(late), "Past the due date", v.at(v.path, "state", "overdue")),
		metric("Waiting for review", count(waiting), "Answered, for the RVP to read", v.at(v.path, "state", "submitted")),
		metric("Closed, still watched", count(watched), "Answered, and the figure is not right yet", v.at(v.path, "state", Watching)),
		metric("Solved", count(solved), "The figure is right again", v.at(v.path, "state", Solved))),
		v.taskTable("Follow-ups and tasks", "Nothing here.", shown, v.leads(), gaps)), nil
}

// taskTable is a list of tasks, with the problem each is about where gaps
// holds one.
func (v *view) taskTable(title, empty string, list []Task, who bool, gaps map[string]Gap) *screensv1.PageBlock {
	columns := []*screensv1.PageColumn{col("Task")}
	if who {
		columns = append(columns, col("Responsible"))
	}
	columns = append(columns, col("Due"), col("State"))
	if len(gaps) > 0 {
		columns = append(columns, col("Problem"))
	}
	rows := []*screensv1.PageRow{}
	for _, t := range list {
		r := row(link(t.Title, Root+"/tasks/"+t.ID))
		if who {
			r.Cells = append(r.Cells, cell(t.AssigneeName))
		}
		r.Cells = append(r.Cells, cell(t.Due.Format("2 Jan 2006")), t.state(v.today))
		r.Details = []*screensv1.PageFact{{Label: "Scope", Value: t.scope(v.region.Name)}, {Label: "Urgency", Value: urgencies.Label(t.Urgency)}}
		if g, ok := gaps[t.ID]; ok {
			r.Cells = append(r.Cells, g.solvedCell())
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Figure", Value: g.moved().GetText()})
		} else if len(gaps) > 0 {
			r.Cells = append(r.Cells, cell(none))
		}
		rows = append(rows, r)
	}
	return paged(title, empty, columns, rows, v.query, "tasks_page")
}

var eventWords = map[string]string{"assigned": "Assigned", "reminder": "Reminder sent", "progress_request": "Progress asked for", "progress_update": "Progress",
	"follow_up": "Follow-up", "acknowledged": "Acknowledged", "started": "Started", "submitted": "Submitted", "returned": "Returned for correction",
	"accepted": "Accepted", "cancelled": "Cancelled"}

func (v *view) task(id string) (*screensv1.GetPageResponse, error) {
	list, err := v.readTasks("x.id = $1", id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !v.concerns(list[0]) {
		return nil, pagegate.ErrNotAvailable
	}
	t := list[0]
	region, _ := v.Structure.Region(t.RegionID)
	h := &screensv1.PageHeader{Eyebrow: region.Name, Title: t.Title, BackLabel: "Follow-ups", BackHref: Root + "/tasks",
		Description: "Assigned by " + t.AssignerName + " to " + t.AssigneeName}
	h.Badges = []*screensv1.PageBadge{{Text: t.state(v.today).Text, Tone: t.state(v.today).Tone}}
	do := func(label, action string, primary bool) {
		h.Actions = append(h.Actions, desk.Button(label, Root+"/tasks/"+t.ID+"/"+action, primary))
	}
	if t.Assignee == v.Person.UserID && t.open() && t.Status != "submitted" {
		if t.Status == "assigned" {
			do("Acknowledge", "acknowledge", false)
		}
		if t.Status != "in_progress" {
			do("Start", "start", false)
		}
		do("Update progress", "progress", false)
		do("Submit", "submit", true)
	}
	if t.Reviewer == v.Person.UserID && t.Status == "submitted" {
		do("Return", "return", false)
		do("Accept", "accept", true)
	}
	if t.Assigner == v.Person.UserID && t.open() && t.Status != "submitted" {
		do("Send reminder", "remind", false)
		do("Request progress", "request-progress", false)
	}
	if t.Assigner == v.Person.UserID {
		do("Follow up", "follow-up", false)
		if t.open() {
			do("Cancel", "cancel", false)
		}
	}
	gaps, err := v.gapsOf(list)
	if err != nil {
		return nil, err
	}
	gap, about := gaps[t.ID]
	if about && t.Assigner == v.Person.UserID && t.Status == "verified" && gap.Ask != "correct" && gap.Outcome != Solved {
		h.Actions = append(h.Actions, raiseAgain(t, gap, v.codeOf(t.Countries)))
	}
	if about && t.Assigner == v.Person.UserID && gap.Outcome == Watching {
		do("Close by decision", "close", false)
	}
	facts := []*screensv1.PageFact{{Label: "Responsible", Value: t.AssigneeName}, {Label: "Scope", Value: t.scope(region.Name)}, {Label: "Due", Value: t.Due.Format("2 Jan 2006")},
		{Label: "Urgency", Value: urgencies.Label(t.Urgency)}, {Label: "Expected deliverable", Value: orNone(t.Expected)},
		{Label: "Related priority", Value: orNone(t.Goal)}, {Label: "Evidence", Value: map[bool]string{true: "Required", false: "Optional"}[t.EvidenceRequired]}}
	items := []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{Text: t.Instruction}}}
	say := func(heading, text string) {
		if text != "" {
			items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Heading{Heading: heading}}, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: text}})
		}
	}
	if t.Status == "returned" {
		say("What to correct", t.ReturnReason)
	}
	say("Outcome", t.Outcome)
	say("Evidence", strings.TrimSpace(t.Evidence+" "+t.EvidenceURI))
	files, err := v.taskFiles(t.ID)
	if err != nil {
		return nil, err
	}
	history, err := v.taskHistory(t.ID)
	if err != nil {
		return nil, err
	}
	if t.Follows != "" {
		facts = append(facts, &screensv1.PageFact{Label: "Follows up", Value: "Earlier task", Href: Root + "/tasks/" + t.Follows})
	}
	var problem *screensv1.PageBlock
	if about {
		problem = gap.panel()
	}
	return v.answer(h, problem, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Facts{Facts: &screensv1.PageFacts{Facts: facts}}},
		&screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "What is asked", Items: items}}}, files, history), nil
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return none
	}
	return s
}

func (v *view) taskFiles(id string) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT f.id::text, f.file_name, f.part, COALESCE(u.name, ''), f.at FROM org_structure.task_file f LEFT JOIN "user" u ON u.id = f.by_user_id
 WHERE f.task_id = $1 ORDER BY f.at, f.id`, id)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a task's files: %w", err)
	}
	var file, name, part, who string
	var at time.Time
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&file, &name, &part, &who, &at}, func() error {
		as := "Attached to the task"
		if part == "evidence" {
			as = "Evidence"
		}
		out = append(out, row(link(name, Root+"/tasks/"+id+"/files/"+file), cell(as), cell(who), cell(when(&at))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a task's files: %w", err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return table("Files", "", []*screensv1.PageColumn{col("File"), col("As"), col("By"), col("Date")}, out), nil
}

func (v *view) taskHistory(id string) (*screensv1.PageBlock, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT e.kind, e.body, COALESCE(u.name, ''), e.at FROM org_structure.task_event e LEFT JOIN "user" u ON u.id = e.by_user_id
 WHERE e.task_id = $1 ORDER BY e.at DESC, e.id`, id)
	if err != nil {
		return nil, fmt.Errorf("regional: reading a task's history: %w", err)
	}
	var kind, body, who string
	var at time.Time
	out := []*screensv1.PageRow{}
	if _, err := pgx.ForEachRow(rows, []any{&kind, &body, &who, &at}, func() error {
		out = append(out, row(cell(at.In(zone).Format("2 Jan 2006 15:04")), cell(eventWords[kind]), cell(who), cell(orNone(body))))
		return nil
	}); err != nil {
		return nil, fmt.Errorf("regional: reading a task's history: %w", err)
	}
	return table("History", "Nothing recorded yet.", []*screensv1.PageColumn{col("When"), col("What"), col("By"), col("Note")}, out), nil
}

// Load is a person's open and overdue regional tasks.
type load struct{ Open, Overdue, Waiting int }

// loads counts the same tasks as the Tasks page: those of the year, without
// the follow-ups the Regional Program Lead sends, which are on that role's
// own pages.
func (v *view) loads() (map[string]load, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT x.assignee_id, count(*), count(*) FILTER (WHERE x.status <> 'submitted' AND x.due_date < $2::date), count(*) FILTER (WHERE x.status = 'submitted')
 FROM hr_extra_assignment x JOIN org_structure.task t ON t.task_id = x.id WHERE t.region_id = $1::uuid AND x.fy = $3 AND x.status NOT IN ('verified', 'cancelled')
  AND NOT EXISTS (SELECT 1 FROM program_lead.follow_up f WHERE f.task_id = x.id) GROUP BY 1`, v.region.ID, v.today, v.fy)
	if err != nil {
		return nil, fmt.Errorf("regional: counting the tasks: %w", err)
	}
	out := map[string]load{}
	var who string
	var l load
	_, err = pgx.ForEachRow(rows, []any{&who, &l.Open, &l.Overdue, &l.Waiting}, func() error { out[who] = l; return nil })
	return out, err
}

// lastSeen is when each account last used the platform.
func (v *view) lastSeen(ids []string) (map[string]*time.Time, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT id, COALESCE(last_seen_at, last_login_at) FROM "user" WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the last activity: %w", err)
	}
	out := map[string]*time.Time{}
	for rows.Next() {
		var id string
		var at *time.Time
		if err := rows.Scan(&id, &at); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// Advice is what a direct report put to the RVP.
type Advice struct {
	ID, Author, AuthorName, Position, Country, Kind, Title, Body, Status, Response string
	At                                                                             time.Time
}

var adviceKinds = desk.Choices{{"recommendation", "Recommendation"}, {"challenge", "Challenge"}, {"risk", "Risk"}, {"achievement", "Achievement"}}

var adviceStates = map[string][2]string{"open": {"Waiting for the RVP", "warning"}, "accepted": {"Accepted", "success"}, "declined": {"Declined", "danger"},
	"noted": {"Noted", "info"}, "done": {"Done", "success"}}

func (v *view) advice(author string) ([]Advice, error) {
	rows, err := v.s.db.Query(v.ctx, `SELECT r.id::text, r.author_user_id, COALESCE(u.name, ''), r.position_key, COALESCE(c.name, ''), r.kind, r.title, r.body, r.status, r.response, r.created_at
 FROM org_structure.recommendation r LEFT JOIN "user" u ON u.id = r.author_user_id LEFT JOIN country_registry.country c ON c.id = r.country_id
 WHERE r.region_id = $1::uuid AND r.fy = $2 AND ($3 = '' OR r.author_user_id = $3) ORDER BY r.status <> 'open', r.created_at DESC, r.id`, v.region.ID, v.fy, author)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the recommendations: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Advice])
}

func (v *view) adviceTable(title string, list []Advice, who bool) *screensv1.PageBlock {
	columns := []*screensv1.PageColumn{col("Subject"), col("Kind")}
	if who {
		columns = append(columns, col("From"))
	}
	columns = append(columns, col("Scope"), col("Date"), col("Answer"), col("State"))
	rows := []*screensv1.PageRow{}
	for _, a := range list {
		scope := a.Country
		if scope == "" {
			scope = v.region.Name
		}
		r := row(&screensv1.PageCell{Text: a.Title, Strong: true})
		r.Cells = append(r.Cells, cell(adviceKinds.Label(a.Kind)))
		if who {
			r.Cells = append(r.Cells, cell(a.AuthorName))
		}
		s := adviceStates[a.Status]
		r.Cells = append(r.Cells, cell(scope), cell(when(&a.At)), cell(orNone(a.Response)), badge(s[0], s[1]))
		r.Details = []*screensv1.PageFact{{Label: "Details", Value: a.Body}}
		if a.Status == "open" && v.leads() {
			desk.Act(r, desk.Button("Answer", Root+"/recommendations/"+a.ID+"/answer", false))
		}
		rows = append(rows, r)
	}
	return paged(title, "None this year.", columns, rows, v.query, "advice_page")
}
