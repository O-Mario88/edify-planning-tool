//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	"net/http"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

const leadsPeople = "retl"

func (r *technology) menu(who string) *screensv1.GetNavigationResponse {
	r.t.Helper()
	answer, err := screensv1connect.NewNavigationServiceClient(http.DefaultClient, baseURL).GetNavigation(r.ctx, authed(&screensv1.GetNavigationRequest{}, r.tokens[who]))
	if err != nil {
		r.t.Fatal(err)
	}
	return answer.Msg
}

// The Regional EdTech Lead has six entries, and every page they lead to, with
// the old addresses, opens.
func TestTheEdTechLeadsMenu(t *testing.T) {
	r := startTechnology(t)
	labels := []string{}
	for _, s := range r.menu(leadsPeople).GetSections() {
		for _, i := range s.GetItems() {
			labels = append(labels, i.GetLabel())
		}
	}
	if got := strings.Join(labels, ", "); got != "Home, My Work, Countries, Schools, Partners, Reports" {
		t.Errorf("the menu is %s", got)
	}
	for _, path := range []string{"/dashboard", "/todos", "/edtech/followups", "/planning", "/calendar", "/regional/meetings", "/edtech/reviews", "/edtech/countries", "/edtech/programs", "/edtech/strategy", "/regional/priorities", "/edtech/schools", "/edtech/schools?tab=core", "/edtech/schools?tab=kit", "/edtech/schools?tab=training",
		"/edtech/partners", "/edtech/reports", "/edtech/results", "/edtech/quality", "/regional/reports", "/edtech/workspace", "/edtech/oversight", "/edtech/oversight?tab=results", "/edtech/oversight?tab=training", "/regional/edtech", "/regional/workspace", "/my-performance", "/fund-requests/weekly", "/work-plan"} {
		if got := r.page(leadsPeople, path); strings.HasPrefix(got, "refused") {
			t.Errorf("%s: %s", path, shorten(got))
		}
	}
	for _, path := range []string{"/edtech/countries", "/edtech/followups", "/edtech/quality"} {
		r.hides("cceo", path)
	}
	// Their Planning page is their own visits and meetings, and no school's.
	r.lacks(leadsPeople, "/planning", "/planning/schedule-modal", "Client Schools")
}

// What a list shows as wrong is asked of a person once, is answered by them,
// and is settled by who asked.
func TestAFollowUpFromAListToItsAnswer(t *testing.T) {
	r := startTechnology(t)
	r.assigned(r.core)
	r.shows(leadsPeople, "/edtech/countries", "Core schools not supported this year", "/edtech/followups/new?")
	ask := "/edtech/followups/new?issue=nosupport&country=" + r.uganda + "&ids=" + r.core
	form := r.drawer(leadsPeople, ask)
	if strings.Contains(form, "was asked about this on") {
		t.Errorf("a first follow-up warns of another: %s", shorten(form))
	}
	values := map[string]string{"what": "Plan a visit to this school.", "person": r.ids["pc"], "due": r.day(20)}
	r.refuses("cceo", ask, values, "")
	r.refuses(leadsPeople, ask, map[string]string{"what": "x", "person": r.ids["cceo"], "due": r.day(20)}, "")
	r.saves(leadsPeople, ask, values)
	id := r.text(`SELECT assignment_id FROM edtech.task WHERE suggestion_key LIKE 'issue:nosupport:%'`)
	r.is("1", `SELECT count(*)::text FROM org_structure.school_ask WHERE task_id = $1 AND school_id = $2`, id, r.core)
	at := "/edtech/followups/" + id
	r.shows(leadsPeople, "/edtech/followups", at)
	r.shows(leadsPeople, at, "Remind", "Plan a visit to this school.")

	// Asked again, the form says so and wants it said.
	if form = r.drawer(leadsPeople, ask); !strings.Contains(form, "was asked about this on") {
		t.Errorf("a second follow-up does not warn: %s", shorten(form))
	}
	r.refuses(leadsPeople, ask, values, "")

	// The Project Coordinator finds it, does it and answers.
	r.shows("pc", "/extra-work", "Core schools not supported this year")
	r.shows("pc", "/todos", "Core schools not supported this year")
	r.refuses("pc", at+"/accept", nil, "")
	r.saves("pc", "/extra-work/"+id+"/start", nil)
	r.saves("pc", "/extra-work/"+id+"/submit", map[string]string{"outcome": "Visited on Monday."})
	r.shows(leadsPeople, at, "Visited on Monday.", at+"/accept", at+"/return")
	r.shows(leadsPeople, "/dashboard", "Your to-dos")
	r.saves(leadsPeople, at+"/return", map[string]string{"reason": "Add the date of the training."})
	r.shows("pc", "/extra-work", "Add the date of the training.")
	r.saves("pc", "/extra-work/"+id+"/submit", map[string]string{"outcome": "Training on 12 January."})
	r.saves(leadsPeople, at+"/accept", nil)
	r.is("verified", `SELECT status FROM hr_extra_assignment WHERE id = $1`, id)
	r.refuses(leadsPeople, at+"/remind", nil, "")
	if form = r.drawer(leadsPeople, ask); strings.Contains(form, "was asked about this on") {
		t.Errorf("a settled follow-up is still warned about: %s", shorten(form))
	}
}

