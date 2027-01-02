//go:build integration

package integration

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The Regional Program Lead plans and holds their own regional work, which
// reaches their plan, budget and calendar, and can change nobody else's
// (RPL-18 to RPL-21).
func TestTheRegionalProgramLeadPlansTheirOwnWorkOnly(t *testing.T) {
	r, school := startProgram(t)
	r.dropsMeetingWork()
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	r.saves("rpl", meetingRoot+"/plan", r.plan(day))
	at := meetingRoot + "/" + r.newest()
	activity := r.text(`SELECT activity_id FROM org_structure.online_session WHERE id::text = $1`, r.newest())
	r.is(r.ids["rpl"], `SELECT sp.user_id FROM activity a JOIN staff_profile sp ON sp.id = a.responsible_staff_id WHERE a.id = $1`, activity)
	r.shows("rpl", at, "Uganda", "Send invitations")
	r.shows("rpl", "/my-plan", "Term planning")
	r.shows("rpl", "/my-plan/"+activity, "Term planning")
	for _, page := range []string{"/planning", "/budget", "/work-plan", "/fund-requests/weekly", "/completed-activities"} {
		r.shows("rpl", page, "header")
	}
	r.refuses("cceo", at+"/cancel", map[string]string{"reason": "x"}, "")

	theirs := r.text(`SELECT a.id FROM activity a JOIN "user" u ON u.id = a.responsible_staff_id WHERE u.active_role = 'CCEO' AND a.deleted_at IS NULL ORDER BY a.id LIMIT 1`)
	was := r.text(`SELECT planned_date::text FROM activity WHERE id = $1`, theirs)
	before := r.text(`SELECT row(status, planned_date, responsible_staff_id, updated_at)::text FROM activity WHERE id = $1`, theirs)
	cluster := r.text(`SELECT id FROM cluster WHERE deleted_at IS NULL ORDER BY id LIMIT 1`)
	district := r.text(`SELECT district_id FROM cluster WHERE id = $1`, cluster)
	member := r.text(`SELECT id FROM school WHERE cluster_id = $1 AND deleted_at IS NULL ORDER BY id LIMIT 1`, cluster)
	loose := r.text(`SELECT id FROM school WHERE deleted_at IS NULL AND cluster_id IS DISTINCT FROM $1 ORDER BY id LIMIT 1`, cluster)
	clusterWas := `SELECT row(c.name, c.district_id, c.deleted_at, (SELECT count(*) FROM school WHERE cluster_id = c.id))::text FROM cluster c WHERE c.id = $1`
	grouped := r.text(clusterWas, cluster)
	day1 := day.Format(time.DateOnly)
	try := func() {
		for path, values := range map[string]map[string]string{
			"/my-plan/" + theirs + "/reschedule-drawer":               {"planned_date": day1, "new_date": day1, "reason": "x"},
			"/my-plan/" + theirs + "/cancel-drawer":                   {"reason": "x"},
			"/my-plan/" + theirs + "/edit-drawer":                     {"purpose": "x"},
			"/my-plan/" + theirs + "/complete-drawer":                 {"notes": "x"},
			"/activities/" + theirs + "/start/action":                 {},
			"/activities/" + theirs + "/submit/action":                {},
			"/activities/" + theirs + "/salesforce-id/action":         {"salesforce_id": "x"},
			"/planning/schedule-modal?school_id=" + school:            {"planned_date": day1, "activity_type": "school_visit"},
			"/planning/schedule-modal?cluster_id=" + cluster:          {"planned_date": day1, "activity_type": "cluster_meeting"},
			"/planning/assign-partner-modal?school_id=" + school:      {"planned_date": day1},
			"/clusters/" + cluster + "/bulk-assign-drawer":            {"school_ids": loose, "schools": loose},
			"/clusters/" + cluster + "/edit-drawer":                   {"name": "x", "district_id": district},
			"/clusters/" + cluster + "/delete":                        {"reason": "x"},
			"/clusters/" + cluster + "/schools/" + member + "/remove": {"reason": "x"},
			"/clusters/create-drawer":                                 {"name": "Journey", "district_id": district},
			"/schools/" + school + "/edit-drawer":                     {"name": "x"},
			"/schools/" + school + "/take":                            {},
		} {
			r.refuses("rpl", path, values, "")
		}
	}
	try()
	r.is(grouped, clusterWas, cluster)
	// Nor a cluster nobody holds.
	holder := r.text(`SELECT COALESCE(responsible_staff_id, '') FROM cluster WHERE id = $1`, cluster)
	r.exec(`UPDATE cluster SET responsible_staff_id = NULL WHERE id = $1`, cluster)
	r.t.Cleanup(func() {
		r.exec(`UPDATE cluster SET responsible_staff_id = NULLIF($2, '') WHERE id = $1`, cluster, holder)
	})
	// Nor work of theirs that is still to come.
	r.exec(`UPDATE activity SET status = 'scheduled', planned_date = $2::date WHERE id = $1`, theirs, day1)
	r.t.Cleanup(func() {
		r.exec(`UPDATE activity SET status = 'completed', planned_date = $2::date WHERE id = $1`, theirs, was)
	})
	before = r.text(`SELECT row(status, planned_date, responsible_staff_id, updated_at)::text FROM activity WHERE id = $1`, theirs)
	try()
	r.is(before, `SELECT row(status, planned_date, responsible_staff_id, updated_at)::text FROM activity WHERE id = $1`, theirs)
	r.is(grouped, clusterWas, cluster)
}

