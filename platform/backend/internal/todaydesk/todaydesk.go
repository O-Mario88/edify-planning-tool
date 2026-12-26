// Package todaydesk saves what the Today page offers: one decision from a
// row, through the record's own save, a snooze and its undo, and the
// prepared week (apps.frontend.views.today_views, apps.command_center.
// today_actions, apps.autopilot.services). internal/todaypage draws the page.
package todaydesk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/autopilotjobs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todaypage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todosnooze"
)

const (
	onItsPage    = "This item is decided on its own page."
	notOffered   = "That decision is not available for this item."
	longReason   = "Keep the reason under 2,000 characters."
	mostReason   = 2000
	mostField    = 128
	profileFirst = "A staff profile is required to prepare a week."
	weekTaken    = "This week is already accepted. Its activities are planned work now: adjust them in My Plan."
	ownersWeek   = "A proposed week belongs to its owner."
	noVisit      = "This visit could not be scheduled."
)

// Saver makes the save at a web path as the person in ctx, as the web's own
// post would, and answers its confirmation; a refusal is a *desk.Refused.
type Saver interface {
	SaveAt(ctx context.Context, path string, values map[string]string, from activities.Origin) (string, error)
}

// Service holds what the decisions need.
type Service struct {
	Save    Saver
	Plans   *activities.Service
	Snoozes *todosnooze.Service
	Page    *todaypage.Service
}

// Routes are the page's actions.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: todaypage.DecidePath + "/([^/]+)/([a-z_]+)", Gate: todaypage.Path, Drawer: s.decisionDrawer, Save: s.decide, Own: true},
		{Path: todaypage.SnoozePath + "/([^/]+)/([a-z_]+)", Gate: todaypage.Path, Drawer: s.snoozeDrawer, Save: s.snooze, Own: true},
		{Path: todaypage.SnoozedPath, Gate: todaypage.Path, Drawer: s.snoozedDrawer, Save: s.bringBack, Own: true},
		{Path: requestsPath + "/([^/]+)/(approve|decline)", Gate: requestsPath, Drawer: s.requestDrawer},
		{Path: todaypage.WeekPath + "/prepare", Gate: todaypage.Path, Save: s.prepare, Drawer: desk.Confirm("Prepare my week", "",
			"The platform drafts next week from the schools you hold, those still waiting for this year's SSA first. A draft you have not accepted is replaced.",
			"Prepare my week")},
		{Path: todaypage.WeekPath + "/accept/([^/]+)", Gate: todaypage.Path, Save: s.accept, Own: true, Drawer: desk.Confirm("Accept week", "",
			"Every visit of the draft becomes planned work on your plan. A visit the planning rules refuse is left out, and you are told why.", "Accept week")},
		{Path: todaypage.WeekPath + "/dismiss/([^/]+)", Gate: todaypage.Path, Save: s.dismiss, Drawer: desk.Confirm("Dismiss the draft week", "",
			"The draft is put aside. Nothing on your plan changes.", "Dismiss")},
	}
}

const requestsPath = "/planning/visit-requests"

// Draw puts the owner's two decisions on the Visit Requests cards.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(requestsPath, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		waiting, err := desk.Column[string](c, `SELECT id FROM activity WHERE deleted_at IS NULL AND status = 'awaiting_owner_approval'
  AND approval_owner_id = ANY($1) ORDER BY planned_date, created_at`, []string{c.Person.UserID, c.Person.StaffProfileID})
		if err != nil {
			return err
		}
		// The cards follow their own heading, one for each request.
		at := -1
		desk.Blocks(page, func(b *screensv1.PageBlock) {
			if b.GetSection() == awaitingTitle {
				at = 0
				return
			}
			card := b.GetPanel()
			if at < 0 || card == nil || at >= len(waiting) {
				return
			}
			link := func(text, step string) *screensv1.PageLink {
				return &screensv1.PageLink{Text: text, Href: requestsPath + "/" + waiting[at] + "/" + step, Drawer: true}
			}
			card.Items = append(card.Items, &screensv1.PagePanelItem{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
				Links: []*screensv1.PageLink{link("Approve", "approve"), link("Decline", "decline")}}}})
			at++
		})
		return nil
	})
}

const awaitingTitle = "Awaiting your decision"

// requestDrawer is the short form of one of those decisions.
func (s *Service) requestDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	var about string
	found, err := c.One(`SELECT concat_ws(' · ', s.name, to_char(a.planned_date, 'FMDD Mon YYYY'), NULLIF(a.visit_justification, '')) FROM activity a
