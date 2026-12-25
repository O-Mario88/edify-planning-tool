// Package actiondesk saves what a person answers a colleague with outside a
// plan: a school action acknowledged or raised to a supervisor
// (action_views.action_transition_view), an escalation raised, picked up or
// decided (escalation_views.escalations_view), and what a reader thinks of a
// Help Center article (help_center.views.feedback).
package actiondesk

import (
	"errors"
	"fmt"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/escalations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/helpcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myactions"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
)

const (
	escalationKind = "escalation"
	escalationRow  = "LeadershipEscalation"
	actionRow      = "TeamAction"
)

// Routes are the package's saves.
func Routes() []desk.Route {
	return []desk.Route{
		{Path: `/actions/([^/]+)/(acknowledge|escalate)`, Gate: myactions.Path, Drawer: actionDrawer, Save: stepAction},
		{Path: escalations.Path, Form: "raise", Gate: escalations.Path, Save: raise},
		{Path: escalations.Path + `/([^/]+)/acknowledge`, Gate: escalations.Path, Drawer: pickUpDrawer, Save: pickUp},
		{Path: escalations.Path + `/([^/]+)/decide`, Gate: escalations.Path, Drawer: decideDrawer, Save: decide},
		{Path: `/help/articles/([^/]+)/feedback`, Gate: "/help/", Drawer: feedbackDrawer, Save: feedback},
	}
}

// Draw opens My Actions' steps as drawers and asks what an article's reader
// thought of it.
func Draw(d *desk.Desk) {
	d.Draw(`/actions/(?:mine|sent)`, func(_ *desk.Call, page *screensv1.GetPageResponse) error {
		desk.Tables(page, func(t *screensv1.PageTable) {
			for _, r := range t.GetRows() {
				for _, cell := range r.GetCells() {
					for _, a := range cell.GetActions() {
						a.Drawer = a.Drawer || strings.HasPrefix(a.GetHref(), "/actions/")
					}
				}
			}
		})
		return nil
	})
	d.Draw(`/help/(?:articles|roles|workflows|features)/[^/]+`, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		slug := helpcenter.SlugOf(strings.TrimSuffix(c.Path, "/"))
		if slug == "" {
			return nil
		}
		page.Blocks = append(page.Blocks, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{
			Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{
				Links: []*screensv1.PageLink{{Text: "Was this helpful?", Href: "/help/articles/" + slug + "/feedback", Drawer: true}}}}}}}}})
		return nil
	})
}

// said is a writer's own refusal as the drawer's.
func said(err error) error {
	var escalation *escalations.RaiseError
	var step *actionsweep.SendError
	switch {
	case errors.As(err, &escalation):
		return desk.Refuse("%s", escalation.Message)
	case errors.As(err, &step):
		return desk.Refuse("%s", step.Error())
	}
	return err
}

// ── School actions ─────────────────────────────────────────────────────────

// readAction is the action and whether this step is the person's to make: the
// recipient acknowledges, the sender escalates, Admin does either.
func readAction(c *desk.Call, lock bool) (*actionsweep.Action, error) {
	a, err := actionsweep.ReadAction(c, c.Q, c.Args[0], lock)
	switch {
	case err != nil:
		return nil, err
	case a == nil:
		return nil, desk.Refuse("Action not found.")
	case c.Is(rbac.Admin):
	case c.Args[1] == "acknowledge" && a.Recipient != c.Person.UserID:
		return nil, desk.Refuse("This action was not assigned to you.")
	case c.Args[1] == "escalate" && a.Sender != c.Person.UserID:
		return nil, desk.Refuse("You did not send this action.")
	}
	return a, nil
}

func actionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := readAction(c, false)
	if err != nil {
		return nil, err
	}
	if c.Args[1] == "escalate" {
		return desk.Form("Escalate the action", a.Requested, "Escalate",
			desk.Line("Your supervisor is told this is overdue. The person you sent it to still owes the work.")), nil
	}
	return desk.Form("Acknowledge the action", a.Requested, "Acknowledge",
		desk.Line("The sender sees that you have it. It closes on its own once the work is done.")), nil
}

