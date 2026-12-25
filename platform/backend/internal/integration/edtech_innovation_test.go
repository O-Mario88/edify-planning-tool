//go:build integration

package integration

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
)

func plan(r *partnering, more ...string) map[string]string {
	return with(f("title", "Innovation Day", "theme", "Water", "purpose", "Show what students built", "on", r.day(20), "venue", "Kampala", "schools", "30", "teachers", "60", "parents", "40", "businesses", "10", "sponsors", "A bank",
		"currency", "UGX", "c_venue", "3000000", "c_transport", "2000000", "source", "EdTech project", "transport", "Two buses", "safeguarding", "One adult for ten children"), more...)
}

func with(m map[string]string, more ...string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	for k, v := range f(more...) {
		out[k] = v
	}
	return out
}

// exhibits plans one and gives its address.
func (r *partnering) exhibits(more ...string) string {
	r.t.Helper()
	r.saves("pc", "/edtech/events/exhibition", plan(r, more...))
	return "/edtech/events/" + r.text(`SELECT e.id::text FROM edtech.event e ORDER BY e.created_at DESC LIMIT 1`)
}

// innovates registers a project and gives its address.
func (r *partnering) innovates(school, title string, more ...string) string {
	r.t.Helper()
	r.saves("pc", "/edtech/innovations/new?school="+school, with(f("school", school, "title", title, "category", "environment", "stage", "building", "mentor_name", "Peter Ouma"), more...))
	return "/edtech/innovations/" + r.text(`SELECT id::text FROM edtech.innovation WHERE title = $1`, title)
}

func (r *partnering) approvedBy(event string, who ...string) {
	r.t.Helper()
	for _, w := range who {
		r.saves(w, event+"/approve", f("version", r.valueOf(w, event+"/approve", "version")))
	}
}

func (r *partnering) stageIs(project, want string) {
	r.t.Helper()
	r.counts("the stage of "+project, want, `SELECT stage FROM edtech.innovation WHERE id::text = $1`, strings.TrimPrefix(project, "/edtech/innovations/"))
}

