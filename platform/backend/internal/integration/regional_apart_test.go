//go:build integration

package integration

import (
	"testing"
	"time"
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
	for _, p := range []string{"dashboard", "courses", "registrations", "teachers", "schools", "monitoring", "resources", "analytics", "reports"} {
		r.hides("rpl", "/teacher-learning/"+p)
	}
	for _, p := range []string{"oversight", "reviews", "quality", "reports"} {
		r.hides("otc", "/regional/program/"+p)
	}
}
