//go:build integration

package countryhost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// at is one country's copy, used by its own people through the front door.
type at struct {
	w        *world
	code     string
	database string
	tokens   map[string]string
}

func (a at) sql(statement string, args ...any) string {
	a.w.t.Helper()
	return a.w.sql(a.database, statement, args...)
}

func (a at) save(who, path string, values map[string]string, form ...string) string {
	a.w.t.Helper()
	in := map[string]any{"path": path, "values": values}
	if len(form) > 0 {
		in["form"] = form[0]
	}
	r := a.w.ask(a.code, a.tokens[who], http.MethodPost, "/edify.screens.v1.PageDrawerService/SaveDrawer", in)
	var out struct {
		Saved          bool   `json:"saved"`
		Message, Error string `json:"-"`
	}
	r.into(a.w.t, &out)
	if r.status != 200 || !out.Saved {
		a.w.t.Fatalf("%s: %s as %s: %d %.600s", a.code, path, who, r.status, r.body)
	}
	return string(r.body)
}

func (a at) page(who, path string) string {
	a.w.t.Helper()
	r := a.w.ask(a.code, a.tokens[who], http.MethodPost, "/edify.screens.v1.PageScreenService/GetPage", map[string]any{"path": path, "desktop": true})
	if r.status != 200 {
		a.w.t.Errorf("%s: %s as %s: %d %.300s", a.code, path, who, r.status, r.body)
	}
	return string(r.body)
}

func (a at) hire(who, name, role, district string) {
	a.w.t.Helper()
	email := who + "@" + strings.ToLower(a.code) + ".test"
	r := a.w.ask(a.code, a.tokens["admin"], http.MethodPost, "/edify.identity.v1.AccountAdminService/CreateAccount",
		map[string]any{"name": name, "email": email, "role": role, "primaryDistrictId": district})
	var in struct {
		InvitationLink string `json:"invitationLink"`
	}
	r.into(a.w.t, &in)
	u, err := url.Parse(in.InvitationLink)
	if err != nil || !strings.HasPrefix(in.InvitationLink, a.w.door+"/c/"+a.code+"/") {
		a.w.t.Fatalf("%s: %s's invitation is %q (%d %.200s)", a.code, name, in.InvitationLink, r.status, r.body)
	}
	a.w.choosePassword(a.code, u.Query().Get("token"))
	a.tokens[who] = a.w.signIn(a.code, email)
}