// One exhibition from its plan to its costs: planned by the coordinator,
// approved by the EdTech Lead and the Country Director, and completed by the
// coordinator once it is over.
func TestAnExhibitionIsPlannedApprovedTwiceAndCompleted(t *testing.T) {
	r := startAllPartnerWork(t)
	r.joined("eic", r.mine[:4]...)

	r.refuses("cceo", "/edtech/innovations/new", nil, "not open to you")
	r.refuses("retl", "/edtech/innovations/new", nil, "not open to you")
	r.refuses("pc", "/edtech/innovations/new", f("school", r.mine[0], "title", "Rain gauge", "category", "environment", "stage", "idea"), "Choose the mentor")
	r.refuses("pc", "/edtech/innovations/new", f("school", r.mine[0], "title", "Rain gauge", "category", "environment", "stage", "exhibited", "mentor_name", "Peter"), "Choose from the list")
	rain := r.innovates(r.mine[0], "Rain gauge", "mentor_name", "Grace Akello")
	well := r.innovates(r.mine[1], "Well sensor", "mentor", r.ids["pl"], "mentor_name", "")
	seed := r.innovates(r.mine[2], "Seed robot", "category", "robotics", "stage", "idea")
	r.told("pl", "You mentor a student project")
	r.refuses("pc", "/edtech/innovations/new", f("school", r.mine[0], "title", "rain gauge", "category", "coding", "stage", "idea", "mentor_name", "Peter"), "this title already")
	r.shows("pc", "/edtech/programs?tab=eic", "Rain gauge", "Grace Akello", "Building", "Register a student project")
	r.shows("cceo", "/edtech/programs?tab=eic", "Rain gauge")
	r.lacks("cceo", "/edtech/programs?tab=eic", "Stop the project")
	r.shows("cceo", "/edtech/schools/"+r.mine[0], "Rain gauge")
	r.shows("pl", well, "Well sensor")
	r.refuses("pc", well+"/support", nil, "Only a project that was shown")

	// The plan and the two approvals.
	for _, who := range []string{"retl", "cd", "ia", "cceo", "rvp"} {
		r.refuses(who, "/edtech/events/exhibition", nil, "not open to you")
	}
	r.refuses("pc", "/edtech/events/new", f("title", "Day", "kind", "conference", "country", r.uganda, "on", r.day(3), "venue", "Kampala", "expected", "10"), "Choose from the list")
	r.refuses("pc", "/edtech/events/exhibition", plan(r, "c_venue", "", "c_transport", ""), "at least one amount")
	at := r.exhibits()
	r.refuses("cd", at+"/approve", nil, "does not wait for your answer")
	r.refuses("retl", at+"/send", nil, "not open to you")
	r.refuses("pc", at+"/invite", nil, "once both have approved")
	r.saves("pc", at+"/send", nil)
	r.told("retl", "Exhibition to approve")
	r.told("cd", "Exhibition to approve")
	r.waits("retl", "Approve the exhibition")
	r.waits("cd", "Approve the exhibition")
	r.shows("rvp", at, "Waiting for approval", "One adult for ten children", "5,000,000")
	for _, who := range []string{"rvp", "ia", "pc"} {
		r.refuses(who, at+"/approve", nil, "not open to you")
	}
	r.refuses("pc", at+"/change", nil, "waits for approval")
	r.approvedBy(at, "retl")
	r.told("pc", "Exhibition approved")
	r.told("cd", "Exhibition approved")
	r.refuses("retl", at+"/approve", nil, "does not wait")
	r.exec(`UPDATE edtech.event SET held_on = current_date`)
	r.refuses("pc", at+"/held", nil, "both have to approve")
	r.exec(`UPDATE edtech.event SET held_on = current_date + 20`)
	r.approvedBy(at, "cd")
	r.shows("pc", "/edtech/partners?tab=events", "Innovation Day", "Approved")
	r.saves("pc", at+"/invite", f("which", r.mine[3]))
	r.told("cceo", "Your schools are invited to an exhibition")

	// Once it is over the coordinator completes it in one form. A school that
	// was not invited can have come.
	r.refuses("pc", at+"/held", nil, "after that")
	r.exec(`UPDATE edtech.event SET held_on = current_date - 1`)
	r.waits("pc", "Complete the exhibition")
	if got := r.counted("EDTECH_CONFERENCE"); got != 0 {
		t.Errorf("counted before it was held: %d", got)
	}
	id := func(project string) string { return strings.TrimPrefix(project, "/edtech/innovations/") }
	went := f("came", r.mine[1]+","+r.mine[2], "shown", id(well)+","+id(rain), "teachers", "50", "parents", "30", "businesses", "8", "outcome", "Six schools asked for a trainer", "c_venue", "3000000", "c_transport", "2500000")
	r.refuses("retl", at+"/held", went, "not open to you")
	r.refuses("cd", at+"/held", went, "not open to you")
	r.refuses("pc", at+"/held", went, "not among the schools that came")
	went["shown"] = id(well) + "," + id(seed)
	r.refuses("pc", at+"/held", with(went, "c_transport", ""), "Fill this in")
	r.refuses("pc", at+"/held", went, "Say why")
	r.refuses("pc", at+"/award", nil, "Complete the exhibition first")
	r.saves("pc", at+"/held", with(went, "why", "Fuel cost more"))
	r.told("cd", "Exhibition completed")
	r.told("retl", "Exhibition completed")
	r.refuses("pc", at+"/held", nil, "This event is")
	r.stageIs(well, "exhibited")
	r.stageIs(seed, "exhibited")
	r.stageIs(rain, "building")
	if got := r.counted("EDTECH_CONFERENCE"); got != 1 {
		t.Errorf("the priority counts %d conferences", got)
	}
	r.counts("the schools that came", "2 true", `SELECT count(*) || ' ' || bool_and(g.learners = s.enrollment) FROM edtech.exhibition_school g JOIN school s ON s.id = g.school_id WHERE g.present`)

	// Prizes, pledges and documents can follow.
	r.refuses("pc", at+"/award", f("project", id(rain), "title", "First prize"), "Choose from the list")
	r.saves("pc", at+"/award", f("project", id(well), "title", "First prize", "gift", "A laptop", "giver", "A bank"))
	r.saves("pc", at+"/pledge", f("giver", "A bank", "gift", "Tablets", "promised", "5000000", "currency", "UGX", "due", r.day(30)))
	r.saves("pc", at+"/document", f("what", "Programme of the day", "file", r.attach("pc", "day.pdf")))
	file := "/edtech/files/exhibition/" + r.text(`SELECT id::text FROM edtech.exhibition_file`)
	for who, want := range map[string]bool{"pc": true, "cd": true, "retl": true, "partner": false} {
		if code, _ := r.download(who, file); (code == 200) != want {
			t.Errorf("%s opens the document: %d", who, code)
		}
	}
	r.shows("rvp", at, "Completed", "Cost against budget", "5,500,000", "500,000 over", "Fuel cost more", "First prize", "Schools that came", "Did not come", "Programme of the day", "Pledges received")
	r.shows("retl", at, "Tablets")
	r.shows("cceo", well, "Innovation Day")
	r.saves("pc", well+"/support", f("support", "The bank pays for ten more"))
	r.stageIs(well, "supported")
	r.saves("pc", well+"/change", f("title", "Well alarm", "category", "environment", "mentor_name", "Peter Ouma"))
	r.stageIs(well, "supported")
	r.saves("pc", rain+"/stop", f("why", "The students left"))
	r.refuses("pc", rain+"/change", nil, "was stopped")
}

