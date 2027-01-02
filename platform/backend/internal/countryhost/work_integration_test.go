//go:build integration

package countryhost

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/frontdoor"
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

// addPlaces adds a place at each level, under the one added before it, and
// checks that none can be there twice.
func (a at) addPlaces() {
	t := a.w.t
	t.Helper()
	const path = "/admin-panel/region-district-setup"
	refused := func(form string, values map[string]string, words string) {
		t.Helper()
		r := a.w.ask(a.code, a.tokens["admin"], http.MethodPost, "/edify.screens.v1.PageDrawerService/SaveDrawer", map[string]any{"path": path, "form": form, "values": values})
		if !strings.Contains(string(r.body), words) || strings.Contains(string(r.body), `"saved":true`) {
			t.Errorf("%s: %s %v: %.300s, want %q", a.code, form, values, r.body, words)
		}
	}
	id := func(table, name string) string { return a.sql(`SELECT id FROM `+table+` WHERE name = $1`, name) }
	if text := a.page("admin", path); !strings.Contains(text, "Add a province") || !strings.Contains(text, "Add a sector") && a.code != "ZZ" {
		t.Errorf("%s's page does not use its own words: %.900s", a.code, text)
	}
	a.save("admin", path, map[string]string{"place_name": " New  Region "}, "create_region")
	refused("create_region", map[string]string{"place_name": "new region"}, "New Region is already in")
	refused("create_region", map[string]string{"place_name": " "}, "Enter the name of the province.")
	a.save("admin", path, map[string]string{"district_name": "New District", "region_id": id("region", "New Region")}, "/admin/region-district-setup")
	refused("/admin/region-district-setup", map[string]string{"district_name": "NEW DISTRICT", "region_id": a.sql(`SELECT id FROM region WHERE name <> 'New Region' LIMIT 1`)}, "Give this one a different name.")
	a.save("admin", path, map[string]string{"place_name": "New Sector", "district_id": id("district", "New District")}, "create_sub_county")
	refused("create_sub_county", map[string]string{"place_name": "New sector", "district_id": id("district", "New District")}, "New Sector is already in New District.")
	refused("create_sub_county", map[string]string{"place_name": "Lost", "district_id": "nowhere"}, "Choose a district from the list.")
	a.save("admin", path, map[string]string{"place_name": "New Cell", "sub_county_id": id("sub_county", "New Sector")}, "create_parish")
	added := id("district", "New District")
	if text := a.page("admin", path); !strings.Contains(text, "New Sector") || !strings.Contains(text, path+"/districts/"+added+"/classify") {
		t.Errorf("%s's page does not show what was added, with its menu: %.900s", a.code, text)
	}
	a.save("admin", path+"/districts/"+added+"/classify", map[string]string{"district_type": "secondary"})
	r := a.w.ask(a.code, a.tokens["officer"], http.MethodPost, "/edify.screens.v1.PageDrawerService/SaveDrawer",
		map[string]any{"path": path, "form": "create_region", "values": map[string]string{"place_name": "Officer's Region"}})
	if strings.Contains(string(r.body), `"saved":true`) || id("region", "Officer's Region") != "" {
		t.Errorf("%s: an officer added a region", a.code)
	}
}

// sendSchools uploads a school file said to be for a country, and answers
// what the page said.
func (a at) sendSchools(forCountry, name, file string) string {
	t := a.w.t
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte(file))
	_ = form.Close()
	req, _ := http.NewRequest(http.MethodPost, a.w.door+"/api/v1/files/stage", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set(frontdoor.CountryHeader, a.code)
	req.Header.Set("Authorization", "Bearer "+a.tokens["admin"])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var kept struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&kept); err != nil || kept.ID == "" {
		t.Fatalf("%s: staging %s: %d %v", a.code, name, res.StatusCode, err)
	}
	r := a.w.ask(a.code, a.tokens["admin"], http.MethodPost, "/edify.screens.v1.PageDrawerService/SaveDrawer", map[string]any{"path": "/schools/upload", "form": "upload",
		"values": map[string]string{"country": forCountry, "schools_file": kept.ID}})
	return string(r.body)
}

// uploadSchools sends this country's schools and another's, each said to be
// for one and the other: only this country's own are kept.
func (a at) uploadSchools(s, other sample) {
	t := a.w.t
	t.Helper()
	district := func(of sample) string { return strings.Split(strings.Split(of.places, "\n")[1], ",")[1] }
	list := func(of sample, more string) string {
		return "School ID,School Name,District,Phone" + more + "\nUP-1,First " + of.name + " School," + district(of) + ",+" + of.dial + " 700000001\n"
	}
	refused := func(said, words string) {
		t.Helper()
		if strings.Contains(said, `"saved":true`) || !strings.Contains(said, words) {
			t.Errorf("%s: %.500s, want %q", a.code, said, words)
		}
	}
	page := a.page("admin", "/schools/upload")
	for _, name := range []string{"Choose the country", s.name, other.name, "Uganda"} {
		if !strings.Contains(page, name) {
			t.Errorf("%s's upload does not offer %q", a.code, name)
		}
	}
	refused(a.sendSchools("", "a.csv", list(s, "")), "Choose the country")
	refused(a.sendSchools(other.code, "b.csv", list(other, "")), "only "+s.name+"'s schools can be uploaded here")
	refused(a.sendSchools(s.code, "c.csv", list(other, "")), "None of its places are in "+s.name)
	refused(a.sendSchools(s.code, "d.csv", "School ID,School Name,Country\nUP-1,One,"+s.name+"\nUP-2,Two,"+other.name+"\n"), "a country other than "+s.name+" ("+other.name+")")
	if n := a.sql(`SELECT count(*)::text FROM school_import_batch`); n != "0" {
		t.Errorf("%s kept %s rejected files", a.code, n)
	}
	said := a.sendSchools(s.code, "e.csv", list(s, ""))
	var kept struct {
		Saved    bool   `json:"saved"`
		Redirect string `json:"redirect"`
	}
	if err := json.Unmarshal([]byte(said), &kept); err != nil || !kept.Saved {
		t.Fatalf("%s refused its own schools: %.500s", a.code, said)
	}
	a.save("admin", strings.TrimSuffix(kept.Redirect, "/preview")+"/confirm", nil)
	if got := a.sql(`SELECT k.code FROM country_registry.school_country c JOIN country_registry.country k ON k.id = c.country_id JOIN school s ON s.id = c.school_id
 WHERE s.school_id = 'UP-1' AND s.name = $1`, "First "+s.name+" School"); got != a.code {
		t.Errorf("%s's uploaded school is recorded in %q", a.code, got)
	}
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