LEFT JOIN school s ON s.id = a.school_id WHERE a.id = $1 AND a.deleted_at IS NULL AND a.approval_owner_id = ANY($2)`,
		[]any{c.Args[0], []string{c.Person.UserID, c.Person.StaffProfileID}}, &about)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse("Visit request not found.")
	}
	if c.Args[1] == "decline" {
		return desk.Form("Decline the visit", about, "Decline", desk.Area("reason", "Why the visit is declined", "", true, 512, "")), nil
	}
	return desk.Form("Approve the visit", about, "Approve", desk.Area("note", "Note for the requester (optional)", "", false, 512, "")), nil
}

// item is the row a path names: its id, and what the queue holds of it.
func (s *Service) item(c *desk.Call) (id, title, about string, err error) {
	if id, err = url.PathUnescape(c.Args[0]); err != nil {
		return "", "", "", desk.Refuse(onItsPage)
	}
	row, err := s.Page.Row(c, c.Person, id)
	if err != nil || row == nil {
		return id, "", "", err
	}
	about = row.Linked
	if row.Description != "" {
		if about != "" {
			about += " · "
		}
		about += row.Description
	}
	return id, row.Title, about, nil
}

func (s *Service) operation(c *desk.Call, id string) (*todaypage.Operation, error) {
	op, known := todaypage.OperationOf(id, c.Args[1])
	switch {
	case !known:
		return nil, desk.Refuse(onItsPage)
	case op == nil:
		return nil, desk.Refuse(notOffered)
	}
	return op, nil
}

func (s *Service) decisionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	id, title, about, err := s.item(c)
	if err != nil {
		return nil, err
	}
	op, err := s.operation(c, id)
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	if about != "" {
		items = append(items, desk.Line(about))
	}
	if len(op.Field) == 2 {
		items = append(items, desk.Input("text", op.Field[0], op.Field[1], "", true))
	}
	if op.Reason != "" {
		items = append(items, desk.Area("reason", op.ReasonLabel, "", op.Reason == "required", mostReason, ""))
	}
	if op.Attest != "" {
		items = append(items, desk.Field(&desk.F{Name: "attested", Label: op.Attest, Kind: "checkbox", Required: true}))
	}
	if title == "" {
		title = op.Label
	}
	return desk.Form(op.Label, title, op.Label, items...), nil
}

// step is where a decision is saved, what it posts and what Today says once
// it is made.
type step struct {
	path   string
	values map[string]string
	said   string
}

// decide is today_actions.perform: the record's own save, then the trace
// that it was decided from Today.
func (s *Service) decide(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	id, err := url.PathUnescape(c.Args[0])
	if err != nil {
		return none, desk.Refuse(onItsPage)
	}
	op, err := s.operation(c, id)
	if err != nil {
		return none, err
	}
	field := ""
	if len(op.Field) == 2 {
		if field = c.Values.Text(op.Field[0]); field == "" {
			return none, desk.Refuse("%s is required.", op.Field[1])
		}
		if utf8.RuneCountInString(field) > mostField {
			return none, desk.Refuse("%s must be at most %d characters.", op.Field[1], mostField)
		}
	}
	reason := c.Values.Text("reason")
	if op.Reason == "required" && reason == "" {
		label := op.ReasonLabel
		if label == "" {
			label = "A reason"
		}
		return none, desk.Refuse("%s is required.", label)
	}
	if utf8.RuneCountInString(reason) > mostReason {
		return none, desk.Refuse(longReason)
	}
	if op.Attest != "" && !c.Values.On("attested") {
		return none, desk.Refuse("Tick “%s” first.", op.Attest)
	}
	to, err := s.stepOf(c, op, reason, field)
	if err != nil {
		return none, err
	}
	if _, err := s.Save.SaveAt(c, to.path, to.values, c.Origin); err != nil {
		return none, err
	}
	// The decision stands whatever becomes of its trace.
	if err := c.InTx(func() error { return trace(c, id, op, reason) }); err != nil {
		c.Logger().ErrorContext(c, "todaydesk: the decision was made and its trace was not written", slog.String("todo", id), slog.String("error", err.Error()))
	}
	return desk.Answer{Message: to.said}, nil
}

func (s *Service) stepOf(c *desk.Call, op *todaypage.Operation, reason, field string) (*step, error) {
	id, asked := url.PathEscape(op.Record), op.Key
	because := map[string]string{"reason": reason}
	switch op.Kind {
	case "completion_review":
		if asked == "confirm" {
			return &step{"/pl/review-queue/" + id + "/confirm", nil, "Completion confirmed and verified; the officer has been told."}, nil
		}
		return &step{"/pl/review-queue/" + id + "/return", because, "Completion returned to the officer with your reason."}, nil
	case "weekly_fund_approval":
		if !c.Is("Program Lead") {
			return nil, desk.Refuse("Open the request to decide it.")
		}
		if asked == "return" {
			return &step{"/fund-requests/weekly/" + id + "/return", because, "Fund request returned to the officer with your reason."}, nil
		}
		var total int64
		var from time.Time
		found, err := c.One(`SELECT COALESCE(total_amount, 0)::bigint, week_start_date FROM weekly_fund_request WHERE id = $1`, []any{op.Record}, &total, &from)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, desk.Refuse("Fund request not found.")
		}
		return &step{"/fund-requests/weekly/" + id + "/approve", nil, fmt.Sprintf("Approved "+homecountry.Currency+" %s for the week of %s; the Accountant can now disburse it.",
			desk.Thousands(total), from.Format("2 Jan"))}, nil
	case "weekly_receipt":
		return &step{"/fund-requests/weekly/" + id + "/confirm-receipt", map[string]string{"bank_message_received": "yes"},
			"Receipt confirmed; you can now account for the week's spend."}, nil
	case "monthly_receipt":
		return &step{"/fund-requests/receipt-confirm?fund_request_id=" + url.QueryEscape(op.Record), nil, "Receipt confirmed."}, nil
	case "weekly_fund_request":
		return &step{"/fund-requests/weekly/" + id + "/confirm", nil, "Sent to your Program Lead for approval."}, nil
	case "leave_approval":
		if asked == "approve" {
			return &step{"/leave/approvals/" + id + "/approve", nil, "Leave approved; the team is told who covers."}, nil
		}
		return &step{"/leave/approvals/" + id + "/reject", because, "Leave request declined; the staff member is told why."}, nil
	case "visit_request":
		if asked == "approve" {
			return &step{"/planning/visit-requests/" + id + "/approve", map[string]string{"note": reason}, "Visit request approved; it is now scheduled work."}, nil
		}
		return &step{"/planning/visit-requests/" + id + "/decline", because, "Visit request declined; the requester is told why."}, nil
	case "ssa_verification":
		var school string
		found, err := c.One(`SELECT s.name FROM ssa_record r JOIN school s ON s.id = r.school_id WHERE r.id = $1 AND r.deleted_at IS NULL`,
			[]any{op.Record}, &school)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, desk.Refuse("SSA record not found.")
		}
		if asked == "confirm" {
			return &step{"/ssa/verification/" + id + "/verify", nil, "SSA for " + school + " confirmed; it now informs planning."}, nil
		}
		return &step{"/ssa/verification/" + id + "/return-drawer", because, "SSA for " + school + " returned to its collector with your reason."}, nil
	case "partner_evidence":
		return &step{"/ia/partner-evidence/" + id + "/complete", map[string]string{"salesforce_id": field, "verification_note": reason},
			"Partner evidence confirmed; the activity is verified."}, nil
	}
	return nil, desk.Refuse(onItsPage)
}

// trace is the TodayActionRecord and the audit row of a decision.
func trace(c *desk.Call, id string, op *todaypage.Operation, reason string) error {
	if _, err := c.Exec(`INSERT INTO command_center_today_action (id, created_at, updated_at, user_id, todo_id, kind, operation, record_id, reason)
VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8)`, cuid.New(), c.Now, c.Person.UserID, clip(id, 128), op.Kind, op.Key, clip(op.Record, 64), reason); err != nil {
		return err
	}
	return c.AuditRow(desk.Row{Action: "today.decision", Kind: op.Kind, ID: op.Record, Reason: reason,
		Payload: map[string]any{"operation": op.Key, "todo_id": id}})
}

func clip(s string, most int) string {
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

func (s *Service) snoozeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	id, title, _, err := s.item(c)
	if err != nil {
		return nil, err
	}
	for _, choice := range todaypage.SnoozeChoices() {
		if choice[0] == c.Args[1] {
			if title == "" {
				title = id
			}
			return desk.Form("Snooze "+strings.ToLower(choice[1]), title, "Snooze", desk.Line("The item leaves Today and comes back then. Nothing about the work itself changes.")), nil
		}
	}
	return nil, desk.Refuse("Choose when the item comes back.")
}

func (s *Service) snooze(c *desk.Call) (desk.Answer, error) {
	id, title, _, err := s.item(c)
	if err != nil {
		return desk.Answer{}, err
	}
	saved, err := s.Snoozes.Snooze(c, c.Person, todosnooze.Request{TodoID: id, Choice: c.Args[1], Title: title})
	var refused *todosnooze.Refusal
	if errors.As(err, &refused) {
		return desk.Answer{}, desk.Refuse("%s", refused.Message)
	}
	if title != "" {
		title += ": "
	}
	return desk.Answer{Message: title + saved.Message}, err
}

func (s *Service) held(c *desk.Call) (desk.Choices, error) {
	return c.Pairs(`SELECT todo_id, COALESCE(NULLIF(title, ''), todo_id) || ' (until ' || to_char(until, 'FMDD Mon') || ')' FROM command_center_todo_snooze