// After a return only who returned it looks again, unless what was changed is
// for the other to decide.
func TestAReturnedExhibitionGoesBackToWhoDecidesOnTheChange(t *testing.T) {
	r := startAllPartnerWork(t)
	r.joined("eic", r.mine[:2]...)
	at := r.exhibits()
	id := strings.TrimPrefix(at, "/edtech/events/")
	is := func(when, want string) {
		t.Helper()
		r.counts(when, want, `SELECT lead || ' ' || director FROM edtech.exhibition WHERE event_id::text = $1`, id)
	}
	r.saves("pc", at+"/send", nil)
	r.approvedBy(at, "cd")
	r.saves("retl", at+"/return", f("version", r.valueOf("retl", at+"/return", "version"), "note", "Say more about safety"))
	r.told("cd", "Exhibition returned")
	r.waits("pc", "Correct the exhibition's plan")
	is("returned", "returned approved")

	r.saves("pc", at+"/change", plan(r, "safeguarding", "One adult for five children"))
	is("new arrangements", "returned approved")
	r.refuses("pc", at+"/send", nil, "Fill this in")
	r.saves("pc", at+"/send", f("note", "The arrangements"))
	is("sent again", "waiting approved")
	r.refuses("cd", at+"/approve", nil, "does not wait")
	r.approvedBy(at, "retl")
	is("both", "approved approved")

	for _, x := range []struct{ what, want string }{{"venue", "approved changed"}, {"theme", "changed approved"}, {"purpose", "changed approved"}, {"source", "changed changed"}, {"c_meals", "changed changed"}, {"parents", "approved approved"}} {
		r.exec(`UPDATE edtech.exhibition SET lead = 'approved', director = 'approved'`)
		value := map[string]string{"venue": "Mukono", "theme": "Clean water", "source": "A sponsor", "purpose": "Another", "c_meals": "500000", "parents": "41"}[x.what]
		// Each change starts from the plan as it was.
		r.saves("pc", at+"/change", plan(r))
		r.exec(`UPDATE edtech.exhibition SET lead = 'approved', director = 'approved'`)
		r.saves("pc", at+"/change", plan(r, x.what, value))
		is("a change of "+x.what, x.want)
	}
	r.exec(`UPDATE edtech.exhibition SET lead = 'approved', director = 'approved'`)
	r.saves("pc", at+"/change", plan(r, "theme", "Clean water", "on", r.day(26)))
	is("a new theme and day", "changed changed")
	r.waits("pc", "Send the exhibition for approval again")

	// An approval of a plan that was changed meanwhile is not taken.
	r.saves("pc", at+"/send", f("note", "Theme and day"))
	old := r.valueOf("cd", at+"/approve", "version")
	r.saves("retl", at+"/return", f("version", r.valueOf("retl", at+"/return", "version"), "note", "Name the theme"))
	r.saves("pc", at+"/change", plan(r, "theme", "Clean water", "on", r.day(27)))
	r.refuses("cd", at+"/approve", f("version", old), "changed after you opened this")
	r.approvedBy(at, "cd")

	// Nobody answers for five working days: they are asked once more.
	r.saves("pc", at+"/send", f("note", "They are added"))
	pooled := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: mustNairobi(t)}
	r.exec(`UPDATE edtech.exhibition SET sent_at = now() - interval '12 days'`)
	r.exec(`DELETE FROM notification WHERE title = 'Still waiting for your answer'`)
	for range 2 {
		if err := edtech.Sweep(r.ctx, pooled); err != nil {
			t.Fatal(err)
		}
	}
	r.counts("reminders to the EdTech Lead", "1", `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = 'Still waiting for your answer'`, r.ids["retl"])
	r.counts("reminders to the Country Director", "0", `SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = 'Still waiting for your answer'`, r.ids["cd"])
}

