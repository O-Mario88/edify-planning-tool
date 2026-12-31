//go:build integration

package integration

import (
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regionaldesk"
)

// sweep is the daily job over figures read new.
func (r *regionalRun) sweep(at time.Time) {
	r.t.Helper()
	now := func() time.Time { return at }
	pooled := &desk.Desk{Pool: gateway, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: now, Zone: mustNairobi(r.t)}
	if err := regionaldesk.Sweep(r.ctx, pooled, regional.NewService(gateway, now)); err != nil {
		r.t.Fatal(err)
	}
}

// A follow-up starts from the problem a figure shows. Closing it is not
// solving it: the figure is watched, and only the figure ends it.
func TestAClosedFollowUpIsNotASolvedProblem(t *testing.T) {
	r := startRegion(t)
	staff := r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["cceo"])
	late := []string{}
	for i := range 11 {
		late = append(late, stage(t, "activity", map[string]any{"activity_type": "school_visit", "fy": fyNow(), "quarter": "Q1", "delivery_type": "staff", "status": "scheduled", "responsible_staff_id": staff,
			"planned_date": mustDay(t, time.Now().AddDate(0, 0, -2-i%3).Format(time.DateOnly))}))
	}
	clear := func() {
		r.exec(`DELETE FROM activity WHERE id = ANY($1)`, late)
	}
	t.Cleanup(clear)
	raise := "/regional/tasks/raise?country=UG&issue=workload&ask=explain&region=" + r.region + "&person=" + r.ids["cd"]
	// The gateway keeps its figures for a minute when pages are not kept.
	for range 65 {
		if strings.Contains(r.drawer("rvp", raise), "ten or more overdue activities") {
			break
		}
		time.Sleep(time.Second)
	}
	if form := r.drawer("rvp", raise); !strings.Contains(form, "ten or more overdue activities") || !strings.Contains(form, "Request explanation") {
		t.Fatalf("the form is not written from the problem: %s", shorten(form))
	}
	for _, who := range []string{"cd", "hrd", "rpl"} {
		if form, err := r.drawers.GetDrawer(r.ctx, authed(&screensv1.GetDrawerRequest{Path: raise}, r.tokens[who])); err == nil && form.Msg.GetRefusal() == "" {
			t.Errorf("%s may ask in the Vice President's name", who)
		}
	}
	asked := map[string]string{"person": r.ids["cd"], "title": "Ten or more overdue", "description": "Please say how the work is shared out", "deliverable": "The reasons", "due_date": r.day(7), "urgency": "normal", "evidence": "", "about": "workload", "countries": "", "priority": ""}
	r.saves("rvp", raise, asked)
	task := r.text(`SELECT task_id FROM org_structure.gap WHERE issue = 'workload'`)
	at := "/regional/tasks/" + task
	r.is("1", `SELECT before::int::text FROM org_structure.gap WHERE task_id = $1`, task)

	r.refuses("cd", at+"/submit", map[string]string{"why": "", "plan": "Share it", "right_by": r.day(20)}, "Say why")
	r.refuses("cd", at+"/submit", map[string]string{"why": "Two posts are empty", "plan": "Share it", "right_by": r.day(-3)}, "from today on")
	r.saves("cd", at+"/submit", map[string]string{"why": "Two posts are empty", "plan": "Share it between three officers", "right_by": r.day(20)})
	r.shows("rvp", at, "Two posts are empty", "Share it between three officers")
	r.refuses("rvp", at+"/accept", map[string]string{}, "Say what happens to the problem")
	r.refuses("rvp", at+"/accept", map[string]string{"end": "closed"}, "Say why it is closed")
	r.refuses("cd", at+"/close", map[string]string{"note": "Done"}, "")
	r.saves("rvp", at+"/accept", map[string]string{"end": "watching"})
	r.is("watching", `SELECT outcome FROM org_structure.gap WHERE task_id = $1`, task)

	// The figure is not right yet, so nothing ends; then it is.
	r.sweep(time.Now())
	r.is("watching", `SELECT outcome FROM org_structure.gap WHERE task_id = $1`, task)
	clear()
	r.sweep(time.Now())
	r.sweep(time.Now())
	r.is("solved 0", `SELECT outcome || ' ' || latest::int FROM org_structure.gap WHERE task_id = $1`, task)
	r.is("1", `SELECT count(*)::text FROM notification WHERE title = 'Problem solved' AND recipient_id = $1`, r.ids["rvp"])
	r.shows("rvp", "/regional/tasks", "Solved")

	// One closed by decision stays on record as not solved.
	r.saves("rvp", raise, asked)
	second := r.text(`SELECT x.id FROM hr_extra_assignment x JOIN org_structure.task t ON t.task_id = x.id WHERE x.title = 'Ten or more overdue' AND x.id <> $1`, task)
	r.exec(`INSERT INTO org_structure.gap (task_id, issue, ask, finding, higher, outcome, created_at) VALUES ($1, 'ssa', 'follow', 'SSA fell', true, 'watching', now())
 ON CONFLICT (task_id) DO UPDATE SET issue = 'ssa', outcome = 'watching'`, second)
	r.refuses("rvp", "/regional/tasks/"+second+"/close", map[string]string{"note": ""}, "Say why")
	r.saves("rvp", "/regional/tasks/"+second+"/close", map[string]string{"note": "The country changed its plan"})
	r.is("closed", `SELECT outcome FROM org_structure.gap WHERE task_id = $1`, second)
}

