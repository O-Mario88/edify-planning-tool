//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/teams"
)

type partnerProfileAnswer struct {
	Refused     int        `json:"refused"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	May         []string   `json:"may"`
	Facts       []string   `json:"facts"`
	Figures     []string   `json:"figures"`
	Kinds       []string   `json:"kinds"`
	Progress    []string   `json:"progress"`
	Visits      [][]string `json:"visits"`
	Trainings   [][]string `json:"trainings"`
	Supported   [][]string `json:"supported"`
	Activities  []int      `json:"activities"`
	Log         [][]string `json:"log"`
	Waiting     []string   `json:"waiting"`
	Team        [][]string `json:"team"`
}

// A partner's profile says what the existing view says to each reader.
// Skipped unless EDIFY_PARTNER_PROFILE_GOLDEN names a file
// internal/partnerprofile/testdata/golden.py wrote.
func TestPartnerProfileMatchesTheExistingPage(t *testing.T) {
	path := os.Getenv("EDIFY_PARTNER_PROFILE_GOLDEN")
	if path == "" {
		t.Skip("EDIFY_PARTNER_PROFILE_GOLDEN is not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Partner string                          `json:"partner"`
		Restore json.RawMessage                 `json:"restore"`
		Answers map[string]partnerProfileAnswer `json:"answers"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() {
		for _, table := range []string{"partner_engagement", "cce_regional_engagement", "partner_school_member", "partner_member", "partner_assignment", "activity"} {
			if _, err := admin.Exec(ctx, `DELETE FROM `+table+` WHERE id LIKE 'gpr%'`); err != nil {
				t.Errorf("%s: %v", table, err)
			}
		}
		if _, err := admin.Exec(ctx, `UPDATE partner p SET (contact_person, phone, email, expertise_areas, region_names, ssa_interventions, contract_status,
  certification_status, is_certified, coverage_districts, onboarded_at, notes, onboarded_by_user_id) = (SELECT r.contact_person, r.phone, r.email, r.expertise_areas,
  r.region_names, r.ssa_interventions, r.contract_status, r.certification_status, r.is_certified, r.coverage_districts, r.onboarded_at, r.notes,
  r.onboarded_by_user_id FROM json_populate_record(NULL::partner, $2::json) r) WHERE p.id = $1`, golden.Partner, string(golden.Restore)); err != nil {
			t.Error(err)
		}
	})
	if len(golden.Answers) == 0 {
		t.Fatal("the golden asks nothing")
	}
	svc := partnerprofile.NewService(gateway, teams.NewPartnerService(teams.NewStore(gateway), nil, time.Now), time.Now)
	for email, want := range golden.Answers {
		t.Run(email, func(t *testing.T) {
			page, served, err := svc.Build(ctx, snoozer(t, email), "/partners/"+golden.Partner, url.Values{})
			if want.Refused != 0 {
				if !served || !errors.Is(err, pagegate.ErrForbidden) {
					t.Fatalf("served %v, %v; want %d", served, err, want.Refused)
				}
				return
			}
			if err != nil || !served {
				t.Fatalf("served %v: %v", served, err)
			}
			got := readPartnerProfile(page)
			// The existing page draws the codes' underscores.
			for _, i := range []int{8, 11} {
				want.Facts[i] = strings.ReplaceAll(want.Facts[i], "_", " ")
				if want.Facts[i] == "Not Specified" {
					want.Facts[i] = "Not specified"
				}
			}
			slices.SortFunc(got.Supported, slices.Compare)
			slices.SortFunc(want.Supported, slices.Compare)
			if slices.Contains(want.May, "record") != slices.Contains(got.May, "record") {
				t.Errorf("may %v, want %v", got.May, want.May)
			}
			a, _ := json.MarshalIndent(got, "", " ")
			b, _ := json.MarshalIndent(want, "", " ")
			if string(a) != string(b) {
				left, right := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
				for i := range min(len(left), len(right)) {
					if left[i] != right[i] {
						t.Errorf("line %d: got %s, want %s\nafter %s", i, left[i], right[i], strings.Join(right[max(0, i-4):i], " "))
						break
					}
				}
				if len(left) != len(right) {
					t.Errorf("%d lines, want %d", len(left), len(right))
				}
			}
		})
	}
}

