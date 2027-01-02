//go:build integration

package integration

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// startProgram is a region with its people, a school of a Program Lead's
// team and that Program Lead and CCEO signed in.
func startProgram(t *testing.T) (r *regionalRun, school string) {
	r = startRegion(t)
	school = r.text(`SELECT s.id FROM school s JOIN staff_supervisor_assignment a ON a.supervisee_id = s.account_owner_id JOIN staff_profile sp ON sp.id = a.supervisor_id JOIN "user" u ON u.id = sp.user_id AND u.active_role = 'Program Lead'
 JOIN staff_profile op ON op.id = s.account_owner_id JOIN "user" o ON o.id = op.user_id AND o.active_role = 'CCEO' WHERE s.deleted_at IS NULL AND s.school_type = 'core' ORDER BY s.id LIMIT 1`)
	for who, sql := range map[string]string{
		"owner": `SELECT sp.user_id FROM school s JOIN staff_profile sp ON sp.id = s.account_owner_id WHERE s.id = $1`,
		"lead":  `SELECT sp.user_id FROM school s JOIN staff_supervisor_assignment a ON a.supervisee_id = s.account_owner_id JOIN staff_profile sp ON sp.id = a.supervisor_id WHERE s.id = $1 ORDER BY a.id LIMIT 1`,
	} {
		r.ids[who] = r.text(sql, school)
		r.tokens[who] = token(t, r.ids[who], r.text(`SELECT active_role FROM "user" WHERE id = $1`, r.ids[who]), time.Hour)
	}
	return r, school
}

func (r *regionalRun) day(n int) string {
	return time.Now().In(mustNairobi(r.t)).AddDate(0, 0, n).Format(time.DateOnly)
}

