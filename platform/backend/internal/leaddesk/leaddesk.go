// Package leaddesk saves what a Programme Lead, and the Country Director over
// them, asks of others from the oversight pages: reminders about an officer's
// work, a school's urgent need, a planning risk, a Core school's package, and
// the answers to a follow-up. Supervision asks; it never changes the work.
package leaddesk

import (
	"errors"
	"slices"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

const (
	dashboardPath = "/dashboard"
	teamPath      = "/team-planning-oversight/"
	countryPath   = "/country-planning-oversight/"
	corePath      = "/core-schools"

	overdueReminder = "pl_activity_overdue_reminder"

	notPastDue    = "Only the officer's Programme Lead can send a past-due plan, and only while it is still past due."
	notSupervisor = "Delegating work here belongs to the Programme Lead who supervises the team. You can read this page but not send from it."
	notThisDue    = "Only the officer's Programme Lead can send this, and only for work the officer has not completed that is due by the end of this week."
)

// The roles rbac does not name.
const (
	countryDirector = "CountryDirector"
	accountant      = "Accountant"
)

// Service is the Lead's and Director's asks.
type Service struct{}

// Routes are the package's saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: `/dashboard/notify-past-due/([^/]+)/?`, Gate: dashboardPath, Drawer: s.pastDueDrawer, Save: s.remindPastDue},
		{Path: `/dashboard/pl-week-send/([^/]+)/?`, Gate: dashboardPath, Drawer: s.weekDrawer, Save: s.remindWeek},
		{Path: `/dashboard/pl-send-urgent-action`, Gate: dashboardPath, Drawer: s.urgentDrawer, Save: s.sendUrgent},
		{Path: `/team-planning-oversight/(?:detail|send)`, Open: true, Drawer: s.riskDrawer, Save: s.sendRisk},
		{Path: `/core-schools/oversight/send`, Gate: corePath, Drawer: s.coreDrawer, Save: s.sendCore},
		{Path: `/core-schools/recommendations/([^/]+)/(accept|defer|reject)`, Gate: corePath, Drawer: s.recommendationDrawer, Save: s.recommendation},
		{Path: `/planning-follow-ups/([^/]+)/(acknowledge|ask|waiting|return)`, Gate: teamPath, Drawer: s.answerDrawer, Save: s.answer},
		{Path: `/country-planning-oversight/follow-up/([^/]+)/(close|cancel|escalate)`, Gate: countryPath, Drawer: s.directDrawer, Save: s.direct},
		{Path: `/ia/collection/([^/]+)/ask-owner/?`, Gate: worklistPath, Roles: []string{rbac.ImpactAssessment}, Denied: notCollecting, Drawer: s.collectDrawer, Save: s.collect},
	}
}

// Draw adds the buttons the pages' own builders leave out.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(dashboardPath, s.drawUrgent)
	d.Draw(`/team-planning-oversight`, s.drawFollowUp)
	d.Draw(`/team-targets`, s.drawFollowUp)
	d.Draw(`/country-planning-oversight`, s.drawFollowUps)
}

// team is team_members in both ids.
func team(c *desk.Call) ([]string, error) {
	members, err := trainingsummary.TeamMembers(c, c.Q, c.Person.StaffProfileID, c.Now)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range members {
		ids = append(ids, m.StaffID)
		if m.UserID != "" {
			ids = append(ids, m.UserID)
		}
	}
	return ids, nil
}

// remindable is the work behind a reminder; due is whether it is not yet
// past its day.
func remindable(c *desk.Call, week bool) (work *myplan.Reminded, due bool, err error) {
	refusal, read := notPastDue, myplan.TeamPastDue
	if week {
		refusal, read = notThisDue, myplan.TeamWeekWork
	}
	if !c.Is(rbac.ProgramLead) {
		return nil, false, desk.Refuse("%s", refusal)
	}
	ids, err := team(c)
	if err != nil {
		return nil, false, err
	}
	if work, err = read(c, c.Q, ids, c.Args[0], c.Today()); err != nil {
		return nil, false, err
	}
	if work == nil {
		return nil, false, desk.Refuse("%s", refusal)
	}
	return work, week && !(work.Day != nil && work.Day.Before(c.Today())), nil
}