// The platform writes a report for each period that ended, once. Nobody but
// the Vice President sees it before they approve it, and then only whom they
// sent it to; an approved report never changes.
func TestTheRegionsReportsWaitForTheVicePresident(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	r.exec(`DELETE FROM notification WHERE title LIKE '%report to review' OR title = 'Regional report approved'`)
	on := time.Date(2027, time.January, 11, 9, 0, 0, 0, time.UTC) // a Monday after a quarter's end
	r.sweep(on)
	r.sweep(on.Add(time.Hour))
	r.is("daily 2027-01-10 2027-01-10|monthly 2026-12-01 2026-12-31|quarterly 2026-10-01 2026-12-31|weekly 2027-01-04 2027-01-10",
		`SELECT string_agg(kind || ' ' || starts_on || ' ' || ends_on, '|' ORDER BY kind) FROM org_structure.briefing WHERE region_id = $1::uuid`, r.region)
	r.is("3", `SELECT count(*)::text FROM notification WHERE title LIKE '%report to review' AND recipient_id = $1`, r.ids["rvp"])
	id := r.text(`SELECT id::text FROM org_structure.briefing WHERE kind = 'quarterly' AND region_id = $1::uuid`, r.region)
	at := "/regional/briefings/" + id
	r.shows("rvp", "/todos", "Review the Quarterly Report")
	r.shows("rvp", at, "Executive summary", "What was done in these days", "Achievement against targets", "Countries beside each other", "Finance, the year so far", "Risks and problems", "Follow-ups and corrective actions", "School outcomes", "Stories of change", "Recommendations from the team", "Rains", "Decisions that wait")
	for _, who := range []string{"hrd", "cd", "rpl", "bto"} {
		r.hides(who, at)
		r.refuses(who, at+"/approve", map[string]string{"comment": "x"}, "permission")
	}
	r.saves("rvp", at+"/comment", map[string]string{"comment": "The rains cost us November"})
	r.saves("rvp", at+"/refresh", nil)
	r.shows("rvp", at, "The rains cost us November")
	r.saves("rvp", at+"/approve", map[string]string{"comment": "The rains cost us November", "reader_" + r.ids["cd"]: "on"})
	r.shows("cd", at, "The rains cost us November", "Approved by")
	r.shows("cd", "/regional/briefings", "Quarterly report")
	r.hides("hrd", at)
	r.is("1", `SELECT count(*)::text FROM notification WHERE title = 'Regional report approved'`)
	for _, form := range []string{"/comment", "/refresh", "/approve"} {
		r.refuses("rvp", at+form, map[string]string{"comment": "Changed"}, "approved already")
	}
	if got := r.page("rvp", "/todos"); strings.Contains(got, "Review the Quarterly Report") {
		t.Error("an approved report is still asked for")
	}
}