// A gap goes to the Country Director, on to the Program Lead and to a CCEO,
// and each answers whoever asked, until the Regional Program Lead closes it
// (RPL-13 to RPL-17).
func TestAFollowUpGoesDownTheLineAndComesBack(t *testing.T) {
	r, school := startProgram(t)
	const at = "/regional/program/follow-ups"
	name := r.text(`SELECT name FROM school WHERE id = $1`, school)
	about := at + "/new?about=school:" + school + "&issue=package&from=/regional/program/oversight"
	send := func(more map[string]string) map[string]string {
		v := map[string]string{"ask": "correct", "to": r.ids["cd"], "title": "Core package of " + name, "gap": "No package visit has been made.", "action": "Plan the visits.", "expected": "Visits planned", "urgency": "high", "due_date": r.day(10), "evidence": "on"}
		for k, x := range more {
			v[k] = x
		}
		return v
	}
	for _, who := range []string{"cd", "cceo", "lead", "hrd", "rvp"} {
		r.refuses(who, about, send(nil), "")
	}
	r.refuses("rpl", about, send(map[string]string{"to": r.ids["lead"]}), "Choose from the list")
	r.refuses("rpl", about, send(map[string]string{"due_date": r.day(-1)}), "from today")
	r.refuses("rpl", at+"/new?about=school:nothere", send(nil), "not open to you")

	// A draft is the author's alone.
	r.saves("rpl", about, send(map[string]string{"draft": "on", "gap": "Half written"}))
	draft := r.text(`SELECT id::text FROM program_lead.follow_up_draft WHERE user_id = $1 AND sent_as IS NULL`, r.ids["rpl"])
	r.shows("rpl", at+"?state=draft", "Core package of")
	if strings.Contains(r.page("rvp", at), draft) {
		t.Error("a draft is shown to someone else")
	}
	r.refuses("rvp", at+"/drafts/"+draft, send(nil), "not open to you")
	r.saves("rpl", at+"/drafts/"+draft, send(nil))
	root := r.text(`SELECT task_id FROM program_lead.follow_up WHERE region_id = $1::uuid AND root_id IS NULL`, r.region)
	if got := r.text(`SELECT about_id || '|' || about_name || '|' || source_page FROM program_lead.follow_up WHERE task_id = $1`, root); got != school+"|"+name+"|/regional/program/oversight" {
		t.Errorf("the follow-up says it is about %s", got)
	}
	r.refuses("rpl", at+"/drafts/"+draft, send(nil), "not open to you")
	for _, who := range []string{"rpl", "rvp", "cd"} {
		r.shows(who, at+"/"+root, name, "No package visit has been made.", "Before and now", "No change")
	}
	// A second one about the same thing says so before it is sent.
	if form := r.drawer("rpl", about); !strings.Contains(form, "already being followed up") {
		t.Errorf("a repeat follow-up gives no warning: %s", shorten(form))
	}
	for _, who := range []string{"cceo", "lead", "owner", "hrd", "bto"} {
		r.hides(who, at+"/"+root)
	}
	r.shows("cd", "/todos", at+"/"+root)
	r.hides("cd", "/regional/tasks/"+root)
	if strings.Contains(r.page("rvp", "/regional/tasks"), root) {
		t.Error("a follow-up is listed among the Regional Vice President's tasks")
	}

	// The Country Director passes it on; the Regional Program Lead cannot.
	r.refuses("rpl", at+"/"+root+"/pass-on", map[string]string{"to": r.ids["lead"], "action": "x", "expected": "x", "due_date": r.day(5)}, "not open to you")
	r.saves("cd", at+"/"+root+"/acknowledge", nil)
	r.refuses("cd", at+"/"+root+"/pass-on", map[string]string{"to": r.ids["lead"], "action": "Plan them", "expected": "Planned", "due_date": r.day(20)}, "Your own answer is due")
	r.saves("cd", at+"/"+root+"/pass-on", map[string]string{"to": r.ids["lead"], "action": "Plan them", "expected": "Planned", "due_date": r.day(8), "evidence": "on"})
	r.refuses("cd", at+"/"+root+"/respond", map[string]string{"outcome": "Done", "evidence_note": "x"}, "passed on and not answered")
	toLead := r.text(`SELECT f.task_id FROM program_lead.follow_up f WHERE f.parent_id = $1`, root)
	r.shows("lead", at+"/"+toLead, "Plan them")
	r.shows("lead", at, "Core package of")
	r.saves("lead", at+"/"+toLead+"/pass-on", map[string]string{"to": r.ids["owner"], "action": "Agree dates with the school", "expected": "Dates", "due_date": r.day(6)})
	toOwner := r.text(`SELECT f.task_id FROM program_lead.follow_up f WHERE f.parent_id = $1`, toLead)
	r.hides("owner", at+"/"+toLead)
	r.shows("owner", "/todos", at+"/"+toOwner)
	r.refuses("owner", at+"/"+toOwner+"/pass-on", map[string]string{"to": r.ids["cceo"], "action": "x", "expected": "x", "due_date": r.day(5)}, "not open to you")
	r.saves("owner", at+"/"+toOwner+"/respond", map[string]string{"outcome": "The school agreed 12 March."})
	r.refuses("cd", at+"/"+toOwner+"/close", nil, "not open to you")
	r.saves("lead", at+"/"+toOwner+"/close", nil)
	r.refuses("lead", at+"/"+toLead+"/respond", map[string]string{"outcome": "Planned"}, "requires evidence")
	r.saves("lead", at+"/"+toLead+"/respond", map[string]string{"outcome": "Two visits planned", "evidence_note": "See the plan"})
	r.saves("cd", at+"/"+toLead+"/return", map[string]string{"reason": "Name the dates"})
	r.saves("lead", at+"/"+toLead+"/respond", map[string]string{"outcome": "Planned for 12 and 26 March", "evidence_note": "See the plan"})
	r.saves("cd", at+"/"+toLead+"/close", nil)
	r.saves("cd", at+"/"+root+"/respond", map[string]string{"outcome": "Both visits are planned", "evidence_note": "The plan"})
	r.refuses("cd", at+"/"+root+"/close", nil, "not open to you")

	// Not settled: it goes to the Regional Vice President, who gives
	// direction, and back.
	r.refuses("cd", at+"/"+root+"/escalate", map[string]string{"reason": "x"}, "not open to you")
	r.saves("rpl", at+"/"+root+"/escalate", map[string]string{"reason": "The dates are after the term ends."})
	r.shows("rvp", at+"?state=escalated", "Core package of")
	r.shows("rvp", at+"/"+root, "Escalated", "The dates are after the term ends.")
	r.saves("rvp", at+"/"+root+"/direct", map[string]string{"reason": "Bring them forward."})
	r.shows("cd", at+"/"+root, "Bring them forward.", "Returned")
	r.saves("cd", at+"/"+root+"/respond", map[string]string{"outcome": "Moved to 3 and 10 February", "evidence_note": "The new plan"})
	r.saves("rpl", at+"/"+root+"/close", map[string]string{"note": "Thank you"})
	r.shows("rpl", at+"?state=closed", "Closed")
	r.shows("rpl", at+"/"+root, "Moved to 3 and 10 February", "Plan them", "Agree dates with the school")
	if n := r.text(`SELECT count(*)::text FROM notification WHERE target_route LIKE '/regional/program/follow-ups/%' AND recipient_id = $1`, r.ids["cd"]); n == "0" {
		t.Error("the Country Director was not told")
	}

	// A gap put to the Regional Vice President at once is among what they
	// answer already.
	r.saves("rpl", about, send(map[string]string{"ask": "escalate", "to": ""}))
	r.text(`SELECT id::text FROM org_structure.recommendation WHERE region_id = $1::uuid AND kind = 'risk'`, r.region)
}

