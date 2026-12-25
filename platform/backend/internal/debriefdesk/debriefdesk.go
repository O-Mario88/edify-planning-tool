// Package debriefdesk saves what a debrief's readers do with it: the lead's
// review and clarification, the officer's answer, the recommendation, the
// leadership actions, the peer solutions and the recurring-issue insights
// (debrief_views.field_debrief_action_view).
package debriefdesk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/debriefs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

const (
	page = "/debriefs"
	kind = "field_debrief"

	notVisible    = "Debrief not found or not visible to you."
	oversightOnly = "You have read-only supervisory oversight of this record. Operational planning must be completed by the responsible CCEO."
)

// Planner puts an accepted recommendation on its owner's plan.
type Planner interface {
	PlanDraft(ctx context.Context, p auth.Principal, d activities.Draft, origin activities.Origin) (string, error)
}

// Service is the debriefs' saves.
type Service struct{ Plans Planner }

// Routes are the package's saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: `/debriefs/insights/([^/]+)/(acknowledge|dismiss)`, Gate: page, Drawer: s.insightDrawer, Save: s.insight},
		{Path: `/debriefs/(commitments|support)/([^/]+)/resolve`, Gate: page, Drawer: s.resolveDrawer, Save: s.resolve},
		{Path: `/debriefs/actions/([^/]+)/update`, Gate: page, Drawer: s.actionDrawer, Save: s.updateAction},
		{Path: `/debriefs/solutions/([^/]+)/(endorse|classify)`, Gate: page, Drawer: s.solutionDrawer, Save: s.judge},
		{Path: `/debriefs/([^/]+)/(review|clarify|answer|accept|reject|action|solution)`, Gate: page, Drawer: s.drawer, Save: s.save},
	}
}

func (s *Service) read(c *desk.Call, id string) (*debriefs.Debrief, error) {
	d, err := debriefs.Read(c, c.Q, c.Person, c.Now, id)
	if err == nil && d == nil {
		err = desk.Refuse(notVisible)
	}
	return d, err
}

// may is each act's door, in the existing words.
func may(c *desk.Call, d *debriefs.Debrief, act string) error {
	decides := c.Is(debriefs.DeciderRoles...)
	switch act {
	case "review":
		if !d.Supervises {
			return desk.Refuse("Only the Programme Lead this officer reports to may mark their debrief reviewed.")
		}
		if !d.Reviewable() {
			return desk.Refuse("This debrief is not waiting for your review.")
		}
	case "clarify":
		if !decides {
			return desk.Refuse("Only a supervisor may request clarification.")
		}
	case "answer":
		if !d.Mine {
			return desk.Refuse("You may only update your own debrief.")
		}
		if d.Status != "clarification_requested" {
			return desk.Refuse("This debrief is not awaiting clarification.")
		}
	case "accept", "reject":
		if !decides {
			return desk.Refuse("Only a supervisor may %s a debrief recommendation.", act)
		}
		if d.RecommendationStatus != "proposed" {
			return desk.Refuse("This debrief has no pending recommendation.")
		}
	case "action":
		if !c.Is(debriefs.ManagerRoles...) {
			return desk.Refuse("Your role cannot create a leadership action.")
		}
	case "solution":
		if d.Mine {
			return desk.Refuse("You cannot propose a peer solution on your own debrief.")
		}
	}
	return nil
}