// A cancelled exhibition is not completed, and does not count.
func TestAnExhibitionCanBeCancelled(t *testing.T) {
	r := startAllPartnerWork(t)
	r.joined("eic", r.mine[0])
	at := r.exhibits()
	r.saves("pc", at+"/send", nil)
	r.approvedBy(at, "retl", "cd")
	r.refuses("retl", at+"/cancel", nil, "not open to you")
	r.saves("pc", at+"/cancel", f("outcome", "The hall flooded"))
	r.told("retl", "Exhibition cancelled")
	r.told("cd", "Exhibition cancelled")
	r.shows("cd", at, "Cancelled", "The hall flooded")
	r.refuses("pc", at+"/send", nil, "is cancelled")
	r.exec(`UPDATE edtech.event SET held_on = current_date - 1`)
	r.refuses("pc", at+"/held", nil, "is cancelled")
	if got := r.counted("EDTECH_CONFERENCE"); got != 0 {
		t.Errorf("a cancelled one counts: %d", got)
	}
}

// An administrator adds a category, and every form that asks for one has it.
func TestAnAdministratorAddsAProjectCategory(t *testing.T) {
	r := startAllPartnerWork(t)
	r.trained("eic", r.mine[0], 80)
	r.refuses("pc", "/edtech/settings/categories/new", f("name", "Health"), "")
	r.refuses("admin", "/edtech/settings/categories/new", f("name", "robotics"), "on the list already")
	r.saves("admin", "/edtech/settings/categories/new", f("name", "Health"))
	code := r.text(`SELECT code FROM edtech.category`)
	project := r.innovates(r.mine[0], "Pulse meter", "category", code)
	r.shows("pc", project, "Health")
	for _, form := range []string{"/edtech/innovations/new", "/edtech/schools/" + r.mine[0] + "/project"} {
		if got := r.drawer("pc", form); !strings.Contains(got, "Health") {
			t.Errorf("%s does not offer the category", form)
		}
	}
	r.shows("admin", "/edtech/settings", "Health")
	r.saves("admin", "/edtech/settings/categories/"+code+"/end", nil)
	if got := r.drawer("pc", "/edtech/innovations/new"); strings.Contains(got, "Health") {
		t.Error("a category taken off is still offered")
	}
	r.shows("pc", project, "Health")
}
