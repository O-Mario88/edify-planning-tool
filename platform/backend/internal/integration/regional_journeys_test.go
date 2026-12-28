//go:build integration

package integration

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programlead"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// An administrator's appointment opens the role, signs in, and puts the
// person under the Regional Vice President in the staff records too
// (RPL-01 to RPL-03).
func TestTheProgramLeadIsAppointedUnderTheVicePresident(t *testing.T) {
	r := startRegion(t)
	line := `SELECT string_agg(boss.user_id, ',') FROM staff_supervisor_assignment l JOIN staff_profile me ON me.id = l.supervisee_id JOIN staff_profile boss ON boss.id = l.supervisor_id WHERE me.user_id = $1`
	r.is(r.ids["rvp"], line, r.ids["rpl"])
	r.tokens["rpl"] = sessionOf(t, "regional-lead@edify.org", seededPassword).GetAccessToken()
	r.shows("rpl", "/dashboard", `"title": "Home"`, "Needs my attention")
	r.refuses("rpl", "/regional/structure/appoint", map[string]string{"region_id": r.region, "position": "country_director", "person": r.ids["cd"], "kind": "substantive", "starts_on": r.day(0)}, "")
	// Country staff stay under their own Country Director.
	for _, who := range []string{"cceo", "cd"} {
		if r.text(`SELECT COALESCE((`+line+`), '')`, r.ids[who]) == r.ids["rpl"] {
			t.Errorf("%s was put under the Regional Program Lead", who)
		}
	}
}

// Human Resources opens the quarter's conversation, the Regional Program
// Lead reflects and the Regional Vice President alone reviews and signs it
// off (RPL-44, RPL-45).
func TestTheVicePresidentHoldsTheProgramLeadsConversation(t *testing.T) {
	r := startRegion(t)
	p := recordPages{T: t, tokens: r.tokens}
	r.ids["hr"] = r.text(`SELECT id FROM "user" WHERE email = 'hr@edify.org'`)
	r.tokens["hr"] = token(t, r.ids["hr"], "HumanResources", time.Hour)
	fy := schooldirectory.OperationalFY(time.Now())
	const cycle, conversation = "/hr/performance-cycle", "/performance-conversation"
	p.press("hr", cycle+"/open?fy="+fy, "", nil)
	review := r.text(`SELECT id FROM hr_performance_review WHERE staff_id = $1 AND fy = $2 AND review_type = 'annual_priorities'`, p.staffOf("regional-lead"), fy)
	stage := r.text(`SELECT stage FROM hr_performance_review WHERE id = $1`, review)
	window := r.text(`SELECT active_window FROM hr_performance_cycle WHERE fy = $1`, fy)
	t.Cleanup(func() {
		r.exec(`DELETE FROM hr_performance_snapshot WHERE review_id = $1`, review)
		r.exec(`DELETE FROM hr_performance_priority WHERE review_id = $1 AND id = 'journeypriorityrpl1'`, review)
		r.exec(`UPDATE hr_performance_review SET stage = $2 WHERE id = $1`, review, stage)
		r.exec(`UPDATE hr_performance_cycle SET active_window = $2 WHERE fy = $1`, fy, window)
	})
	r.exec(`INSERT INTO hr_performance_priority (id, created_at, updated_at, review_id, sequence, priority_layer, strategic_alignment, outcome_statement, metric_key, weight, target_number, target, is_mandatory, status)
 VALUES ('journeypriorityrpl1', now(), now(), $1, 99, 'org', 'Journey', 'Every country reviewed each month', '', 100, 12, '12 reviews', true, 'not_assessed')`, review)
	r.exec(`UPDATE hr_performance_review SET stage = 'priorities_manager_review' WHERE id = $1`, review)
	agree := conversation + "/" + review + "/agree-priorities"
	for _, who := range []string{"rpl", "cd", "otc"} {
		p.declined(p.press(who, agree, "", nil))
	}
	p.kept(p.press("rvp", agree, "", nil), "priorities are agreed")
	r.exec(`UPDATE hr_performance_cycle SET active_window = 'none' WHERE fy = $1`, fy)

	says := conversation + "/priority/journeypriorityrpl1"
	mine := map[string]string{"employee_reflection": "Reviewed five countries", "employee_rating": "met"}
	theirs := map[string]string{"manager_assessment": "A good quarter", "manager_rating": "met", "agreed_action": "Visit Rwanda"}
	p.refused(p.press("rpl", says+"/employee", "", mine), "locked outside an HR-activated window")
	p.kept(p.press("hr", cycle+"/activate?fy="+fy, "", map[string]string{"window": "q1"}), "snapshots frozen")
	p.kept(p.press("rpl", says+"/employee", "", mine), "")
	for _, who := range []string{"rpl", "cd", "otc"} {
		p.declined(p.press(who, says+"/manager", "", theirs))
	}
	r.shows("rvp", conversation+"?staff="+p.staffOf("regional-lead"), "Reviewed five countries")
	r.hides("cd", conversation+"?staff="+p.staffOf("regional-lead"))
	p.kept(p.press("rvp", says+"/manager", "", theirs), "")
	p.kept(p.press("rvp", conversation+"/"+review+"/sign-off", "", nil), "signed off and locked")
	p.refused(p.press("rpl", says+"/employee", "", mine), "signed off")
	r.shows("rpl", conversation, "A good quarter")
}

