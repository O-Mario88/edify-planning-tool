package targetdesk

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teamtargets"
)

// Team Targets' catch-up plans (apps.targets.team_targets.PLCatchUpPlanService):
// a lead proposes recovery work for a member who is behind, and approving it
// puts that work into the member's own Planning.

const (
	teamTargetsPage = "/team-targets"
	catchUpKind     = "catchup_plan"
	planProposed    = "catchup_plan_proposed"
	planApproved    = "catchup_plan_approved"
	planReturned    = "catchup_plan_returned"
	ownRisk         = "team_target_own_at_risk"
	staffRisk       = "team_target_staff_at_risk"
)

// recoveryWork is AREA_ACTIVITY_TYPE: what recovers each target area. MSCS
// stories recover through submission, not scheduling.
var recoveryWork = map[string]string{"school_visits": "school_visit", "cluster_meetings": "cluster_meeting",
	"cluster_trainings": "cluster_training", "ssa_completed": "school_visit_ssa_collection"}

func (s *Service) catchUpRoutes() []desk.Route {
	return []desk.Route{
		{Path: teamTargetsPage + "/catchup", Gate: teamTargetsPage, Drawer: catchUpDrawer, Save: submitCatchUp},
		{Path: teamTargetsPage + "/catchup/([^/]+)/action", Gate: teamTargetsPage, Drawer: decideCatchUpDrawer, Save: s.decideCatchUp, Own: true},
	}
}

func teamOf(c *desk.Call) (desk.Choices, error) {
	members, err := teamtargets.Team(c, c.Q, c.Person, c.Now)
	out := desk.Choices{}
	for _, m := range members {
		out = append(out, [2]string{m.UserID, m.Name})
	}
	return out, err
}

func areas(c *desk.Call) (desk.Choices, error) {
	return c.Pairs(`SELECT key, label FROM target_area WHERE active ORDER BY sort_order`)
}

// period is the year and month a plan recovers: the page's own, else now.
func period(c *desk.Call) (string, int) {
	fy, month := asked(c, "fy", "fy"), 0
	if n, err := strconv.Atoi(asked(c, "month", "month")); err == nil && n >= 1 && n <= 12 {
		month = n
	}
	current := schooldirectory.OperationalFY(c.Now)
	if fy == "" {
		fy = current
	}
	if month == 0 {
		month = targets.MonthOfFY(c.Today(), current)
	}
	return fy, month
}

func catchUpDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	team, err := teamOf(c)
	if err != nil {
		return nil, err
	}
	kinds, err := areas(c)
	if err != nil {
		return nil, err
	}
	fy, month := period(c)
	months := desk.Choices{}
	for m := 1; m <= 12; m++ {
		months = append(months, [2]string{strconv.Itoa(m), targets.MonthLabel(fy, m)})
	}
	area := asked(c, "area", "area")
	if area == "" {
		area = "school_visits"
	}
	return desk.Form("Create catch-up plan", "Approved recovery activities enter the team member’s Planning workflow. Dated items are also scheduled and costed.",
		"Submit catch-up plan",
		desk.Select("staff_user_id", "Team member", asked(c, "staff_user_id", "staff"), true, team.Options("Select a team member")),
		desk.Select("area", "Target area", area, true, kinds.Options("")),
		desk.Select("month", "Month to recover", strconv.Itoa(month), true, months.Options("")),
		number("school_ids", "School IDs (comma-separated)", "", "00123, 00456", false),
		number("dates", "Planned dates (optional, YYYY-MM-DD)", "", "2026-07-20, 2026-07-22", false),
		desk.Area("note", "Intervention note", "", false, 0, "Describe the recovery outcome and support required.")), nil
}

