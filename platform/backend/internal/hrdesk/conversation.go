package hrdesk

import (
	"fmt"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/perfconversation"
)

const (
	notRating     = "'%s' is not a valid performance rating."
	noWindow      = "The performance form is locked outside an HR-activated window."
	notFunctional = "Only the configured functional manager writes this column."
)

// openWindow is the window the review's year has open, "" when none is.
func openWindow(c *desk.Call, a *agreement) (string, error) {
	var window string
	if _, err := c.One(`SELECT active_window FROM hr_performance_cycle WHERE fy = $1`, []any{a.FY}, &window); err != nil {
		return "", err
	}
	if window == "none" {
		return "", nil
	}
	return window, nil
}

// writable refuses the form outside an open window, and in one already
// signed off.
func writable(c *desk.Call, a *agreement) error {
	window, err := openWindow(c, a)
	if err != nil {
		return err
	}
	if window == "" {
		return desk.Refuse(noWindow)
	}
	var signed bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM hr_performance_snapshot WHERE review_id = $1 AND "window" = $2 AND signed_off_at IS NOT NULL)`,
		[]any{a.ID, window}, &signed); err != nil {
		return err
	}
	if signed {
		return desk.Refuse("The %s conversation has been signed off. Changing it now needs a governed amendment, not an edit.", strings.ReplaceAll(window, "_", " "))
	}
	return nil
}

func (a *agreement) own(c *desk.Call) bool { return a.UserID != "" && a.UserID == c.Person.UserID }

func (a *agreement) functional(c *desk.Call) bool {
	return a.Functional != nil && *a.Functional == c.Person.UserID
}

// reviewer is whether the reader reviews the employee, or covers whoever does.
func (a *agreement) reviewer(c *desk.Call) (bool, error) {
	return perfconversation.Reviews(c, c.Q, a.Staff, a.Role, c.Person.StaffProfileID, c.Now)
}

func oversees(c *desk.Call) bool { return c.Is(humanResources, "Admin") }

// mayWrite refuses a channel that is not the reader's.
func (a *agreement) mayWrite(c *desk.Call, channel string) error {
	switch channel {
	case "employee":
		if !a.own(c) {
			return desk.Refuse("Only the employee writes their own reflection.")
		}
		return nil
	case "functional":
		if !a.functional(c) {
			return desk.Refuse(notFunctional)
		}
		return nil
	}
	mine, err := a.reviewer(c)
	if err != nil || mine {
		return err
	}
	var who string
	if _, err := c.One(`
SELECT su.name FROM staff_supervisor_assignment l JOIN staff_profile sp ON sp.id = l.supervisor_id JOIN "user" su ON su.id = sp.user_id
WHERE l.supervisee_id = $1 AND su.active_role = ANY($2) AND su.is_active AND su.deleted_at IS NULL AND sp.deleted_at IS NULL AND sp.onboarding_state = ANY($3)
ORDER BY sp.id LIMIT 1`, []any{a.Staff, perfconversation.ReviewerRoles(a.Role), perfconversation.LiveStates()}, &who); err != nil {
		return err
	}
	if oversees(c) {
		if who == "" {
			who = "the manager"
		}
		return desk.Refuse("HR oversees the cycle but does not write the manager columns on a manager's behalf. Return the review to %s instead.", who)
	}
	if who == "" {
		who = "the reporting manager"
	}
	return desk.Refuse("Only %s may write the manager columns for this review.", who)
}

func back(c *desk.Call, a *agreement, said string) desk.Answer {
	if a.own(c) {
		return desk.Answer{Message: said, Redirect: conversationPage}
	}
	return desk.Answer{Message: said, Redirect: conversationPage + "?staff=" + a.Staff}
}

func spoke(c *desk.Call, a *agreement) error {
	_, err := c.Exec(`UPDATE hr_performance_review SET employee_reflection_at = $2, updated_at = $2 WHERE id = $1`, a.ID, c.Now)
	return err
}

// line is one priority or commitment and the review it is on.
type line struct {
	review, name                                string
	reflection, assessment, action, behaviour   *string
	employeeRating, managerRating, functionalIs *string
}

func priority(c *desk.Call) (*line, *agreement, error) {
	var x line
	found, err := c.One(`SELECT review_id, sequence || '. ' || outcome_statement, employee_reflection, manager_assessment, agreed_action, employee_rating, manager_rating, functional_manager_rating
