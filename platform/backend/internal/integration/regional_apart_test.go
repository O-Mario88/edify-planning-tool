//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The Regional Program Lead and the Teacher Online Learning Manager plan their
// own work only, and neither finds the other's pages or meetings.
func TestTheTwoRegionalRolesStayApart(t *testing.T) {
	r := startRegion(t)
	r.dropsMeetingWork()
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	item := func(c string) string {
		return r.text(`SELECT id FROM activity_catalogue_item WHERE stable_code = $1`, c)
	}
	r.saves("rpl", meetingRoot+"/plan", r.plan(day, "item", item("REGIONAL_COUNTRY_REVIEW"), "title", "Uganda program review"))
	at := meetingRoot + "/" + r.newest()
	r.shows("rpl", meetingRoot, "Uganda program review")
	r.shows("rpl", at, "Uganda program review")
	r.shows("rvp", at, "Uganda program review")
	r.hides("otc", at)
	r.refuses("otc", meetingRoot+"/plan", r.plan(day, "item", item("REGIONAL_COUNTRY_REVIEW")), "")
	r.refuses("rpl", meetingRoot+"/plan", r.plan(day, "item", item("REGIONAL_LMS_ONBOARDING")), "")
	r.saves("otc", meetingRoot+"/plan", r.plan(day, "item", item("REGIONAL_WEBINAR"), "title", "Reading webinar", "kind", "training", "time", "14:00"))
	r.hides("rpl", meetingRoot+"/"+r.newest())
	// Coaching Program Leads, training staff and following how countries work:
	// the Regional Program Lead's plan holds oversight and nothing else.
	form := r.drawer("rpl", meetingRoot+"/plan")
	for _, c := range []string{"REGIONAL_LEADERSHIP_COACHING", "REGIONAL_PL_TRAINING", "REGIONAL_CCEO_TRAINING", "REGIONAL_COUNTRY_SUPPORT", "REGIONAL_JOINT_FIELD_VISIT", "REGIONAL_QUALITY_ASSESSMENT"} {
		if !strings.Contains(form, item(c)) {
			t.Errorf("the Regional Program Lead is not offered %s", c)
		}
	}
	for _, c := range []string{"REGIONAL_STAFF_COACHING", "REGIONAL_CORE_SCHOOL_VISIT", "REGIONAL_CHAMPION_SCHOOL_VISIT", "REGIONAL_SCHOOL_VISIT", "REGIONAL_CLASSROOM_OBSERVATION", "REGIONAL_CLUSTER_SUPPORT", "REGIONAL_PROPRIETOR_MEETING", "REGIONAL_DONOR_VISIT", "REGIONAL_RESEARCH"} {
		if strings.Contains(form, item(c)) {
			t.Errorf("the Regional Program Lead is offered %s", c)
		}
		r.refuses("rpl", meetingRoot+"/plan", r.plan(day, "item", item(c)), "not an activity your role plans")
	}
	coach := meetingRoot + "/plan?group=leads&activity=REGIONAL_LEADERSHIP_COACHING"
	if form := r.drawer("rpl", coach); !strings.Contains(form, "Schedule Leadership Coaching") || strings.Contains(form, item("REGIONAL_PL_MEETING")) {
		t.Errorf("the coaching form is not about coaching: %s", shorten(form))
	}
	coaching := r.plan(day, "item", item("REGIONAL_LEADERSHIP_COACHING"), "kind", "", "title", "Coaching the leads", "time", "16:00", "groups", "officers")
	r.refuses("rpl", coach, coaching, "coached by their own Program Lead")
	coaching["groups"] = "leads,directors"
	r.refuses("rpl", coach, coaching, "Country Directors by the Regional Vice President")
	coaching["groups"], coaching["required"] = "leads", r.ids["cceo"]
	r.refuses("rpl", coach, coaching, "coached by their own Program Lead")
	coaching["required"] = r.ids["lead"]
	r.saves("rpl", coach, coaching)
	people := meetingRoot + "/" + r.newest() + "/people"
	for _, form := range []string{r.drawer("rpl", coach), r.drawer("rpl", people)} {
		if !strings.Contains(form, "Every Program Lead of the countries ticked") || strings.Contains(form, "Only these schools") || strings.Contains(form, r.ids["cceo"]) {
			t.Errorf("the coaching form offers more than Program Leads: %s", shorten(form))
		}
	}
	r.refuses("rpl", people, map[string]string{"groups": "officers"}, "coached by their own Program Lead")
	// Planning lists that oversight and no school; schools are read under
	// planning oversight.
	r.shows("rpl", "/planning", "Planned oversight", "Coaching the leads", "Uganda program review", "Open planning oversight", "Schedule coaching", "Schedule Program Lead training", "Schedule CCEO training", "Schedule oversight visit")
	if got := r.page("rpl", "/planning?area=coaching"); !strings.Contains(got, "Coaching the leads") || strings.Contains(got, "Uganda program review") {
		t.Errorf("coaching alone is not what is listed: %s", shorten(got))
	}
	school := r.text(`SELECT school_id FROM school WHERE deleted_at IS NULL AND cluster_id IS NOT NULL ORDER BY id LIMIT 1`)
	for _, q := range []string{"", "?tab=core", "?tab=clusters", "?q=" + school, "?priority_allocation=x"} {
		got := r.page("rpl", "/planning"+q)
		for _, none := range []string{"/planning/schedule-modal", "/planning/recent-changes", `href:"/schools/`, `href:"/clusters/`, "SSA", "Client Schools", school} {
			if strings.Contains(got, none) {
				t.Errorf("/planning%s shows the Regional Program Lead %q", q, none)
			}
		}
	}
	if code, _ := r.download("rpl", "/planning?export=csv"); code == 200 {
		t.Error("the Regional Program Lead saved the schools of the Planning page")
	}
	r.shows("rpl", "/regional/program/oversight?tab=planning", "/regional/program/figures/planning")
	r.shows("rpl", "/regional/program/figures/planning?country=UG&by=school", "/regional/program/records/school-")
	r.shows("otc", "/planning", "Schedule meeting")
	for _, at := range []string{"/planning", "/work-plan", "/fund-requests/weekly"} {
		if strings.Contains(r.page("rpl", at), "/work-plan/add") {
			t.Errorf("%s offers the Regional Program Lead a country's own activities", at)
		}
	}
	if _, err := r.drawers.SaveDrawer(r.ctx, authed(&screensv1.SaveDrawerRequest{Path: "/work-plan/add", Values: map[string]string{"catalogue_item_id": item("REGIONAL_PL_MEETING"), "scheduled_date": day.Format(time.DateOnly)}}, r.tokens["rpl"])); err == nil {
		t.Error("the Regional Program Lead added a country's own activity")
	}
	for _, p := range []string{"dashboard", "courses", "registrations", "teachers", "schools", "monitoring", "resources", "analytics", "reports"} {
		r.hides("rpl", "/teacher-learning/"+p)
	}
	for _, p := range []string{"oversight", "reviews", "quality", "reports"} {
		r.hides("otc", "/regional/program/"+p)
	}
}