func (s *Service) drawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	d, err := s.read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	act := c.Args[1]
	if err := may(c, d, act); err != nil {
		return nil, err
	}
	switch act {
	case "review":
		return desk.Form("Mark reviewed", d.Title, "Mark reviewed",
			desk.Area("feedback", "Feedback for the officer", "", true, 4000, "What went well, what to change, and any support you will give")), nil
	case "clarify":
		return desk.Form("Request clarification", d.Title, "Request clarification",
			desk.Area("note", "What needs clarifying?", "", false, 4000, "")), nil
	case "answer":
		items := []*desk.Item{}
		if d.ReviewNote != "" {
			items = append(items, desk.Note(d.ReviewNote, "warning"))
		}
		return desk.Form("Answer the clarification", d.Title, "Submit update",
			append(items, desk.Area("next_action", "Your response or update", d.NextAction, true, 512, ""))...), nil
	case "accept":
		return desk.Confirm("Accept the recommendation", d.Title, fmt.Sprintf(
			"A draft %s goes on the follow-up owner's plan. It costs nothing until they schedule it.",
			strings.ToLower(debriefs.FollowUpLabel(d.Recommended))), "Accept & draft activity")(c)
	case "reject":
		return desk.Confirm("Reject the recommendation", d.Title, "The officer is told that the recommended follow-up was not accepted.", "Reject")(c)
	case "action":
		people, err := owners(c, d)
		if err != nil {
			return nil, err
		}
		return desk.Form("Create a leadership action", d.Title, "Create action",
			desk.Area("issue", "Issue", "", true, 2000, ""), desk.Area("action_text", "Action", "", true, 2000, ""),
			desk.Select("owner_user_id", "Owner", "", true, people.Options("Choose who will do it")),
			desk.Select("priority", "Priority", "medium", true, priorities.Options("")),
			desk.Day("due_date", "Due date", "", false, "")), nil
	default:
		return desk.Form("Propose a solution", d.Title, "Propose solution", desk.Area("suggestion", "Your suggestion", "", true, 4000, ""),
			desk.Area("related_experience", "Where it worked before", "", false, 2000, "")), nil
	}
}

var priorities = desk.Choices{{"low", "Low"}, {"medium", "Medium"}, {"high", "High"}, {"critical", "Critical"}}

// owners are the active staff of the debrief's country, by name.
func owners(c *desk.Call, d *debriefs.Debrief) (desk.Choices, error) {
	return c.Pairs(`SELECT u.id, u.name || ' (' || COALESCE(u.active_role, '') || ')' FROM "user" u JOIN staff_profile p ON p.user_id = u.id
 WHERE u.status = 'active' AND u.is_active AND u.deleted_at IS NULL AND p.deleted_at IS NULL AND ($1 = '' OR p.country = $1) ORDER BY u.name, u.id`, d.Country)
}

func (s *Service) save(c *desk.Call) (desk.Answer, error) {
	id, act := c.Args[0], c.Args[1]
	// One decision at a time on a debrief.
	if _, err := c.One(`SELECT id FROM daily_debrief WHERE id = $1 FOR UPDATE`, []any{id}, new(string)); err != nil {
		return desk.Answer{}, err
	}
	d, err := s.read(c, id)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := may(c, d, act); err != nil {
		return desk.Answer{}, err
	}
	switch act {
	case "review":
		return s.review(c, d)
	case "clarify":
		return s.clarify(c, d)
	case "answer":
		return s.answer(c, d)
	case "accept":
		return s.accept(c, d)
	case "reject":
		return s.reject(c, d)
	case "action":
		return s.newAction(c, d)
	}
	return s.propose(c, d)
}

func (s *Service) review(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	feedback := c.Values.Text("feedback")
	if feedback == "" {
		return desk.Answer{}, desk.Refuse("Write your feedback for the officer before marking it reviewed.")
	}
	if err := reviewed(c, d.ID, "reviewed", feedback); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("field_debrief_reviewed", "DailyDebrief", d.ID, map[string]any{"title": d.Title}); err != nil {
		return desk.Answer{}, err
	}
	if err := c.SettleFor("field_debrief_routed", kind, d.ID, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Debrief marked reviewed. The officer has your feedback."}, c.Trigger(desk.Notice{Event: "field_debrief_reviewed",
		Category: kind, Priority: "normal", Title: "Debrief reviewed: " + d.Title, Body: first(feedback, 300), Kind: kind, ID: d.ID}, d.Author)
}

func reviewed(c *desk.Call, id, status, note string) error {
	_, err := c.Exec(`UPDATE daily_debrief SET status = $2, review_note = $3, reviewed_by_user_id = $4, reviewed_at = $5 WHERE id = $1`,
		id, status, note, c.Person.UserID, c.Now)
	return err
}

