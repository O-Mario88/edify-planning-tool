//go:build integration

package integration

import (
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
)

const allKinds = "robotics,coding,agriculture,environment"

func plan(r *partnering, more ...string) map[string]string {
	return with(f("title", "Innovation Day", "theme", "Water", "purpose", "Show what students built", "on", r.day(20), "venue", "Kampala", "schools", "30", "teachers", "60", "parents", "40", "businesses", "10", "sponsors", "A bank",
		"categories", allKinds, "places", "2", "currency", "UGX", "c_venue", "3000000", "c_transport", "2000000", "source", "EdTech project", "transport", "Two buses", "safeguarding", "One adult for ten children"), more...)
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

// exhibits plans one with the judges of the test and gives its address.
func (r *partnering) exhibits(judges []string, more ...string) string {
	r.t.Helper()
	r.saves("pc", "/edtech/events/exhibition", plan(r, more...))
	at := "/edtech/events/" + r.text(`SELECT e.id::text FROM edtech.event e ORDER BY e.created_at DESC LIMIT 1`)
	for _, j := range judges {
		form := f("judge_name", j, "organisation", "A university")
		if id := r.ids[j]; id != "" {
			form = f("judge", id)
		}
		r.saves("pc", at+"/judge", form)
	}
	return at
}

// innovates registers a project and gives its address.
func (r *partnering) innovates(school, title string, more ...string) string {
	r.t.Helper()
	r.saves("pc", "/edtech/innovations/new?school="+school, with(f("school", school, "title", title, "category", "environment", "stage", "building", "mentor_name", "Peter Ouma"), more...))
	return "/edtech/innovations/" + r.text(`SELECT id::text FROM edtech.innovation WHERE title = $1`, title)
}

func (r *partnering) enters(project, event string, more ...string) string {
	r.t.Helper()
	r.saves("pc", project+"/submit", with(f("event", strings.TrimPrefix(event, "/edtech/events/"), "problem", "Rain is not measured", "does", "It measures rain"), more...))
	return "/edtech/entries/" + r.text(`SELECT id::text FROM edtech.entry WHERE innovation_id::text = $1 AND withdrawn_at IS NULL`, strings.TrimPrefix(project, "/edtech/innovations/")) + "/score"
}

func (r *partnering) judge(event, name string) string {
	r.t.Helper()
	return r.text(`SELECT id::text FROM edtech.judge WHERE event_id::text = $1 AND name = $2 AND removed_at IS NULL`, strings.TrimPrefix(event, "/edtech/events/"), name)
}

// marked are the same mark for every part, so that 7 makes 70 of 100.
func marked(n string, more ...string) map[string]string {
	return with(f("linked", "no", "m_creativity", n, "m_problem", n, "m_use", n, "m_technical", n, "m_thinking", n, "m_benefit", n, "m_presentation", n, "m_ethics", n), more...)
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
// approved by the EdTech Lead and the Country Director, judged, confirmed,
// held and closed.
func TestAnExhibitionIsPlannedApprovedTwiceJudgedAndClosed(t *testing.T) {
	r := startAllPartnerWork(t)
	r.joined("eic", r.mine[:4]...)
	ia := r.text(`SELECT name FROM "user" WHERE id = $1`, r.ids["ia"])

	r.refuses("cceo", "/edtech/innovations/new", nil, "not open to you")
	r.refuses("retl", "/edtech/innovations/new", nil, "not open to you")
	r.refuses("pc", "/edtech/innovations/new", f("school", r.mine[0], "title", "Rain gauge", "category", "environment", "stage", "idea"), "Choose the mentor")
	r.refuses("pc", "/edtech/innovations/new", f("school", r.mine[0], "title", "Rain gauge", "category", "environment", "stage", "judged", "mentor_name", "Peter"), "Choose from the list")
	rain := r.innovates(r.mine[0], "Rain gauge", "mentor_name", "Grace Akello")
	well := r.innovates(r.mine[1], "Well sensor", "mentor", r.ids["pl"], "mentor_name", "")
	seed := r.innovates(r.mine[2], "Seed robot", "category", "robotics", "stage", "idea")
	r.told("pl", "You mentor a student project")
	r.refuses("pc", "/edtech/innovations/new", f("school", r.mine[0], "title", "rain gauge", "category", "coding", "stage", "idea", "mentor_name", "Peter"), "this title already")
	r.shows("pc", "/edtech/programs?tab=eic", "Rain gauge", "Grace Akello", "Building", "Not entered", "Register a student project")
	r.shows("cceo", "/edtech/programs?tab=eic", "Rain gauge")
	r.lacks("cceo", "/edtech/programs?tab=eic", "Submit to a competition")
	r.shows("cceo", "/edtech/schools/"+r.mine[0], "Rain gauge")
	r.shows("pl", well, "Well sensor")
	r.refuses("pc", rain+"/submit", nil, "No exhibition takes projects now")

	// The plan, its judges and the two approvals.
	for _, who := range []string{"retl", "cd", "ia", "cceo", "rvp"} {
		r.refuses(who, "/edtech/events/exhibition", nil, "not open to you")
	}
	r.refuses("pc", "/edtech/events/new", f("title", "Day", "kind", "conference", "country", r.uganda, "on", r.day(3), "venue", "Kampala", "expected", "10"), "Choose from the list")
	r.refuses("pc", "/edtech/events/exhibition", plan(r, "c_venue", "", "c_transport", ""), "at least one amount")
	at := r.exhibits(nil)
	r.refuses("pc", at+"/send", nil, "at least 2 judges")
	r.refuses("cd", at+"/approve", nil, "does not wait for your answer")
	for _, j := range []string{"pl", "ia", "Grace Akello", "John Okot"} {
		form := f("judge_name", j, "organisation", "A university")
		if id := r.ids[j]; id != "" {
			form = f("judge", id)
		}
		r.saves("pc", at+"/judge", form)
	}
	r.refuses("pc", at+"/judge", f("judge_name", "john okot"), "a judge already")
	r.refuses("pc", at+"/judge", f("judge_name", "Somebody", "judge", r.ids["cd"]), "not both")
	r.told("pl", "You are a judge")
	r.refuses("retl", at+"/send", nil, "not open to you")
	r.refuses("pc", at+"/invite", nil, "once both have approved")
	r.saves("pc", at+"/send", nil)
	r.told("retl", "Exhibition to approve")
	r.told("cd", "Exhibition to approve")
	r.waits("retl", "Approve the exhibition")
	r.waits("cd", "Approve the exhibition")
	r.shows("rvp", at, "Waiting for approval", "One adult for ten children", "5,000,000")
	r.refuses("rvp", at+"/approve", nil, "not open to you")
	r.refuses("ia", at+"/approve", nil, "not open to you")
	r.refuses("pc", at+"/approve", nil, "not open to you")
	r.refuses("pc", at+"/change", nil, "waits for approval")

	rainScore, wellScore := r.enters(rain, at), ""
	r.refuses("pc", rain+"/submit", nil, "already")
	r.refuses("ia", rainScore, marked("7"), "has to approve the judges")
	r.approvedBy(at, "retl")
	r.told("pc", "Exhibition approved")
	r.told("cd", "Exhibition approved")
	r.refuses("retl", at+"/approve", nil, "does not wait")
	r.approvedBy(at, "cd")
	r.shows("pc", "/edtech/partners?tab=events", "Innovation Day", "Approved")

	r.saves("pc", at+"/invite", f("which", r.mine[3]))
	r.told("cceo", "Your schools are invited to an exhibition")
	r.saves("pc", at+"/register", f("which", ""))
	r.counts("invited and registered", "2 1", `SELECT count(*) || ' ' || count(registered_at) FROM edtech.exhibition_school`)

	// A photo of a child needs the signed consent.
	child := f("event", strings.TrimPrefix(at, "/edtech/events/"), "problem", "Wells dry up", "does", "It warns early", "photo", r.attach("pc", "photo.pdf"), "child", "yes")
	r.refuses("pc", well+"/submit", child, "Attach the signed consent")
	r.refuses("pc", well+"/submit", with(child, "consent", r.attach("pc", "consent.pdf")), "parent or guardian")
	r.refuses("pc", well+"/submit", with(child, "child", ""), "whether the photo shows a child")
	wellScore = r.enters(well, at, "photo", r.attach("pc", "photo.pdf"), "child", "yes", "consent", r.attach("pc", "consent.pdf"), "guardian", "on")
	seedScore := r.enters(seed, at)
	r.stageIs(seed, "submitted")
	entry := strings.TrimSuffix(strings.TrimPrefix(wellScore, "/edtech/entries/"), "/score")
	for who, want := range map[string][2]int{"pc": {200, 200}, "retl": {200, 200}, "ia": {200, 403}, "cceo": {200, 403}, "pl": {200, 403}, "partner": {403, 403}} {
		for i, kind := range []string{"picture", "permission"} {
			if code, _ := r.download(who, "/edtech/files/"+kind+"/"+entry); (code == 200) != (want[i] == 200) {
				t.Errorf("%s opens the %s: %d", who, kind, code)
			}
		}
	}

	// Marks. A judge who mentored at the school does not mark it.
	r.waits("ia", "Mark the students' projects", "3 projects")
	r.waits("pl", "Mark the students' projects", "2 projects")
	r.refuses("pl", wellScore, nil, "does not mark this project")
	grace, john := r.judge(at, "Grace Akello"), r.judge(at, "John Okot")
	r.refuses("pc", rainScore+"?judge="+grace, nil, "Mentored a project there")
	r.refuses("ia", rainScore+"?judge="+john, nil, "not open to you")
	r.refuses("pc", rainScore+"?judge="+r.judge(at, ia), nil, "not open to you")
	r.refuses("cd", rainScore, nil, "not open to you")
	r.refuses("ia", rainScore, with(marked("7"), "m_use", ""), "Give a mark")
	r.refuses("ia", rainScore, with(marked("7"), "m_use", "11"), "from 0 to 10")
	r.refuses("ia", rainScore, with(marked("7"), "linked", ""), "Fill this in")
	r.saves("ia", rainScore, marked("7", "m_creativity", "10", "note", "Well made"))
	r.counts("the weights", "76.00", `SELECT total::text FROM edtech.score`)
	r.stageIs(rain, "submitted")
	r.refuses("pc", rainScore+"?judge="+john, marked("8"), "Attach the sheet")
	r.saves("pc", rainScore+"?judge="+john, marked("8", "sheet", r.attach("pc", "sheet.pdf")))
	r.stageIs(rain, "judged")
	r.shows("pc", rain, "78.00", "John Okot", "Well made")
	r.lacks("cceo", rain, "78.00", "Well made")
	r.shows("cceo", rain, "Not announced")
	r.lacks("cd", at, "78.00")
	r.refuses("pc", at+"/results", nil, "Still to mark")
	for score, n := range map[string]string{wellScore: "9", seedScore: "5"} {
		r.saves("ia", score, marked(n))
		r.saves("pc", score+"?judge="+john, marked(n, "sheet", r.attach("pc", "sheet.pdf")))
	}
	r.waits("pc", "Send the competition's results")
	r.shows("pl", at, "Projects for you to mark", "Not for you: mentored a project there")
	r.lacks("pl", at, "Cost", "One adult for ten children", "78.00")

	// The results are the EdTech Lead's to confirm before anybody is told.
	r.refuses("retl", at+"/results", nil, "not open to you")
	r.saves("pc", at+"/results", nil)
	r.told("retl", "Competition results to confirm")
	r.waits("retl", "Confirm the competition's results")
	r.refuses("ia", rainScore, marked("1"), "results are with the Regional EdTech Lead")
	r.refuses("cd", at+"/results/confirm", nil, "not open to you")
	r.saves("retl", at+"/results/return", f("note", "Ask John about the seed robot"))
	r.told("pc", "Competition results returned")
	r.saves("ia", seedScore, marked("6"))
	r.saves("pc", at+"/results", nil)
	r.lacks("cceo", seed, "55.00")
	r.saves("retl", at+"/results/confirm", nil)
	r.told("cceo", "Competition results for your schools")
	r.stageIs(rain, "qualified")
	r.stageIs(well, "qualified")
	r.stageIs(seed, "judged")
	r.shows("cceo", well, "90.00", "Qualified")
	r.shows("cd", at, "90.00", "Did not qualify")
	r.refuses("pc", at+"/judge", nil, "judging is over")

	// The day, the awards, the pledges and the costs.
	r.refuses("pc", at+"/held", nil, "after that")
	r.exec(`UPDATE edtech.event SET held_on = current_date - 1`)
	r.waits("pc", "Say how the exhibition went")
	if got := r.counted("EDTECH_CONFERENCE"); got != 0 {
		t.Errorf("counted before it was held: %d", got)
	}
	entries := func(score string) string {
		return strings.TrimSuffix(strings.TrimPrefix(score, "/edtech/entries/"), "/score")
	}
	went := f("came", r.mine[1]+","+r.mine[3], "shown", entries(wellScore)+","+entries(rainScore), "teachers", "50", "parents", "30", "businesses", "8", "outcome", "Six schools asked for a trainer")
	r.refuses("retl", at+"/held", went, "not open to you")
	r.refuses("pc", at+"/held", went, "not among the schools that came")
	went["shown"] = entries(wellScore)
	r.refuses("pc", at+"/close", nil, "Say first how")
	r.saves("pc", at+"/held", went)
	r.stageIs(well, "exhibited")
	r.stageIs(rain, "judged")
	if got := r.counted("EDTECH_CONFERENCE"); got != 1 {
		t.Errorf("the priority counts %d conferences", got)
	}
	r.counts("learners are the enrollment", "true", `SELECT bool_and(g.learners = s.enrollment)::text FROM edtech.exhibition_school g JOIN school s ON s.id = g.school_id WHERE g.present`)
	r.saves("pc", at+"/award", f("project", entries(wellScore), "title", "First prize", "gift", "A laptop", "giver", "A bank"))
	r.saves("pc", at+"/pledge", f("giver", "A bank", "gift", "Tablets", "promised", "5000000", "currency", "UGX", "due", r.day(30)))
	r.saves("pc", at+"/document", f("what", "Programme of the day", "file", r.attach("pc", "day.pdf")))
	r.waits("pc", "Close the exhibition with its costs")
	r.refuses("cd", at+"/close", nil, "not open to you")
	r.refuses("pc", at+"/close", f("c_venue", "3000000"), "Fill this in")
	r.refuses("pc", at+"/close", f("c_venue", "3000000", "c_transport", "2500000"), "Say why")
	r.saves("pc", at+"/close", f("c_venue", "3000000", "c_transport", "2500000", "why", "Fuel cost more"))
	r.told("cd", "Exhibition closed")
	r.refuses("pc", at+"/close", nil, "was closed on")
	r.shows("rvp", at, "Cost against budget", "5,500,000", "500,000 over", "Fuel cost more", "First prize", "Schools present", "Programme of the day", "Pledges received")
	r.shows("retl", at, "Tablets")
	r.saves("pc", well+"/support", f("support", "The bank pays for ten more"))
	r.stageIs(well, "supported")
	r.refuses("pc", seed+"/support", nil, "Only a project that qualified")
	r.saves("pc", seed+"/stop", f("why", "The students left"))
	r.refuses("pc", seed+"/change", nil, "was stopped")
	r.saves("pc", well+"/photo-off", f("why", "The guardian asked"))
	r.lacks("pc", well, "Open the photo", "Open the signed consent")
	if code, _ := r.download("pc", "/edtech/files/permission/"+entry); code == 200 {
		t.Error("the consent of a photo taken down still opens")
	}
}

// After a return only who returned it looks again, unless what was changed is
// for the other to decide.
func TestAReturnedExhibitionGoesBackToWhoDecidesOnTheChange(t *testing.T) {
	r := startAllPartnerWork(t)
	r.joined("eic", r.mine[:2]...)
	at := r.exhibits([]string{"ia", "John Okot"})
	id := strings.TrimPrefix(at, "/edtech/events/")
	is := func(when, want string) {
		t.Helper()
		r.counts(when, want, `SELECT lead || ' ' || director FROM edtech.exhibition WHERE event_id::text = $1`, id)
	}
	r.saves("pc", at+"/send", nil)
	r.approvedBy(at, "cd")
	r.saves("retl", at+"/return", f("version", r.valueOf("retl", at+"/return", "version"), "note", "Say more about the theme"))
	r.told("cd", "Exhibition returned")
	r.waits("pc", "Correct the exhibition's plan")
	is("returned", "returned approved")

	r.saves("pc", at+"/change", plan(r, "theme", "Clean water"))
	is("a new theme", "returned approved")
	r.refuses("pc", at+"/send", nil, "Fill this in")
	r.saves("pc", at+"/send", f("note", "The theme"))
	is("sent again", "waiting approved")
	r.refuses("cd", at+"/approve", nil, "does not wait")
	r.approvedBy(at, "retl")
	is("both", "approved approved")

	for _, x := range []struct{ what, want string }{{"venue", "approved changed"}, {"places", "changed approved"}, {"purpose", "changed changed"}, {"c_meals", "changed changed"}, {"parents", "approved approved"}} {
		r.exec(`UPDATE edtech.exhibition SET lead = 'approved', director = 'approved'`)
		value := map[string]string{"venue": "Mukono", "places": "3", "purpose": "Another", "c_meals": "500000", "parents": "41"}[x.what]
		// Each change starts from the plan as it was.
		r.saves("pc", at+"/change", plan(r, "theme", "Clean water"))
		r.exec(`UPDATE edtech.exhibition SET lead = 'approved', director = 'approved'`)
		r.saves("pc", at+"/change", plan(r, "theme", "Clean water", x.what, value))
		is("a change of "+x.what, x.want)
	}
	r.saves("pc", at+"/change", plan(r, "theme", "Clean water", "on", r.day(25)))
	r.exec(`UPDATE edtech.exhibition SET lead = 'approved', director = 'approved'`)
	r.saves("pc", at+"/judge", f("judge", r.ids["pl"]))
	is("a new judge", "changed approved")
	r.saves("pc", "/edtech/judges/"+r.judge(at, "John Okot")+"/remove", f("why", "He is away"))
	r.saves("pc", at+"/change", plan(r, "theme", "Clean water", "on", r.day(26)))
	is("and a new day", "changed changed")
	r.waits("pc", "Send the exhibition for approval again")

	// An approval of a plan that was changed meanwhile is not taken.
	r.saves("pc", at+"/send", f("note", "Judges and day"))
	old := r.valueOf("cd", at+"/approve", "version")
	r.saves("retl", at+"/return", f("version", r.valueOf("retl", at+"/return", "version"), "note", "Two more judges"))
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

// Links, ties, a project taken back, and an exhibition cancelled.
func TestACompetitionIsFairAndCanBeCancelled(t *testing.T) {
	r := startAllPartnerWork(t)
	r.joined("eic", r.mine[:3]...)
	at := r.exhibits([]string{"ia", "cceo", "John Okot", "Mary Auma"}, "places", "1")
	r.saves("pc", at+"/send", nil)
	r.approvedBy(at, "retl", "cd")
	first, second := r.innovates(r.mine[0], "First"), r.innovates(r.mine[1], "Second")
	coding := r.innovates(r.mine[2], "Third", "category", "business")
	r.refuses("pc", coding+"/submit", f("event", strings.TrimPrefix(at, "/edtech/events/"), "problem", "x", "does", "y"), "does not take this category")
	a, b := r.enters(first, at), r.enters(second, at)
	r.refuses("pc", first+"/change", nil, "Take it back")
	r.refuses("cceo", a, nil, "in their care")
	john, mary := "?judge="+r.judge(at, "John Okot"), "?judge="+r.judge(at, "Mary Auma")
	for _, s := range []string{a, b} {
		r.saves("ia", s, marked("7"))
		r.saves("pc", s+john, marked("8", "sheet", r.attach("pc", "sheet.pdf")))
	}
	r.refuses("pc", at+"/results", nil, "have the same score for the last")
	r.saves("pc", a+mary, marked("9", "sheet", r.attach("pc", "sheet.pdf")))

	// A link said late makes the marks void.
	r.saves("ia", a, f("linked", "yes", "what", "A cousin teaches there"))
	r.told("pc", "A judge has a link to a school")
	r.refuses("ia", a, marked("9"), "Declared a link")
	r.shows("pc", first, "85.00")
	r.saves("pc", "/edtech/judges/"+r.judge(at, "Mary Auma")+"/link", f("school", r.mine[0], "what", "Her sister is the head teacher"))
	r.stageIs(first, "submitted")
	r.refuses("pc", at+"/results", nil, "Still to mark: First")
	r.refuses("cceo", "/edtech/judges/"+r.judge(at, "Mary Auma")+"/link", nil, "not open to you")

	r.saves("pc", second+"/take-back", f("why", "They rebuild it"))
	r.stageIs(second, "building")
	r.counts("marks that count", "1", `SELECT count(*)::text FROM edtech.score WHERE void_at IS NULL`)
	again := r.enters(second, at)
	r.counts("an entry sent again has no marks", "0", `SELECT count(*)::text FROM edtech.score k JOIN edtech.entry n ON n.id = k.entry_id WHERE k.void_at IS NULL AND n.innovation_id::text = $1`, strings.TrimPrefix(second, "/edtech/innovations/"))
	r.saves("ia", again, marked("6"))
	r.refuses("pc", at+"/change", plan(r, "places", "1", "categories", "robotics"), "was submitted in a category")

	// Two judges save at once.
	var wait sync.WaitGroup
	for _, x := range []string{john, mary} {
		sheet := r.attach("pc", "sheet.pdf")
		wait.Go(func() { r.send("pc", again+x, marked("6", "sheet", sheet)) })
	}
	wait.Wait()
	r.counts("marks saved together", "3", `SELECT count(*)::text FROM edtech.score k JOIN edtech.entry n ON n.id = k.entry_id WHERE k.void_at IS NULL AND n.innovation_id::text = $1`, strings.TrimPrefix(second, "/edtech/innovations/"))
	r.stageIs(second, "judged")

	r.refuses("retl", at+"/cancel", nil, "not open to you")
	r.saves("pc", at+"/cancel", f("outcome", "The hall flooded"))
	r.told("retl", "Exhibition cancelled")
	r.stageIs(first, "building")
	r.stageIs(second, "building")
	r.shows("cd", at, "Cancelled", "The hall flooded")
	r.refuses("pc", at+"/send", nil, "is cancelled")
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
	for _, form := range []string{"/edtech/events/exhibition", "/edtech/schools/" + r.mine[0] + "/project"} {
		if got := r.drawer("pc", form); !strings.Contains(got, "Health") {
			t.Errorf("%s does not offer the category", form)
		}
	}
	r.shows("admin", "/edtech/settings", "Health")
	r.saves("admin", "/edtech/settings/categories/"+code+"/end", nil)
	if got := r.drawer("pc", "/edtech/events/exhibition"); strings.Contains(got, "Health") {
		t.Error("a category taken off is still offered")
	}
	r.shows("pc", project, "Health")
}