func readPartnerProfile(page *screensv1.GetPageResponse) partnerProfileAnswer {
	h := page.GetHeader()
	got := partnerProfileAnswer{Title: h.GetTitle(), Description: h.GetDescription(), May: []string{}, Progress: []string{}, Kinds: []string{},
		Log: [][]string{}, Waiting: []string{}, Team: [][]string{}}
	names := map[string]string{"login": "login", "edit": "edit", "status": "status", "add_person": "roster", "record": "record"}
	for _, a := range h.GetActions() {
		if n := names[a.GetKey()]; n != "" {
			got.May = append(got.May, n)
		}
	}
	rows := func(t *screensv1.PageTable, columns ...int) [][]string {
		out := [][]string{}
		for _, r := range t.GetRows() {
			row := []string{}
			for _, c := range columns {
				row = append(row, r.GetCells()[c].GetText())
			}
			out = append(out, row)
		}
		return out
	}
	for _, b := range page.GetBlocks() {
		switch title := b.GetPanel().GetTitle() + b.GetTable().GetTitle(); {
		case title == "Organisation & Contact":
			for _, f := range b.GetPanel().GetItems()[0].GetFields().GetFacts() {
				got.Facts = append(got.Facts, f.GetValue())
			}
		case title == "Activities" && b.GetPanel() != nil:
			for i, f := range b.GetPanel().GetItems()[0].GetFields().GetFacts() {
				if i < 4 {
					got.Figures = append(got.Figures, f.GetValue())
				} else {
					got.Kinds = append(got.Kinds, f.GetLabel()+": "+f.GetValue())
				}
			}
			slices.Sort(got.Kinds)
			if len(b.GetPanel().GetItems()) > 2 {
				for _, f := range b.GetPanel().GetItems()[2].GetFields().GetFacts() {
					year, schools, _ := strings.Cut(f.GetLabel(), " · ")
					got.Progress = append(got.Progress, strings.TrimPrefix(year, "FY")+": "+strings.Fields(schools)[0])
				}
			}
		case title == "Schools assigned for visits":
			got.Visits = rows(b.GetTable(), 1, 2, 3, 4, 5, 6, 7, 8, 9)
		case title == "Trainings to facilitate":
			got.Trainings = rows(b.GetTable(), 0, 1, 3, 4, 5, 6, 7, 8)
		case title == "Schools supported":
			got.Supported = rows(b.GetTable(), 1, 2, 3, 4, 5, 6, 7)
		case title == "Partner engagements":
			for _, r := range b.GetTable().GetRows() {
				cells, row := r.GetCells(), []string{}
				for _, c := range cells[:len(cells)-1] {
					row = append(row, c.GetText())
				}
				for _, a := range cells[len(cells)-1].GetActions() {
					row = append(row, a.GetLabel())
				}
				got.Log = append(got.Log, row)
			}
		case title == "Staff and volunteers":
			for _, r := range b.GetTable().GetRows() {
				cells := r.GetCells()
				if badge := cells[1].GetText(); strings.HasPrefix(badge, "Named on") {
					got.Team = append(got.Team, []string{cells[0].GetText(), "named " + strings.Fields(badge)[2]})
					continue
				}
				name, _, _ := strings.Cut(cells[0].GetText(), " · ")
				got.Team = append(got.Team, []string{name, cells[4].GetText()})
				if slices.ContainsFunc(cells[len(cells)-1].GetActions(), func(a *screensv1.PageAction) bool { return a.GetLabel() == "Assign schools" }) &&
					!slices.Contains(got.May, "team") {
					got.May = append(got.May, "team")
				}
			}
		case b.GetList() != nil:
			for _, x := range b.GetList().GetItems() {
				got.Waiting = append(got.Waiting, x.GetTitle()+": "+x.GetLines()[0])
			}
		case b.GetSegments() != nil:
			for _, s := range b.GetSegments().GetSegments() {
				n, _ := strconv.Atoi(s.GetCount())
				got.Activities = append(got.Activities, n)
			}
		}
	}
	slices.Sort(got.May)
	return got
}

