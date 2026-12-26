//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// Extra work, from the lead's instruction to the checked result.
func TestExtraWorkGoesFromTheInstructionToTheCheck(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM hr_extra_assignment`)
	give := map[string]string{"assignee_id": userIDOf(t, "cceo@edify.org"), "due_date": time.Now().AddDate(0, 0, 9).Format(time.DateOnly),
		"title": "Journey survey", "instruction": "Visit three markets", "category": "operational_support"}
	r.declined(r.press("cceo", "/extra-work/assign-drawer", "", give))
	r.kept(r.fills("pl1", "/extra-work/assign-drawer", give), "")
	id := r.newest("hr_extra_assignment", `title = 'Journey survey'`)
	at := "/extra-work/" + id + "/"
	r.shows("cceo", "/extra-work", "Journey survey")
	r.declined(r.press("cceo1", at+"start", "", nil))
	r.kept(r.press("cceo", at+"acknowledge", "", nil), "")
	r.kept(r.fills("cceo", at+"start", nil), "")
	r.kept(r.fills("cceo", at+"submit", map[string]string{"outcome": "Two markets done", "evidence_note": "Photos sent"}), "")
	r.declined(r.press("cceo", at+"verify", "", nil))
	r.declined(r.press("pl2", at+"verify", "", nil))
	r.declined(r.press("pl1", at+"return", "", nil))
	r.kept(r.fills("pl1", at+"return", map[string]string{"reason": "One market is missing"}), "")
	r.kept(r.fills("cceo", at+"submit", map[string]string{"outcome": "All three done", "evidence_note": "Photos sent"}), "")
	r.kept(r.fills("pl1", at+"verify", nil), "")
	r.declined(r.press("pl1", at+"verify", "", nil))
	r.is(`SELECT status FROM hr_extra_assignment WHERE id = '`+id+`'`, "verified")
}

// A story of change, told by an officer and judged by Impact Assessment.
func TestAStoryOfChangeIsToldAndJudged(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM mscs_story`)
	story := map[string]string{"title": "Journey story", "story_date": time.Now().Format(time.DateOnly), "narrative": "A head teacher changed the day", "school_id": r.one(`SELECT id FROM school WHERE account_owner_id = '` + r.staffOf("cceo") + `' LIMIT 1`)}
	tell := func(who string) *screensv1.SaveDrawerResponse {
		return r.press(who, "/my-targets", "/my-targets/mscs", story)
	}
	r.kept(tell("cceo"), "submitted for review")
	id := r.newest("mscs_story", `title = 'Journey story'`)
	at := "/ia/stories/" + id + "/"
	r.shows("ia", "/ia/stories/", "Journey story")
	r.declined(r.press("cceo", at, "", map[string]string{"decision": "approve", "intervention": "leadership"}))
	r.shows("cd", "/ia/stories/", "Journey story")
	r.declined(r.press("cd", at, "", map[string]string{"decision": "approve", "intervention": "leadership"}))
	r.opensDrawer("ia", at, "A head teacher changed the day")
	r.refused(r.press("ia", at, "", map[string]string{"decision": "approve"}), "Tag the outcome area")
	r.refused(r.press("ia", at, "", map[string]string{"decision": "return"}), "needs a reason")
	r.kept(r.fills("ia", at, map[string]string{"decision": "return", "note": "Say when it changed"}), "returned")
	r.told("cceo", "mscs.story_reviewed", id, 1)
	r.logged("ia", id, "mscs.story_returned")
	r.refused(r.press("ia", at, "", map[string]string{"decision": "approve", "intervention": "leadership"}), "only a submitted story")

	story["title"] = "Journey story again"
	r.kept(tell("cceo"), "submitted for review")
	id = r.newest("mscs_story", `title = 'Journey story again'`)
	r.kept(r.fills("ia", "/ia/stories/"+id+"/", map[string]string{"decision": "approve", "intervention": "leadership"}), "approved")
	r.is(`SELECT status || '/' || intervention || '/' || country FROM mscs_story WHERE id = '`+id+`'`, "approved/leadership/Uganda")
}