// One activity in several countries is one record with one cost, each
// country reads it at its own hour, and it is counted once (RPL-19 to
// RPL-22, RPL-56).
func TestAnActivityInSeveralCountriesCountsOnce(t *testing.T) {
	r, _ := startProgram(t)
	r.dropsMeetingWork()
	r.exec(`INSERT INTO country_registry.country (id, code, name, created_by, updated_by) VALUES (gen_random_uuid(), 'RW', 'Rwanda', $1, $1) ON CONFLICT DO NOTHING`, r.ids["admin"])
	rwanda := r.text(`SELECT id::text FROM country_registry.country WHERE code = 'RW'`)
	r.exec(`INSERT INTO country_registry.country_config_version (id, country_id, version, default_language, languages, currency_code, currency_minor_units, time_zone, date_format, fy_start_month, effective_from, changed_by, change_reason)
 VALUES (gen_random_uuid(), $1::uuid, 1, 'en', '{en}', 'RWF', 0, 'Africa/Kigali', 'DD/MM/YYYY', 10, current_date - 1, $2, 'Test')`, rwanda, r.ids["admin"])
	r.exec(`INSERT INTO org_structure.region_country (region_id, country_id, starts_on, added_by, added_at) VALUES ($1::uuid, $2::uuid, current_date, $3, now())`, r.region, rwanda, r.ids["admin"])
	t.Cleanup(func() {
		for _, sql := range []string{`DELETE FROM weekly_fund_request_line WHERE weekly_fund_request_id IN (SELECT id FROM weekly_fund_request WHERE responsible_user = $1)`, `DELETE FROM advance_request WHERE responsible_user_id = $1`, `DELETE FROM weekly_fund_request WHERE responsible_user = $1`} {
			r.exec(sql, r.ids["rpl"])
		}
		r.exec(`DELETE FROM org_structure.online_session_country WHERE country_id = $1::uuid`, rwanda)
		r.exec(`DELETE FROM org_structure.region_country WHERE country_id = $1::uuid`, rwanda)
		r.exec(`DELETE FROM country_registry.country_config_version WHERE country_id = $1::uuid`, rwanda)
		r.exec(`DELETE FROM country_registry.country_alias WHERE country_id = $1::uuid`, rwanda)
		r.exec(`DELETE FROM country_registry.country WHERE id = $1::uuid`, rwanda)
	})
	day := openDay(time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 21))
	was := r.text(`SELECT count(*)::text FROM activity WHERE deleted_at IS NULL`)
	r.saves("rpl", meetingRoot+"/plan", r.plan(day, "mode", "physical", "venue", "Kampala office", "countries", r.uganda()+","+rwanda, "title", "Term planning together"))
	id := r.newest()
	r.is("1", `SELECT (count(*) - $1::int)::text FROM activity WHERE deleted_at IS NULL`, was)
	r.is("2 100", `SELECT count(*) || ' ' || sum(cost_share) FROM org_structure.online_session_country WHERE session_id::text = $1`, id)
	r.is("1", `SELECT count(DISTINCT c.activity_id)::text FROM activity_schedule_cost_line c JOIN org_structure.online_session s ON s.activity_id = c.activity_id WHERE s.id::text = $1`, id)
	r.shows("rpl", meetingRoot+"/"+id, day.Format("2 Jan")+" 10:00", day.Format("2 Jan")+" 09:00", "One meeting, counted once")
}

