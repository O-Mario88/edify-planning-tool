//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/edtech"
)

const clearEdTech = `DO $$ DECLARE t text; made varchar[]; BEGIN
 made := ARRAY(SELECT assignment_id FROM edtech.task);
 SELECT string_agg(format('%I.%I', schemaname, tablename), ', ') INTO t FROM pg_tables WHERE schemaname = 'edtech' AND tablename NOT LIKE '%migration%' AND tablename NOT LIKE '%version%';
 EXECUTE 'TRUNCATE ' || t || ' CASCADE';
 DELETE FROM hr_extra_assignment WHERE id = ANY(made);
 DELETE FROM impact_edtech_check;
 DELETE FROM impact_edtech_deployment;
 DELETE FROM hr_employee_skill WHERE skill_id IN (SELECT id FROM hr_skill WHERE name LIKE '%EdTech%');
END $$`

type technology struct {
	*regionalRun
	uganda, core, client, fy string
	today                    time.Time
}

// startTechnology is a region with its eight people, and Uganda's Project
// Coordinator, Impact Assessment and a Program Lead.
func startTechnology(t *testing.T) *technology {
	r := &technology{regionalRun: startRegion(t)}
	r.exec(clearEdTech)
	t.Cleanup(func() { r.exec(clearEdTech) })
	for who, email := range map[string]string{"pc": "coordinator@edify.org", "ia": "ia@edify.org", "pl": "pl1@edify.org"} {
		borrowAccount(t, email)
		r.ids[who] = r.text(`SELECT id FROM "user" WHERE email = $1`, email)
		r.tokens[who] = token(t, r.ids[who], r.text(`SELECT active_role FROM "user" WHERE email = $1`, email), time.Hour)
	}
	now := time.Now().In(mustNairobi(t))
	r.today = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	r.fy = now.AddDate(0, 3, 0).Format("2006")
	r.uganda = r.text(`SELECT id::text FROM country_registry.country WHERE code = 'UG'`)
	r.core = r.text(`SELECT id FROM school WHERE school_type = 'core' AND deleted_at IS NULL AND closed_at IS NULL ORDER BY id LIMIT 1`)
	r.client = r.text(`SELECT id FROM school WHERE school_type = 'client' AND deleted_at IS NULL AND closed_at IS NULL ORDER BY id LIMIT 1`)
	return r
}

// assigned puts schools forward for EdTech, as the CCEO's form does.
func (r *technology) assigned(schools ...string) {
	r.t.Helper()
	r.exec(`INSERT INTO edtech.program (project_id, code, country_id, set_by, set_at) SELECT id, 'eft', $1::uuid, $2, now() FROM project ORDER BY code LIKE '%EDTECH%' DESC, id LIMIT 1 ON CONFLICT DO NOTHING`, r.uganda, r.ids["pc"])
	for _, school := range schools {
		r.exec(`INSERT INTO edtech.request (project_id, school_id, fy, reason, added_by, added_at) SELECT project_id, $1, $2, 'asked', $3, now() FROM edtech.program LIMIT 1`, school, r.fy, r.ids["cceo"])
	}
}

func (r *technology) day(n int) string { return r.today.AddDate(0, 0, n).Format(time.DateOnly) }

func f(pairs ...string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i]] = pairs[i+1]
	}
	return out
}

// attach stages a small PDF as the person's own file.
func (r *technology) attach(who, name string) string { return r.stage(who, name, "document") }