FROM hr_performance_priority WHERE id = $1`, []any{c.Args[0]}, &x.review, &x.name, &x.reflection, &x.assessment, &x.action, &x.employeeRating, &x.managerRating, &x.functionalIs)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, desk.Refuse("That priority no longer exists.")
	}
	return allowed(c, &x)
}

// allowed reads the line's review and refuses a reader who may not write
// the channel the address names, now.
func allowed(c *desk.Call, x *line) (*line, *agreement, error) {
	a, err := review(c, x.review, false)
	if err != nil {
		return nil, nil, err
	}
	return x, a, writable(c, a)
}

func (s *Service) priorityDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, a, err := priority(c)
	if err != nil {
		return nil, err
	}
	if err := a.mayWrite(c, c.Args[1]); err != nil {
		return nil, err
	}
	switch c.Args[1] {
	case "employee":
		return desk.Form("My reflection", x.name, "Save my reflection",
			desk.Area("employee_reflection", "Reflection", deref(x.reflection), false, 0, "Progress, achievements, barriers, support needed"),
			desk.Select("employee_rating", "Self-rating", deref(x.employeeRating), false, ratingOptions("Not rated"))), nil
	case "functional":
		return desk.Form("Functional rating", x.name, "Save rating", desk.Select("functional_manager_rating", "Rating", deref(x.functionalIs), false, ratingOptions("Not rated"))), nil
	}
	return desk.Form("Manager review", x.name, "Save manager review",
		desk.Area("manager_assessment", "Manager comment", deref(x.assessment), false, 0, ""),
		desk.Select("manager_rating", "Manager rating", deref(x.managerRating), false, ratingOptions("Not rated")),
		desk.Area("agreed_action", "Agreed action", deref(x.action), false, 0, "")), nil
}

func (s *Service) savePriority(c *desk.Call) (desk.Answer, error) {
	_, a, err := priority(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := a.mayWrite(c, c.Args[1]); err != nil {
		return desk.Answer{}, err
	}
	rating := func(name string) (*string, error) {
		v := c.Values.Text(name)
		if v == "" {
			return nil, nil
		}
		if !perfconversation.IsRating(v) {
			return nil, desk.Refuse(notRating, v)
		}
		return &v, nil
	}
	id := c.Args[0]
	switch c.Args[1] {
	case "employee":
		r, err := rating("employee_rating")
		if err != nil {
			return desk.Answer{}, err
		}
		words := c.Values.Text("employee_reflection")
		if _, err := c.Exec(`UPDATE hr_performance_priority SET employee_reflection = $2, employee_rating = $3, updated_at = $4 WHERE id = $1`, id, words, r, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if words != "" || r != nil {
			if err := spoke(c, a); err != nil {
				return desk.Answer{}, err
			}
		}
	case "functional":
		r, err := rating("functional_manager_rating")
		if err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_performance_priority SET functional_manager_rating = $2, updated_at = $3 WHERE id = $1`, id, r, c.Now); err != nil {
			return desk.Answer{}, err
		}
	default:
		r, err := rating("manager_rating")
		if err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_performance_priority SET manager_assessment = $2, manager_rating = $3, agreed_action = $4, updated_at = $5 WHERE id = $1`,
			id, c.Values.Text("manager_assessment"), r, c.Values.Text("agreed_action"), c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	return back(c, a, "Saved."), nil
}

func value(c *desk.Call) (*line, *agreement, error) {
	var x line
	found, err := c.One(`SELECT review_id, value_name, agreed_behaviour, employee_reflection, manager_evidence, functional_manager_observation FROM hr_value_commitment WHERE id = $1`,
		[]any{c.Args[0]}, &x.review, &x.name, &x.behaviour, &x.reflection, &x.assessment, &x.action)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, desk.Refuse("That commitment no longer exists.")
	}
	return allowed(c, &x)
}

// mayObserve is a commitment's columns: the employee's, the reviewer's or
// HR's observation, and the functional manager's.
func (a *agreement) mayObserve(c *desk.Call, channel string) error {
	ok := false
	switch channel {
	case "employee":
		ok = a.own(c)
	case "functional":
		ok = a.functional(c)
	default:
		if ok = oversees(c); !ok {
			var err error
			if ok, err = a.reviewer(c); err != nil {
				return err
			}
		}
	}
	if !ok {
		return desk.Refuse("You have no writable column on this commitment.")
	}
	return nil
}

func (s *Service) valueDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, a, err := value(c)
	if err != nil {
		return nil, err
	}
	if err := a.mayObserve(c, c.Args[1]); err != nil {
		return nil, err
	}
	switch c.Args[1] {
	case "employee":
		return desk.Form("My commitment", x.name, "Save commitment", desk.Area("agreed_behaviour", "Agreed behaviour / commitment", deref(x.behaviour), false, 0, ""),
			desk.Area("employee_reflection", "My reflection", deref(x.reflection), false, 0, "")), nil
	case "functional":
		return desk.Form("Functional observation", x.name, "Save observation", desk.Area("functional_manager_observation", "Observation", deref(x.action), false, 0, "")), nil
	}
	return desk.Form("Manager observation", x.name, "Save observation", desk.Area("manager_evidence", "Observation", deref(x.assessment), false, 0, "")), nil
}

func (s *Service) saveValue(c *desk.Call) (desk.Answer, error) {
	_, a, err := value(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := a.mayObserve(c, c.Args[1]); err != nil {
		return desk.Answer{}, err
	}
	id := c.Args[0]
	switch c.Args[1] {
	case "employee":
		words := c.Values.Text("employee_reflection")
		if _, err := c.Exec(`UPDATE hr_value_commitment SET agreed_behaviour = $2, employee_reflection = $3, updated_at = $4 WHERE id = $1`, id, c.Values.Text("agreed_behaviour"), words, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if words != "" {
			err = spoke(c, a)
		}
	case "functional":
		_, err = c.Exec(`UPDATE hr_value_commitment SET functional_manager_observation = $2, updated_at = $3 WHERE id = $1`, id, c.Values.Text("functional_manager_observation"), c.Now)
	default:
		_, err = c.Exec(`UPDATE hr_value_commitment SET manager_evidence = $2, updated_at = $3 WHERE id = $1`, id, c.Values.Text("manager_evidence"), c.Now)
	}
	return back(c, a, "Saved."), err
}

func (s *Service) stepDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := review(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	who := a.Name + " · FY" + a.FY
	switch c.Args[1] {
	case "send-priorities":
		to, err := a.maySend(c)
		if err != nil {
			return nil, err
		}
		return desk.Form("Send my priorities to my manager", "FY"+a.FY, "Send to my manager",
			desk.Line(to.spoken()+" reads them and agrees them with you. Once they are agreed, they are the year's agreement."),
			desk.Area("note", "Note to my manager (optional)", "", false, 1000, "Anything you want to discuss before they are agreed")), nil
	case "agree-priorities":
		if err := a.mayAgree(c); err != nil {
			return nil, err
		}
		return desk.Form("Agree these priorities", who, "Agree these priorities",
			desk.Line("Agreeing locks them as the year's agreement, and their numbers become "+a.Name+"'s monthly targets."),
			desk.Area("note", "Note for the record (optional)", "", false, 0, "")), nil
	case "acknowledge":
		if err := a.mayAcknowledge(c); err != nil {
			return nil, err
		}
		return desk.Confirm("Acknowledge final rating", who, "This records that you have seen your confirmed final rating.", "Acknowledge")(c)
	}
	if _, err := a.maySign(c); err != nil {
		return nil, err
	}
	return desk.Confirm("Sign off this conversation", who, "Locks the snapshot permanently. Only HR can reopen it, with a reason.", "Sign off & lock")(c)
}

// recipients are who receives an employee's priorities: their managers, or
// Human Resources when nobody reviews them.
type recipients struct {
	users []string
	name  string
}

func (r recipients) spoken() string {
	if r.name == "" {
		return "Human Resources"
	}
	return r.name
}

// agreed tells the employee that their priorities are the year's agreement.
func (a *agreement) agreed(c *desk.Call) {
	if a.UserID != "" && a.UserID != c.Person.UserID {
		c.Tells(desk.Notice{Event: "hr.priorities_agreed", Category: "hr", Priority: "normal", Title: "Your FY" + a.FY + " priorities are agreed", Body: c.Person.Name + " agreed them. They are the year's agreement, and their numbers are your monthly targets.",
			Kind: reviewKind, ID: a.ID, Sender: c.Person.UserID}, a.UserID)
	}
}

// Drafted is whether an agreement still waits for the employee to send it.
func Drafted(stage string) bool { return desk.Among(stage, "priorities_draft", "not_started") }

// maySend refuses anyone but the employee, and an agreement already sent or
// with nothing in it.
func (a *agreement) maySend(c *desk.Call) (to recipients, err error) {
	switch {
	case !a.own(c):
		return to, desk.Refuse("Only the employee sends their own priorities.")
	case a.Stage == "priorities_manager_review":
		return to, desk.Refuse("Your priorities are with your manager already.")
	case !Drafted(a.Stage):
		return to, desk.Refuse("Your priorities are agreed already.")
	}
	var written int
	if _, err := c.One(`SELECT count(*) FROM hr_performance_priority WHERE review_id = $1`, []any{a.ID}, &written); err != nil {
		return to, err
	}
	if written == 0 {
		return to, desk.Refuse("There are no priorities on your agreement yet. Human Resources adds them when leadership publishes the year's priorities.")
	}
	if to.users, err = perfconversation.Reviewers(c, c.Q, a.Staff, a.Role); err != nil {
		return to, err
	}
	if len(to.users) == 0 {
		to.users, err = c.RoleRecipients(humanResources, c.Person.UserID, "")
		return to, err
	}
	_, err = c.One(`SELECT name FROM "user" WHERE id = $1`, []any{to.users[0]}, &to.name)
	return to, err
}

func (a *agreement) mayAgree(c *desk.Call) error {
	if a.own(c) {
		return desk.Refuse("You cannot agree priorities on your own performance review.")
	}
	mine, err := a.reviewer(c)
	if err != nil {
		return err
	}
	if !mine {
		if !oversees(c) {
			return desk.Refuse("Only the employee's manager or HR may agree priorities.")
		}
		if _, err := review(c, a.ID, true); err != nil {
			return desk.Refuse("You do not have access to this performance review.")
		}
	}
	if a.Stage != "priorities_manager_review" {
		return desk.Refuse("These priorities are not awaiting manager review.")
	}
	return nil
}

func (a *agreement) mayAcknowledge(c *desk.Call) error {
	if !a.own(c) {
		return desk.Refuse("Only the employee acknowledges their own review.")
	}
	if a.Stage != "final_rating_confirmed" {
		return desk.Refuse("There is no confirmed final rating to acknowledge yet.")
	}
	return nil
}

// signing is the conversation a reader may sign off.
type signing struct {
	window, snapshot string
	signed           bool
}

func (a *agreement) maySign(c *desk.Call) (signing, error) {
	var g signing
	reviewer := false
	if !a.own(c) {
		var err error
		if reviewer, err = a.reviewer(c); err != nil {
			return g, err
		}
		if !reviewer && !oversees(c) {
			return g, desk.Refuse("You cannot sign this conversation off.")
		}
	}
	window := c.Values.Text("window")
	if window == "" {
		var err error
		if window, err = openWindow(c, a); err != nil {
			return g, err
		}
	}
	g.window = window
	var taken time.Time
	found, err := c.One(`SELECT id, taken_at, signed_off_at IS NOT NULL FROM hr_performance_snapshot WHERE review_id = $1 AND "window" = $2`, []any{a.ID, window}, &g.snapshot, &taken, &g.signed)
	if err != nil {
		return g, err
	}
	if !found {
		return g, desk.Refuse("No snapshot exists for that window.")
	}
	if g.signed || a.own(c) || oversees(c) {
		return g, nil
	}
	said, err := perfconversation.Reflected(c, c.Q, a.ID, &taken)
	if err != nil {
		return g, err
	}
	if !said {
		return g, desk.Refuse("%s has not saved their reflection for the %s conversation yet. Sign-off opens once they have.", a.Name, spoken(window))
	}
	return g, nil
}

func (s *Service) saveStep(c *desk.Call) (desk.Answer, error) {
	a, err := review(c, c.Args[0], false)
	if err != nil {
		return desk.Answer{}, err
	}
	switch c.Args[1] {
	case "send-priorities":
		to, err := a.maySend(c)
		if err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_performance_review SET stage = 'priorities_manager_review', status = 'With the manager', updated_at = $2 WHERE id = $1`, a.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		body, note := a.Name+" sent their FY"+a.FY+" priorities. Read them and agree them together.", c.Values.Text("note")
		if note != "" {
			body += " Their note: " + note
		}
		c.Tells(desk.Notice{Event: "hr.priorities_sent", Category: "hr", Priority: "high", Title: a.Name + "'s priorities wait for you", Body: body, Kind: "staff", ID: a.Staff, Sender: c.Person.UserID}, to.users...)
		return desk.Answer{Message: "Your priorities are with " + to.spoken() + ".", Redirect: conversationPage}, c.Audit("hr.priorities_sent", "performance_review", a.ID,
			map[string]any{"staffId": a.Staff, "period": a.Period, "stage": "priorities_manager_review", "note": note})
	case "agree-priorities":
		if err := a.mayAgree(c); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_performance_review SET stage = 'priorities_agreed', status = 'Priorities agreed', updated_at = $2 WHERE id = $1`, a.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if _, err := syncTargets(c, a); err != nil {
			return desk.Answer{}, err
		}
		a.agreed(c)
		return back(c, a, a.Name+"'s priorities are agreed."), c.Audit("hr.priorities_agreed", "performance_review", a.ID,
			map[string]any{"staffId": a.Staff, "period": a.Period, "stage": "priorities_agreed", "note": c.Values.Text("note")})
	case "acknowledge":
		if err := a.mayAcknowledge(c); err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`UPDATE hr_performance_review SET stage = 'employee_acknowledged', acknowledged_at = $2, updated_at = $2 WHERE id = $1`, a.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Final rating acknowledged."}, c.Audit("hr.performance_acknowledged", reviewKind, a.ID, map[string]any{})
	}
	g, err := a.maySign(c)
	if err != nil {
		return desk.Answer{}, err
	}
	done := back(c, a, "Conversation signed off and locked.")
	if g.signed {
		return done, nil
	}
	if _, err := c.Exec(`UPDATE hr_performance_snapshot SET signed_off_at = $2, signed_off_by_id = $3, updated_at = $2 WHERE id = $1`, g.snapshot, c.Now, c.Person.UserID); err != nil {
		return desk.Answer{}, fmt.Errorf("hrdesk: signing the conversation off: %w", err)
	}
	return done, c.Audit("hr.performance_signed_off", reviewKind, a.ID, map[string]any{"window": g.window})
}