WHERE user_id = $1 AND until > $2::date ORDER BY until, title, todo_id`, c.Person.UserID, c.Today().Format(time.DateOnly))
}

func (s *Service) snoozedDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	list, err := s.held(c)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return desk.Informs("Snoozed", "", desk.Line("Nothing is snoozed.")), nil
	}
	return desk.Form("Snoozed", "Tick what should be back on Today now.", "Bring back", desk.Checks("items", "Snoozed items", nil, list.Options(""))), nil
}

func (s *Service) bringBack(c *desk.Call) (desk.Answer, error) {
	ticked := c.Values.List("items")
	if len(ticked) == 0 {
		return desk.Answer{}, desk.Refuse("Tick at least one item.")
	}
	for _, id := range ticked {
		if _, err := s.Snoozes.Unsnooze(c, c.Person, todosnooze.UnsnoozeRequest{TodoID: id}); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Back on Today."}, nil
}

func (s *Service) prepare(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	if c.Person.StaffProfileID == "" {
		return none, desk.Refuse(profileFirst)
	}
	from, visits, made, err := autopilotjobs.Prepare(c, c.Tx(), c.Person.StaffProfileID, c.Now, c.Zone)
	if err != nil {
		return none, err
	}
	if !made {
		return none, desk.Refuse(weekTaken)
	}
	return desk.Answer{Message: fmt.Sprintf("Week of %s prepared: %d visits to review.", from.Format("02 Jan"), visits)}, nil
}

// draft locks the caller's own live draft.
func draft(c *desk.Call, what string) (string, error) {
	var id, staff, status string
	found, err := c.One(`SELECT id, staff_id, status FROM autopilot_proposed_plan WHERE id = $1 FOR UPDATE`, []any{c.Args[0]}, &id, &staff, &status)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", desk.Refuse("This draft week was not found.")
	case staff != c.Person.StaffProfileID:
		return "", desk.Refuse(ownersWeek)
	case status != "proposed":
		return "", desk.Refuse("Only a live proposal can be %s.", what)
	}
	return id, nil
}

func (s *Service) dismiss(c *desk.Call) (desk.Answer, error) {
	id, err := draft(c, "dismissed")
	if err != nil {
		return desk.Answer{}, err
	}
	_, err = c.Exec(`UPDATE autopilot_proposed_plan SET status = 'dismissed', updated_at = $2 WHERE id = $1`, id, c.Now)
	return desk.Answer{Message: "Draft week dismissed."}, err
}

// refusal is a visit the planning rules turned down.
type refusal struct{ school, why string }

// accept is accept_plan: every visit goes through the ordinary scheduling
// save, and those it refuses are told, never forced. The week is claimed
// first, so that two presses cannot plan it twice.
func (s *Service) accept(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	var visits []todaypage.Proposed
	outstanding, codes := map[string]bool{}, map[string]string{}
	if err := c.InTx(func() error {
		id, err := draft(c, "accepted")
		if err != nil {
			return err
		}
		if visits, err = todaypage.ProposedVisits(c, c.Q, id); err != nil {
			return err
		}
		type school struct {
			ID, Code string
			Waits    bool
		}
		schools, err := desk.Rows[school](c, `SELECT id, school_id, COALESCE(current_fy_ssa_status, '') <> 'done' FROM school