func listed(raw string) []string {
	out := []string{}
	for _, x := range strings.Split(raw, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// submitCatchUp is PLCatchUpPlanService.submit.
func submitCatchUp(c *desk.Call) (desk.Answer, error) {
	team, err := teamOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	staff := c.Values.Text("staff_user_id")
	if !team.Has(staff) {
		return desk.Answer{}, desk.Refuse("Not in your supervised team.")
	}
	key := c.Values.Text("area")
	if key == "" {
		key = "school_visits"
	}
	var area, label string
	if found, err := c.One(`SELECT id, label FROM target_area WHERE active AND key = $1`, []any{key}, &area, &label); err != nil || !found {
		if err == nil {
			err = desk.Refuse("Unknown active target area.")
		}
		return desk.Answer{}, err
	}
	fy, month := period(c)
	schools, dates := listed(c.Values.Text("school_ids")), listed(c.Values.Text("dates"))
	for _, d := range dates {
		on, ok := desk.ISODay(d)
		if !ok {
			return desk.Answer{}, desk.Refuse("%s is not a date. Write each planned date as YYYY-MM-DD.", d)
		}
		if err := c.OpenDay(on); err != nil {
			return desk.Answer{}, err
		}
	}
	count := len(schools)
	if raw := c.Values.Text("count"); raw != "" {
		if count, err = strconv.Atoi(raw); err != nil {
			return desk.Answer{}, desk.Refuse("Enter the number of activities as a whole number.")
		}
	}
	// A fresh proposal for the same gap answers the notice of the one returned.
	superseded, err := desk.Column[string](c, `SELECT id FROM target_catchup_plan WHERE staff_user_id = $1 AND area_id = $2 AND fy = $3 AND month_of_fy = $4
  AND status = 'returned'`, staff, area, fy, month)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, id := range superseded {
		if err := c.Settle(planReturned, catchUpKind, id); err != nil {
			return desk.Answer{}, err
		}
	}
	var partner *string
	if p := c.Values.Text("partner_id"); p != "" {
		partner = &p
	}
	id := cuid.New()
	if _, err := c.Exec(`INSERT INTO target_catchup_plan (created_at, updated_at, id, pl_user_id, staff_user_id, area_id, fy, month_of_fy, activities_proposed,
  school_ids, planned_dates, partner_id, note, status, created_activity_ids) VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, 'submitted', '[]')`,
		c.Now, id, c.Person.UserID, staff, area, fy, month, count, schools, dates, partner, c.Values.Text("note")); err != nil {
		return desk.Answer{}, err
	}
	c.Tells(desk.Notice{Event: planProposed, Category: "team_targets", Priority: "high", Title: "Catch-up plan proposed",
		Body: "Your PL proposed a " + label + " catch-up plan for " + targets.MonthLabel(fy, month) + ".", Kind: catchUpKind, ID: id}, staff)
	return desk.Answer{Message: "Catch-up plan submitted for approval.", Redirect: teamTargetsPage}, nil
}

type catchUpPlan struct {
	ID, Staff, StaffName, AreaKey, Area, FY string
	Month, Proposed                         int
	Schools, Dates                          []string
	Note, Status                            string
}

// ownPlan is the lead's own plan, still to be decided.
func ownPlan(c *desk.Call, lock string) (*catchUpPlan, error) {
	rows, err := desk.Rows[catchUpPlan](c, `SELECT p.id, p.staff_user_id, COALESCE(u.name, '—'), a.key, a.label, p.fy, p.month_of_fy, p.activities_proposed,
  p.school_ids, p.planned_dates, COALESCE(p.note, ''), p.status FROM target_catchup_plan p JOIN target_area a ON a.id = p.area_id
 LEFT JOIN "user" u ON u.id = p.staff_user_id WHERE p.id = $1 AND p.pl_user_id = $2`+lock, c.Args[0], c.Person.UserID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Not your catch-up plan.")
	}
	if p := rows[0]; p.Status != "submitted" {
		return nil, desk.Refuse("This catch-up plan is already %s.", strings.ToLower(teamtargets.PlanStatusLabel(p.Status)))
	}
	return &rows[0], nil
}

func decideCatchUpDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	p, err := ownPlan(c, "")
	if err != nil {
		return nil, err
	}
	facts := []string{"Team member", p.StaffName, "Target area", p.Area, "Month", targets.MonthLabel(p.FY, p.Month), "Activities proposed", strconv.Itoa(p.Proposed)}
	if len(p.Schools) > 0 {
		facts = append(facts, "Schools", strings.Join(p.Schools, ", "))
	}
	if len(p.Dates) > 0 {
		facts = append(facts, "Planned dates", strings.Join(p.Dates, ", ")+" (will be scheduled and costed)")
	}
	if p.Note != "" {
		facts = append(facts, "Note", p.Note)
	}
	reason := desk.Area("reason", "Return reason", "", false, 512, "")
	reason.ShowWhen = []*screensv1.DrawerCondition{{Field: "action", Values: []string{"return"}}}
	return desk.Form("Decide catch-up plan", "Approving a catch-up plan sends its activities into Planning.", "Save decision", desk.Lines(facts...),
		desk.Select("action", "Decision", "approve", true, desk.Choices{{"approve", "Approve"}, {"return", "Return"}}.Options("")), reason), nil
}

func (s *Service) decideCatchUp(c *desk.Call) (desk.Answer, error) {
	switch c.Values.Text("action") {
	case "approve":
		return s.approveCatchUp(c)
	case "return":
		return desk.Answer{Message: "Catch-up plan returned.", Redirect: teamTargetsPage}, c.InTx(func() error { return returnCatchUp(c) })
	}
	return desk.Answer{}, desk.Refuse("Unknown action.")
}

// returnCatchUp is return_plan: from "submitted" only, with the reason in the
// member's notice and their messages.
func returnCatchUp(c *desk.Call) error {
	p, err := ownPlan(c, " FOR UPDATE OF p")
	if err != nil {
		return err
	}
	reason := clip(c.Values.Text("reason"), 512)
	if _, err := c.Exec(`UPDATE target_catchup_plan SET status = 'returned', return_reason = $2, updated_at = $3 WHERE id = $1`, p.ID, reason, c.Now); err != nil {
		return err
	}
	if err := c.Settle(planProposed, catchUpKind, p.ID); err != nil {
		return err
	}
	body := reason
	if body == "" {
		body = "Returned for correction."
	}
	c.Tells(desk.Notice{Event: planReturned, Category: "team_targets", Priority: "high", Title: "Catch-up plan returned", Body: body, Kind: catchUpKind, ID: p.ID}, p.Staff)
	if err := c.Try(func() error { return threadOf(c, p, reason) }); err != nil {
		c.Logger().WarnContext(c, "the returned plan's message was not kept", "plan", p.ID, "error", err.Error())
	}
	return nil
}

// threadOf keeps the lead's reason in the plan's own conversation.
func threadOf(c *desk.Call, p *catchUpPlan, body string) error {
	var thread string
	found, err := c.One(`SELECT id FROM messaging_messagethread WHERE context_type = $1 AND context_id = $2`, []any{catchUpKind, p.ID}, &thread)
	if err != nil {
		return err
	}
	if !found {
		thread = cuid.New()
		if _, err := c.Exec(`INSERT INTO messaging_messagethread (created_at, updated_at, id, subject, context_type, context_id, category, priority, created_by,
  is_system_generated, linked_items, participant_a_id, participant_b_id) VALUES ($1, $1, $2, $3, $4, $5, 'team_targets', 'normal', $6::varchar, true, '[]', $6::varchar, $7)`,
			c.Now, thread, "Catch-Up Plan · "+p.Area+" · "+targets.MonthLabel(p.FY, p.Month), catchUpKind, p.ID, c.Person.UserID, p.Staff); err != nil {
			return err
		}
	}
	if body == "" {
		return nil
	}
	_, err = c.Exec(`INSERT INTO message (created_at, updated_at, id, thread_id, sender_id, recipient_id, body, context_type, context_id, priority, action_required,
  is_system_generated, status) VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, 'normal', false, false, 'unread')`,
		c.Now, cuid.New(), thread, c.Person.UserID, p.Staff, body, catchUpKind, p.ID)
	return err
}

// approveCatchUp is approve: the plan is claimed under its lock, then each
// school's work enters the member's Planning as a save of its own, so one
// school that cannot be planned does not undo the rest.
func (s *Service) approveCatchUp(c *desk.Call) (desk.Answer, error) {
	var p *catchUpPlan
	if err := c.InTx(func() (err error) {
		if p, err = ownPlan(c, " FOR UPDATE OF p"); err != nil {
			return err
		}
		_, err = c.Exec(`UPDATE target_catchup_plan SET status = 'approved', approved_by = $2, approved_at = $3, updated_at = $3 WHERE id = $1`, p.ID, c.Person.UserID, c.Now)
		return err
	}); err != nil {
		return desk.Answer{}, err
	}
	created, refused, err := s.recover(c, p)
	if err != nil {
		return desk.Answer{}, err
	}
	status := "approved"
	if len(created) > 0 && len(p.Dates) > 0 {
		status = "scheduled"
	}
	entered := strconv.Itoa(len(created)) + " activit" + ies(len(created)) + " entered"
	if err := c.InTx(func() error {
		if _, err := c.Exec(`UPDATE target_catchup_plan SET status = $2, created_activity_ids = $3, updated_at = $4 WHERE id = $1`, p.ID, status, created, c.Now); err != nil {
			return err
		}
		if err := c.Settle(planProposed, catchUpKind, p.ID); err != nil {
			return err
		}
		c.Tells(desk.Notice{Event: planApproved, Category: "team_targets", Priority: "high", Title: "Catch-up plan approved",
			Body: fmt.Sprintf("%d recovery activit%s entered your Planning.", len(created), ies(len(created))), Kind: catchUpKind, ID: p.ID}, p.Staff)
		return nil
	}); err != nil {
		return desk.Answer{}, err
	}
	message := "Catch-up plan approved — " + entered + " Planning."
	if len(refused) > 0 {
		message += " Not planned: " + strings.Join(refused[:min(3, len(refused))], " ")
		if more := len(refused) - 3; more > 0 {
			message += fmt.Sprintf(" And %d more.", more)
		}
	}
	return desk.Answer{Message: message, Redirect: teamTargetsPage}, nil
}

func ies(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

func (s *Service) recover(c *desk.Call, p *catchUpPlan) (created, refused []string, err error) {
	created = []string{}
	kind := recoveryWork[p.AreaKey]
	if kind == "" || len(p.Schools) == 0 {
		return created, nil, nil
	}
	var profile, role string
	if _, err := c.One(`SELECT COALESCE(sp.id, ''), COALESCE(u.active_role, '') FROM "user" u
 LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL WHERE u.id = $1`, []any{p.Staff}, &profile, &role); err != nil {
		return nil, nil, err
	}
	officer := auth.Principal{Account: auth.Account{UserID: p.Staff, StaffProfileID: profile, ActiveRole: role, Roles: []string{role}, Country: c.Person.Country, Name: p.StaffName}}
	for i, code := range p.Schools {
		work := activities.Recovery{SchoolCode: code, ActivityType: kind, Purpose: "Catch-up plan recovery — " + p.Area,
			Period: activities.RecoveryPeriod{FY: p.FY, Quarter: targets.QuarterOfMonth(p.Month), Month: p.Month}}
		if i < len(p.Dates) {
			work.Date = p.Dates[i]
		}
		id, err := s.Save.Recover(c, officer, work, c.Origin)
		var no *activities.Refusal
		switch {
		case err == nil:
			created = append(created, id)
		case errors.As(err, &no):
			refused = append(refused, code+": "+no.Message)
		default:
			c.Logger().ErrorContext(c, "recovery work was not planned", "plan", p.ID, "school", code, "error", err.Error())
			why := "it could not be planned."
			if strings.HasPrefix(kind, "cluster_") {
				why = "a cluster session is planned from its cluster, not from a school."
			}
			refused = append(refused, code+": "+why)
		}
	}
	return created, refused, nil
}

// drawTeamTargets puts the plans waiting for a decision on the page, and
// brings up to date what opening it settles: the risk notices of members who
// fell behind or recovered, and the plans whose recovery work moved on.
func drawTeamTargets(c *desk.Call, page *screensv1.GetPageResponse) error {
	if page.Header == nil {
		return nil
	}
	if err := settleTeamTargets(c); err != nil {
		c.Logger().WarnContext(c, "the team's risk notices were not brought up to date", "error", err.Error())
	}
	link := teamTargetsPage + "/catchup"
	if q := c.Query.Encode(); q != "" {
		link += "?" + q
	}
	page.Header.Actions = append(page.Header.Actions, desk.Button("Create recovery plan", link, true))
	type row struct {
		ID, Staff, Area, FY string
		Month, Proposed     int
		Dated               bool
		Note                string
	}
	rows, err := desk.Rows[row](c, `SELECT p.id, COALESCE(u.name, '—'), a.label, p.fy, p.month_of_fy, p.activities_proposed, p.planned_dates <> '[]'::jsonb, COALESCE(p.note, '')
 FROM target_catchup_plan p JOIN target_area a ON a.id = p.area_id LEFT JOIN "user" u ON u.id = p.staff_user_id
 WHERE p.pl_user_id = $1 AND p.status = 'submitted' ORDER BY p.created_at DESC LIMIT 30`, c.Person.UserID)
	if err != nil || len(rows) == 0 {
		return err
	}
	t := &screensv1.PageTable{Title: "Recovery approval queue", Subtitle: "Approving a catch-up plan sends its activities into Planning."}
	for _, h := range []string{"Team member", "Target area", "Month", "Proposed", "Note"} {
		t.Columns = append(t.Columns, &screensv1.PageColumn{Label: h})
	}
	for _, r := range rows {
		proposed := strconv.Itoa(r.Proposed)
		if r.Dated {
			proposed += " (dated)"
		}
		line := &screensv1.PageRow{Cells: []*screensv1.PageCell{{Text: r.Staff, Strong: true}, {Text: r.Area}, {Text: targets.MonthLabel(r.FY, r.Month)}, {Text: proposed}, {Text: r.Note}}}
		desk.Act(line, desk.Button("Decide", teamTargetsPage+"/catchup/"+url.PathEscape(r.ID)+"/action", true))
		t.Rows = append(t.Rows, line)
	}
	at := min(1, len(page.Blocks))
	page.Blocks = slices.Insert(page.Blocks, at, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: t}})
	return nil
}