// What a country does shows on the regional dashboard, whose pages may be
// kept, and a year that has turned keeps the last one's figures (RPL-51,
// RPL-52, RPL-58).
func TestTheRegionFollowsACountrysWorkAndKeepsItsYears(t *testing.T) {
	r, _ := startProgram(t)
	lead := auth.Principal{Account: auth.Account{UserID: r.ids["rpl"], ActiveRole: "RegionalProgramLead"}}
	// A reading serves for up to thirty seconds; a new service reads anew.
	dashboard := func(now time.Time, year string) string {
		clock := func() time.Time { return now }
		blocks, ok, err := programlead.NewService(gateway, clock, regional.NewService(gateway, clock)).Overview(r.ctx, lead, url.Values{"fy": {year}})
		if err != nil || !ok {
			t.Fatalf("the dashboard of %s: %v %v", year, ok, err)
		}
		raw, _ := protojson.Marshal(&screensv1.GetPageResponse{Blocks: slices.DeleteFunc(blocks, func(b *screensv1.PageBlock) bool { return b.GetStrip() == nil })})
		return string(raw)
	}
	fy := schooldirectory.OperationalFY(time.Now())
	before := dashboard(time.Now(), fy)
	activity := r.text(`SELECT a.id FROM activity a JOIN school s ON s.id = a.school_id AND s.deleted_at IS NULL AND s.closed_at IS NULL WHERE a.deleted_at IS NULL AND a.status = 'completed' ORDER BY a.id LIMIT 1`)
	day, year, _ := strings.Cut(r.text(`SELECT planned_date::text || '|' || fy FROM activity WHERE id = $1`, activity), "|")
	t.Cleanup(func() {
		r.exec(`UPDATE activity SET status = 'completed', planned_date = $2::date, fy = $3 WHERE id = $1`, activity, day, year)
	})
	// What this copy sends the region is never from before the last save.
	sender := programlead.NewService(gateway, time.Now, regional.NewService(gateway, time.Now))
	sent := func() int64 {
		f, err := sender.Figures(r.ctx)
		if err != nil || f == nil {
			t.Fatalf("the figures sent: %v %v", f, err)
		}
		return f.DueDone
	}
	r.exec(`UPDATE activity SET planned_date = current_date - 3, fy = $2 WHERE id = $1`, activity, fy)
	done := sent()
	r.exec(`UPDATE activity SET status = 'scheduled' WHERE id = $1`, activity)
	if got := sent(); got != done-1 {
		t.Errorf("the figures sent count %d activities done, want %d", got, done-1)
	}
	late := dashboard(time.Now(), fy)
	r.exec(`UPDATE activity SET status = 'completed' WHERE id = $1`, activity)
	if again := dashboard(time.Now(), fy); before == late || late == again {
		t.Error("the region's figures did not follow the country's work")
	}
	r.exec(`UPDATE activity SET planned_date = $2::date, fy = $3 WHERE id = $1`, activity, day, year)

	next := time.Now().AddDate(1, 0, 0)
	if now, later := dashboard(time.Now(), "2026"), dashboard(next, "2026"); now != later {
		t.Errorf("last year's figures changed with the year:\n%s\n%s", now, later)
	}
	if dashboard(next, schooldirectory.OperationalFY(next)) == "" {
		t.Error("the new year does not open")
	}
}