// The one Schedule form asks little and fills the rest; a visit keeps its
// school, and the person who planned it, nobody else, carries it on the
// phone.
func TestAVisitIsScheduledShortlyAndCarried(t *testing.T) {
	r, school := startProgram(t)
	r.dropsMeetingWork()
	t.Cleanup(func() {
		r.exec(`DELETE FROM weekly_fund_request_line WHERE weekly_fund_request_id IN (SELECT id FROM weekly_fund_request WHERE responsible_user = $1)`, r.ids["rpl"])
		r.exec(`DELETE FROM advance_request WHERE responsible_user_id = $1`, r.ids["rpl"])
		r.exec(`DELETE FROM weekly_fund_request WHERE responsible_user = $1`, r.ids["rpl"])
	})
	code, name := r.text(`SELECT school_id FROM school WHERE id = $1`, school), r.text(`SELECT name FROM school WHERE id = $1`, school)
	form := r.drawer("rpl", meetingRoot+"/plan?kind=visit&purpose=See+lessons")
	for _, words := range []string{"More choices", "See lessons", "Only when you go to a school"} {
		if !strings.Contains(form, words) {
			t.Errorf("the Schedule form does not show %q", words)
		}
	}
	// Coaching picked in the same form offers Program Leads alone.
	if !strings.Contains(form, "coached_people") || !strings.Contains(form, "Or name Program Leads") {
		t.Error("the Schedule form does not narrow coaching to Program Leads")
	}
	coachDay := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 2))
	coaching := map[string]string{"short": "1", "item": r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_LEADERSHIP_COACHING'`), "countries": r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`),
		"day": coachDay.Format(time.DateOnly), "time": "15:00", "minutes": "60", "mode": "online", "coached_people": r.ids["lead"]}
	r.saves("rpl", meetingRoot+"/plan", coaching)
	r.is(r.ids["lead"], `SELECT string_agg(user_id, ',') FROM org_structure.meeting_person WHERE session_id::text = $1 AND user_id <> $2`, r.newest(), r.ids["rpl"])
	coaching["time"], coaching["coached_people"], coaching["groups"] = "17:00", "", "directors"
	r.refuses("rpl", meetingRoot+"/plan", coaching, "This coaching is for Program Leads")
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1))
	r.saves("rpl", meetingRoot+"/plan", map[string]string{"short": "1", "item": r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = 'REGIONAL_JOINT_FIELD_VISIT'`), "countries": r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`),
		"day": day.Format(time.DateOnly), "time": "09:00", "minutes": "60", "mode": "physical", "schools": code, "purpose": "See lessons", "required": r.ids["lead"]})
	id := r.newest()
	r.is("Joint Field Visit, Uganda", `SELECT title FROM org_structure.online_session WHERE id::text = $1`, id)
	r.is(name, `SELECT venue FROM org_structure.online_session WHERE id::text = $1`, id)
	r.shows("rpl", meetingRoot+"/"+id, "1 school to visit", name, code)
	r.shows("rpl", "/planning", name)

	carried := func(who string) (int, string) {
		t.Helper()
		request, err := http.NewRequestWithContext(r.ctx, http.MethodGet, baseURL+"/api/v1/my-day", nil)
		if err != nil {
			t.Fatal(err)
		}
		if who != "" {
			request.Header.Set("Authorization", "Bearer "+r.tokens[who])
		}
		answer, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = answer.Body.Close() }()
		raw, err := io.ReadAll(answer.Body)
		if err != nil {
			t.Fatal(err)
		}
		return answer.StatusCode, string(raw)
	}
	if status, got := carried("rpl"); status != http.StatusOK || !strings.Contains(got, id) || !strings.Contains(got, name+" ("+code+")") || !strings.Contains(got, "Purpose: See lessons") {
		t.Errorf("the planner's day is %d %s", status, got)
	}
	for _, who := range []string{"rvp", "lead", "cd"} {
		if status, got := carried(who); status != http.StatusOK || strings.Contains(got, id) {
			t.Errorf("%s carries another person's day: %d %s", who, status, got)
		}
	}
	if status, _ := carried(""); status != http.StatusUnauthorized {
		t.Errorf("a day is given to nobody: %d", status)
	}

	// The team's buttons are the Regional Program Lead's.
	const team = "/regional/program/countries/ug?tab=team"
	r.shows("rpl", team, "Schedule coaching", "Follow up")
	if got := r.page("rvp", team); strings.Contains(got, "Schedule coaching") || strings.Contains(got, "Follow up") {
		t.Error("the Regional Vice President is offered the Regional Program Lead's buttons")
	}
}