func (s *Service) clarify(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	note := c.Values.Text("note")
	if err := reviewed(c, d.ID, "clarification_requested", note); err != nil {
		return desk.Answer{}, err
	}
	body := note
	if body == "" {
		body = "Your supervisor requested clarification."
	}
	return desk.Answer{Message: "Clarification requested."}, c.Trigger(desk.Notice{Event: "field_debrief_clarification_requested", Category: kind,
		Priority: "high", Title: "Clarification needed: " + d.Title, Body: body, Kind: kind, ID: d.ID}, d.Author)
}

// answer keeps the debrief's summary and account: the existing form empties
// both, because it posts only the reply.
func (s *Service) answer(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	reply := c.Values.Text("next_action")
	if reply == "" {
		return desk.Answer{}, desk.Refuse("Write your response before sending it.")
	}
	if len([]rune(reply)) > 512 {
		return desk.Answer{}, desk.Refuse("Keep your response to 512 characters.")
	}
	if _, err := c.Exec(`UPDATE daily_debrief SET status = 'updated', next_action = $2, updated_at = $3 WHERE id = $1`, d.ID, reply, c.Now); err != nil {
		return desk.Answer{}, err
	}
	said := desk.Answer{Message: "Debrief updated."}
	if d.Reviewer == "" || d.Reviewer == c.Person.UserID {
		return said, nil
	}
	return said, c.Trigger(desk.Notice{Event: "field_debrief_clarification_response", Category: kind, Priority: "normal",
		Title: "Clarification response: " + d.Title, Body: "The submitter updated the debrief you asked to be clarified.", Kind: kind, ID: d.ID}, d.Reviewer)
}

// visitKinds are the follow-ups that are a visit to the debrief's school. An
// unknown kind is a follow-up visit, as the existing service reads it.
var visitKinds = map[string]string{"school_visit": "school_visit", "baseline_ssa": "baseline_ssa_visit", "core_visit": "core_visit"}

func (s *Service) accept(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	switch d.Recommended {
	case "partner_coaching":
		return desk.Answer{}, desk.Refuse("Assign the School to a Partner in Planning before accepting a Partner coaching recommendation.")
	case "cluster_meeting", "cluster_training":
		return desk.Answer{}, desk.Refuse("Plan this session from the school's cluster, where its schools and numbers are chosen, then reject the recommendation here.")
	case "core_training":
		return desk.Answer{}, desk.Refuse("Plan this training from the school's Core package, where its course is chosen, then reject the recommendation here.")
	}
	if len(d.Schools) == 0 || d.Schools[0] == "" {
		return desk.Answer{}, desk.Refuse("Select the School that the recommended follow-up belongs to.")
	}
	if d.FollowUpOn == nil {
		return desk.Answer{}, desk.Refuse("The recommendation names no day for the follow-up. Plan it from Planning, then reject the recommendation here.")
	}
	who := d.FollowUpOwner
	if who == "" {
		who = d.StaffID
	}
	if who == "" {
		who = c.Person.StaffProfileID
	}
	var owner string
	found, err := c.One(`SELECT p.id FROM staff_profile p JOIN "user" u ON u.id = p.user_id WHERE (p.id = $1 OR p.user_id = $1)
 AND p.deleted_at IS NULL AND u.is_active AND u.status = 'active' ORDER BY (p.id = $1) DESC LIMIT 1`, []any{who}, &owner)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("Select an active staff member to own the recommended follow-up.")
	}
	if ok, err := mayPlanFor(c, owner, d.Schools[0]); err != nil || !ok {
		if err == nil {
			err = desk.Refuse("%s", oversightOnly)
		}
		return desk.Answer{}, err
	}
	visit := visitKinds[d.Recommended]
	if visit == "" {
		visit = "follow_up_visit"
	}
	made, err := s.Plans.PlanDraft(c, c.Person, activities.Draft{School: d.Schools[0], Owner: owner, ActivityType: visit, FY: d.FY,
		On: *d.FollowUpOn, Focus: d.Intervention, Goal: "Recommended from Field Debrief: " + d.Title}, c.Origin)
	var refusal *activities.Refusal
	if errors.As(err, &refusal) {
		return desk.Answer{}, desk.Refuse("%s", refusal.Message)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	if err := decide(c, d.ID, "accepted", made); err != nil {
		return desk.Answer{}, err
	}
	if err := tellDecision(c, d, "accepted", "accepted — a draft Activity was created"); err != nil {
		return desk.Answer{}, err
	}
	said := desk.Answer{Message: "Recommendation accepted. The draft activity is in the owner's My Plan."}
	if owner == c.Person.StaffProfileID {
		return said, nil
	}
	return said, c.Trigger(desk.Notice{Event: "field_debrief_follow_up_assigned", Category: kind, Priority: "normal",
		Title: "Follow-up activity assigned: " + d.Title,
		Body:  "A field debrief recommendation was accepted and a draft follow-up activity was created for you to schedule.",
		Kind:  "activity", ID: made}, owner)
}