// A bad record is taken by one person and closed.
func TestADataIssueIsTakenAndResolved(t *testing.T) {
	r := asPeople(t)
	at := "/data-quality/issue/" + r.one(`SELECT id FROM data_quality_issue WHERE status = 'open' ORDER BY id LIMIT 1`)
	r.declined(r.press("cceo19", at+"/assign", "", nil))
	r.kept(r.fills("ia", at+"/assign", nil), "assigned to you")
	r.kept(r.fills("ia", at+"/resolve", nil), "resolved")
	r.refused(r.press("ia", at+"/resolve", "", nil), "already resolved")
}

// A fault of the system is owned, then closed.
func TestASystemIncidentIsOwnedAndClosed(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM admin_system_incident WHERE id = 'journeyincident01'`)
	r.is(`INSERT INTO admin_system_incident (created_at, updated_at, id, reference, signature, title, category, severity, status, affected_route, affected_component, affected_roles, detail,
 samples, occurrence_count, first_detected_at, last_detected_at, reopened_count) VALUES (now(), now(), 'journeyincident01', 'INC-JOURNEY', 'journey', 'Journey fault', 'error', 'high', 'open', '/x', '', '[]', '{}', '[]', 1, now(), now(), 0)
 RETURNING status`, "open")
	at := "/admin-ops/incidents/journeyincident01/"
	r.declined(r.press("cd", at+"acknowledge", "", nil))
	r.kept(r.fills("admin", at+"acknowledge", nil), "acknowledged")
	r.kept(r.fills("admin", at+"resolve", map[string]string{"note": "Restarted"}), "resolved")
	r.declined(r.press("admin", at+"resolve", "", nil))
}

// Next year's prices start from this year's.
func TestNextYearsPricesStartFromThisYears(t *testing.T) {
	r := asPeople(t)
	const from = "/cost-settings/carry-forward?fy=2027"
	r.declined(r.press("cceo", from, "", nil))
	r.declined(r.press("admin", from, "", nil))
	r.declined(r.press("cd", from, "", nil)) // FY2027 has its card.
	// Without one, it starts from FY2026's.
	made := `(SELECT id FROM cost_catalogue WHERE created_at >= '` + time.Now().UTC().Format(time.RFC3339Nano) + `')`
	held := `UPDATE cost_catalogue SET fy = CASE fy WHEN '2027' THEN '2026' ELSE '2027' END`
	clear(t,
		`DELETE FROM cost_setting WHERE catalogue_id IN `+made, `DELETE FROM cost_catalogue WHERE id IN `+made, held)
	if _, err := admin.Exec(context.Background(), held); err != nil {
		t.Fatal(err)
	}
	r.kept(r.fills("cd", from, nil), "rate card prepared from FY2026")
	r.refused(r.press("cd", from, "", nil), "already has a published")
	if got := r.one(`SELECT count(*) FROM cost_setting WHERE catalogue_id IN ` + made); got == "0" {
		t.Error("the new card holds no rate")
	}
}

// Two records of one visit: Impact Assessment looks and decides.
func TestATwiceRecordedVisitIsDecided(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM ia_duplicate_activity`)
	pair := `SELECT string_agg(id, ',') FROM (SELECT id FROM activity WHERE deleted_at IS NULL AND activity_type LIKE '%visit%' ORDER BY id LIMIT 2) x`
	r.is(`INSERT INTO ia_duplicate_activity (created_at, updated_at, id, status, reason, activity_id, duplicate_of_id)
 SELECT now(), now(), 'journeydup000001', 'potential', 'Same day', split_part(p.p, ',', 1), split_part(p.p, ',', 2) FROM (`+pair+`) p(p) RETURNING status`, "potential")
	r.declined(r.press("cceo", "/ia/duplicates/journeydup000001/ignore", "", nil))
	r.kept(r.fills("ia", "/ia/duplicates/journeydup000001/ignore", nil), "ignored")
	r.refused(r.press("ia", "/ia/duplicates/journeydup000001/ignore", "", nil), "already ignored")
}