// TestTheProgramLeadChoosesACountryEverywhere holds the owner's rule of
// 2026-12-28: every page of the Countries entry has a Country filter, with one
// country as with several, and the overview totals the region.
func TestTheProgramLeadChoosesACountryEverywhere(t *testing.T) {
	r := startRegion(t)
	country := func(who, path string) *screensv1.PageFilter {
		page, err := pageOf(r.tokens[who], path, nil)
		if err != nil {
			t.Fatalf("%s %s: %v", who, path, err)
		}
		for _, b := range page.GetBlocks() {
			for _, f := range b.GetFilters().GetFilters() {
				if f.GetName() == "country" {
					return f
				}
			}
		}
		return nil
	}
	for _, path := range []string{"/dashboard", "/regional/program/countries", "/regional/program/figures/planning", "/regional/program/oversight",
		"/country-planning-oversight", "/team-planning-oversight", "/team-performance", "/core-schools-oversight", "/cluster-oversight",
		"/partner-oversight", "/country-map", "/priorities/master", "/regional/priorities", "/regional/work-plan", "/regional/program/countries/ug"} {
		if f := country("rpl", path); f == nil || f.GetLabel() != "Country" || !strings.HasPrefix(f.GetOptions()[0].GetLabel(), "Every country") {
			t.Errorf("%s has no Country filter: %v", path, f)
		}
	}
	if f := country("cd", "/country-planning-oversight"); f != nil {
		t.Errorf("a Country Director is offered countries: %v", f)
	}
	for path, to := range map[string]string{
		"/country-planning-oversight?country=every":    "redirect: /regional/program/figures/planning",
		"/cluster-oversight?country=every":             "redirect: /regional/program/countries",
		"/regional/priorities?country=UG":              "redirect: /regional/program/countries/ug?tab=priorities",
		"/regional/program/countries/ug?country=every": "redirect: /regional/program/countries",
	} {
		if got := r.page("rpl", path); got != to {
			t.Errorf("%s answers %s, not %s", path, shorten(got), to)
		}
	}
	r.shows("rpl", "/regional/program/countries", "The region in numbers", "Visits Planned", "Schools Without a Visit")
	r.shows("rpl", "/regional/program/figures/planning", "/country-planning-oversight")
}
