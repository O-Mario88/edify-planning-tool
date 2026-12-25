package leaddesk

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningoversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

const (
	notYourTeams  = "That record is not in your team."
	noLongerTrue  = "That condition is no longer true of this record, so there is nothing to send."
	noSchoolOwner = "This work has no school, so there is no assigned owner to hold responsible. Raise it with the team directly."

	notCoreSender  = "Sending an action here belongs to the supervisor of the team. You can read this page but not send from it."
	notTeamCore    = "That core school is not in your team, so there is nobody here to send it to."
	notYoursDecide = "This recommendation is not yours to decide."
)

// ── A planning risk, to whoever answers for it ─────────────────────────────

func record(c *desk.Call) (*planningoversight.Record, error) {
	rec, refusal, err := planningoversight.NewService(c.Pool, func() time.Time { return c.Now }).Record(c, c.Person, c.Query)
	switch {
	case errors.Is(err, planningoversight.ErrDetailHandOn):
		return nil, desk.ErrPass
	case err != nil:
		return nil, err
	case refusal != "":
		return nil, desk.Refuse("%s", refusal)
	}
	return rec, nil
}

// riskDrawer is the record with what may be sent about it. A record with
// nothing to send, and any record for a reader who is not a Programme Lead,
// is the page's own drawer.
func (s *Service) riskDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !c.Is(rbac.ProgramLead) {
		return nil, desk.ErrPass
	}
	rec, err := record(c)
	if err != nil {
		return nil, err
	}
	risks := rec.Sendable()
	if len(risks) == 0 {
		return nil, desk.ErrPass
	}
	d := rec.Drawer
	items := []*desk.Item{desk.Heading("Needs attention")}
	options := desk.Choices{}
	for _, r := range risks {
		items = append(items, desk.Line(r.Action+": "+r.Reason+" Owner: "+r.Owner+"."))
		options = append(options, [2]string{r.Key, r.Action + " — send to " + r.Owner})
	}
	submit := "Send to " + risks[0].Owner
	if len(risks) > 1 {
		submit = "Send"
	}
	items = append(items, desk.Select("risk", "What to send", risks[0].Key, true, options.Options("")), note("Note for the recipient"))
	return desk.Form(d.Title, d.Subtitle, submit, append(items, d.Items...)...), nil
}

func (s *Service) sendRisk(c *desk.Call) (desk.Answer, error) {
	if !c.Is(rbac.ProgramLead) {
		return desk.Answer{}, desk.Refuse(notSupervisor)
	}
	rec, err := record(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if !rec.Found {
		return desk.Answer{}, desk.Refuse(notYourTeams)
	}
	risks := rec.Risks()
	i := slices.IndexFunc(risks, func(r planningoversight.SendRisk) bool { return r.Key == c.Values.Text("risk") })
	if i < 0 {
		return desk.Answer{}, desk.Refuse(noLongerTrue)
	}
	risk, words := risks[i], c.Values.Text("note")
	kind, id := "activity", rec.ActivityID
	if id == "" {
		kind, id = "assignment", rec.AssignmentID
	}
	if risk.Role != "" {
		return s.nudge(c, rec, risk, kind, id, words)
	}
	if rec.SchoolPK == "" {
		return desk.Answer{}, desk.Refuse(noSchoolOwner)
	}
	within := rec.Supervised
	if len(within) == 0 {
		within = nil
	}
	owner, err := actionsweep.SchoolOwner(c, c.Q, rec.SchoolPK, within)
	if err != nil {
		return desk.Answer{}, err
	}
	sent, err := ask(c, actionsweep.Ask{IssueType: risk.Key, ConditionKey: "oversight|" + risk.Key + "|" + kind + "|" + id, Severity: risk.Severity,
		Detail: risk.Reason, RelatedActivityID: rec.ActivityID, SchoolID: rec.SchoolPK, FY: rec.FY, MonthOfFY: rec.Month, Recipient: owner, Note: words})
	if err != nil {
		return desk.Answer{}, err
	}
	return tracked(sent, "the responsible staff member"), nil
}

// nudge is nudge_role_queue: Impact Assessment's or the Accountant's queue
// asked to clear one record. Nobody in a queue owns it, so no action is kept.
func (s *Service) nudge(c *desk.Call, rec *planningoversight.Record, risk planningoversight.SendRisk, kind, id, words string) (desk.Answer, error) {
	where, asker := rec.Context, c.Person.Name
	if where == "" {
		where = "an activity"
	}
	if asker == "" {
		asker = "A supervisor"
	}
	body := asker + " asked about " + where + ": " + risk.Reason
	if words != "" {
		body += "\n\n" + words
	}
	context, priority, route := "Activity", "normal", risk.Route
	if kind == "assignment" {
		context = "PartnerAssignment"
	}
	if risk.Severity == "critical" {
		priority = "high"
	}
	if route == "" {
		route = dashboardPath
	}
	told, err := c.NudgeQueue(desk.Nudge{Role: risk.Role, Subject: risk.Action + " — " + where, Body: body, Kind: context, ID: id,
		Event: "oversight_nudge." + risk.Key, Route: route, Action: risk.Action, Priority: priority, Sender: c.Person.UserID, SenderRole: c.Person.ActiveRole})
	if err != nil {
		return desk.Answer{}, err
	}
	if told == 0 {
		return desk.Answer{}, desk.Refuse("There is no active %s on the system, so this cannot be asked of anyone here.", queueNames[risk.Role])
	}
	return desk.Answer{Message: "Sent to " + strconv.Itoa(told) + " colleague(s) in that queue."}, nil
}

var queueNames = map[string]string{rbac.ImpactAssessment: "Impact Assessment", accountant: "Accountant"}

// ── A Core school's package, to its officer ────────────────────────────────

// coreSchool is the team's core school the sender names, with its officer.
func coreSchool(c *desk.Call) (id, name, owner string, within []string, a actionsweep.Ask, err error) {
	if !c.Is(rbac.ProgramLead, rbac.Admin) {
		return "", "", "", nil, a, desk.Refuse(notCoreSender)
	}
	if _, within, err = span(c); err != nil {
		return
	}
	code := strings.TrimSpace(c.Query.Get("school_id"))
	found, err := c.One(`SELECT s.id, s.name FROM school s WHERE s.school_id = $1 AND s.deleted_at IS NULL AND s.school_type = 'core'
 AND s.operational_status = ANY($3)
 AND EXISTS (SELECT 1 FROM staff_school_assignment a WHERE a.school_id = s.id AND a.staff_id = ANY($2))`,
		[]any{code, orEmpty(within), operating}, &id, &name)
	if err != nil {
		return
	}
	if !found {
		err = desk.Refuse(notTeamCore)
		return
	}
	if a, err = actionsweep.CoreAsk(c, c.Q, id, code, year(c), c.Today()); err != nil {
		err = said(err)
		return
	}
	owner, err = actionsweep.SchoolOwner(c, c.Q, id, within)
	return
}

func (s *Service) coreDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, name, owner, _, a, err := coreSchool(c)
	if err != nil {
		return nil, err
	}
	officer, err := personName(c, owner)
	if err != nil {
		return nil, err
	}
	return desk.Form("Send to "+firstName(officer), name, "Send to "+firstName(officer), desk.Line(a.Detail), note("Note (optional)")), nil
}