func settleTeamTargets(c *desk.Call) error {
	due, err := teamtargets.Outstanding(c, c.Q, c.Person, teamtargets.Query(c.Query), c.Now)
	if err != nil {
		return err
	}
	fresh := slices.ContainsFunc(due.Risks, func(r teamtargets.Risk) bool { return !r.Told })
	if !fresh && len(due.Recovered) == 0 && len(due.Plans) == 0 {
		return nil
	}
	return c.InTx(func() error {
		for _, r := range due.Risks {
			if r.Told {
				continue
			}
			c.Tells(desk.Notice{Event: staffRisk, Category: "team_targets", Priority: "high", Title: r.Name + " is " + r.Status + " on targets",
				Body: r.Body, Kind: "staff_risk", ID: r.UserID}, c.Person.UserID)
			c.Tells(desk.Notice{Event: ownRisk, Category: "team_targets", Priority: "high", Title: "Your targets are " + r.Status,
				Body: "Open My Targets to see which areas need recovery this month.", Kind: "staff_risk", ID: r.UserID}, r.UserID)
		}
		for _, id := range due.Recovered {
			for _, event := range []string{staffRisk, ownRisk} {
				if err := c.Settle(event, "staff_risk", id); err != nil {
					return err
				}
			}
		}
		for id, status := range due.Plans {
			moved, err := c.Exec(`UPDATE target_catchup_plan SET status = $2, updated_at = $3 WHERE id = $1 AND status IN ('approved', 'scheduled', 'in_progress')`, id, status, c.Now)
			if err != nil {
				return err
			}
			if moved > 0 && status == "completed" {
				if err := c.Settle(planApproved, catchUpKind, id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
