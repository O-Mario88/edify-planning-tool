package leaddesk

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

// A planning follow-up's answers: the Programme Lead's (acknowledge, ask the
// officer, waiting, return) and the Country Director's (close, cancel,
// escalate). The follow-up closes by itself when its gap clears.

const (
	// schoolAsksAtOnce is how many schools one "Ask <officer>" reaches.
	schoolAsksAtOnce = 25

	notThatLead  = "Only the Programme Lead this was sent to can do that."
	followClosed = "This follow-up is already closed."
	notDirector  = "Only the Country Director can do that."
	noSchoolAsk  = "This gap is not one a school action settles. Say what it is waiting on instead."
	noOfficer    = "This follow-up is about your own or your whole team's schools; open one officer's gap to ask them."
	gapHasNone   = "No school in this gap still needs a school action."
)

type followUp struct {
	ID, Module, Issue, FY, Period, PeriodLabel, Country string
	Start                                               time.Time
	Lead, LeadUser, LeadName, Officer, OfficerName      string
	School, SchoolName, Partner, PartnerName, Activity  string
	Blocker, Status, Key, Instruction, Priority         string
	By, ByName                                          string
	At, Due                                             time.Time
	Reminders, Required, Planned, Remaining, Affected   int
	Live, Overdue                                       *int
	Linked                                              []byte
}

const followUpColumns = `SELECT f.id, f.module, f.issue_type, f.fy, f.period_type, f.period_label, f.country, f.period_start,
  f.program_lead_staff_id, f.program_lead_user_id, f.program_lead_name, COALESCE(f.cceo_staff_id, ''), f.cceo_name, COALESCE(f.school_id, ''),
  f.school_name, COALESCE(f.partner_id, ''), f.partner_name, f.activity_label, f.blocker_owner, f.status, f.condition_key, f.instruction, f.priority,
  f.assigned_by_id, f.assigned_by_name, f.assigned_at, f.due_date, f.reminder_count, f.required_value, f.planned_value, f.remaining_value,
  f.affected_count, f.live_remaining, f.days_overdue, f.linked_team_action_ids
 FROM planning_oversight_follow_up f WHERE `

func (f followUp) label() string {
	label, _ := planningmonitor.FollowUpIssue(f.Issue)
	return label
}

func (f followUp) gap() planningmonitor.FollowUpGap {
	return planningmonitor.FollowUpGap{Issue: f.Issue, FY: f.FY, Period: f.Period, Country: f.Country, Start: f.Start, Lead: f.Lead,
		Officer: f.Officer, School: f.School}
}

// mayAsk is whether a school action settles the gap and one officer holds it.
func (f followUp) mayAsk() bool {
	_, action := planningmonitor.FollowUpIssue(f.Issue)
	return action != "" && f.Officer != ""
}

func readFollowUp(c *desk.Call, id, lock string) (*followUp, error) {
	found, err := desk.Rows[followUp](c, followUpColumns+`f.id = $1`+lock, id)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// ── The Programme Lead's ───────────────────────────────────────────────────

func leadsFollowUp(c *desk.Call, lock string) (*followUp, error) {
	f, err := readFollowUp(c, c.Args[0], lock)
	switch {
	case err != nil:
		return nil, err
	case f == nil || (f.LeadUser != c.Person.UserID && !c.Is(countryDirector, rbac.ImpactAssessment, rbac.Admin)):
		return nil, desk.Refuse(desk.NoPage)
	case f.LeadUser != c.Person.UserID:
		return nil, desk.Refuse(notThatLead)
	case !planningmonitor.FollowUpOpen(f.Status):
		return nil, desk.Refuse(followClosed)
	}
	return f, nil
}

func (s *Service) answerDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	f, err := leadsFollowUp(c, "")
	if err != nil {
		return nil, err
	}
	title := f.label()
	switch c.Args[1] {
	case "acknowledge":
		return desk.Confirm("Acknowledge this follow-up", title, "“"+f.Instruction+"”", "Acknowledge")(c)
	case "ask":
		if err := f.askable(); err != nil {
			return nil, err
		}
		asks := "Sends " + f.OfficerName + " a school action for each school still in the gap (up to 25, worst first), through the usual school action workflow. Each closes by itself when its school is planned."
		if f.SchoolName != "" {
			asks = "Sends " + f.OfficerName + " a school action for " + f.SchoolName + ", through the usual school action workflow. It closes by itself when the school is planned."
		}
		return desk.Form("Ask "+f.OfficerName, title, "Send school actions",
			desk.Line(asks),
			desk.Area("note", "Note to "+f.OfficerName, "", false, 2000, "Optional — the Director's instruction is used if left blank")), nil
	case "waiting":
		items := []*desk.Item{}
		if f.Module == "execution" {
			on := "team_member"
			if f.Partner != "" || f.Blocker == "partner" {
				on = "partner"
			}
			items = append(items, desk.Select("waiting_on", "Waiting on", on, true, desk.Choices{{"team_member", "A team member"},
				{"partner", "The Partner"}, {"external", "An external dependency — the school, the community, access"}}.Options("")))
		}
		return desk.Form("Waiting on…", title, "Save", append(items, desk.Area("note", "What is the gap waiting on?", "", true, 2000, ""))...), nil
	}
	return desk.Form("Return for clarification", title, "Return to the Country Director", desk.Area("note", "What needs clarifying?", "", true, 2000, "")), nil
}