// stage sends a file ahead of the form that keeps it.
func (r *technology) stage(who, name, purpose string) string {
	r.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="` + name + `"`}, "Content-Type": {"application/pdf"}})
	_, _ = part.Write([]byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[]/Count 0>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"))
	_ = form.Close()
	req, _ := http.NewRequestWithContext(r.ctx, http.MethodPost, baseURL+"/api/v1/files/stage?for="+purpose, &body)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	var kept struct {
		ID string `json:"id"`
	}
	if res.StatusCode != http.StatusOK || json.Unmarshal(raw, &kept) != nil || kept.ID == "" {
		r.t.Fatalf("staging %s: %d %s", name, res.StatusCode, raw)
	}
	return kept.ID
}

func (r *regionalRun) download(who, target string) (int, string) {
	r.t.Helper()
	at, more, _ := strings.Cut(target, "?")
	q, _ := url.ParseQuery(more)
	q.Set("target", at)
	req, _ := http.NewRequestWithContext(r.ctx, http.MethodGet, baseURL+"/api/v1/quick-export?"+q.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+r.tokens[who])
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func (r *technology) told(who, title string) {
	r.t.Helper()
	if n := r.text(`SELECT count(*)::text FROM notification WHERE recipient_id = $1 AND title = $2 AND created_at > now() - interval '5 minutes'`, r.ids[who], title); n == "0" {
		r.t.Errorf("%s was not told %q", who, title)
	}
}

func (r *technology) lacks(who, path string, words ...string) {
	r.t.Helper()
	got := r.page(who, path)
	for _, w := range words {
		if strings.Contains(got, w) {
			r.t.Errorf("%s %s shows %q", who, path, w)
		}
	}
}

var planWords = f("situation", "Few schools have power", "objectives", "More core schools using technology", "approach", "Train, then observe", "risks", "Late delivery")

// planned writes Uganda's plan and leaves it approved when all is true.
func (r *technology) planned(all bool) string {
	r.t.Helper()
	r.saves("pc", "/edtech/plans/new", planWords)
	plan := r.text(`SELECT id::text FROM edtech.document WHERE kind = 'plan' ORDER BY version DESC LIMIT 1`)
	at := "/edtech/documents/" + plan
	r.saves("pc", at+"/lines/new", f("priority", "EDTECH_PIPELINE", "work", "assess", "what", "Assess every core school", "quarter", "1", "school_type", "core", "schools", "40", "target", "40", "budget", "0", "currency", "UGX"))
	if all {
		r.saves("pc", at+"/submit", nil)
		r.saves("retl", at+"/approve", nil)
		r.saves("rvp", at+"/approve", nil)
	}
	return plan
}

// The Project Coordinator plans, the Regional EdTech Lead approves, and only
// then does the plan reach the Regional Vice President.
func TestAnEdTechPlanGoesFromTheCoordinatorToTheLeadToTheVicePresident(t *testing.T) {
	r := startTechnology(t)
	for _, who := range []string{"retl", "cd", "ia", "pl", "cceo", "rvp", "bto", "admin"} {
		r.refuses(who, "/edtech/plans/new", planWords, "not open to you")
	}
	r.saves("pc", "/edtech/plans/new", f("situation", "Few schools have power"))
	plan := r.text(`SELECT id::text FROM edtech.document WHERE kind = 'plan'`)
	at := "/edtech/documents/" + plan
	r.shows("pc", at, "Draft", "Add planned work")
	r.hides("rvp", at)
	r.refuses("pc", at+"/submit", nil, "Write this part first")
	r.saves("pc", at+"/write", planWords)
	r.refuses("pc", at+"/submit", nil, "at least one line")
	assess := f("priority", "EDTECH_PIPELINE", "work", "assess", "what", "Assess every core school", "quarter", "1", "school_type", "core", "schools", "40", "target", "40", "budget", "0", "currency", "UGX")
	r.saves("pc", at+"/lines/new", assess)
	r.refuses("pc", at+"/lines/new", assess, "already plans these results")
	r.saves("pc", at+"/lines/new", f("priority", "EDTECH_CONFERENCE", "work", "other", "what", "Prepare the conference", "quarter", "2", "schools", "5", "currency", "UGX", "budget", "2000000"))
	for _, who := range []string{"retl", "rvp", "cd"} {
		r.refuses(who, at+"/lines/new", assess, "not open to you")
		r.refuses(who, at+"/submit", nil, "not open to you")
	}
	r.saves("pc", at+"/submit", nil)
	r.told("retl", "EdTech plan to approve")
	r.refuses("pc", at+"/lines/new", assess, "can no longer be changed")
	r.refuses("pc", at+"/approve", nil, "does not wait for your answer")
	// The Vice President does not have it before the Lead has approved it.
	r.refuses("rvp", at+"/approve", nil, "")
	r.shows("retl", "/edtech/workspace", "Answer the plan")
	r.shows("retl", "/todos", "Answer the plan")
	r.lacks("rvp", "/edtech/workspace", "Answer the plan")
	r.saves("retl", at+"/return", f("note", "Say who trains"))
	r.told("pc", "EdTech plan returned")
	r.shows("pc", "/todos", "Correct the plan")
	r.saves("pc", at+"/write", f("situation", "Few schools have power", "objectives", "More core schools using technology", "approach", "The coordinator trains", "risks", "Late delivery"))
	r.saves("pc", at+"/submit", nil)
	r.saves("retl", at+"/approve", f("note", "Good"))
	r.told("rvp", "EdTech plan to approve")
	r.refuses("retl", at+"/approve", nil, "does not wait")
	r.shows("rvp", at, "Approve", "Say who trains")
	r.saves("rvp", at+"/return", f("note", "Show the cost"))
	r.saves("pc", at+"/submit", nil)
	if got := r.text(`SELECT status FROM edtech.document WHERE id::text = $1`, plan); got != "lead" {
		t.Fatalf("a corrected plan went to %q, not to the Lead", got)
	}
	r.saves("retl", at+"/approve", nil)
	r.saves("rvp", at+"/approve", nil)
	r.told("pc", "EdTech plan approved")
	r.shows("cd", "/edtech/strategy?tab=plans", "Approved")
	r.shows("pc", at, "Assess every core school", "Record progress")
	r.refuses("pc", at+"/lines/new", assess, "can no longer be changed")
	other := r.text(`SELECT id::text FROM edtech.plan_line WHERE work = 'other'`)
	r.saves("pc", at+"/lines/"+other+"/progress", f("done", "2", "note", "Venue booked"))
	r.shows("retl", at, "2 of 5")
	counted := r.text(`SELECT id::text FROM edtech.plan_line WHERE work = 'assess'`)
	r.refuses("pc", at+"/lines/"+counted+"/progress", f("done", "2", "note", "x"), "counted from what is confirmed")
	// A change is a new version, through the same two approvals; the
	// approved one stays in force until then.
	r.saves("pc", at+"/revise", f("note", "Add checks"))
	next := r.text(`SELECT id::text FROM edtech.document WHERE kind = 'plan' AND version = 2`)
	if n := r.text(`SELECT count(*)::text FROM edtech.plan_line WHERE document_id::text = $1`, next); n != "2" {
		t.Errorf("the new version starts with %s lines", n)
	}
	r.saves("pc", "/edtech/documents/"+next+"/submit", nil)
	if got := r.text(`SELECT status FROM edtech.document WHERE id::text = $1`, plan); got != "approved" {
		t.Errorf("version 1 is %q while version 2 waits", got)
	}
	r.saves("retl", "/edtech/documents/"+next+"/approve", nil)
	r.saves("rvp", "/edtech/documents/"+next+"/approve", nil)
	if got := r.text(`SELECT status FROM edtech.document WHERE id::text = $1`, plan); got != "replaced" {
		t.Errorf("version 1 is %q after version 2 was approved", got)
	}
}

// A strategy goes from the Lead to the Vice President to the Chief
// Operating Officer; a number is proposed in the country and agreed by
// Impact Assessment.
func TestTheEdTechStrategyAndItsNumbersAreApproved(t *testing.T) {
	r := startTechnology(t)
	words := f("situation", "a", "objectives", "b", "countries", "c", "core", "d", "training", "e", "financing", "f", "risks", "g", "measures", "h")
	r.refuses("pc", "/edtech/strategy/new", words, "not open to you")
	r.saves("retl", "/edtech/strategy/new", words)
	at := "/edtech/documents/" + r.text(`SELECT id::text FROM edtech.document WHERE kind = 'strategy'`)
	r.saves("retl", at+"/submit", nil)
	r.saves("rvp", at+"/approve", nil)
	if got := r.text(`SELECT status FROM edtech.document WHERE kind = 'strategy'`); got != "coo" {
		t.Fatalf("after the Vice President the strategy is %q", got)
	}
	r.refuses("rvp", at+"/approve", nil, "does not wait")
	r.hides("hrd", at)
	r.refuses("retl", "/edtech/settings/approvers/new", f("kind", "coo", "person", r.ids["hrd"], "from", r.day(0)), "not open to you")
	r.saves("admin", "/edtech/settings/approvers/new", f("kind", "coo", "person", r.ids["hrd"], "from", r.day(0)))
	r.refuses("admin", "/edtech/settings/approvers/new", f("kind", "coo", "person", r.ids["hrd"], "from", r.day(0)), "already")
	r.shows("hrd", "/edtech/workspace", "Answer the strategy")
	r.saves("hrd", at+"/approve", nil)
	r.shows("rvp", "/edtech/strategy", "Approved")

	number := f("priority", "EDTECH_INTEGRATION", "school_type", "core", "value", "60", "why", "Two teachers in each core school")
	r.refuses("cceo", "/edtech/targets/new", number, "not open to you")
	r.refuses("cd", "/edtech/targets/new", f("priority", "EDTECH_INTEGRATION", "value", "60", "why", "x"), "Choose which")
	r.saves("cd", "/edtech/targets/new", number)
	r.refuses("cd", "/edtech/targets/new", number, "already waits")
	target := "/edtech/targets/" + r.text(`SELECT id::text FROM edtech.target`)
	r.refuses("cd", target+"/agree", nil, "not open to you")
	r.refuses("retl", target+"/agree", nil, "not open to you")
	r.shows("ia", "/edtech/workspace", "Agree an EdTech number")
	r.saves("ia", target+"/agree", nil)
	r.shows("cd", "/edtech/strategy?tab=priorities", "EdTech Integration", "60")

	r.saves("retl", "/edtech/milestones/new", f("title", "Vendors chosen", "owner", r.ids["pc"], "due", r.day(3), "priority", "EDTECH_ACCESS"))
	r.shows("pc", "/edtech/workspace", "Vendors chosen")
	r.shows("pc", "/todos", "Vendors chosen")
	done := "/edtech/milestones/" + r.text(`SELECT id::text FROM edtech.milestone`) + "/done"
	r.refuses("cceo", done, f("note", "x"), "not open to you")
	r.saves("pc", done, f("note", "List kept"))
	r.lacks("pc", "/edtech/workspace", "Vendors chosen")
}

func ready(mark string, more ...string) map[string]string {
	out := f(more...)
	for _, a := range []string{"leadership", "infrastructure", "devices", "teachers", "access", "content", "classroom", "safe_use", "financing", "maintenance"} {
		out[a] = mark
	}
	return out
}

// Only the Project Coordinator records at a school, only Impact Assessment
// confirms, and only what is confirmed counts.
func TestSchoolTechnologyIsRecordedByTheCoordinatorAndConfirmed(t *testing.T) {
	r := startTechnology(t)
	at := "/edtech/schools/" + r.core
	r.assigned(r.core)
	assessed := ready("2", "on", r.day(-5), "note", "Lab open", "maintainer", "ICT teacher")
	for _, who := range []string{"retl", "cd", "ia", "pl", "cceo", "rvp", "acd"} {
		r.refuses(who, at+"/assess", assessed, "not open to you")
		r.refuses(who, at+"/equip", nil, "not open to you")
	}
	r.saves("pc", at+"/assess", assessed)
	r.refuses("pc", at+"/assess", assessed, "already has an assessment")
	r.shows("pc", at, "Waiting for confirmation")
	first := "/edtech/readiness/" + r.text(`SELECT id::text FROM edtech.readiness`)
	r.refuses("pc", first+"/confirm", nil, "not open to you")
	r.refuses("cd", first+"/confirm", nil, "not open to you")
	r.shows("ia", "/edtech/workspace", "Records to confirm", "Readiness assessment")
	r.saves("ia", first+"/return", f("reason", "Photo is unclear", "note", "Photo is unclear"))
	r.shows("pc", "/todos", "Correct a returned record")
	r.saves("pc", first+"/correct", ready("2", "on", r.day(-5), "note", "Lab open, seen again", "maintainer", "ICT teacher"))
	r.saves("ia", first+"/confirm", nil)
	r.refuses("pc", first+"/correct", assessed, "no longer changed")

	r.saves("pc", at+"/equip", f("asset", "laptop", "quantity", "10", "on", r.day(-5), "funding", "school", "teachers", "2", "reference", "DN-1"))
	deployment := r.text(`SELECT id FROM impact_edtech_deployment`)
	kit := "/edtech/equipment/" + deployment
	check := f("on", r.day(-1), "working", "9", "teachers", "4", "hours", "12.5", "reference", "Log book")
	r.refuses("pc", kit+"/check", check, "once it is confirmed")
	// Returned from the School Evidence page, it is corrected where the coordinator can: on the school's own page.
	r.saves("ia", "/ia/school-evidence/edtech/"+deployment+"/decide", f("decision", "return", "reason", "Which delivery note?"))
	if got := r.text(`SELECT target_route FROM notification WHERE recipient_id = $1 AND title = 'EdTech deployment returned for correction'`, r.ids["pc"]); got != at {
		t.Errorf("the coordinator was sent to %q to correct returned equipment", got)
	}
	r.shows("pc", at, "Which delivery note?")
	r.saves("pc", kit+"/correct", f("asset", "laptop", "quantity", "10", "on", r.day(-5), "funding", "school", "teachers", "2", "reference", "DN-1 of 5"))
	r.saves("ia", kit+"/confirm", nil)
	r.refuses("pc", kit+"/check", f("on", r.day(-10), "working", "9", "teachers", "4", "hours", "10"), "A check comes after")
	r.refuses("pc", kit+"/check", f("on", r.day(-1), "working", "11", "teachers", "4", "hours", "10"), "")
	r.saves("pc", kit+"/check", check)
	r.saves("ia", "/edtech/checks/"+r.text(`SELECT id FROM impact_edtech_check`)+"/confirm", nil)
	// Learners are the school's enrollment; no form asks for them.
	for _, form := range []string{at + "/equip", kit + "/check", at + "/need"} {
		answer, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: form}, r.tokens["pc"]))
		if err != nil || answer.Msg.GetRefusal() != "" || strings.Contains(protojson.Format(answer.Msg), "Learners") {
			t.Errorf("%s does not open, or asks for learners: %v", form, err)
		}
	}
	if got := r.text(`SELECT (d.learners_with_access = s.enrollment AND k.learners_using = s.enrollment AND s.enrollment > 0)::text FROM impact_edtech_check k JOIN impact_edtech_deployment d ON d.id = k.deployment_id JOIN school s ON s.id = d.school_id`); got != "true" {
		t.Error("the learners on file are not the enrollment")
	}
	r.refuses("pc", at+"/observe", f("on", r.day(-1), "round", "1", "observed", "3", "applying", "2", "lesson", "P5 English"), "no EdTech training")

	r.shows("retl", at, "10", "Confirmed")
	profile, err := profileClient().GetSchoolProfile(r.ctx, authed(&screensv1.GetSchoolProfileRequest{SchoolId: r.core, Tab: "edtech"}, r.tokens["cd"]))
	if err != nil || !strings.Contains(protojson.Format(profile.Msg), "Working at the last report") {
		t.Errorf("the school's profile does not say where its technology stands: %v", err)
	}
	r.shows("retl", "/edtech/oversight?tab=core", "1 of ", "Needs next")
	r.shows("cd", "/edtech/strategy?tab=priorities", "EdTech access")
	if got := r.page("retl", "/edtech/oversight?tab=countries"); strings.HasPrefix(got, "refused") {
		t.Error(got)
	}

	// Anyone who visits the school reports a fault; the coordinator follows it.
	r.saves("pl", at+"/fault", f("equipment", deployment, "what", "Two screens are broken", "units", "2"))
	fault := "/edtech/faults/" + r.text(`SELECT id::text FROM edtech.fault`)
	r.told("pc", "Equipment fault")
	r.refuses("pl", fault+"/fixed", f("on", r.day(0), "note", "x"), "not open to you")
	r.saves("pc", fault+"/fixed", f("on", r.day(0), "note", "Screens replaced"))
	r.saves("pc", fault+"/reopen", f("note", "One failed again"))
	r.saves("pc", fault+"/fixed", f("on", r.day(0), "note", "Replaced again"))
	r.saves("pc", fault+"/close", f("works", "true"))
}

// The platform notices what a school needs next, and the coordinator plans
// it, passes it on or says why not.
func TestWhatASchoolNeedsNextIsSuggestedAndAnswered(t *testing.T) {
	r := startTechnology(t)
	for i, s := range []string{r.core, r.client} {
		r.saves("pc", "/edtech/schools/"+s+"/equip", f("asset", "tablet", "quantity", "20", "on", r.day(-40-i), "funding", "school", "reference", "DN"))
		r.saves("ia", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment WHERE school_id = $1`, s)+"/confirm", nil)
	}
	r.shows("pc", "/edtech/workspace", "Suggested next steps", "Plan EdTech Foundations training")
	r.lacks("cceo", "/todos", "Plan EdTech")
	keys := regexp.MustCompile(`/edtech/suggestions/(untrained:[^/"]+)/plan`).FindAllStringSubmatch(r.page("pc", "/edtech/workspace"), -1)
	if len(keys) < 2 {
		t.Fatalf("%d suggestions", len(keys))
	}
	r.refuses("retl", "/edtech/suggestions/"+keys[0][1]+"/plan", f("on", r.day(10), "reason", "Training"), "")
	r.saves("pc", "/edtech/suggestions/"+keys[0][1]+"/plan", f("on", r.day(10), "reason", "Foundations training"))
	r.refuses("pc", "/edtech/suggestions/"+keys[0][1]+"/plan", f("on", r.day(10), "reason", "Again"), "dealt with already")
	r.saves("pc", "/edtech/suggestions/"+keys[1][1]+"/pass", f("person", r.ids["pl"], "reason", "Ask the school for a day", "on", r.day(5)))
	r.told("pl", "EdTech task")
	r.told("cd", "EdTech task for a Program Lead")
	r.shows("pl", "/extra-work", "Ask the school")
	r.shows("pc", "/edtech/reviews?tab=tasks", "Assigned")
	r.lacks("pc", "/edtech/workspace", keys[0][1], keys[1][1])
	// Trained, and the devices are hardly used: more training on using them in lessons, until a check finds them in use.
	r.taughtAt(r.core, "EDTECH_FOUNDATIONS", r.day(-35), "completed")
	checks := func(day int, hours string) {
		r.saves("pc", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment WHERE school_id = $1`, r.core)+"/check", f("on", r.day(day), "working", "19", "teachers", "2", "hours", hours))
		r.saves("ia", "/edtech/checks/"+r.text(`SELECT id FROM impact_edtech_check ORDER BY created_at DESC LIMIT 1`)+"/confirm", nil)
	}
	checks(-1, "1")
	r.shows("pc", "/edtech/workspace", "Plan EdTech Integration training", "less than 2 hours a week")
	checks(-1, "6")
	r.lacks("pc", "/edtech/workspace", "Plan EdTech Integration training")
	r.refuses("pc", "/edtech/settings/rules/untrained", f("on", "no", "amount", "30"), "not open to you")
	r.saves("admin", "/edtech/settings/rules/untrained", f("on", "no", "amount", "30"))
	r.shows("admin", "/edtech/settings", "Off")
}

// A vendor's solution reaches schools once the Country Director approves it;
// a purchase counts once Impact Assessment confirms what arrived.
func TestAnEdTechPurchaseRunsFromNeedToConfirmedDelivery(t *testing.T) {
	r := startTechnology(t)
	r.refuses("pc", "/edtech/vendors/new", f("name", "Bright", "about", "x", "contact", "y", "active", "yes", "countries", r.uganda), "not open to you")
	r.saves("retl", "/edtech/vendors/new", f("name", "Bright Classrooms", "about", "Tablets with lessons", "contact", "Sales desk", "active", "yes", "countries", r.uganda))
	vendor := r.text(`SELECT id::text FROM edtech.vendor`)
	r.saves("retl", "/edtech/vendors/"+vendor+"/solutions/new", f("name", "Tablet set", "kind", "devices", "about", "20 tablets", "price", "9000000", "currency", "UGX", "priced_on", r.day(-10), "warranty", "12", "active", "yes"))
	solution := r.text(`SELECT id::text FROM edtech.solution`)
	r.saves("pc", "/edtech/schools/"+r.core+"/need", f("need", "Reading practice"))
	purchase := "/edtech/purchases/" + r.text(`SELECT id::text FROM edtech.purchase`)
	choice := f("solution", solution, "units", "20", "price", "9000000", "currency", "UGX")
	r.refuses("pc", purchase+"/choose", choice, "approved no solution")
	r.saves("retl", "/edtech/solutions/"+solution+"/offer", f("countries", r.uganda, "note", "Works without internet"))
	r.shows("cd", "/edtech/workspace", "Decide on an EdTech solution")
	answer := "/edtech/solutions/" + solution + "/countries/" + r.uganda
	r.refuses("retl", answer+"/approve", f("conflict", "no"), "")
	r.refuses("cd", answer+"/approve", f("conflict", "yes"), "Say what the interest is")
	r.saves("cd", answer+"/approve", f("conflict", "no"))
	r.saves("retl", "/edtech/vendors/"+vendor+"/agreements/new", f("title", "Supply", "countries", r.uganda, "from", r.day(-30), "to", r.day(45), "delivery", "14", "repair", "7", "terms", "Pay on delivery", "conflict", "no", "file", r.attach("retl", "supply.pdf")))
	agreement := r.text(`SELECT id::text FROM edtech.agreement`)
	r.shows("pc", "/edtech/partners?tab=agreements", "Supply")
	r.saves("pc", purchase+"/choose", choice)
	r.refuses("pc", purchase+"/order", f("on", r.day(-6), "expected", r.day(1)), "not the next step")
	r.refuses("pc", purchase+"/fund", f("own", "4000000"), "Correct them")
	r.refuses("pc", purchase+"/fund", f("own", "4000000", "instalments", "5000000"), "Say from whom")
	r.saves("pc", purchase+"/fund", f("own", "4000000", "instalments", "5000000", "instalments_from", "Bright Classrooms"))
	r.saves("pc", purchase+"/order", f("on", r.day(-6), "expected", r.day(-1)))
	delivered := f("asset", "tablet", "quantity", "20", "on", r.day(-2), "funding", "school", "reference", "DN-9", "delivered_on", r.day(-2))
	r.saves("pc", purchase+"/deliver", delivered)
	r.refuses("pc", purchase+"/rate", nil, "confirmed the delivery")
	r.saves("ia", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment`)+"/confirm", nil)
	r.shows("retl", purchase, "UGX", "Bright Classrooms")
	r.saves("pc", purchase+"/rate", f("quality", "5", "repairs", "4", "delivery", "5", "price", "4", "satisfaction", "5", "agreement", "5", "note", "Good"))
	r.refuses("pc", purchase+"/rate", f("quality", "5", "repairs", "4", "delivery", "5", "price", "4", "satisfaction", "5", "agreement", "5", "note", "Good"), "rated already")
	r.shows("bto", "/edtech/partners?tab=financing", "UGX")
	r.saves("bto", "/edtech/financing/new", f("country", r.uganda, "way", "vendor_loan", "provider", "Bank", "vendor", vendor, "terms", "Two years", "yearly", "18.5", "currency", "UGX"))
	r.saves("bto", "/edtech/financing/"+r.text(`SELECT id::text FROM edtech.offer`)+"/taken", f("on", r.day(-1)))
	r.hides("cceo", "/edtech/partners")
	r.hides("cceo", "/edtech/vendors/"+vendor)

	if code, body := r.download("retl", "/edtech/files/agreement/"+agreement); code != http.StatusOK || !strings.HasPrefix(body, "%PDF") {
		t.Errorf("the agreement: %d %.80s", code, body)
	}
	if code, _ := r.download("cceo", "/edtech/files/agreement/"+agreement); code == http.StatusOK {
		t.Error("an officer downloaded a vendor's agreement")
	}
	for _, p := range []string{"/edtech/oversight/export?tab=core", "/edtech/oversight/export?tab=countries", "/edtech/partners/export?tab=vendors", "/edtech/partners/export?tab=purchases"} {
		if code, body := r.download("retl", p); code != http.StatusOK || !strings.HasPrefix(body, "PK") {
			t.Errorf("%s: %d %.80s", p, code, body)
		}
		if code, _ := r.download("cceo", p); code == http.StatusOK {
			t.Errorf("an officer downloaded %s", p)
		}
	}

	// An agreement near its end is said once at each of its three days.
	pooled := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Zone: mustNairobi(t)}
	for range 2 {
		if err := edtech.Sweep(r.ctx, pooled); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.text(`SELECT count(*)::text FROM notification WHERE title = 'Agreement ending' AND recipient_id = $1`, r.ids["retl"]); n != "1" {
		t.Errorf("the ending agreement was said %s times", n)
	}
	// Unread, it would be brought up to date instead of said again.
	r.exec(`DELETE FROM notification WHERE title = 'Agreement ending'`)
	r.exec(`UPDATE edtech.agreement SET ends_on = $1::date`, r.day(20))
	if err := edtech.Sweep(r.ctx, pooled); err != nil {
		t.Fatal(err)
	}
	if n := r.text(`SELECT count(*)::text FROM notification WHERE title = 'Agreement ending' AND recipient_id = $1`, r.ids["retl"]); n != "1" {
		t.Errorf("after the 30 days it was said %s times", n)
	}
	r.exec(`DELETE FROM notification WHERE title = 'Agreement ending'`)
}