func (s *Service) pastDueDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return remindDrawer(c, false)
}
func (s *Service) weekDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	return remindDrawer(c, true)
}

func remindDrawer(c *desk.Call, week bool) (*screensv1.PageDrawer, error) {
	work, due, err := remindable(c, week)
	if err != nil {
		return nil, err
	}
	name, err := personName(c, work.Owner)
	if err != nil {
		return nil, err
	}
	_, body := reminder(work, due)
	return desk.Confirm("Send to "+firstName(name), work.TypeLabel+" · "+work.Where, "They will be told: “"+body+"”", "Send to "+firstName(name))(c)
}

func (s *Service) remindPastDue(c *desk.Call) (desk.Answer, error) { return remind(c, false) }
func (s *Service) remindWeek(c *desk.Call) (desk.Answer, error)    { return remind(c, true) }

func remind(c *desk.Call, week bool) (desk.Answer, error) {
	work, due, err := remindable(c, week)
	if err != nil {
		return desk.Answer{}, err
	}
	name, err := personName(c, work.Owner)
	if err != nil {
		return desk.Answer{}, err
	}
	title, body := reminder(work, due)
	if err := c.Trigger(desk.Notice{Event: overdueReminder, Category: "action_required", Priority: "high", Title: title, Body: body,
		Kind: "activity", ID: work.ID, Sender: c.Person.UserID}, work.Owner); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Sent to " + firstName(name) + "."}, nil
}

// reminder is _send_lead_reminder's notice.
func reminder(w *myplan.Reminded, due bool) (title, body string) {
	day := "the scheduled date"
	if w.Day != nil {
		day = w.Day.Format("Jan 2, 2006")
	}
	if due {
		return "Action Required: " + w.TypeLabel + " due " + day,
			"Your activity for " + w.Where + " is due on " + day + ". Please complete it — enter its Salesforce ID — or reschedule it."
	}
	return "Action Required: Overdue " + w.TypeLabel,
		"Your activity for " + w.Where + " scheduled on " + day + " is past due. Please complete, reschedule, or cancel this activity."
}

func personName(c *desk.Call, id string) (string, error) {
	name := ""
	_, err := c.One(`SELECT COALESCE(u.name, '') FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id
 WHERE sp.id = $1 OR u.id = $1 ORDER BY sp.id = $1 DESC NULLS LAST LIMIT 1`, []any{id}, &name)
	if strings.TrimSpace(name) == "" {
		name = "Team Member"
	}
	return name, err
}

func firstName(name string) string {
	if f := strings.Fields(name); len(f) > 0 && name != "Team Member" {
		return f[0]
	}
	return name
}

// ask sends one action in the save's transaction, its refusal in words.
func ask(c *desk.Call, a actionsweep.Ask) (actionsweep.Sent, error) {
	a.SenderID, a.SenderRole, a.SenderName, a.Origin = c.Person.UserID, c.Person.ActiveRole, c.Person.Name, c.Origin
	sent, err := actionsweep.Send(c, c.Tx(), c.Push(), c.Logger(), c.Now, c.Today(), a)
	c.Reached(sent.Told...)
	return sent, said(err)
}

func said(err error) error {
	var refusal *actionsweep.SendError
	if errors.As(err, &refusal) {
		return desk.Refuse("%s", refusal.Message)
	}
	return err
}

func tracked(sent actionsweep.Sent, fallback string) desk.Answer {
	name := sent.RecipientName
	if name == "" {
		name = fallback
	}
	return desk.Answer{Message: "Sent to " + name + ". Tracked under Actions Sent."}
}

func note(label string) *desk.Item {
	return desk.Area("note", label, "", false, 1000, "Add a note (optional)")
}

// span is who the sender may hold responsible: a Lead's own team, anyone for
// a role with the whole country.
func span(c *desk.Call) (schooldirectory.Scope, []string, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
	if err != nil {
		return scope, nil, err
	}
	return scope, slices.Clone(scope.SupervisedStaffIDs), nil
}

func year(c *desk.Call) string {
	if fy := strings.TrimSpace(c.Query.Get("fy")); fy != "" {
		return fy
	}
	return schooldirectory.OperationalFY(c.Now)
}