func (f followUp) askable() error {
	switch _, action := planningmonitor.FollowUpIssue(f.Issue); {
	case action == "":
		return desk.Refuse(noSchoolAsk)
	case f.Officer == "":
		return desk.Refuse(noOfficer)
	}
	return nil
}

func (s *Service) answer(c *desk.Call) (desk.Answer, error) {
	f, err := leadsFollowUp(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	words := c.Values.Text("note")
	switch c.Args[1] {
	case "acknowledge":
		if f.Status != "sent_to_pl" {
			return desk.Answer{Message: "Acknowledged."}, nil
		}
		err := f.move(c, "acknowledged", "acknowledged", "", "acknowledged", nil, `acknowledged_at = $2`)
		return desk.Answer{Message: "Acknowledged."}, err
	case "ask":
		return s.askOfficer(c, f, words)
	case "waiting":
		return f.wait(c, words)
	}
	if words == "" {
		return desk.Answer{}, desk.Refuse("Say what needs clarifying before returning it.")
	}
	if err := f.move(c, "returned_for_clarification", "returned", words, "", nil, `returned_reason = $5, returned_at = $2`, words); err != nil {
		return desk.Answer{}, err
	}
	if f.By != "" {
		label := f.label()
		if label == "" {
			label = "Follow-up"
		}
		if err := tell(c, activities.PersonNotice{Recipient: f.By, ContextType: planningmonitor.FollowUpContext, ContextID: f.ID,
			Event: "planning_followup_returned", Sender: c.Person.UserID, Fields: map[string]any{"title": "Follow-up returned: " + label,
				"body": f.LeadName + " returned it for clarification: " + words, "category": "planning", "target_route": countryPath,
				"priority": "normal", "status": "unread", "source_event_id": f.ID, "read_at": nil}}); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Returned to the Country Director for clarification."}, f.audit(c, "returned", map[string]any{"reason": words})
}

// wait is mark_waiting, or mark_waiting_on for the work's own follow-ups.
func (f *followUp) wait(c *desk.Call, words string) (desk.Answer, error) {
	const acknowledged = `linked_note = $5, acknowledged_at = COALESCE(acknowledged_at, $2)`
	on := c.Values.Text("waiting_on")
	status := map[string]string{"team_member": "waiting_for_team_member", "partner": "waiting_for_partner", "external": "waiting_for_external"}[on]
	if f.Module != "execution" || status == "" {
		if words == "" {
			return desk.Answer{}, desk.Refuse("Say what the gap is waiting on.")
		}
		err := f.move(c, "waiting_for_resolution", "waiting", words, "waiting", map[string]any{"note": words}, acknowledged, words)
		return desk.Answer{Message: "Marked as waiting for resolution."}, err
	}
	if words == "" {
		return desk.Answer{}, desk.Refuse("Say what the work is waiting on.")
	}
	err := f.move(c, status, "waiting_"+on, words, "waiting", map[string]any{"waiting_on": on, "note": words}, acknowledged, words)
	return desk.Answer{Message: map[string]string{"team_member": "Marked as waiting on a team member.", "partner": "Marked as waiting on the Partner.",
		"external": "Marked as waiting on an external dependency."}[on]}, err
}

// askOfficer is ask_cceo: a school action for each school still in the gap,
// worst first; one already open is linked, not sent again.
func (s *Service) askOfficer(c *desk.Call, f *followUp, words string) (desk.Answer, error) {
	if err := f.askable(); err != nil {
		return desk.Answer{}, err
	}
	_, action := planningmonitor.FollowUpIssue(f.Issue)
	schools, err := f.gap().Schools(c, c.Q, c.Now, schoolAsksAtOnce)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(schools) == 0 {
		return desk.Answer{}, desk.Refuse(gapHasNone)
	}
	officer, err := partneroversight.BothIDSpaces(c, c.Q, []string{f.Officer})
	if err != nil {
		return desk.Answer{}, err
	}
	keys := make([]string, len(schools))
	for i, id := range schools {
		keys[i] = "planning_gap|" + action + "|school|" + id + "|" + f.FY
	}
	open, err := actionsweep.OpenActions(c, c.Q, keys)
	if err != nil {
		return desk.Answer{}, err
	}
	names, err := c.Pairs(`SELECT id, COALESCE(name, '') FROM school WHERE id = ANY($1)`, schools)
	if err != nil {
		return desk.Answer{}, err
	}
	linked := []string{}
	if err := json.Unmarshal(f.Linked, &linked); err != nil {
		return desk.Answer{}, fmt.Errorf("leaddesk: the follow-up's linked actions: %w", err)
	}
	note := words
	if note == "" {
		note = strings.TrimSpace(f.Instruction)
	}
	sent, refusals := 0, []string{}
	for i, id := range schools {
		if held := open[keys[i]]; held != "" {
			if !desk.Among(held, linked...) {
				linked = append(linked, held)
			}
			continue
		}
		owner, err := actionsweep.SchoolOwner(c, c.Q, id, officer)
		if err != nil {
			return desk.Answer{}, err
		}
		done, err := ask(c, actionsweep.Ask{IssueType: action, ConditionKey: keys[i], Severity: "high", SchoolID: id, FY: f.FY, Recipient: owner, Note: note})
		if refused, ok := desk.Said(err); ok {
			refusals = append(refusals, names.Label(id)+": "+refused)
			continue
		}
		if err != nil {
			return desk.Answer{}, err
		}
		linked = append(linked, done.ID)
		sent++
	}
	if len(linked) == 0 {
		return desk.Answer{}, desk.Refuse("%s", "No school action could be sent. "+strings.Join(refusals[:min(1, len(refusals))], ""))
	}
	kept, _ := json.Marshal(linked)
	if err := f.move(c, "action_linked", "action_linked", fmt.Sprintf("%d sent, %d linked", sent, len(linked)), "action_linked",
		map[string]any{"sent": sent, "linked": len(linked)}, `linked_team_action_ids = $5::jsonb, action_linked_at = $2,
  acknowledged_at = COALESCE(acknowledged_at, $2), linked_note = CASE WHEN $6 = '' THEN linked_note ELSE $6 END`, string(kept), words); err != nil {
		return desk.Answer{}, err
	}
	message := fmt.Sprintf("Sent %d school action%s to %s; linked to this follow-up.", sent, plural(sent), f.OfficerName)
	if len(refusals) > 0 {
		message += fmt.Sprintf(" %d could not be sent.", len(refusals))
	}
	return desk.Answer{Message: message}, nil
}

// ── The Country Director's ─────────────────────────────────────────────────

func directedFollowUp(c *desk.Call, lock string) (*followUp, error) {
	f, err := readFollowUp(c, c.Args[0], lock)
	switch {
	case err != nil:
		return nil, err
	case f == nil:
		return nil, desk.Refuse(desk.NoPage)
	case !c.Is(countryDirector):
		return nil, desk.Refuse(notDirector)
	case !planningmonitor.FollowUpOpen(f.Status):
		return nil, desk.Refuse(followClosed)
	case c.Args[1] == "escalate" && !f.Due.Before(c.Today()):
		return nil, desk.Refuse("Only a follow-up past its due date can be escalated.")
	}
	return f, nil
}

func (s *Service) directDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	f, err := directedFollowUp(c, "")
	if err != nil {
		return nil, err
	}
	about := f.label() + " · " + f.LeadName
	switch c.Args[1] {
	case "close":
		return desk.Form("Close this follow-up", about, "Close", desk.Area("reason", "Why is it closed?", "", true, 2000, "")), nil
	case "cancel":
		return desk.Form("Cancel this follow-up", about, "Cancel the follow-up", desk.Area("reason", "Reason (optional)", "", false, 2000, "")), nil
	}
	return desk.Form("Escalate this follow-up", about, "Escalate", desk.Line("It becomes critical and goes back to the top of the Lead's queue."),
		desk.Area("reason", "Why is it being escalated?", "", true, 2000, "")), nil
}

func (s *Service) direct(c *desk.Call) (desk.Answer, error) {
	f, err := directedFollowUp(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	words := c.Values.Text("reason")
	const closing = `resolution_note = $5, resolved_at = $2, closed_by_id = $6`
	switch c.Args[1] {
	case "close":
		if words == "" {
			return desk.Answer{}, desk.Refuse("A follow-up closed by hand needs a reason.")
		}
		if err := f.move(c, "closed_by_cd", "closed", words, "closed", map[string]any{"reason": words}, closing, words, c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Closed. The reason is on the record."}, f.settle(c)
	case "cancel":
		if err := f.move(c, "cancelled", "cancelled", words, "cancelled", nil, closing, words, c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Cancelled."}, f.settle(c)
	}
	if words == "" {
		return desk.Answer{}, desk.Refuse("Say why the follow-up is being escalated.")
	}
	if err := f.move(c, "escalated", "escalated", words, "", nil, `priority = 'critical'`); err != nil {
		return desk.Answer{}, err
	}
	label, who := f.label(), c.Person.Name
	if label == "" {
		label = "Follow-up"
	}
	if who == "" {
		who = "The Country Director"
	}
	if err := tell(c, activities.PersonNotice{Recipient: f.LeadUser, ContextType: planningmonitor.FollowUpContext, ContextID: f.ID,
		Event: planningmonitor.FollowUpAsked, Sender: c.Person.UserID, Fields: map[string]any{"recipient_role": rbac.ProgramLead,
			"title": "Escalated: " + label, "body": fmt.Sprintf("%s escalated this follow-up, due %s: “%s”", who, f.Due.Format("2 Jan"), words),
			"category": "planning", "target_route": f.gap().LeadLink(f.ID), "action_label": "Follow up", "action_required": true, "priority": "high",
			"status": "unread", "source_event_id": f.ID, "read_at": nil, "resolved_at": nil}}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Escalated. It is critical and back in the Lead's queue."}, f.audit(c, "escalated", map[string]any{"note": words})
}

// settle is _resolve_lead_notifications.
func (f *followUp) settle(c *desk.Call) error {
	_, err := c.Exec(`SELECT gateway_desk.settle_followup_notices($1, $2)`, f.ID, c.Now)
	return err
}

// ── What every answer writes ───────────────────────────────────────────────

// move puts the follow-up in a state with its history line and its other
// columns (their arguments from $5), then its audit row when one is named.
func (f *followUp) move(c *desk.Call, status, line, words, audited string, payload map[string]any, columns string, args ...any) error {
	name := c.Person.Name
	if name == "" {
		name = "System"
	}
	entry, err := json.Marshal([]map[string]any{{"at": isoTime(c.Now), "by": c.Person.UserID, "name": name, "action": line, "note": words}})
	if err != nil {
		return err
	}
	if _, err := c.Exec(`UPDATE planning_oversight_follow_up SET status = $3, updated_at = $2, history = COALESCE(history, '[]'::jsonb) || $4::jsonb, `+
		columns+` WHERE id = $1`, append([]any{f.ID, c.Now, status, string(entry)}, args...)...); err != nil {
		return err
	}
	f.Status = status
	if audited == "" {
		return nil
	}
	return f.audit(c, audited, payload)
}

func (f *followUp) audit(c *desk.Call, action string, extra map[string]any) error {
	payload := map[string]any{"condition_key": f.Key, "issue_type": f.Issue, "program_lead": f.Lead, "cceo": orNil(f.Officer),
		"school": orNil(f.School), "status": f.Status}
	for k, v := range extra {
		payload[k] = v
	}
	return c.Audit("planning_followup."+action, planningmonitor.FollowUpContext, f.ID, payload)
}

func tell(c *desk.Call, n activities.PersonNotice) error {
	_, _, err := c.Tell(n)
	if errors.Is(err, activities.ErrPhoneCopy) {
		return nil
	}
	return err
}

// isoTime is datetime.isoformat in UTC.
func isoTime(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/int(time.Microsecond) == 0 {
		return t.Format("2006-01-02T15:04:05") + "+00:00"
	}
	return t.Format("2006-01-02T15:04:05.000000") + "+00:00"
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ── On the pages ───────────────────────────────────────────────────────────

var priorities = map[string]string{"normal": "Normal", "attention": "Attention", "high": "High", "critical": "Critical"}

// drawFollowUp puts the follow-up a page was opened from in the place its
// placeholder holds: what the Director asked, the gap, the Lead's answers.
func (s *Service) drawFollowUp(c *desk.Call, page *screensv1.GetPageResponse) error {
	id := c.Query.Get("followup")
	if id == "" || len(page.Blocks) == 0 {
		return nil
	}
	f, err := readFollowUp(c, id, "")
	if err != nil {
		return err
	}
	if f == nil || (f.LeadUser != c.Person.UserID && !c.Is(countryDirector, rbac.ImpactAssessment, rbac.Admin)) {
		page.Blocks = page.Blocks[1:]
		return nil
	}
	by := f.ByName
	if by == "" {
		by = "the Country Director"
	}
	kicker := "Follow-up from " + by + " · " + desk.DayText(&f.At)
	if f.Reminders > 0 {
		kicker += " · reminded " + strconv.Itoa(f.Reminders) + "×"
	}
	title := f.label()
	if title == "" {
		title = f.Issue
	}
	for _, x := range []string{f.OfficerName, f.SchoolName} {
		if x != "" {
			title += " · " + x
		}
	}
	remaining := fmt.Sprintf("%d remaining when sent", f.Remaining)
	facts := []string{f.PeriodLabel}
	if f.Module == "execution" {
		remaining = fmt.Sprintf("%d open when sent", f.Remaining)
		for _, x := range []string{f.Activity, f.PartnerName} {
			if x != "" {
				facts = append(facts, x)
			}
		}
	} else {
		facts = append(facts, fmt.Sprintf("required %d", f.Required), fmt.Sprintf("planned %d", f.Planned))
	}
	if f.Live != nil {
		remaining += fmt.Sprintf(", %d now", *f.Live)
	}
	facts = append(facts, remaining)
	if f.Module == "execution" && f.Overdue != nil && *f.Overdue > 0 {
		facts = append(facts, fmt.Sprintf("oldest %d day%s past its date", *f.Overdue, plural(*f.Overdue)))
	}
	if f.Affected > 0 {
		facts = append(facts, fmt.Sprintf("%d school%s", f.Affected, plural(f.Affected)))
	}
	facts = append(facts, "due "+desk.DayText(&f.Due), priorities[f.Priority])
	text := func(t string) *screensv1.PagePanelItem {
		return &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Text{Text: t}}
	}
	items := []*screensv1.PagePanelItem{text(planningmonitor.FollowUpState(f.Status)), text("“" + f.Instruction + "”"), text(strings.Join(facts, " · "))}
	if f.LeadUser == c.Person.UserID && planningmonitor.FollowUpOpen(f.Status) {
		base := "/planning-follow-ups/" + f.ID + "/"
		links := []*screensv1.PageLink{}
		if f.Status == "sent_to_pl" {
			links = append(links, &screensv1.PageLink{Text: "Acknowledge", Href: base + "acknowledge", Drawer: true})
		}
		if f.mayAsk() {
			links = append(links, &screensv1.PageLink{Text: "Ask " + f.OfficerName, Href: base + "ask", Drawer: true})
		}
		links = append(links, &screensv1.PageLink{Text: "Waiting on…", Href: base + "waiting", Drawer: true},
			&screensv1.PageLink{Text: "Return for clarification", Href: base + "return", Drawer: true})
		items = append(items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: links}}})
	}
	page.Blocks[0] = &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: title, Subtitle: kicker, Items: items}}}
	return nil
}