// A partner's record, team and engagement log are kept from its page, by the
// people who may.
func TestAPartnerIsRunFromItsPage(t *testing.T) {
	ctx := context.Background()
	const id = "prt-partner"
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	login := userIDOf(t, "partner-admin@edify.org")
	var home string
	if err := admin.QueryRow(ctx, `SELECT id FROM partner WHERE user_id = $1`, login).Scan(&home); err != nil {
		t.Fatal(err)
	}
	clear := func() {
		for _, sql := range []string{
			`DELETE FROM notification WHERE context_id = 'prt-partner'`,
			`DELETE FROM partner_engagement WHERE partner_id = 'prt-partner'`,
			`DELETE FROM partner_school_member WHERE partner_id = 'prt-partner'`,
			`CREATE TEMP TABLE IF NOT EXISTS prt_gone AS SELECT user_id FROM partner_member WHERE false`,
			`INSERT INTO prt_gone SELECT id FROM "user" WHERE email LIKE 'prt-%@example.org'`,
			`DELETE FROM partner_member WHERE partner_id = 'prt-partner'`,
			`DELETE FROM refresh_token WHERE user_id IN (SELECT user_id FROM prt_gone)`,
			`DELETE FROM user_invitation WHERE user_id IN (SELECT user_id FROM prt_gone)`,
			`DELETE FROM "user" WHERE id IN (SELECT user_id FROM prt_gone)`,
			`DELETE FROM partner_assignment WHERE partner_id = 'prt-partner'`,
			`DELETE FROM partner WHERE id = 'prt-partner'`,
			`DELETE FROM bt_mfi_organization WHERE name LIKE 'Prt %'`,
		} {
			if _, err := admin.Exec(ctx, sql); err != nil {
				t.Errorf("%s: %v", sql, err)
			}
		}
		if _, err := admin.Exec(ctx, `UPDATE partner SET user_id = $2 WHERE id = $1`, home, login); err != nil {
			t.Error(err)
		}
	}
	clear()
	t.Cleanup(clear)
	exec(`UPDATE partner SET user_id = NULL WHERE id = $1`, home)
	exec(`INSERT INTO partner SELECT (json_populate_record(NULL::partner, (row_to_json(p)::jsonb || jsonb_build_object('id', 'prt-partner', 'name', 'Prt Readers',
  'user_id', $1::text, 'loan_lender_id', null, 'partner_role', 'delivery', 'active_status', true))::json)).* FROM partner p WHERE p.id = $2`, login, home)
	exec(`INSERT INTO partner_assignment SELECT (json_populate_record(NULL::partner_assignment, (row_to_json(a)::jsonb ||
  '{"id": "prt-held", "partner_id": "prt-partner", "status": "assigned", "scheduled_activity_id": null}'::jsonb)::json)).* FROM partner_assignment a ORDER BY id LIMIT 1`)

	pages := screensv1connect.NewPageScreenServiceClient(http.DefaultClient, baseURL)
	drawers := screensv1connect.NewPageDrawerServiceClient(http.DefaultClient, baseURL)
	own := token(t, login, "PartnerAdmin", time.Hour)
	director := token(t, userIDOf(t, "cd@edify.org"), "CountryDirector", time.Hour)
	lead := token(t, userIDOf(t, "pl1@edify.org"), "Program Lead", time.Hour)
	otherLead := token(t, userIDOf(t, "pl2@edify.org"), "Program Lead", time.Hour)
	accountant := token(t, userIDOf(t, "accountant@edify.org"), "Accountant", time.Hour)
	at := "/partners/" + id
	save := func(bearer, path string, values map[string]string) string {
		t.Helper()
		a, err := drawers.SaveDrawer(ctx, authed(&screensv1.SaveDrawerRequest{Path: path, Values: values}, bearer))
		if err != nil {
			t.Fatalf("saving %s: %v", path, err)
		}
		if a.Msg.GetSaved() {
			return a.Msg.GetMessage()
		}
		return "refused: " + a.Msg.GetError()
	}
	open := func(bearer, path string) *screensv1.GetDrawerResponse {
		t.Helper()
		a, err := drawers.GetDrawer(ctx, authed(&screensv1.GetDrawerRequest{Path: path}, bearer))
		if err != nil {
			t.Fatalf("opening %s: %v", path, err)
		}
		return a.Msg
	}
	want := func(got, wanted string) {
		t.Helper()
		if !strings.HasPrefix(got, wanted) {
			t.Fatalf("got %q, want %q", got, wanted)
		}
	}
	values := func(d *screensv1.GetDrawerResponse) map[string]string {
		t.Helper()
		if d.GetRefusal() != "" {
			t.Fatalf("the drawer refused: %s", d.GetRefusal())
		}
		out := map[string]string{}
		for _, i := range d.GetDrawer().GetItems() {
			if f := i.GetField(); f != nil {
				out[f.GetName()] = f.GetValue()
			}
		}
		return out
	}
	one := func(sql string, args ...any) string {
		t.Helper()
		var v string
		if err := admin.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return v
	}

	// Its details: the country side's, and its own.
	form := values(open(director, at+"/edit-drawer"))
	if form["name"] != "Prt Readers" || form["partner_role"] != "delivery" {
		t.Fatalf("Edit opened with %v", form)
	}
	want(open(accountant, at+"/edit-drawer").GetRefusal(), "You may only edit your own partner organisation.")
	want(save(accountant, at+"/edit-drawer", form), "refused: You may only edit your own partner organisation.")
	form["name"] = " "
	want(save(director, at+"/edit-drawer", form), "refused: Organisation name is required.")
	region := one(`SELECT name FROM region ORDER BY name LIMIT 1`)
	form["name"], form["region_names"], form["expertise"], form["email"] = "Prt Readers", region+","+strings.ToUpper(region), "Reading, Phonics", "Team@Example.org"
	form["ssa_interventions"] = "leadership"
	want(save(director, at+"/edit-drawer", form), "Prt Readers saved.")
	want(one(`SELECT concat_ws('|', email, array_to_string(expertise_areas, ','), cardinality(region_names), region_name, ssa_intervention) FROM partner WHERE id = $1`, id),
		"team@example.org|Reading,Phonics|1|"+region+"|leadership")
	mine := values(open(own, at+"/edit-drawer"))
	if _, shown := mine["partner_role"]; shown {
		t.Fatal("an organisation is offered its own role")
	}
	mine["contact_person"], mine["partner_role"], mine["name"] = "Ruth Akello", "loan", "Prt Bank"
	want(save(own, at+"/edit-drawer", mine), "Prt Readers saved.")
	want(one(`SELECT concat_ws('|', name, contact_person, partner_role) FROM partner WHERE id = $1`, id), "Prt Readers|Ruth Akello|delivery")
	form["partner_role"] = "loan"
	want(save(director, at+"/edit-drawer", form), "Prt Readers saved.")
	want(one(`SELECT concat_ws('|', m.code, m.name, m.active) FROM partner p JOIN bt_mfi_organization m ON m.id = p.loan_lender_id WHERE p.id = $1`, id), "PRT-READERS|Prt Readers|t")
	form["partner_role"] = "delivery"
	want(save(director, at+"/edit-drawer", form), "Prt Readers saved.")

	// Whether it is active.
	want(save(own, at+"/status?active=0", nil), "refused: Only an Admin or Country Director")
	want(save(director, at+"/status?active=0", nil), "'Prt Readers' deactivated.")
	want(save(director, at+"/status?active=1", nil), "'Prt Readers' activated.")
	want(one(`SELECT string_agg(action, ',' ORDER BY action) FROM (SELECT DISTINCT action FROM audit_log WHERE subject_id = $1 AND action IN
  ('partner.activated', 'partner.deactivated', 'partner.updated')) a`, id),
		"partner.activated,partner.deactivated,partner.updated")

	// Its team.
	want(save(lead, at+"/members/drawer", map[string]string{"name": "Grace Atim", "role": "staff"}), "refused: ")
	want(save(own, at+"/members/drawer", map[string]string{"name": "Grace Atim", "role": "staff", "title": "Trainer"}), "Grace Atim added to the roster.")
	person := at + "/members/" + one(`SELECT id FROM partner_member WHERE partner_id = $1`, id)
	want(open(lead, person+"/schools").GetRefusal(), "Only the organisation's Partner Admin or an Edify Admin assigns")
	schools := open(own, person+"/schools").GetDrawer()
	offered := schools.GetItems()[1].GetField().GetOptions()
	if len(offered) != 1 || schools.GetTitle() != "Schools for Grace Atim" {
		t.Fatalf("the schools drawer: %v", schools)
	}
	want(save(own, person+"/schools", map[string]string{"school_ids": offered[0].GetValue()}), "Grace Atim now looks after 1 school.")
	want(save(own, person+"/schools", map[string]string{"school_ids": "nowhere"}), "refused: ")
	want(open(own, person+"/activate").GetRefusal(), "Grace Atim has no login yet.")
	want(open(own, person+"/login").GetDrawer().GetTitle(), "Set up a login for Grace Atim")
	want(save(own, person+"/login", map[string]string{"email": "prt-grace@example.org", "password": "Correct-Horse-9!"}),
		"Grace Atim can sign in with prt-grace@example.org")
	want(save(own, person+"/login", map[string]string{"new_password": "Another-Horse-9!"}), "Password reset for Grace Atim.")
	want(save(own, person+"/deactivate", nil), "Grace Atim can no longer sign in.")
	want(save(own, person+"/activate", nil), "Grace Atim can sign in again.")
	want(open(own, person+"/remove").GetDrawer().GetTitle(), "Remove Grace Atim")
	want(save(own, person+"/remove", nil), "Removed from the roster.")

	// Its engagement log.
	const register = "/partner-engagements"
	want(save(accountant, register+"/new", nil), "refused: Only a Programme Lead or the Country Director records")
	entry := values(open(lead, register+"/new?partner="+id))
	if entry["partner_id"] != id || entry["held_on"] == "" {
		t.Fatalf("the record drawer opened with %v", entry)
	}
	entry["kind"] = "review_meeting"
	want(save(lead, register+"/new", entry), "refused: Give the engagement a subject.")
	entry["subject"], entry["follow_up_due"] = "Term review", entry["held_on"]
	want(save(lead, register+"/new", entry), "refused: Say which improvements were agreed")
	entry["agreed_improvements"] = "Longer practice"
	want(save(lead, register+"/new", entry), "Engagement with Prt Readers recorded.")
	it := register + "/" + one(`SELECT id FROM partner_engagement WHERE partner_id = $1`, id)
	want(save(otherLead, it, entry), "refused: Engagement not found.")
	want(save(director, it, entry), "refused: Only the person who recorded")
	entry["subject"] = "Term 2 review"
	want(save(lead, it, entry), "Engagement updated.")
	page, err := pages.GetPage(ctx, authed(&screensv1.GetPageRequest{Path: at, Query: map[string]string{"engagement": strings.TrimPrefix(it, register+"/"), "step": "follow-up"}}, lead))
	if err != nil {
		t.Fatal(err)
	}
	if asked := page.Msg.GetBlocks()[0].GetPanel(); asked.GetTitle() != "Partner engagement" || asked.GetItems()[0].GetLinks().GetLinks()[0].GetHref() != it+"/follow-up" {
		t.Fatalf("a To-Do's link shows %v", asked)
	}
	want(save(lead, it+"/follow-up", nil), "refused: Say what the follow-up found")
	want(save(lead, it+"/follow-up", map[string]string{"follow_up_note": "Done in both schools."}), "Follow-up with Prt Readers closed.")
	want(save(lead, it+"/follow-up", map[string]string{"follow_up_note": "Again."}), "refused: The follow-up is already closed.")
	want(save(lead, it, entry), "refused: This engagement was shared with the partner or its follow-up is closed")
	want(open(own, it).GetDrawer().GetItems()[0].GetNote().GetText(), "This engagement is not one you can open.")
	want(save(lead, it+"/share", nil), "Shared with Prt Readers.")
	want(save(lead, it+"/share", nil), "refused: This engagement is already shared with the partner.")
	if d := open(own, it).GetDrawer(); d.GetItems()[0].GetFacts() == nil || d.GetCanSubmit() {
		t.Fatalf("the partner reads %v", d)
	}
	want(one(`SELECT title FROM notification WHERE context_id = $1 AND recipient_id = $2`, id, login), one(`SELECT name FROM "user" WHERE email = 'pl1@edify.org'`)+
		" shared a partnership record with Prt Readers")
}