func stepAction(c *desk.Call) (desk.Answer, error) {
	a, err := readAction(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	audited := func(state string) error {
		return c.Audit("school_action."+state, actionRow, a.ID, map[string]any{"condition_key": a.ConditionKey})
	}
	if c.Args[1] == "acknowledge" {
		changed, err := actionsweep.Acknowledge(c, c.Tx(), a, c.Now)
		if err != nil || !changed {
			return desk.Answer{Message: "Nothing to acknowledge: this action has already moved on."}, err
		}
		return desk.Answer{Message: "Acknowledged."}, audited("acknowledged")
	}
	if _, err := actionsweep.Escalate(c, c.Tx(), c.Push(), a, c.Now); err != nil {
		return desk.Answer{}, said(err)
	}
	return desk.Answer{Message: "Escalated to your supervisor."}, audited("escalated")
}

// ── Escalations ────────────────────────────────────────────────────────────

func raise(c *desk.Call) (desk.Answer, error) {
	v := c.Values
	r := escalations.Raise{RaiserID: c.Person.UserID, RaiserRole: c.Person.ActiveRole, RaiserName: c.Person.Name,
		Category: v.Text("category"), Severity: v.Text("severity"), Subject: v.Text("subject"), Detail: v.Text("detail"),
		RequestedDecision: v.Text("requested_decision"), ScopeType: v.Text("scope_type"), ScopeID: v.Text("scope_id"),
		ScopeName: v.Text("scope_name"), Origin: c.Origin}
	if day := v.Text("due_date"); day != "" {
		due, err := time.Parse(time.DateOnly, day)
		if err != nil {
			return desk.Answer{}, desk.Refuse("Enter the needed-by date as a calendar date.")
		}
		r.Due = &due
	}
	raised, err := escalations.RaiseIn(c, c.Tx(), c.Push(), c.Now, r)
	if err != nil {
		return desk.Answer{}, said(err)
	}
	return desk.Answer{Message: fmt.Sprintf("Escalated to the %s — “%s”. They have been notified.", raised.AddressedTo, r.Subject)}, nil
}

func pickUpDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := escalations.ForDecider(c, c.Q, c.Person, c.Args[0], false)
	if err != nil {
		return nil, said(err)
	}
	return desk.Form("Acknowledge the escalation", w.Subject, "Acknowledge",
		desk.Line("The person who raised it is told you have picked it up. Your decision follows.")), nil
}

func pickUp(c *desk.Call) (desk.Answer, error) {
	w, err := escalations.ForDecider(c, c.Q, c.Person, c.Args[0], true)
	if err == nil {
		err = escalations.Acknowledge(c, c.Tx(), w, c.Person.UserID, c.Now)
	}
	if err != nil {
		return desk.Answer{}, said(err)
	}
	tellRaiser(c, w, escalations.AcknowledgedEvent, "Your escalation was acknowledged", w.Subject)
	return desk.Answer{Message: "Escalation acknowledged."}, c.Audit("escalation_acknowledge", escalationRow, w.ID, nil)
}

func decideDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	w, err := escalations.ForDecider(c, c.Q, c.Person, c.Args[0], false)
	if err != nil {
		return nil, said(err)
	}
	items := []*desk.Item{desk.Heading("What is happening"), desk.Line(w.Detail)}
	if w.Asked != "" {
		items = append(items, desk.Line("Asking for: "+w.Asked))
	}
	items = append(items, desk.Select("decision", "Decision", "", true, desk.Choices(escalations.Decisions()).Options("Decide…")),
		desk.Area("decision_note", "Reasoning", "", true, 0, "Why — the raiser needs the reasoning."))
	return desk.Form("Decide the escalation", w.Subject, "Record decision", items...), nil
}