// schoolToPayment takes a country from empty to a school visit that is
// priced in its own money, funded, done, confirmed and accounted for, each
// step by the person whose job it is, through the pages' own saves.
func (a at) schoolToPayment(s sample, transport, lunch int) {
	t := a.w.t
	t.Helper()
	district := a.sql(`SELECT id FROM district ORDER BY name LIMIT 1`)
	a.hire("officer", "Field Officer", "CCEO", district)
	a.hire("lead", "Team Lead", "Program Lead", district)
	a.hire("director", "Country Director", "CountryDirector", district)
	a.hire("accountant", "Program Accountant", "Accountant", district)
	staff := func(who string) string {
		return a.sql(`SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = $1`, who+"@"+strings.ToLower(a.code)+".test")
	}
	a.save("admin", "/admin-panel/users/"+a.sql(`SELECT id FROM "user" WHERE email = $1`, "lead@"+strings.ToLower(a.code)+".test"),
		map[string]string{"managed_staff_ids": staff("officer")}, "configure_managed_people")

	code := a.code + "-001"
	a.save("admin", "/schools/create-drawer", map[string]string{"school_id": code, "salesforce_account_id": "0011a0000" + a.code + "HOPE01", "name": "Hope School",
		"district_id": district, "account_owner_id": staff("officer"), "school_type": "client", "enrollment": "240"})
	if got := a.sql(`SELECT string_agg(k.code, ',') FROM country_registry.school_country c JOIN country_registry.country k ON k.id = c.country_id
		JOIN school s ON s.id = c.school_id WHERE s.school_id = $1`, code); got != a.code {
		t.Errorf("%s's school is recorded in %q", a.code, got)
	}

	schedule := func(goal string) (bool, string) {
		r := a.w.ask(a.code, a.tokens["officer"], http.MethodPost, "/edify.screens.v1.PlanningDrawerService/SavePlanningDrawer", map[string]any{"schoolId": code,
			"kind": "schedule", "values": map[string]string{"school_id": code, "purpose_of_visit": "donor_visit", "scheduled_date": a.workday(),
				"activity_purpose_text": goal, "expected_outcome": "Follow-up recorded.", "require_catalogue": "yes"}})
		var out struct {
			Saved bool `json:"saved"`
		}
		_ = json.Unmarshal(r.body, &out)
		return out.Saved, string(r.body)
	}
	if text := a.save("director", "/cost-settings/initialize-default", nil); !strings.Contains(text, s.currency) {
		t.Errorf("%s's list of costs is not in %s: %s", a.code, s.currency, text)
	}
	if n := a.sql(`SELECT count(*)::text FROM cost_setting WHERE unit_cost > 0`); n != "0" {
		t.Errorf("%s was given %s prices it did not choose", a.code, n)
	}
	if saved, said := schedule("Before any price"); saved || !strings.Contains(said, "missing required rate") {
		t.Errorf("%s planned a visit at no price: %s", a.code, said)
	}
	for key, amount := range map[string]int{"primary_transport_per_day": transport, "secondary_transport_per_day": transport, "lunch_per_day": lunch} {
		a.save("director", "/cost-settings/row/"+key+"?mode=edit", map[string]string{"unit_cost": fmt.Sprint(amount), "approved_minimum": fmt.Sprint(amount), "reason": "The first price"})
	}
	if saved, said := schedule("First visit"); !saved {
		t.Fatalf("%s could not plan a visit: %s", a.code, said)
	}
	visit := a.sql(`SELECT id FROM activity WHERE deleted_at IS NULL`)
	if cost := a.sql(`SELECT est_cost_cents::text FROM activity WHERE id = $1`, visit); cost != fmt.Sprint(transport+lunch) {
		t.Errorf("%s's visit costs %s, want %d", a.code, cost, transport+lunch)
	}

	week := a.sql(`SELECT id FROM weekly_fund_request`)
	a.save("officer", "/fund-requests/weekly/"+week+"/confirm", nil)
	a.save("lead", "/fund-requests/weekly/"+week+"/approve", nil)
	a.save("accountant", "/finance/actions/drawer?action=disburse_advance&request_id="+week, map[string]string{"amount": fmt.Sprint(lunch), "method": "mobile_money", "reference": "PAY-1"})
	a.save("officer", "/fund-requests/weekly/"+week+"/confirm-receipt", map[string]string{"bank_message_received": "yes"})

	// The day comes.
	done := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	a.w.exec(a.database, `UPDATE activity SET scheduled_date = '`+done+`', planned_date = '`+done+`' WHERE id = '`+visit+`'`)
	a.save("officer", "/my-plan/"+visit+"/complete-drawer", map[string]string{"actual_delivery_date": done, "purpose_type": "donor_visit",
		"ssa_not_collected_reason": "Not planned", "salesforce_id": "SVE-100200", "actual_outcome": "Seen", "actual_observations": "Good"})
	a.save("lead", "/pl/review-queue/"+visit+"/drawer", nil)
	a.save("officer", "/my-plan/"+visit+"/accountability", map[string]string{"amount_spent": fmt.Sprint(lunch), "amount_returned": "0", "netsuite_code": "EXP-1"})
	a.save("lead", "/fund-requests/advances/"+a.sql(`SELECT id FROM advance_request`)+"/pl-approve", nil)
	a.save("accountant", "/finance/actions/drawer?action=confirm_accountability&request_id="+week, nil)
	if got := a.sql(`SELECT a.ia_verification_status || ' ' || a.payment_status || ' ' || r.status || ' ' || r.accounted_amount FROM activity a, advance_request r WHERE a.id = $1`,
		visit); got != fmt.Sprintf("confirmed accountant_cleared accounted %d", lunch) {
		t.Errorf("%s's visit ended as %q", a.code, got)
	}
	for who, paths := range map[string][]string{
		"officer": {"/dashboard", "/my-plan", "/calendar", "/planning", "/fund-requests/weekly", "/todos"}, "lead": {"/dashboard", "/pl/review-queue", "/team/coaching"},
		"director": {"/dashboard", "/cost-settings", "/budget", "/country-map/"}, "accountant": {"/dashboard", "/disbursements"}, "admin": {"/admin-panel/users", "/reports"}} {
		for _, path := range paths {
			text := a.page(who, path)
			for _, word := range []string{"Uganda", "UGX", "Kampala", "+256"} {
				if strings.Contains(text, word) {
					t.Errorf("%s: %s as %s says %s", a.code, path, who, word)
				}
			}
		}
	}
	if text := a.page("director", "/cost-settings"); !strings.Contains(text, s.currency) {
		t.Errorf("%s's prices are not shown in %s", a.code, s.currency)
	}
}

// workday is a weekday far enough ahead that no holiday near today is on it.
func (a at) workday() string {
	d := time.Now().UTC().AddDate(0, 0, 10)
	for d.Weekday() != time.Wednesday {
		d = d.AddDate(0, 0, 1)
	}
	return d.Format(time.DateOnly)
}