// Home shows the work To-Do shows, and no other.
func TestHomeShowsTheEdTechLeadsToDos(t *testing.T) {
	r := startTechnology(t)
	r.saves(leadsPeople, "/edtech/followups/new?country="+r.uganda, map[string]string{"title": "Router prices", "what": "Send three prices.", "person": r.ids["pc"], "due": r.day(5)})
	id := r.text(`SELECT assignment_id FROM edtech.task ORDER BY assignment_id DESC LIMIT 1`)
	r.saves("pc", "/extra-work/"+id+"/submit", map[string]string{"outcome": "Three prices are attached."})
	todo, home := r.page(leadsPeople, "/todos"), r.page(leadsPeople, "/dashboard")
	found := 0
	for _, title := range []string{"Send the EdTech report", "Check the answer", "Follow up with the country", "Ask the vendor about the repair", "Renew or end the agreement"} {
		if in, on := strings.Contains(todo, title), strings.Contains(home, title); in != on {
			t.Errorf("%q: on To-Do %v, on Home %v", title, in, on)
		} else if in {
			found++
		}
	}
	if found == 0 {
		t.Error("nothing was compared")
	}
	r.shows(leadsPeople, "/dashboard", "What needs you today", "Your to-dos", "Your next dates", "What holds schools back", "Schools reached", "Uganda")
	r.lacks(leadsPeople, "/dashboard", "No figures received")
}