func decide(c *desk.Call) (desk.Answer, error) {
	w, err := escalations.ForDecider(c, c.Q, c.Person, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, said(err)
	}
	decision, note := c.Values.Text("decision"), c.Values.Text("decision_note")
	label, err := escalations.Resolve(c, c.Tx(), w, c.Person.UserID, decision, note, c.Now)
	if err != nil {
		return desk.Answer{}, said(err)
	}
	// The addressees have nothing left to act on, and the raiser's
	// "acknowledged" notice is answered by the decision.
	for _, event := range []string{escalations.OpenEvent, escalations.AcknowledgedEvent} {
		if err := c.Settle(event, escalationKind, w.ID); err != nil {
			return desk.Answer{}, err
		}
	}
	tellRaiser(c, w, escalations.DecidedEvent, w.Level+" decision: "+label, w.Subject+" — "+cut(note, 200))
	raiser := w.RaisedByName
	if raiser == "" {
		raiser = "the raiser"
	}
	return desk.Answer{Message: fmt.Sprintf("Decision recorded — %s has been notified.", raiser)},
		c.AuditRow(desk.Row{Action: "escalation_resolve", Kind: escalationRow, ID: w.ID, Reason: note,
			Payload: map[string]any{"decision": decision, "subject": w.Subject}})
}

// tellRaiser is _notify_raiser: never a reason to lose the decision.
func tellRaiser(c *desk.Call, w *escalations.Waiting, event, title, body string) {
	if w.RaisedBy == "" {
		return
	}
	if err := c.Try(func() error {
		return c.Notify(w.ID, activities.Notice{Title: title, Body: cut(body, 300), Event: event, Category: "leadership",
			ContextType: escalationKind, Priority: "normal"},
			activities.NoticeTo{UserID: w.RaisedBy, Route: escalations.Path, Label: "Open Escalation"})
	}); err != nil {
		c.Logger().WarnContext(c, "the escalation's raiser was not told", "escalation", w.ID, "error", err.Error())
	}
}

// cut is a Python slice [:n].
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ── The Help Center ────────────────────────────────────────────────────────

var opinions = desk.Choices{{"helpful", "Yes, it helped"}, {"outdated", "Report outdated"}, {"missing", "Report missing step"}}

func feedbackDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := readArticle(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Was this helpful?", a.Title, "Send feedback",
		desk.Select("feedback_type", "Your answer", "helpful", true, opinions.Options("")),
		desk.Area("comment", "Anything to add", "", false, 0, "")), nil
}

func readArticle(c *desk.Call) (helpcenter.Readable, error) {
	a, ok, err := helpcenter.Reading(c, c.Q, c.Person, c.Args[0])
	if err == nil && !ok {
		err = desk.Refuse(desk.NoPage)
	}
	return a, err
}

func feedback(c *desk.Call) (desk.Answer, error) {
	a, err := readArticle(c)
	if err != nil {
		return desk.Answer{}, err
	}
	kind := c.Values.Text("feedback_type")
	if kind == "" {
		kind = "helpful"
	}
	if !opinions.Has(kind) {
		return desk.Answer{}, desk.Refuse("Choose one of the answers.")
	}
	var helped *bool // a missing step says nothing of the rest
	if kind != "missing" {
		yes := kind == "helpful"
		helped = &yes
	}
	if _, err := c.Exec(`SELECT gateway_workforce_ops.record_help_feedback($1, $2, $3, $4, $5, $6, $7)`, a.ID, c.Person.UserID,
		c.Person.ActiveRole, helped, kind, c.Values.Text("comment"), "/help/articles/"+c.Args[0]); err != nil {
		return desk.Answer{}, fmt.Errorf("actiondesk: recording the feedback: %w", err)
	}
	return desk.Answer{Message: "Thanks — your feedback has been recorded for the documentation review queue."}, nil
}