// mayPlanFor is whether the decider may put work at a school on someone's
// plan: their own, or a team member's, at a school one of the two holds. The
// country roles may at any school in their reach.
func mayPlanFor(c *desk.Call, owner, school string) (bool, error) {
	if owner == c.Person.StaffProfileID || !c.Is(rbac.ProgramLead) {
		return true, nil
	}
	holders := []string{c.Person.StaffProfileID}
	members, err := trainingsummary.TeamMembers(c, c.Q, c.Person.StaffProfileID, c.Now)
	if err != nil {
		return false, err
	}
	for _, m := range members {
		if m.StaffID == owner {
			holders = append(holders, owner)
		}
	}
	var held bool
	_, err = c.One(`SELECT EXISTS (SELECT 1 FROM staff_school_assignment WHERE school_id = $1 AND staff_id = ANY($2))`,
		[]any{school, holders}, &held)
	return held, err
}

func (s *Service) reject(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	if err := decide(c, d.ID, "rejected", ""); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Recommendation rejected."}, tellDecision(c, d, "rejected", "rejected")
}

func decide(c *desk.Call, id, status, made string) error {
	_, err := c.Exec(`UPDATE daily_debrief SET recommendation_status = $2, recommendation_accepted_activity_id = COALESCE(NULLIF($3::text, ''),
  recommendation_accepted_activity_id), recommendation_reviewed_by_user_id = $4, recommendation_reviewed_at = $5 WHERE id = $1`,
		id, status, made, c.Person.UserID, c.Now)
	return err
}

func tellDecision(c *desk.Call, d *debriefs.Debrief, word, verdict string) error {
	if d.Author == "" || d.Mine {
		return nil
	}
	return c.Trigger(desk.Notice{Event: "field_debrief_recommendation_reviewed", Category: kind, Priority: "normal",
		Title: "Recommendation " + word + ": " + d.Title,
		Body:  "Your recommended " + debriefs.FollowUpLabel(d.Recommended) + " was " + verdict + ".", Kind: kind, ID: d.ID}, d.Author)
}

func (s *Service) propose(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	suggestion := c.Values.Text("suggestion")
	if suggestion == "" {
		return desk.Answer{}, desk.Refuse("A suggestion is required.")
	}
	var experience *string
	if e := c.Values.Text("related_experience"); e != "" {
		experience = &e
	}
	if _, err := c.Exec(`INSERT INTO daily_debrief_peer_solution (id, created_at, updated_at, debrief_id, author_user_id, suggestion,
  related_experience, status, endorsed_by_user_ids) VALUES ($1, $2, $2, $3, $4, $5, $6, 'proposed', '{}')`,
		cuid.New(), c.Now, d.ID, c.Person.UserID, suggestion, experience); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Peer solution proposed."}, c.Trigger(desk.Notice{Event: "field_debrief_peer_solution", Category: kind,
		Priority: "normal", Title: "A peer proposed a solution on your debrief", Body: first(suggestion, 200), Kind: kind, ID: d.ID}, d.Author)
}

func first(s string, n int) string {
	r := []rune(s)
	return string(r[:min(n, len(r))])
}

// ── What hangs on a debrief ────────────────────────────────────────────────

// settler is who may close a commitment or a support request.
func settler(c *desk.Call, d *debriefs.Debrief) bool {
	return d.Mine || c.Is(debriefs.ManagerRoles...)
}

