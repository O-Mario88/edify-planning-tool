package pddesk

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cpdlearning"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/hrregister"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const gone = "This request is not waiting for your approval. It may already have been decided, or it is routed to someone else."

// senders are _REMINDER_SENDER.
var senders = map[string]string{hr: "HR", "Program Lead": "your Programme Lead", director: "your Country Director",
	regional: "your Regional Vice President", admin: "a platform administrator"}

// due are the statuses each "Remind all" reaches.
var due = map[string][]string{
	"not_started":            {toSupervisor, toHR, exception, toDirector, pendingFunding, unfunded, disbursed, enrolPending},
	"in_progress":            {enrolled, inProgress},
	"pending_certificate":    {ended, markedComplete},
	"pending_accountability": {bambooConfirmed, accountabilityIn},
}

func returnDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	const title = "Return a development request"
	r, err := find(c, c.Query.Get("request_id"), false)
	if _, said := desk.Said(err); said || (err == nil && r.Status != toSupervisor) {
		return desk.Informs(title, "Nothing to return", desk.Line(gone)), nil
	}
	if err != nil {
		return nil, err
	}
	if may, err := r.reviews(c); err != nil || !may {
		return desk.Informs(title, "Nothing to return", desk.Line(gone)), err
	}
	return desk.Form("Return "+r.Name+"'s request", r.Course+" · FY "+r.FY, "Return to the officer",
		desk.Line("The request goes back to the officer with your reason. They can correct it and submit again."),
		desk.Field(&desk.F{Name: "action", Kind: "hidden", Value: "supervisor_return"}), note("reason", "Reason for returning", true, redo)), nil
}

// learningDrawer confirms what one of the page's buttons does.
func learningDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	q := c.Query.Get
	name, course := "", ""
	if id := q("request_id"); id != "" {
		if _, err := c.One(`SELECT staff_name, course_name FROM pd_request WHERE id = $1`, []any{id}, &name, &course); err != nil {
			return nil, err
		}
	}
	words := map[string][3]string{
		"sign_off":             {"Sign off and close", "Sign off " + name + "'s course “" + course + "” and close the record?", "Sign off"},
		"supervisor_approve":   {"Approve a development request", "Approve " + name + "'s request for “" + course + "” and send it to HR?", "Approve"},
		"send_reminder":        {"Send a reminder", "Remind " + name + " about “" + course + "”?", "Send reminder"},
		"send_apply_reminder":  {"Remind to apply", "Remind this person to apply for Professional Development?", "Send reminder"},
		"bulk_apply_reminders": {"Remind all to apply", "Remind everyone who has not applied this year?", "Send reminders"},
		"bulk_send_reminders":  {"Remind all", "Remind everyone in this list about their course?", "Send reminders"},
	}[q("action")]
	if words[0] == "" {
		return nil, desk.Refuse("Unknown action.")
	}
	return desk.Confirm(words[0], "", words[1], words[2])(c)
}