// Reviews keep the day's figures, stories need consent, and training
// content needs its three reviews.
func TestReviewsStoriesSkillsAndContent(t *testing.T) {
	r := startTechnology(t)
	r.refuses("pl", "/edtech/reviews/new", f("country", r.uganda, "on", r.day(0)), "not open to you")
	r.saves("retl", "/edtech/reviews/new", f("country", r.uganda, "on", r.day(0)))
	r.refuses("pc", "/edtech/reviews/new", f("country", r.uganda, "on", r.day(0)), "already has a review")
	review := "/edtech/reviews/" + r.text(`SELECT id::text FROM edtech.review`)
	r.told("pl", "EdTech review planned")
	for _, who := range []string{"pc", "cd", "pl", "retl", "rvp"} {
		r.shows(who, review, "Core schools furthest from the goal")
	}
	r.saves("retl", review+"/task", f("title", "Visit five schools", "what", "Look at power", "person", r.ids["pc"], "due", r.day(7)))
	r.told("pc", "EdTech task")
	r.refuses("pl", review+"/hold", f("attended", "All", "decisions", "Go"), "not open to you")
	r.saves("cd", review+"/hold", f("attended", "All five", "decisions", "Visit first"))
	r.refuses("cd", review+"/hold", f("attended", "All five", "decisions", "Again"), "closed")
	before := r.page("retl", review)
	r.saves("pc", "/edtech/schools/"+r.core+"/assess", ready("2", "on", r.day(0), "note", "Open"))
	r.saves("ia", "/edtech/readiness/"+r.text(`SELECT id::text FROM edtech.readiness`)+"/confirm", nil)
	if r.page("retl", review) != before {
		t.Error("a closed review's figures changed")
	}

	story := f("title", "Reading at home", "words", "The class reads more", "on", r.day(-1), "child", "yes", "consent_by", "A parent")
	at := "/edtech/schools/" + r.core + "/story"
	r.refuses("pc", at, story, "signed consent")
	story["consent"] = r.attach("pc", "consent.pdf")
	r.refuses("pc", at, story, "guardian")
	story["guardian"], story["consent"], story["photo"] = "true", r.attach("pc", "consent.pdf"), r.attach("pc", "photo.pdf")
	r.saves("pc", at, story)
	id := r.text(`SELECT id::text FROM edtech.story`)
	told := "/edtech/stories/" + id
	r.hides("cceo", told)
	r.refuses("pc", told+"/approve", f("consent", "true"), "does not wait")
	r.refuses("ia", told+"/approve", f("consent", "true"), "does not wait")
	r.saves("pl", told+"/approve", f("consent", "true"))
	r.saves("ia", told+"/return", f("note", "Leave the name out"))
	r.saves("pc", told+"/correct", f("title", "Reading at home", "words", "The class reads more now", "on", r.day(-1), "child", "yes", "consent_by", "A parent", "guardian", "true"))
	r.saves("pl", told+"/approve", f("consent", "true"))
	r.saves("ia", told+"/approve", f("consent", "true"))
	r.saves("retl", told+"/approve", f("consent", "true"))
	r.refuses("retl", told+"/approve", f("consent", "true"), "does not wait")
	r.saves("admin", "/edtech/settings/approvers/new", f("kind", "stories", "person", r.ids["hrd"], "from", r.day(0)))
	r.shows("hrd", "/edtech/reviews?tab=stories", "Reading at home")
	r.saves("hrd", told+"/approve", f("consent", "true"))
	r.shows("rvp", told, "In the library", "The class reads more now")
	if code, _ := r.download("rvp", "/edtech/files/consent/"+id); code == http.StatusOK {
		t.Error("the signed consent opened for someone who does not judge it")
	}
	if code, _ := r.download("retl", "/edtech/files/photo/"+id); code != http.StatusOK {
		t.Errorf("the photo: %d", code)
	}
	r.saves("pc", told+"/withdraw", f("reason", "The parent asked"))
	r.lacks("retl", told, "The class reads more now")
	r.hides("rvp", told)
	if code, _ := r.download("retl", "/edtech/files/photo/"+id); code == http.StatusOK {
		t.Error("a withdrawn story's photo still opens")
	}

	staff := r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["pc"])
	r.refuses("pc", "/edtech/skills/new", f("person", staff, "skill", "readiness", "level", "3", "seen", "x"), "")
	r.refuses("cd", "/edtech/skills/new", f("person", staff, "skill", "readiness", "level", "2", "seen", "Asked for help"), "coaching")
	r.saves("cd", "/edtech/skills/new", f("person", staff, "skill", "readiness", "level", "3", "seen", "Assessed a school alone"))
	r.shows("retl", "/edtech/oversight?tab=training", "Assessing readiness")

	r.saves("retl", "/edtech/content/new", f("title", "Foundations guide", "changes", "First version", "file", r.attach("retl", "guide.pdf")))
	content := "/edtech/content/" + r.text(`SELECT id::text FROM edtech.content`)
	r.refuses("retl", content+"/technical/approve", nil, "not open to you")
	r.shows("otc", "/edtech/content", "Foundations guide", "technical/approve")
	r.shows("otc", "/todos", "Review training content")
	r.hides("otc", "/edtech/oversight")
	r.hides("otc", "/edtech/workspace")
	r.saves("otc", content+"/technical/approve", nil)
	r.saves("pc", content+"/local/approve", nil)
	r.refuses("pc", content+"/mission/approve", nil, "not open to you")
	r.saves("cd", content+"/mission/approve", nil)
	if got := r.text(`SELECT status FROM edtech.content`); got != "approved" {
		t.Errorf("after three reviews the guide is %q", got)
	}

	r.saves("pc", "/edtech/events/new", f("title", "EdTech Day", "kind", "demonstration", "country", r.uganda, "on", r.day(-1), "venue", "Kampala", "expected", "100"))
	event := "/edtech/events/" + r.text(`SELECT id::text FROM edtech.event`)
	r.saves("pc", event+"/held", f("attended", "80", "schools", "30", "outcome", "Six schools asked for tablets"))
	r.saves("pc", event+"/pledge", f("giver", "A company", "gift", "Tablets", "promised", "5000000", "currency", "UGX", "due", r.day(30)))
	r.saves("pc", "/edtech/pledges/"+r.text(`SELECT id::text FROM edtech.pledge`)+"/received", f("received", "2000000", "on", r.day(0)))
	r.shows("cd", "/edtech/strategy?tab=priorities", "EdTech conference")
	r.shows("retl", event, "2,000,000")
}

