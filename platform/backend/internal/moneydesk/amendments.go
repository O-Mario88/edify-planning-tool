package moneydesk

import (
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
)

const amendmentsPage = "/accounts/budget-amendments"

// amendment is a dated move asked for on work whose money is locked.
type amendment struct {
	ID, Activity, Kind, School, Status, RequestedBy, Reason string
	NewDate                                                 time.Time
}

// readAmendment is amendment_service._get_reviewable.
func readAmendment(c *desk.Call, id string) (*amendment, error) {
	a, err := one[amendment](c, `SELECT m.id, m.activity_id, COALESCE(a.activity_type, ''), COALESCE(s.name, ''), m.status, m.requested_by, m.reason, m.new_date
  FROM budget_amendment m JOIN activity a ON a.id = m.activity_id LEFT JOIN school s ON s.id = a.school_id WHERE m.id = $1`, id)
	switch {
	case err != nil:
		return nil, err
	case a == nil:
		return nil, desk.Refuse("Amendment not found.")
	case !c.Is(accountant) && !c.Is(director):
		return nil, desk.Refuse("Only the Accountant or Country Director may review amendments.")
	case a.RequestedBy == c.Person.UserID:
		return nil, desk.Refuse("You cannot review your own amendment.")
	case a.Status != "submitted" && a.Status != "under_review":
		return nil, desk.Refuse("An amendment in status '%s' can no longer be reviewed.", a.Status)
	}
	return a, nil
}

// amendmentDrawer asks for the review note of one decision.
func (s *Service) amendmentDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := readAmendment(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	title, says, button := "Approve & Apply", "The activity and its costs move to the new date. Its amounts and the money already sent do not change.", "Approve & Apply"
	switch c.Args[1] {
	case "return":
		title, says, button = "Return Amendment", "It goes back to the person who asked. The activity keeps its date.", "Return"
	case "reject":
		title, says, button = "Reject Amendment", "The activity keeps its date and its costs.", "Reject"
	}
	name := a.School
	if name == "" {
		name = a.Kind
	}
	return desk.Form(title, name, button,
		desk.Line(says),
		desk.Line("New date: "+a.NewDate.Format("2 Jan 2006")),
		desk.Line("Reason: "+a.Reason),
		desk.Area("note", "Review note (optional)", "", false, 2000, "")), nil
}

// reviewAmendment is budget_amendment_action: approve and apply, return, or
// reject.
func (s *Service) reviewAmendment(c *desk.Call) (desk.Answer, error) {
	if err := hold(c, "amendment", c.Args[0]); err != nil {
		return desk.Answer{}, err
	}
	a, err := readAmendment(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	verbs := map[string][2]string{
		"approve": {"applied", "Amendment approved and applied."},
		"return":  {"returned", "Amendment returned to the requester."},
		"reject":  {"rejected", "Amendment rejected."},
	}
	verb := verbs[c.Args[1]]
	if verb[0] == "applied" {
		if err := activities.NoteAmendedMove(c, c.Tx(), a.Activity, a.NewDate, c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`SELECT gateway_money_desk.review_amendment($1, $2, $3, $4, $5)`,
		a.ID, verb[0], c.Values.Text("note"), c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	payload := map[string]any{"activity_id": a.Activity}
	if verb[0] == "applied" {
		payload["new_date"] = a.NewDate.Format(time.DateOnly)
	}
	if err := c.Audit("budget_amendment."+verb[0], "BudgetAmendment", a.ID, payload); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: verb[1], Redirect: amendmentsPage}, nil
}