// learn is pd_dashboard_action_view.
func (s *Service) learn(c *desk.Call) (desk.Answer, error) {
	action, id := value(c, "action"), value(c, "request_id")
	back := learning
	switch action {
	case "sign_off", "supervisor_approve", "supervisor_return":
		if action == "sign_off" && !c.Is(hr, admin) {
			return desk.Answer{}, desk.Refuse("Only HR signs off a completed course.")
		}
		r, err := find(c, id, true)
		if _, said := desk.Said(err); said {
			err = desk.Refuse("That development request no longer exists.")
		}
		if err != nil {
			return desk.Answer{}, err
		}
		switch action {
		case "sign_off":
			return desk.Answer{Message: "Course signed off and closed.", Redirect: back}, signOff(c, &r)
		case "supervisor_approve":
			return desk.Answer{Message: r.Name + "'s request for “" + r.Course + "” is approved and sent to HR.", Redirect: back}, supervisorApprove(c, &r, "")
		}
		return desk.Answer{Message: r.Name + "'s request was returned with your reason.", Redirect: back}, supervisorReturn(c, &r, value(c, "reason"))
	case "send_apply_reminder", "bulk_apply_reminders":
		return applyReminders(c, action == "bulk_apply_reminders")
	case "send_reminder", "bulk_send_reminders":
	default:
		return desk.Answer{}, desk.Refuse("Unknown action.")
	}
	all, ids, locked, err := cpdlearning.Scoped(c, c.Q, c.Person, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	who := senders[c.Person.ActiveRole]
	if who == "" {
		who = "HR"
	}
	bulk, country := action == "bulk_send_reminders", value(c, "country")
	where, args := `r.id = $4 AND ($3 = '' OR r.country = $3)`, []any{all, ids, locked, id}
	if bulk {
		if locked != "" {
			country = locked
		}
		where, args = `r.status = ANY($4) AND ($5 = '' OR r.fy = $5) AND ($3 = '' OR r.country = $3)`, []any{all, ids, country, due[value(c, "bucket")], value(c, "fy")}
		if args[3] == nil || len(due[value(c, "bucket")]) == 0 {
			args[3] = []string{}
		}
	}
	list, err := desk.Rows[struct{ ID, Name, Course, Owner string }](c, `SELECT r.id, COALESCE(r.staff_name, ''), r.course_name, sp.user_id FROM pd_request r
  JOIN staff_profile sp ON sp.id = r.staff_id AND sp.user_id IS NOT NULL WHERE ($1 OR r.staff_id = ANY($2)) AND `+where+` ORDER BY r.created_at DESC`, args...)
	if err != nil {
		return desk.Answer{}, err
	}
	if !bulk && len(list) == 0 {
		return desk.Answer{}, desk.Refuse("Request not found.")
	}
	due := " — check My Professional Development for what's due."
	if bulk {
		due = " — check My Professional Development."
	}
	for _, x := range list {
		r := request{ID: x.ID}
		r.tell(c, actionRequired, "Reminder from "+who, c.Person.Name+" ("+who+") sent you a reminder about “"+x.Course+"”"+due, x.Owner)
	}
	if bulk {
		return desk.Answer{Message: fmt.Sprintf("Sent %d reminder(s).", len(list)), Redirect: back}, nil
	}
	return desk.Answer{Message: "Reminder sent to " + list[0].Name + ".", Redirect: back}, nil
}

// applyReminders is HR's "Remind to apply", to the page's own Not Applied
// list.
func applyReminders(c *desk.Call, bulk bool) (desk.Answer, error) {
	if !c.Is(hr, admin) {
		return desk.Answer{}, desk.Refuse("Only HR may send apply reminders.")
	}
	fy := value(c, "fy")
	if fy == "" {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	people, err := cpdlearning.NotApplied(c, c.Q, c.Person, fy, value(c, "country"), value(c, "role"), c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if !bulk {
		only, target := []cpdlearning.Waiting{}, value(c, "staff_user_id")
		for _, p := range people {
			if p.UserID == target {
				only = append(only, p)
			}
		}
		if people = only; len(people) == 0 {
			return desk.Answer{}, desk.Refuse("That staff member has already applied, or is outside your scope.")
		}
	}
	sent := 0
	for _, p := range people {
		if p.UserID == "" {
			continue
		}
		if err := c.Trigger(desk.Notice{Event: actionRequired, Category: category, Priority: "medium", Title: "Apply for Professional Development",
			Body: "HR reminder: your FY " + fy + " PD allocation is " + p.Allocation + " and you have not applied yet — open My Professional Development to submit a request.",
			Kind: "pd_apply_reminder", ID: p.StaffID}, p.UserID); err != nil {
			return desk.Answer{}, err
		}
		sent++
	}
	if !bulk {
		return desk.Answer{Message: "Reminder sent to " + people[0].Name + ".", Redirect: learning}, nil
	}
	s := "s"
	if sent == 1 {
		s = ""
	}
	return desk.Answer{Message: fmt.Sprintf("Apply reminders sent to %d staff member%s.", sent, s), Redirect: learning}, nil
}

// roles are PD_ELIGIBLE_ROLES.
var roles = desk.Choices{{"CCEO", "CCEO"}, {"Program Lead", "Program Lead"}, {director, "Country Director"}, {regional, "Regional VP"},
	{"ImpactAssessment", "IA Advisor"}, {accountant, "Accountant"}, {hr, "HR Officer"}, {"ProjectCoordinator", "Project Coordinator"}, {admin, "Admin"}}

func allocationOf(c *desk.Call) (role, fy, country string) {
	role, fy, country = value(c, "role"), value(c, "fy"), value(c, "country")
	if fy == "" {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	if country == "" {
		country = homecountry.Name
	}
	return
}

func allocationDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	role, fy, country := allocationOf(c)
	if !roles.Has(role) {
		return nil, desk.Refuse("Unknown role.")
	}
	var cents int64
	currency, count := "USD", 0
	set, err := c.One(`SELECT annual_allocation_cents, currency FROM pd_role_allocation WHERE role = $1 AND fy = $2 AND country = $3`, []any{role, fy, country}, &cents, &currency)
	if err != nil {
		return nil, err
	}
	if _, err := c.One(`SELECT count(*) FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.active_role = $1 AND sp.country = $2`, []any{role, country}, &count); err != nil {
		return nil, err
	}
	holds := fmt.Sprintf("%d staff members hold this role in %s. ", count, country)
	if count == 1 {
		holds = "1 staff member holds this role in " + country + ". "
	}
	if set {
		holds += "Current default: " + currency + " " + desk.Thousands(cents/100) + " per staff."
	} else {
		holds += "No default set for FY " + fy + " yet."
	}
	each := desk.Input("number", "annual_allocation", "Annual allocation per staff", strconv.FormatInt(cents/100, 10), true)
	low, step := 0.0, 1.0
	each.GetField().Min, each.GetField().Step = &low, &step
	units := desk.Choices{}
	for _, u := range []string{"USD", homecountry.Currency, "KES", "RWF", "TZS"} {
		units = append(units, [2]string{u, u})
	}
	return desk.Form("Adjust PD allocation for "+roles.Label(role), "FY "+fy+" · "+country, "Save allocation", desk.Line(holds), each,
		desk.Select("currency", "Currency", currency, true, units.Options("")),
		desk.Tick("apply_to_existing", fmt.Sprintf("Also apply this amount now to all %d current %s FY %s balances. Unchecked, only future staff get the new default.",
			count, roles.Label(role), fy), false, "")), nil
}

// adjust is adjust_role_allocation.
func adjust(c *desk.Call) (desk.Answer, error) {
	role, fy, country := allocationOf(c)
	major, err := strconv.ParseFloat(strings.TrimSpace(c.Values["annual_allocation"]), 64)
	if raw := strings.TrimSpace(c.Values["annual_allocation"]); raw == "" {
		major, err = 0, nil
	}
	if err != nil || math.IsNaN(major) || math.Abs(major) > 1e13 {
		return desk.Answer{}, desk.Refuse("Invalid amount.")
	}
	if !roles.Has(role) {
		return desk.Answer{}, desk.Refuse("Unknown role.")
	}
	if !c.Is(admin) {
		may, err := hrregister.PeopleReachAllowsCountry(c, c.Q, c.Person, country)
		if err != nil {
			return desk.Answer{}, err
		}
		if !may {
			countries, _, err := hrregister.PeopleReachCountries(c, c.Q, c.Person)
			if err != nil {
				return desk.Answer{}, err
			}
			if len(countries) == 0 {
				return desk.Answer{}, desk.Refuse("Your staff profile has no country, so an allocation cannot be scoped to you.")
			}
			return desk.Answer{}, desk.Refuse("You may only set Professional Development allocations for %s.", strings.Join(countries, ", "))
		}
	}
	cents := int64(math.RoundToEven(major * 100))
	if cents < 0 {
		return desk.Answer{}, desk.Refuse("An allocation cannot be negative.")
	}
	currency := c.Values.Text("currency")
	if currency == "" {
		currency = "USD"
	}
	id, before := cuid.New(), any(nil)
	var old int64
	found, err := c.One(`SELECT id, annual_allocation_cents FROM pd_role_allocation WHERE role = $1 AND fy = $2 AND country = $3 FOR UPDATE`, []any{role, fy, country}, &id, &old)
	if err != nil {
		return desk.Answer{}, err
	}
	if found {
		before = old
	}
	if _, err := c.Exec(`INSERT INTO pd_role_allocation (id, created_at, updated_at, role, fy, country, annual_allocation_cents, currency, set_by)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (role, fy, country) DO UPDATE SET annual_allocation_cents = $6, currency = $7, set_by = $8, updated_at = $2`,
		id, c.Now, role, fy, country, cents, currency, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	skipped, applied := []string{}, 0
	if c.Values.On("apply_to_existing") {
		people, err := desk.Column[string](c, `SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.active_role = $1 AND sp.country = $2`, role, country)
		if err != nil {
			return desk.Answer{}, err
		}
		for _, who := range people {
			used, err := spoken(c, who, fy)
			if err != nil {
				return desk.Answer{}, err
			}
			var has bool
			if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM pd_allocation WHERE staff_id = $1 AND fy = $2)`, []any{who, fy}, &has); err != nil {
				return desk.Answer{}, err
			}
			if has && used > cents {
				skipped = append(skipped, who)
				continue
			}
			if _, err := c.Exec(`INSERT INTO pd_allocation (id, created_at, updated_at, staff_id, fy, country, currency, annual_allocation, status)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, 'active') ON CONFLICT (staff_id, fy) DO UPDATE SET country = $5, currency = $6, annual_allocation = $7, updated_at = $2`,
				cuid.New(), c.Now, who, fy, country, currency, cents); err != nil {
				return desk.Answer{}, err
			}
			applied++
		}
	}
	if err := c.Audit("pd.role_allocation_adjusted", "pd_role_allocation", id, map[string]any{"role": role, "fy": fy, "country": country, "beforeCents": before,
		"afterCents": cents, "appliedToExisting": applied, "skippedOverspentStaff": skipped}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "PD allocation updated for " + roles.Label(role) + ".",
		Redirect: learning + "?fy=" + url.QueryEscape(fy) + "&country=" + url.QueryEscape(country)}, nil
}