func (s *Service) loose(c *desk.Call, lock string) (table, id, what string, err error) {
	table, column, missing, done := "daily_debrief_commitment", "commitment_text", "Commitment not found.", "This commitment is already resolved."
	if c.Args[0] == "support" {
		table, column, missing, done = "daily_debrief_support_request", "COALESCE(note, support_type)", "Support request not found.",
			"This support request is already resolved."
	}
	var debrief, status string
	found, err := c.One(`SELECT id, debrief_id, `+column+`, status FROM `+table+` WHERE id = $1`+lock, []any{c.Args[1]}, &id, &debrief, &what, &status)
	if err != nil {
		return "", "", "", err
	}
	if !found {
		return "", "", "", desk.Refuse("%s", missing)
	}
	d, err := s.read(c, debrief)
	if err != nil {
		return "", "", "", err
	}
	if !settler(c, d) {
		return "", "", "", desk.Refuse("Only the debrief submitter or a manager may resolve this item.")
	}
	if status == "resolved" {
		return "", "", "", desk.Refuse("%s", done)
	}
	return table, id, what, nil
}

func (s *Service) resolveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, _, what, err := s.loose(c, "")
	if err != nil {
		return nil, err
	}
	title := "Resolve the commitment"
	if c.Args[0] == "support" {
		title = "Resolve the support request"
	}
	return desk.Confirm(title, "", what, "Mark resolved")(c)
}

func (s *Service) resolve(c *desk.Call) (desk.Answer, error) {
	table, id, _, err := s.loose(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	if table == "daily_debrief_commitment" {
		_, err = c.Exec(`UPDATE daily_debrief_commitment SET status = 'resolved', resolved_at = $2 WHERE id = $1`, id, c.Now)
		return desk.Answer{Message: "Commitment marked resolved."}, err
	}
	_, err = c.Exec(`UPDATE daily_debrief_support_request SET status = 'resolved', resolved_at = $2, resolved_by_user_id = $3 WHERE id = $1`,
		id, c.Now, c.Person.UserID)
	return desk.Answer{Message: "Support request marked resolved."}, err
}

func (s *Service) insightDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	what, err := readInsight(c, "")
	if err != nil {
		return nil, err
	}
	if c.Args[1] == "dismiss" {
		return desk.Confirm("Dismiss the insight", "", what, "Dismiss")(c)
	}
	return desk.Confirm("Acknowledge the insight", "", what, "Acknowledge")(c)
}

func readInsight(c *desk.Call, lock string) (what string, err error) {
	if !c.Is(debriefs.ManagerRoles...) {
		return "", desk.Refuse("Only a manager may review a recurring-issue insight.")
	}
	found, err := c.One(`SELECT description FROM daily_debrief_insight WHERE id = $1`+lock, []any{c.Args[0]}, &what)
	if err == nil && !found {
		err = desk.Refuse("Insight not found.")
	}
	return what, err
}

func (s *Service) insight(c *desk.Call) (desk.Answer, error) {
	if _, err := readInsight(c, " FOR UPDATE"); err != nil {
		return desk.Answer{}, err
	}
	status := map[string]string{"acknowledge": "acknowledged", "dismiss": "dismissed"}[c.Args[1]]
	_, err := c.Exec(`UPDATE daily_debrief_insight SET status = $2 WHERE id = $1`, c.Args[0], status)
	return desk.Answer{Message: "Insight " + status + "."}, err
}

// ── Peer solutions ─────────────────────────────────────────────────────────

type solution struct {
	ID, Debrief, Author, Suggestion, Status, Class string
	Endorsed                                       []string
}

func (s *Service) readSolution(c *desk.Call, lock string) (*solution, error) {
	if c.Args[1] == "classify" && !c.Is(debriefs.DeciderRoles...) {
		return nil, desk.Refuse("Only a Program Lead may classify a peer solution.")
	}
	rows, err := desk.Rows[solution](c, `SELECT id, debrief_id, author_user_id, suggestion, status, COALESCE(pl_classification, ''), endorsed_by_user_ids
 FROM daily_debrief_peer_solution WHERE id = $1`+lock, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Peer solution not found.")
	}
	if d, err := debriefs.Read(c, c.Q, c.Person, c.Now, rows[0].Debrief); err != nil || d == nil {
		if err == nil {
			err = desk.Refuse("You cannot view this debrief.")
		}
		return nil, err
	}
	return &rows[0], nil
}