// The Regional EdTech Lead plans their own visits and no reading lesson, and
// the Regional Vice President reads them.
func TestTheEdTechLeadPlansTheirOwnWork(t *testing.T) {
	r := startTechnology(t)
	r.dropsMeetingWork()
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	item := func(c string) string {
		return r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = $1`, c)
	}
	r.saves(leadsPeople, meetingRoot+"/plan", r.plan(day, "item", item("REGIONAL_COUNTRY_REVIEW"), "title", "EdTech review with Uganda"))
	r.shows(leadsPeople, "/planning", "EdTech review with Uganda")
	r.shows(leadsPeople, "/dashboard", "EdTech review with Uganda")
	r.shows("rvp", meetingRoot+"/"+r.newest(), "EdTech review with Uganda")
	r.hides("otc", meetingRoot+"/"+r.newest())
	for _, c := range []string{"REGIONAL_LMS_ONBOARDING", "REGIONAL_LEADERSHIP_COACHING", "REGIONAL_CLASSROOM_OBSERVATION"} {
		r.refuses(leadsPeople, meetingRoot+"/plan", r.plan(day.AddDate(0, 0, 1), "item", item(c)), "")
	}
}

// A school's profile has its technology in one tab, for those who work on it.
func TestTheSchoolProfilesEdTechTab(t *testing.T) {
	r := startTechnology(t)
	ask := func(who string) (*screensv1.GetSchoolProfileResponse, error) {
		answer, err := screensv1connect.NewSchoolProfileServiceClient(http.DefaultClient, baseURL).GetSchoolProfile(r.ctx, authed(&screensv1.GetSchoolProfileRequest{SchoolId: r.core, Tab: "edtech"}, r.tokens[who]))
		if err != nil {
			return nil, err
		}
		return answer.Msg, nil
	}
	for _, who := range []string{leadsPeople, "cd", "ia"} {
		got, err := ask(who)
		if err != nil {
			t.Errorf("%s: %v", who, err)
			continue
		}
		open := ""
		for _, x := range got.GetTabs() {
			if x.GetActive() {
				open = x.GetLabel()
			}
		}
		sections := 0
		for _, b := range got.GetBlocks() {
			sections += len(b.GetSegments().GetSegments())
		}
		if open != "EdTech" || sections != 3 {
			t.Errorf("%s: %q is open, with %d sections", who, open, sections)
		}
	}
}

// Partners and Financing has four tabs, the addresses of the eight it had
// still open their part, and what a page shows can be downloaded.
func TestTheEdTechLeadsSmallerPages(t *testing.T) {
	r := startTechnology(t)
	for tab, words := range map[string]string{"agreements": "Agreements", "purchases": "Schools getting technology", "loans": "EdTech loans", "equipment": "Equipment in schools", "financing": "Ways to pay"} {
		r.shows(leadsPeople, "/edtech/partners?tab="+tab, words)
	}
	for _, tab := range []string{"Purchases", "Loans"} {
		r.lacks(leadsPeople, "/edtech/partners", `"label":"`+tab+`"`)
	}
	for _, p := range []string{"/edtech/schools/export?tab=core", "/edtech/schools/export?tab=all&issue=nosupport", "/edtech/countries/export", "/edtech/partners/export?tab=financing", "/edtech/partners/export?tab=loans"} {
		if code, body := r.download(leadsPeople, p); code != http.StatusOK || !strings.HasPrefix(body, "PK") {
			t.Errorf("%s: %d %.80s", p, code, body)
		}
	}

	// A core school nobody supported says so, with the follow-up beside it.
	r.shows(leadsPeople, "/edtech/schools/"+r.core, "What this school needs", "No EdTech support this year", "issue=nosupport&ids="+r.core)
	r.lacks("pc", "/edtech/schools/"+r.core, "What this school needs")

	// What a vendor was asked to repair is the first thing on its page.
	r.saves(leadsPeople, "/edtech/vendors/new", map[string]string{"name": "Bright", "about": "Tablets", "contact": "Desk", "active": "yes", "countries": r.uganda})
	vendor := r.text(`SELECT id::text FROM edtech.vendor WHERE name = 'Bright'`)
	r.shows(leadsPeople, "/edtech/vendors/"+vendor, "No repair is waiting and no agreement ends soon.")
	r.saves("cd", "/edtech/schools/"+r.core+"/fault", map[string]string{"what": "The screen is broken", "units": "1"})
	fault := r.text(`SELECT id::text FROM edtech.fault WHERE school_id = $1`, r.core)
	r.saves("pc", "/edtech/faults/"+fault+"/vendor", map[string]string{"vendor": vendor, "note": "They come on Friday."})
	r.shows(leadsPeople, "/edtech/vendors/"+vendor, "Repair: The screen is broken", "0 days with the vendor")
}

// The Schools page, its issues and Home count the schools CCEOs and Program
// Leads assigned for EdTech, name who did, and nobody else's.
func TestTheEdTechLeadSeesOnlyAssignedSchools(t *testing.T) {
	r := startTechnology(t)
	r.exec(`DELETE FROM project_school_assignment WHERE school_id = ANY($1)`, []string{r.core, r.client})
	list := "/edtech/schools"
	core, client := "/edtech/schools/"+r.core, "/edtech/schools/"+r.client
	r.lacks(leadsPeople, list, core, client)
	r.lacks(leadsPeople, list+"?tab=core", core)

	r.assigned(r.core)
	name := r.text(`SELECT name FROM "user" WHERE id = $1`, r.ids["cceo"])
	r.saves("admin", "/edtech/settings/rules/country", f("on", "yes", "amount", "80"))
	r.shows(leadsPeople, list, core, name+", CCEO")
	r.shows(leadsPeople, list+"?issue=nosupport", core)
	r.shows(leadsPeople, list+"?tab=core", core, "Assigned for EdTech")
	r.lacks(leadsPeople, list, client)

	// Taken back, it leaves the list; its own page still opens.
	r.exec(`UPDATE edtech.request SET status = 'withdrawn', decided_at = now(), decided_by = added_by`)
	r.saves("admin", "/edtech/settings/rules/country", f("on", "yes", "amount", "80"))
	r.lacks(leadsPeople, list, core)
	r.shows(leadsPeople, core, "What this school needs")
}