// Achievement shows whole above 100; the bands are the region's own.
func TestTheRegionSetsItsRatingBands(t *testing.T) {
	r := startRegion(t)
	at := "/regional/performance/ratings"
	set := func(some, far, credit string) map[string]string {
		return map[string]string{"met_some": some, "far": far, "credit": credit}
	}
	for _, who := range []string{"hrd", "cd", "rpl"} {
		r.refuses(who, at, set("80", "150", "110"), "permission")
	}
	r.refuses("rvp", at, set("100", "120", "100"), "between 1 and 99%")
	r.refuses("rvp", at, set("90", "100", "100"), "between 101 and 1000%")
	r.refuses("rvp", at, set("90", "120", "90"), "between 100 and 200%")
	r.shows("rvp", "/regional/priorities", "under 90% Not Met", "above 130% Far Exceeded")
	r.saves("rvp", at, set("85", "140", "110"))
	r.shows("rvp", "/regional/priorities", "under 85% Not Met", "above 140% Far Exceeded", "at most 110%")
}

// The Vice President's menu has eight entries, and every page it had is a
// tab, a link under its entry or in the account menu, and opens.
func TestTheVicePresidentsMenuIsShortAndLosesNothing(t *testing.T) {
	r := startRegion(t)
	menu, err := navigationOf(r.tokens["rvp"])
	if err != nil {
		t.Fatal(err)
	}
	labels, reach := []string{}, map[string]bool{}
	for _, s := range menu.GetSections() {
		for _, x := range s.GetItems() {
			labels = append(labels, x.GetLabel())
			reach[strings.TrimSuffix(x.GetUrl(), "/")] = true
			for _, tab := range x.GetPages() {
				reach[strings.TrimSuffix(tab.GetUrl(), "/")] = true
			}
		}
	}
	if got := strings.Join(labels, ", "); got != "Home, Countries, My Team, Strategy and Planning, Program Oversight, Finance and Approvals, Impact and Reports, Follow-ups" {
		t.Errorf("the menu: %s", got)
	}
	more := strings.Join([]string{r.page("rvp", "/regional/direct-reports"), r.page("rvp", "/regional/programs"), r.page("rvp", "/regional/impact"), r.page("rvp", "/regional/tasks")}, "")
	for _, p := range []string{"/dashboard", "/regional/warnings", "/regional/briefings", "/regional/impact", "/todos", "/calendar", "/country-map", "/leave/approvals", "/staff", "/team-performance", "/cpd-learning", "/hr-today", "/workforce-planning", "/recruitment", "/policy-compliance", "/priorities", "/work-plan", "/core-schools-oversight",
		"/cluster-oversight", "/partner-oversight", "/loans", "/edtech/workspace", "/edtech/strategy", "/edtech/programs", "/edtech/oversight", "/edtech/partners", "/edtech/reviews", "/edtech/reports", "/teacher-learning/dashboard", "/budget", "/cost-intelligence", "/reports",
		"/ia/impact-reports", "/cce-leadership/reports", "/escalations", "/decision-log", "/debriefs", "/extra-work", "/actions/sent", "/actions/mine", "/regional/structure", "/regional/reports", "/regional/meetings", "/regional/program/reviews", "/regional/program/quality"} {
		if !reach[p] && !strings.Contains(more, `"`+p+`"`) {
			t.Errorf("%s is no longer reached", p)
		}
		if got := r.page("rvp", p); strings.HasPrefix(got, "refused") {
			t.Errorf("%s does not open: %s", p, shorten(got))
		}
	}
}

// The Vice President's Home says at most five figures, each with its page,
// and offers the follow-up on the problem itself.
func TestTheVicePresidentsHomeIsShort(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	page, err := pageOf(r.tokens["rvp"], "/dashboard", nil)
	if err != nil {
		t.Fatal(err)
	}
	figures := 0
	for _, b := range page.GetBlocks() {
		for _, m := range b.GetStrip().GetMetrics() {
			figures++
			if m.GetHref() == "" {
				t.Errorf("%s opens nothing", m.GetLabel())
			}
		}
	}
	if figures == 0 || figures > 5 {
		t.Errorf("Home shows %d figures", figures)
	}
	r.shows("rvp", "/dashboard", "Countries", "Requires my attention", "/regional/tasks/raise?")
	// What a Country Director achieved is for whoever they answer to.
	r.shows("rvp", "/regional/countries", `"Priorities"`)
	for _, who := range []string{"rpl", "acd"} {
		if got := r.page(who, "/regional/countries"); strings.Contains(got, `"Priorities"`) || strings.Contains(got, "/regional/direct-reports/") {
			t.Errorf("%s reads the Country Director's performance", who)
		}
	}
}