func (s *Service) sendCore(c *desk.Call) (desk.Answer, error) {
	_, _, owner, _, a, err := coreSchool(c)
	if err != nil {
		return desk.Answer{}, err
	}
	a.Recipient, a.Note = owner, c.Values.Text("note")
	sent, err := ask(c, a)
	if err != nil {
		return desk.Answer{}, err
	}
	return tracked(sent, "the responsible staff member"), nil
}

// ── A recorded SSA recommendation, by the school's owner ───────────────────

type recommendation struct{ id, school, area, state string }

func readRecommendation(c *desk.Call, lock string) (r recommendation, err error) {
	r.id = c.Args[0]
	found, err := c.One(`SELECT r.school_id, r.intervention, r.state FROM ssa_recommendation r WHERE r.id = $1`+lock,
		[]any{r.id}, &r.school, &r.area, &r.state)
	if err != nil {
		return r, err
	}
	if !found {
		return r, desk.Refuse(desk.NoPage)
	}
	scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
	if err != nil {
		return r, err
	}
	if !schoolprofile.MayWriteSchool(scope, r.school) {
		return r, desk.Refuse(notYoursDecide)
	}
	return r, nil
}

func (s *Service) recommendationDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	r, err := readRecommendation(c, "")
	if err != nil {
		return nil, err
	}
	area := schoolprofile.InterventionName(r.area)
	switch c.Args[1] {
	case "accept":
		return desk.Confirm("Accept this recommendation", area, "You take this need on. Plan the support from the school's Schedule.", "Accept")(c)
	case "defer":
		return desk.Form("Defer this recommendation", area, "Defer", desk.Line("The school still has the weakness, so it stays on the list."),
			desk.Area("reason", "Reason to defer", "", true, 1000, "")), nil
	}
	return desk.Form("Reject this recommendation", area, "Reject", desk.Line("This closes the need without the work being done."),
		desk.Area("reason", "Reason to reject", "", true, 1000, "")), nil
}

func (s *Service) recommendation(c *desk.Call) (desk.Answer, error) {
	r, err := readRecommendation(c, " FOR UPDATE")
	if err != nil {
		return desk.Answer{}, err
	}
	action, reason := c.Args[1], c.Values.Text("reason")
	state := map[string]string{"accept": "accepted", "defer": "deferred", "reject": "rejected"}[action]
	switch {
	case action == "defer" && reason == "":
		return desk.Answer{}, desk.Refuse("Deferring a measured weakness requires a reason.")
	case action == "reject" && reason == "":
		return desk.Answer{}, desk.Refuse("Rejecting a measured weakness requires a reason.")
	case !schoolprofile.RecommendationLive(r.state):
		return desk.Answer{}, desk.Refuse("This recommendation is already %s.", schoolprofile.RecommendationState(r.state))
	}
	if action == "accept" {
		reason = ""
	}
	if _, err := c.Exec(`UPDATE ssa_recommendation SET state = $2::varchar, decided_by_id = $3::varchar, decided_at = $4, updated_at = $4,
  decision_reason = CASE WHEN $5::text = '' THEN decision_reason ELSE $5::text END, owner_id = CASE WHEN $2::varchar = 'accepted' THEN $3::varchar ELSE owner_id END WHERE id = $1`,
		r.id, state, c.Person.UserID, c.Now, reason); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("ssa.recommendation_"+state, "ssa_recommendation", r.id, map[string]any{"school": r.school, "intervention": r.area, "state": state,
		"reason": reason}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: schoolprofile.InterventionName(r.area) + ": " + schoolprofile.RecommendationState(state) + "."}, nil
}