WHERE id IN (SELECT school_id FROM autopilot_proposed_activity WHERE plan_id = $1)`, id)
		if err != nil {
			return err
		}
		for _, x := range schools {
			outstanding[x.ID], codes[x.ID] = x.Waits, x.Code
		}
		_, err = c.Exec(`UPDATE autopilot_proposed_plan SET status = 'accepted', accepted_by = $2, accepted_at = $3, updated_at = $3 WHERE id = $1`,
			id, c.Person.UserID, c.Now)
		return err
	}); err != nil {
		return none, err
	}
	created, made, refused := []any{}, map[string]string{}, []refusal{}
	for _, v := range visits {
		code := codes[v.SchoolID]
		if code == "" {
			code = v.SchoolID
		}
		activity, err := s.Plans.Recover(c, c.Person, activities.Recovery{SchoolCode: code, ActivityType: v.Kind, Kind: activities.WeeklyPlan,
			Purpose: "Accepted weekly plan — " + v.Reason, Date: v.On.Format(time.DateOnly), CollectSSA: outstanding[v.SchoolID],
			Period: activities.RecoveryPeriod{FY: schooldirectory.FYOfDay(v.On)}}, c.Origin)
		var no *activities.Refusal
		switch {
		case errors.As(err, &no):
			refused = append(refused, refusal{v.School, no.Message})
		case err != nil:
			c.Logger().ErrorContext(c, "todaydesk: a visit of an accepted week was not scheduled", slog.String("school", v.SchoolID), slog.String("error", err.Error()))
			refused = append(refused, refusal{v.School, noVisit})
		default:
			created, made[v.ID] = append(created, activity), activity
		}
	}
	if err := c.InTx(func() error { return keep(c, created, made, refused) }); err != nil {
		return none, err
	}
	said := fmt.Sprintf("Week accepted: %d activities are now planned work.", len(created))
	for _, r := range refused {
		said += " " + r.school + ": " + r.why
	}
	return desk.Answer{Message: said}, nil
}

// keep records on the week what became of each visit.
func keep(c *desk.Call, created []any, made map[string]string, refused []refusal) error {
	for visit, activity := range made {
		if _, err := c.Exec(`UPDATE autopilot_proposed_activity SET created_activity_id = $2, updated_at = $3 WHERE id = $1`, visit, activity, c.Now); err != nil {
			return err
		}
	}
	turned := []any{}
	for _, r := range refused {
		turned = append(turned, map[string]any{"school": r.school, "error": r.why})
	}
	_, err := c.Exec(`UPDATE autopilot_proposed_plan SET rationale = COALESCE(rationale, '{}'::jsonb) || jsonb_build_object('acceptance', $2::jsonb), updated_at = $3
WHERE id = $1`, c.Args[0], map[string]any{"created": created, "refused": turned}, c.Now)
	return err
}