// The role reads no money it does not owe and no confidential record of
// Human Resources, its files name every school by its School ID, and each
// notice opens the record it is about (RPL-46 to RPL-49, RPL-57).
func TestTheProgramLeadsReachEndsWhereItShould(t *testing.T) {
	r, school := startProgram(t)
	p := recordPages{T: t, tokens: r.tokens}
	for _, path := range []string{"/compensation-benefits", "/compensation-benefits/new", "/payroll-readiness", "/employee-relations", "/employee-relations/new", "/health-safety", "/compliance-register", "/recruitment", "/hr-audit-log", "/hr-analytics", "/hr/performance-cycle", "/leave/approvals", "/admin-panel/users"} {
		r.hides("rpl", path)
	}
	r.hides("rpl", "/performance-conversation?staff="+r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["cd"]))
	r.hides("rpl", "/performance-conversation?staff="+r.text(`SELECT id FROM staff_profile WHERE user_id = $1`, r.ids["owner"]))
	money := `SELECT (SELECT md5(string_agg(row(w.*)::text, '' ORDER BY w.id)) FROM weekly_fund_request w) || (SELECT md5(string_agg(row(a.*)::text, '' ORDER BY a.id)) FROM advance_request a)`
	was := r.text(money)
	for _, id := range strings.Fields(r.text(`SELECT string_agg(id, ' ') FROM (SELECT id FROM weekly_fund_request WHERE responsible_user <> $1 ORDER BY id LIMIT 5) x`, r.ids["rpl"])) {
		for _, action := range []string{"disburse_advance", "confirm_accountability", "return_accountability"} {
			r.refuses("rpl", "/finance/actions/drawer?action="+action+"&request_id="+id, map[string]string{"amount": "1", "method": "cash", "reference": "x", "reason": "x"}, "")
		}
		for _, step := range []string{"approve", "confirm", "return"} {
			r.refuses("rpl", "/fund-requests/weekly/"+id+"/"+step, map[string]string{"reason": "x"}, "")
		}
		r.refuses("rpl", "/regional/budget/requests/"+id+"/approve", nil, "")
	}
	r.is(was, money)

	// Every file of the program pages that lists schools.
	at := []string{"/regional/program/figures/attention/export?fy=2026&by=school", "/regional/program/figures/core/export?fy=2026&by=school", "/regional/program/figures/ssa/export?fy=2026&by=school"}
	for _, x := range []string{"no-visit", "core-missing", "client-twice", "no-training", "no-cluster", "no-match", "no-ssa", "declining", "low-ssa", "unrelated", "little-change", "no-package", "behind-package", "champions", "not-applied", "overdue", "moved", "unverified"} {
		at = append(at, "/regional/program/gaps/"+x+"/export?fy=2026")
	}
	for _, x := range []string{"priorities", "planning", "execution", "ssa", "core", "clusters", "training", "partners", "departments", "finance", "impact"} {
		at = append(at, "/regional/program/oversight/export?fy=2026&tab="+x)
	}
	named, lists := 0, 0
	for _, path := range at {
		status, rows, _ := p.file("rpl", path)
		if status != 200 {
			t.Errorf("%s answers %d", path, status)
			continue
		}
		column := -1
		for _, row := range rows {
			if i := slices.Index(row, "School ID"); i >= 0 {
				column, lists = i, lists+1
				continue
			}
			if slices.Contains(row, "School") {
				t.Errorf("%s lists schools without their School ID: %v", path, row)
			}
			if column >= 0 && len(row) > column && row[column] != "" {
				named++
			}
		}
	}
	if named == 0 || lists < 20 {
		t.Errorf("%d lists of schools name %d schools by their School ID", lists, named)
	}

	about := "/regional/program/follow-ups/new?about=school:" + school + "&issue=package"
	r.saves("rpl", about, map[string]string{"ask": "correct", "to": r.ids["cd"], "title": "The exact record", "gap": "A gap", "action": "Close it", "expected": "Closed", "urgency": "high", "due_date": r.day(10)})
	root := r.text(`SELECT task_id FROM program_lead.follow_up WHERE region_id = $1::uuid`, r.region)
	r.is("/regional/program/follow-ups/"+root, `SELECT target_route FROM notification WHERE recipient_id = $1 AND target_route LIKE '%' || $2`, r.ids["cd"], root)
	r.shows("cd", "/regional/program/follow-ups/"+root, "The exact record")
	r.saves("cd", "/regional/program/follow-ups/"+root+"/respond", map[string]string{"outcome": "Closed"})
	r.is("/regional/program/follow-ups/"+root, `SELECT DISTINCT target_route FROM notification WHERE recipient_id = $1 AND target_route LIKE '%' || $2`, r.ids["rpl"], root)
	r.hides("cceo", "/regional/program/follow-ups/"+root)
}