func (s *Service) solutionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	v, err := s.readSolution(c, "")
	if err != nil {
		return nil, err
	}
	if c.Args[1] == "endorse" {
		return desk.Confirm("Endorse this solution", "", v.Suggestion, "Endorse")(c)
	}
	return desk.Form("Classify this solution", "", "Save", desk.Line(v.Suggestion),
		desk.Select("classification", "What it is worth", v.Class, true, desk.Choices(debriefs.Classifications).Options("Choose one"))), nil
}

func (s *Service) judge(c *desk.Call) (desk.Answer, error) {
	v, err := s.readSolution(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	event, title := "field_debrief_peer_solution_endorsed", "Your peer solution was endorsed"
	said := desk.Answer{Message: "Endorsed."}
	if c.Args[1] == "endorse" {
		if slices.Contains(v.Endorsed, c.Person.UserID) {
			return said, nil
		}
		if _, err := c.Exec(`UPDATE daily_debrief_peer_solution SET endorsed_by_user_ids = endorsed_by_user_ids || $2::varchar,
  status = CASE WHEN status = 'proposed' THEN 'under_discussion' ELSE status END WHERE id = $1`, v.ID, c.Person.UserID); err != nil {
			return desk.Answer{}, err
		}
	} else {
		class := c.Values.Text("classification")
		if !desk.Choices(debriefs.Classifications).Has(class) {
			return desk.Answer{}, desk.Refuse("Choose what the solution is worth.")
		}
		status := v.Status
		if to := map[string]string{"adopt_for_team": "adopted", "pilot": "piloting", "not_applicable": "rejected"}[class]; to != "" {
			status = to
		}
		if _, err := c.Exec(`UPDATE daily_debrief_peer_solution SET pl_classification = $2, pl_classified_by_user_id = $3, pl_classified_at = $4,
  status = $5 WHERE id = $1`, v.ID, class, c.Person.UserID, c.Now, status); err != nil {
			return desk.Answer{}, err
		}
		event, title = "field_debrief_peer_solution_classified", "Your peer solution was classified: "+desk.Choices(debriefs.Classifications).Label(class)
		said.Message = "Peer solution classified."
	}
	if v.Author == "" || v.Author == c.Person.UserID {
		return said, nil
	}
	return said, c.Trigger(desk.Notice{Event: event, Category: kind, Priority: "normal", Title: title, Body: first(v.Suggestion, 200),
		Kind: kind, ID: v.Debrief}, v.Author)
}

// ── Leadership actions ─────────────────────────────────────────────────────

func (s *Service) newAction(c *desk.Call, d *debriefs.Debrief) (desk.Answer, error) {
	issue, action, owner := c.Values.Text("issue"), c.Values.Text("action_text"), c.Values.Text("owner_user_id")
	if issue == "" || action == "" || owner == "" {
		return desk.Answer{}, desk.Refuse("Issue, action, and owner are required.")
	}
	people, err := owners(c, d)
	if err != nil {
		return desk.Answer{}, err
	}
	if !people.Has(owner) {
		return desk.Answer{}, desk.Refuse("Choose an active member of staff to own the action.")
	}
	priority := c.Values.Text("priority")
	if priority == "" {
		priority = "medium"
	}
	if !priorities.Has(priority) {
		return desk.Answer{}, desk.Refuse("Choose a priority from the list.")
	}
	var due any
	if raw := c.Values.Text("due_date"); raw != "" {
		day, ok := desk.ISODay(raw)
		if !ok {
			return desk.Answer{}, desk.Refuse("Enter the due date as a calendar date.")
		}
		due = day
	}
	if _, err := c.Exec(`INSERT INTO daily_debrief_action (id, created_at, updated_at, debrief_id, issue, action, owner_user_id, assigned_by_user_id,
  priority, due_date, status) VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9, 'assigned')`,
		cuid.New(), c.Now, d.ID, issue, action, owner, c.Person.UserID, priority, due); err != nil {
		return desk.Answer{}, err
	}
	if d.Status != "restricted_incident" {
		if err := setStatus(c, d.ID, "action_required"); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: "Leadership action created."},
		tellAction(c, d.ID, "Leadership action assigned to you", action, priority, owner, c.Person.UserID)
}

func setStatus(c *desk.Call, id, status string) error {
	_, err := c.Exec(`UPDATE daily_debrief SET status = $2 WHERE id = $1`, id, status)
	return err
}

func tellAction(c *desk.Call, debrief, title, body, priority string, people ...string) error {
	level := "normal"
	if priority == "high" || priority == "critical" {
		level = "high"
	}
	people = slices.DeleteFunc(people, func(p string) bool { return p == "" })
	slices.Sort(people)
	return c.Trigger(desk.Notice{Event: "field_debrief_action_update", Category: kind, Priority: level, Title: title, Body: body,
		Kind: kind, ID: debrief}, slices.Compact(people)...)
}

type leadAction struct{ ID, Debrief, Issue, Action, Owner, By, Priority, Status string }

func (s *Service) readAction(c *desk.Call, lock string) (*leadAction, error) {
	rows, err := desk.Rows[leadAction](c, `SELECT id, debrief_id, issue, action, owner_user_id, assigned_by_user_id, priority, status
 FROM daily_debrief_action WHERE id = $1`+lock, c.Args[0])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Action not found.")
	}
	a := &rows[0]
	if a.Owner != c.Person.UserID && !c.Is(debriefs.ManagerRoles...) {
		return nil, desk.Refuse("You are not the owner or a manager of this action.")
	}
	if a.Owner != c.Person.UserID {
		// A manager updates the actions of the debriefs they can read.
		if _, err := s.read(c, a.Debrief); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (s *Service) actionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := s.readAction(c, "")
	if err != nil {
		return nil, err
	}
	return desk.Form("Update the action", a.Issue, "Save", desk.Line(a.Action),
		desk.Select("status", "Where it stands", "resolved", true, desk.Choices(debriefs.ActionStatuses).Options("")),
		desk.Area("note", "Note", "", false, 2000, "")), nil
}

func (s *Service) updateAction(c *desk.Call) (desk.Answer, error) {
	a, err := s.readAction(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	status, note := c.Values.Text("status"), c.Values.Text("note")
	if !desk.Choices(debriefs.ActionStatuses).Has(status) {
		return desk.Answer{}, desk.Refuse("Unknown status.")
	}
	ended := status == "resolved" || status == "closed"
	if _, err := c.Exec(`UPDATE daily_debrief_action SET status = $2, updated_at = $3,
  resolution = CASE WHEN $4::bool THEN COALESCE(NULLIF($5::text, ''), resolution) ELSE resolution END,
  resolved_by_user_id = CASE WHEN $4::bool THEN $6::varchar ELSE resolved_by_user_id END,
  resolved_at = CASE WHEN $4::bool THEN $3::timestamptz ELSE resolved_at END WHERE id = $1`,
		a.ID, status, c.Now, ended, note, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	if err := keepStep(c, a.Debrief, status); err != nil {
		return desk.Answer{}, err
	}
	body := note
	if body == "" {
		body = a.Action
	}
	return desk.Answer{Message: "Action updated."}, tellAction(c, a.Debrief,
		"Action update: "+desk.Choices(debriefs.ActionStatuses).Label(status), body, a.Priority, a.Owner, a.By)
}

// keepStep is _sync_debrief_status: an escalated action escalates its debrief;
// once none is, the debrief waits on its open actions, or is resolved.
func keepStep(c *desk.Call, debrief, to string) error {
	var now string
	var escalated, open bool
	if _, err := c.One(`SELECT d.status, EXISTS (SELECT 1 FROM daily_debrief_action a WHERE a.debrief_id = d.id AND a.status = 'escalated'),
  EXISTS (SELECT 1 FROM daily_debrief_action a WHERE a.debrief_id = d.id AND a.status NOT IN ('resolved', 'closed'))
 FROM daily_debrief d WHERE d.id = $1 FOR UPDATE OF d`, []any{debrief}, &now, &escalated, &open); err != nil {
		return err
	}
	target := ""
	switch {
	case now == "restricted_incident":
	case escalated:
		target = "escalated"
	case now == "escalated" && open:
		target = "action_required"
	case now == "escalated", to == "resolved" && !open:
		target = "resolved"
	}
	if target == "" || target == now {
		return nil
	}
	return setStatus(c, debrief, target)
}