// The dashboard's six figures open the table behind each, with the choices
// kept, and every way down adds up to the same whole (RPL-04 to RPL-12).
func TestTheProgramDashboardOpensWhatIsBehindEachFigure(t *testing.T) {
	r, _ := startProgram(t)
	r.shows("rpl", "/dashboard?fy=2026", "Needs my attention", "My day", "Priorities", "Visits planned", "Due work done", "Core on pace", "SSA improved", "Uganda", "At risk", "/regional/program/figures/planning?fy=2026")
	r.shows("rpl", "/dashboard?fy=2026&view=analysis", "The year by month", "SSA by intervention", "Corrective actions still open", "Where the work is")
	r.shows("rpl", "/dashboard?view=coaching", "Programme Lead coaching")
	for _, by := range []string{"country", "sub_region", "district", "cluster", "lead", "owner", "partner", "school"} {
		for _, k := range []string{"planning", "execution", "core", "ssa", "attention"} {
			r.shows("rpl", "/regional/program/figures/"+k+"?fy=2026&by="+by, "In all: ")
		}
	}
	// Work at no school, such as a cluster meeting, still names its lead.
	page, err := pageOf(r.tokens["rpl"], "/regional/program/figures/execution", map[string]string{"fy": "2026", "by": "lead"})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range page.GetBlocks() {
		for _, row := range b.GetTable().GetRows() {
			if c := row.GetCells()[0]; c.GetText() == "" {
				t.Errorf("a line by Program Lead has no name: %v", c)
			}
		}
	}
	r.shows("rpl", "/regional/program/figures/priorities", "Uganda")
	r.hides("cceo", "/regional/program/figures/planning")
	r.hides("rpl", "/regional/program/figures/nothing")
	r.hides("rpl", "/regional/program/figures/planning?country=XX")
	r.shows("rvp", "/regional/program/figures/execution?fy=2026", "Uganda")
}