// drawFollowUps lists the year's open follow-ups for the Country Director
// with what they may do about each.
func (s *Service) drawFollowUps(c *desk.Call, page *screensv1.GetPageResponse) error {
	if !c.Is(countryDirector) {
		return nil
	}
	module := "planning"
	if c.Query.Get("view") == "execution" {
		module = "execution"
	}
	list, err := desk.Rows[followUp](c, followUpColumns+`f.fy = $1 AND f.module = $2 AND f.status = ANY($3) ORDER BY f.due_date, f.id LIMIT 50`,
		year(c), module, planningmonitor.FollowUpOpenStates())
	if err != nil || len(list) == 0 {
		return err
	}
	t := &screensv1.PageTable{Title: "Your open follow-ups"}
	for _, l := range []string{"Follow-up", "Programme Lead", "Status", "Due", "Action"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: l})
	}
	for _, f := range list {
		about := f.label()
		for _, x := range []string{f.Activity, f.SchoolName, f.PartnerName, f.OfficerName, f.LeadName} {
			if x != "" {
				about += " · " + x
				break
			}
		}
		base := countryPath + "follow-up/" + f.ID + "/"
		row := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: about}, {Text: f.LeadName}, {Text: planningmonitor.FollowUpState(f.Status), Badge: true},
			{Text: desk.DayText(&f.Due)}, {}}}
		actions := []*screensv1.PageAction{desk.Button("Close", base+"close", false)}
		if f.Due.Before(c.Today()) {
			row.Cells[3].Tone = "danger"
			actions = append(actions, desk.Button("Escalate", base+"escalate", true))
		}
		desk.Act(row, append(actions, desk.Menu("Cancel", base+"cancel"))...)
		t.Rows = append(t.Rows, row)
	}
	page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}})
	return nil
}