// The Lead's reports fill themselves in and keep their figures.
func TestEdTechReportsAreFilledInSentAndAccepted(t *testing.T) {
	r := startTechnology(t)
	r.exec(`UPDATE org_structure.appointment SET starts_on = $1::date - 40 WHERE region_id = $2::uuid`, r.day(0), r.region)
	r.shows("retl", "/edtech/reports", "Monthly report", "Weekly report", "Overdue")
	r.hides("pc", "/edtech/reports")
	period := regexp.MustCompile(`period=(monthly(?:/|%2F)[0-9-]+)`).FindStringSubmatch(r.page("retl", "/edtech/reports"))
	if period == nil {
		t.Fatal("no monthly report is offered")
	}
	key := strings.ReplaceAll(period[1], "%2F", "/")
	path := "/edtech/reports/new?region=" + r.region + "&fy=" + r.fy + "&period=" + key
	words := f("achieved", "Assessed schools", "behind", "Training", "next", "Train")
	r.refuses("rvp", path, words, "")
	r.saves("retl", path, words)
	at := "/edtech/documents/" + r.text(`SELECT id::text FROM edtech.document WHERE kind = 'report'`)
	r.saves("retl", at+"/submit", nil)
	if r.text(`SELECT (figures IS NOT NULL)::text FROM edtech.document WHERE kind = 'report'`) != "true" {
		t.Fatal("the report kept no figures")
	}
	r.shows("rvp", at, "Confirmed in the period", "Training programs this year", "Countries", "Technology paid for this year", "Follow-ups in the period")
	r.saves("rvp", at+"/approve", nil)
	r.shows("retl", "/edtech/reports?tab=submitted", "Monthly report")
	r.shows("retl", "/edtech/workspace", "The Regional EdTech Lead's result")
}