// Every area of the oversight page opens for whoever watches the country's
// programs, saves as a workbook, and each gap opens its list (RPL-09 and RPL-31
// to RPL-38).
func TestTheProgramOversightOpensEveryAreaAndEveryGap(t *testing.T) {
	r, _ := startProgram(t)
	for _, tab := range []string{"priorities", "planning", "execution", "ssa", "core", "clusters", "training", "partners", "departments", "finance", "impact"} {
		r.shows("rpl", "/regional/program/oversight?fy=2026&tab="+tab, "Program Oversight", "Uganda", "Export to Excel")
		r.hides("cceo", "/regional/program/oversight?tab="+tab)
	}
	for _, gap := range []string{"no-visit", "core-missing", "client-twice", "no-training", "no-cluster", "no-match", "idle-staff", "thin-districts", "partner-waiting", "blocked-day", "unlinked", "overdue", "moved", "evidence", "returned", "salesforce", "unverified",
		"no-ssa", "declining", "low-ssa", "unrelated", "little-change", "no-package", "behind-package", "champions", "quiet-clusters", "few-came", "falling-clusters", "no-leader", "not-applied"} {
		r.shows("rpl", "/regional/program/gaps/"+gap+"?fy=2026", "What was found")
	}
	r.hides("rpl", "/regional/program/gaps/none")

	// A published target nobody was given a part of is named (RPL-09).
	r.t.Cleanup(func() {
		r.exec(`DELETE FROM hr_priority_milestone WHERE id = 'journeymilestonerpl'`)
		r.exec(`DELETE FROM hr_strategic_priority WHERE id = 'journeypriorityrpl'`)
	})
	r.exec(`INSERT INTO hr_strategic_priority (id, created_at, updated_at, fy, level, title, strategic_purpose, weight_min, weight_max, is_mandatory, status, sequence, source_document, source_reference, source_title, version)
 VALUES ('journeypriorityrpl', now(), now(), '2026', 'country', 'Journey priority', '', 0, 100, false, 'published', 1, '', '', '', 1)`)
	r.exec(`INSERT INTO hr_priority_milestone (id, created_at, updated_at, priority_id, title, target_value, allocation_method, active, weight, version, source_order, cap_at_100, needs_confirmation, requires_definition, role_applicability, country_applicability, project_applicability, activity_catalogue_rules, metric_definition_id, definition_status,
  code, source_text, description, milestone_type, measurement_type, progress_source, target_unit, target_source_text, denominator_definition, quality_gate, confirmation_note, responsible_role)
 VALUES ('journeymilestonerpl', now(), now(), 'journeypriorityrpl', 'Journey schools visited', 120, 'field_cascade', true, 0, 1, 1, true, false, false, '[]', '[]', '[]', '[]', (SELECT min(id) FROM hr_milestone_metric_definition), 'approved', '', '', '', '', '', '', '', '', '', '', '', '')`)
	program := programlead.NewService(gateway, time.Now, regional.NewService(gateway, time.Now))
	page, _, err := program.Build(r.ctx, auth.Principal{Account: auth.Account{UserID: r.ids["rpl"], ActiveRole: "RegionalProgramLead"}}, "/regional/program/oversight", url.Values{"fy": {"2026"}, "tab": {"priorities"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := protojson.Marshal(page)
	for _, words := range []string{"Journey schools visited", "Not shared out"} {
		if !strings.Contains(string(raw), words) {
			t.Errorf("the priorities do not show %q", words)
		}
	}
}

// A page's file holds the page's tables, and is refused to whoever may not
// open the page; a record opens as a summary.
func TestTheProgramPagesSaveAsWorkbooksAndOpenTheirRecords(t *testing.T) {
	r, _ := startProgram(t)
	for _, at := range []string{"/regional/program/oversight/export?tab=ssa&fy=2026", "/regional/program/gaps/no-visit/export?fy=2026", "/regional/program/figures/execution/export?fy=2026&by=lead"} {
		if code, body := r.download("rpl", at); code != 200 || !strings.HasPrefix(body, "PK") {
			t.Errorf("%s: %d, %d bytes", at, code, len(body))
		}
		if code, _ := r.download("cceo", at); code == 200 {
			t.Errorf("%s was given to a CCEO", at)
		}
	}
	for kind, sql := range map[string]string{"school": `SELECT id FROM school WHERE deleted_at IS NULL ORDER BY id LIMIT 1`, "cluster": `SELECT id FROM cluster WHERE deleted_at IS NULL ORDER BY id LIMIT 1`, "staff": `SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.active_role = 'CCEO' AND sp.deleted_at IS NULL ORDER BY sp.id LIMIT 1`,
		"activity": `SELECT id FROM activity WHERE fy = '2026' AND deleted_at IS NULL ORDER BY id LIMIT 1`, "partner": `SELECT a.assigned_partner_id || '-ug' FROM activity a WHERE a.assigned_partner_id IS NOT NULL ORDER BY a.id LIMIT 1`} {
		at := "/regional/program/records/" + kind + "-" + r.text(sql) + "?fy=2026"
		r.shows("rpl", at, "Responsible", "Follow up")
		r.hides("cceo", at)
	}
}

// The Regional Program Lead's menu is short and says each thing once, and
// what it leaves out opens from the pages it names.
func TestTheProgramLeadsMenuIsShortAndLosesNothing(t *testing.T) {
	r := startRegion(t)
	r.furnish()
	r.tokens["rpl"] = sessionOf(t, "regional-lead@edify.org", seededPassword).GetAccessToken()
	menu, err := navigationOf(r.tokens["rpl"])
	if err != nil {
		t.Fatal(err)
	}
	labels, urls, groups, entries := map[string]bool{}, []string{}, []string{}, []string{}
	page := func(item *screensv1.NavItem) {
		if labels[item.GetLabel()] {
			t.Errorf("%s is in the menu twice", item.GetLabel())
		}
		if labels[item.GetLabel()] = true; item.GetIconSvg() == "" {
			t.Errorf("%s has no drawing", item.GetLabel())
		}
		urls = append(urls, item.GetUrl())
	}
	for _, section := range menu.GetSections() {
		groups = append(groups, section.GetLabel())
		for _, item := range section.GetItems() {
			entries = append(entries, item.GetLabel())
			if item.GetIconSvg() == "" {
				t.Errorf("%s has no drawing", item.GetLabel())
			}
			for _, x := range item.GetPages() {
				page(x)
			}
		}
	}
	for _, x := range menu.GetAccount() {
		page(x)
	}
	if got := strings.Join(entries, ", "); got != "Home, My Work, Countries, Schools and Programs, Support, Reports" || len(groups) != 1 {
		t.Errorf("the menu is %s, under %q", got, groups)
	}
	bottom := []string{}
	for _, item := range menu.GetBottom() {
		bottom = append(bottom, item.GetLabel())
	}
	if got := strings.Join(bottom, ", "); got != "Home, My Work, Countries, Support" {
		t.Errorf("the phone's bar is %s", got)
	}
	if labels["School Directory"] || labels["Schools"] {
		t.Error("the menu still names the School Directory")
	}
	linked := ""
	own := []string{"/dashboard"}
	for _, at := range urls {
		if strings.HasPrefix(at, "/regional/") {
			own = append(own, at)
		}
	}
	for _, tab := range []string{"planning", "execution", "core", "clusters", "partners", "departments", "finance"} {
		own = append(own, "/regional/program/oversight?tab="+tab)
	}
	for _, at := range own {
		linked += r.page("rpl", at)
	}
	for _, folded := range programlead.Folded {
		if slices.Contains(urls, folded) {
			t.Errorf("%s is still in the menu", folded)
		}
		// Home and Countries took the place of two of them; their old
		// addresses still open.
		if folded == "/regional/workspace" || folded == "/regional/countries" {
			r.page("rpl", folded)
		} else if !regexp.MustCompile(`"` + folded + `/?["?]`).MatchString(linked) {
			t.Errorf("nothing opens %s", folded)
		}
	}
}

// The gateway may read how far these schemas are, which the health page
// asks: a permission left out would say so nowhere but the database's log.
func TestTheGatewayReadsHowFarItsSchemasAre(t *testing.T) {
	r := startRegion(t)
	for _, schema := range []string{"program_lead", "edtech"} {
		r.is("true", `SELECT has_table_privilege('edify_gateway', $1 || '.schema_migration', 'SELECT')::text`, schema)
	}
}