// A form that a phone sends twice makes one record.
func TestAnEdTechFormSentTwiceIsSavedOnce(t *testing.T) {
	r := startTechnology(t)
	values := ready("1", "on", r.day(-3), "note", "Seen", "form_key", "zt-form-1")
	r.saves("pc", "/edtech/schools/"+r.client+"/assess", values)
	if a := r.send("pc", "/edtech/schools/"+r.client+"/assess", values); !a.GetSaved() || !strings.Contains(a.GetMessage(), "already") {
		t.Errorf("the second sending answered %v %q %q", a.GetSaved(), a.GetMessage(), a.GetError())
	}
	if n := r.text(`SELECT count(*)::text FROM edtech.readiness`); n != "1" {
		t.Errorf("%s records", n)
	}
}

var technologyLink = regexp.MustCompile(`"(/edtech/[^"]*)"`)

// Every EdTech page a person's menu opens answers, and so does every page
// and form those link to.
func TestEveryEdTechPageOpensForThePeopleItIsFor(t *testing.T) {
	e := startAllPartnerWork(t)
	r := e.technology
	e.joined("eic", e.mine[:2]...)
	e.joined("olp", e.mine[2])
	show := e.exhibits()
	r.saves("pc", show+"/send", nil)
	e.approvedBy(show, "retl")
	e.innovates(e.mine[0], "Rain gauge")
	e.add("cceo", "eft", strings.Join(e.mine[:3], ","))
	e.add("cceo", "eit", e.mine[0])
	r.saves("pc", "/edtech/programs/accept?ids="+e.waiting("eft", e.mine[0]), nil)
	r.saves("pc", "/edtech/programs/return?ids="+e.waiting("eft", e.mine[1]), f("note", "Later"))
	r.saves("pc", limitsPath, f("project", e.project["eft"], "staff", e.staff, "fy", r.fy, "most", "9"))
	r.saves("cceo", "/edtech/programs/limits/ask", f("project", e.project["eft"], "more", "2", "why", "More"))
	r.planned(true)
	r.saves("pc", "/edtech/schools/"+r.core+"/assess", ready("1", "on", r.day(-3), "note", "Seen"))
	r.saves("pc", "/edtech/schools/"+r.core+"/equip", f("asset", "tablet", "quantity", "20", "on", r.day(-40), "funding", "school", "reference", "DN"))
	r.saves("ia", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment`)+"/confirm", nil)
	r.saves("cd", "/edtech/schools/"+r.core+"/fault", f("what", "Broken", "units", "1"))
	r.saves("retl", "/edtech/vendors/new", f("name", "Bright", "about", "Tablets", "contact", "Desk", "active", "yes", "countries", r.uganda))
	r.saves("retl", "/edtech/reviews/new", f("country", r.uganda, "on", r.day(0)))
	r.saves("pc", "/edtech/events/new", f("title", "Day", "kind", "partner", "country", r.uganda, "on", r.day(-1), "venue", "Kampala", "expected", "10"))
	r.saves("pc", "/edtech/schools/"+r.core+"/need", f("need", "Reading"))
	expect := map[string]int{"retl": 7, "pc": 6, "rvp": 6, "cd": 7, "ia": 5, "bto": 2, "admin": 1, "pl": 3, "otc": 1, "cceo": 1}
	for _, who := range []string{"retl", "pc", "rvp", "cd", "ia", "bto", "admin", "pl", "acd", "rpl", "otc", "hrd", "cceo"} {
		menu, err := navigationOf(r.tokens[who])
		if err != nil {
			t.Fatal(err)
		}
		queue, seen := []string{}, map[string]bool{}
		for _, section := range menu.GetSections() {
			for _, item := range section.GetItems() {
				if strings.HasPrefix(item.GetUrl(), "/edtech/") && item.GetIconSvg() == "" {
					t.Errorf("%s has no drawing in the menu", item.GetUrl())
				}
				// An entry of a grouped menu leads to several pages.
				for _, x := range append([]*screensv1.NavItem{item}, item.GetPages()...) {
					if strings.HasPrefix(x.GetUrl(), "/edtech/") && !slices.Contains(queue, x.GetUrl()) {
						queue = append(queue, x.GetUrl())
					}
				}
			}
		}
		if who == "rvp" {
			// Their menu is short: these pages are linked under Programs.
			for _, m := range technologyLink.FindAllStringSubmatch(r.page(who, "/regional/programs"), -1) {
				if !slices.Contains(queue, m[1]) {
					queue = append(queue, m[1])
				}
			}
		}
		if len(queue) < expect[who] || who == "cceo" && len(queue) != 1 {
			t.Errorf("%s has %d EdTech pages in the menu: %v", who, len(queue), queue)
		}
		for _, tabs := range []string{"strategy?tab=plans", "strategy?tab=priorities", "strategy?tab=milestones", "oversight?tab=core", "oversight?tab=schools", "oversight?tab=training", "oversight?tab=quality", "partners?tab=solutions", "partners?tab=agreements", "partners?tab=financing", "partners?tab=purchases", "partners?tab=events", "reviews?tab=tasks", "reviews?tab=stories", "reports?tab=submitted", "programs?tab=eft", "programs?tab=eit", "programs?tab=eic", "programs?tab=olp", "programs?tab=limits"} {
			page, _, _ := strings.Cut(tabs, "?")
			if slices.Contains(queue, "/edtech/"+page) {
				queue = append(queue, "/edtech/"+tabs)
			}
		}
		pages, forms := 0, 0
		for len(queue) > 0 && len(seen) < 160 {
			at := queue[0]
			queue = queue[1:]
			if seen[at] || strings.Contains(at, "/export") || strings.Contains(at, "/files/") {
				continue
			}
			seen[at] = true
			got := r.page(who, at)
			if strings.HasPrefix(got, "refused") || strings.HasPrefix(got, "redirect") {
				if form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: at}, r.tokens[who])); err != nil || form.Msg.GetRefusal() != "" && form.Msg.GetRefusal() != "Tick the schools first." { // The bar under ticked rows sends them.
					t.Errorf("%s: %s is linked but opens neither as a page (%s) nor as a form (%v)", who, at, shorten(got), firstOf(form, err))
				} else {
					forms++
				}
				continue
			}
			pages++
			for _, m := range technologyLink.FindAllStringSubmatch(got, -1) {
				queue = append(queue, strings.ReplaceAll(m[1], `\u0026`, "&"))
			}
		}
		t.Logf("%s: %d pages, %d forms", who, pages, forms)
	}
}

// taughtAt makes one of the seeded activities a verified EdTech training at
// a school, for the test.
func (r *technology) taughtAt(school, course, on, status string) {
	r.t.Helper()
	id := r.text(`SELECT id FROM activity WHERE deleted_at IS NULL AND catalogue_item_id IS DISTINCT FROM (SELECT id FROM activity_catalogue_item WHERE stable_code = $1) AND COALESCE(activity_name_snapshot, '') <> 'zt-taught' ORDER BY id LIMIT 1`, course)
	was := r.text(`SELECT jsonb_build_object('school_id', school_id, 'catalogue_item_id', catalogue_item_id, 'status', status, 'planned_date', planned_date, 'actual_delivery_date', actual_delivery_date, 'fy', fy, 'teachers_attended', teachers_attended, 'activity_name_snapshot', activity_name_snapshot)::text FROM activity WHERE id = $1`, id)
	r.t.Cleanup(func() {
		r.exec(`UPDATE activity a SET school_id = w.school_id, catalogue_item_id = w.catalogue_item_id, status = w.status, planned_date = w.planned_date, actual_delivery_date = w.actual_delivery_date, fy = w.fy, teachers_attended = w.teachers_attended, activity_name_snapshot = w.activity_name_snapshot
 FROM jsonb_populate_record(NULL::activity, $2::jsonb) w WHERE a.id = $1`, id, was)
	})
	r.exec(`UPDATE activity SET school_id = $2, catalogue_item_id = (SELECT id FROM activity_catalogue_item WHERE stable_code = $3), status = $4, planned_date = $5::date, actual_delivery_date = $5::date, fy = $6, teachers_attended = 6, activity_name_snapshot = 'zt-taught' WHERE id = $1`, id, school, course, status, on, r.fy)
}

// A school climbs one step at a time, only on what is confirmed, and a
// training that nobody has verified counts for nothing.
func TestASchoolClimbsOnlyOnConfirmedEdTechWork(t *testing.T) {
	r := startTechnology(t)
	at := "/edtech/schools/" + r.core
	r.assigned(r.core)
	step := func(want string) {
		t.Helper()
		// The figures are kept a minute, or until a save: this one is a save.
		r.saves("admin", "/edtech/settings/rules/country", f("on", "yes", "amount", "80"))
		r.shows("retl", at, want)
	}
	first := r.text(`SELECT GREATEST($1::date - 60, make_date($2::int - 1, 10, 1))::text`, r.day(0), r.fy)
	step("Not started")
	r.saves("pc", at+"/assess", ready("2", "on", first, "note", "Open", "maintainer", "ICT teacher", "maintenance_plan", "Fees"))
	step("Not started")
	r.saves("ia", "/edtech/readiness/"+r.text(`SELECT id::text FROM edtech.readiness`)+"/confirm", nil)
	r.saves("pc", at+"/equip", f("asset", "tablet", "quantity", "10", "on", first, "funding", "school", "reference", "DN"))
	r.saves("ia", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment`)+"/confirm", nil)
	step("Equipped")
	r.taughtAt(r.core, "EDTECH_FOUNDATIONS", first, "completed")
	r.shows("retl", "/edtech/strategy?tab=priorities", "EdTech Foundations")
	r.exec(`UPDATE activity SET status = 'ia_verified' WHERE activity_name_snapshot = 'zt-taught'`)
	step("Trained")
	r.refuses("pc", at+"/observe", f("on", r.day(-1), "round", "1", "observed", "3", "applying", "4", "lesson", "P5 English"), "More teachers are applying")
	r.saves("pc", at+"/observe", f("on", r.day(-1), "round", "1", "observed", "3", "applying", "1", "lesson", "P5 English"))
	r.saves("ia", "/edtech/observations/"+r.text(`SELECT id::text FROM edtech.observation`)+"/confirm", nil)
	r.shows("pc", "/edtech/workspace", "Plan coaching")
	r.saves("pc", "/edtech/equipment/"+r.text(`SELECT id FROM impact_edtech_deployment`)+"/check", f("on", r.day(-1), "working", "9", "teachers", "4", "hours", "10"))
	r.saves("ia", "/edtech/checks/"+r.text(`SELECT id FROM impact_edtech_check`)+"/confirm", nil)
	step("In use")
	r.shows("retl", "/edtech/oversight?tab=core", "1 of ")
	r.shows("rvp", "/edtech/oversight?tab=training", "From training to use", "1 of 3")
	r.shows("retl", "/regional/edtech", "EdTech")

	// A loan paid out with nothing recorded is followed up by Business
	// Transformation.
	clear := func() {
		r.exec(`DELETE FROM bt_mfi_loan WHERE id = 'zt-loan'`)
		r.exec(`DELETE FROM bt_case WHERE id = 'zt-case'`)
		r.exec(`DELETE FROM bt_mfi_organization WHERE id = 'zt-mfi'`)
	}
	clear()
	t.Cleanup(clear)
	r.exec(`INSERT INTO bt_mfi_organization SELECT (jsonb_populate_record(NULL::bt_mfi_organization, to_jsonb(m) || '{"id": "zt-mfi", "name": "Zt Bank", "code": "ZT"}')).* FROM bt_mfi_organization m LIMIT 1`)
	r.exec(`INSERT INTO bt_case (created_at, updated_at, source, environment, id, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id) VALUES (now(), now(), 'test', 'test', 'zt-case', 'active', $1, '', '', '', $2)`, r.fy, r.client)
	r.exec(`INSERT INTO bt_mfi_loan (created_at, updated_at, source, environment, id, external_loan_reference, assigned_officer_reference, currency, repayment_frequency, status, registered_by, purpose_id, school_id, mfi_id, case_id, ia_return_reason, ia_validation_status, impact_status, salesforce_confirmation_note, salesforce_return_note, salesforce_return_reason, salesforce_status, default_reason, disbursement_date, disbursed_amount, approved_amount, requested_amount, disbursement_confirmed_at)
 VALUES (now(), now(), 'test', 'test', 'zt-loan', 'ZT-1', '', 'UGX', 'monthly', 'disbursed', 'test', (SELECT id FROM bt_loan_purpose WHERE code = 'EDTECH_COMPUTER_LAB'), $1, COALESCE((SELECT id FROM bt_mfi_organization WHERE id = 'zt-mfi'), 'zt-mfi'), 'zt-case', '', 'pending', 'pending', '', '', '', 'pending', '', $2::date, 5000000, 5000000, 5000000, now())`, r.client, r.day(-70))
	r.shows("bto", "/edtech/workspace", "Ask the school what was bought")
	r.shows("bto", "/todos", "Ask the school what was bought")
	r.refuses("pc", "/edtech/suggestions/loan:zt-loan/plan", f("on", r.day(7), "reason", "x"), "not yours")
	r.saves("bto", "/edtech/suggestions/loan:zt-loan/plan", f("on", r.day(7), "reason", "Call the school"))
	r.lacks("bto", "/edtech/workspace", "Ask the school what was bought")
}
