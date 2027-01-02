//go:build integration

package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// assigns gives a school's training to the partner and answers the hand-over.
func (r recordPages) assigns(who, code string) string {
	r.Helper()
	organisation := r.one(`SELECT p.id FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = 'partner@edify.org'`)
	answer, err := screensv1connect.NewPlanningDrawerServiceClient(http.DefaultClient, baseURL).SavePlanningDrawer(context.Background(),
		authed(&screensv1.SavePlanningDrawerRequest{SchoolId: code, Kind: "assign", Values: map[string]string{"partner_id": organisation, "purpose_of_visit": "in_school_training",
			"catalogue_item_id": r.one(`SELECT id FROM activity_catalogue_item WHERE display_name = 'Budgeting'`), "activity_type": "in_school_training",
			"focus_intervention": "financial_health"}}, r.tokens[who]))
	if err != nil || !answer.Msg.GetSaved() {
		r.Fatalf("assigning %s: %v %v", code, err, answer)
	}
	return r.one(`SELECT id FROM partner_assignment WHERE school_id = (SELECT id FROM school WHERE school_id = '` + code + `') ORDER BY created_at DESC LIMIT 1`)
}

// A hand-over made by mistake is undone by the person who made it. The next
// one is delivered, sent back once by the officer who follows it, and then
// verified from Partner Monitoring.
func TestAPartnersWorkIsUndoneReturnedAndVerified(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-601"
	school := r.newSchool("cceo", code, "Second Look Primary School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	mistake := r.assigns("cceo", code)
	r.opensDrawer("cceo", "/planning/recent-changes", "Second Look Primary School")
	r.refused(r.press("pl2", "/planning/undo", "", map[string]string{"changes": "partner:" + mistake}), "not one you made")
	r.refused(r.press("cceo", "/planning/undo", "", nil), "Choose a change to undo")
	r.kept(r.press("cceo", "/planning/undo", "", map[string]string{"changes": "partner:" + mistake}), "")
	r.is(`SELECT count(*) FROM partner_assignment WHERE id = '`+mistake+`' AND status NOT IN ('withdrawn', 'cancelled')`, "0")
	r.refused(r.press("cceo", "/planning/undo", "", map[string]string{"changes": "partner:" + mistake}), "not one you made")

	work := r.assigns("cceo", code)
	r.kept(r.fills("partner", "/partner/assignments/"+work+"/schedule-drawer", map[string]string{"scheduled_date": nextWorkday(4)}), "scheduled")
	id := r.one(`SELECT scheduled_activity_id FROM partner_assignment WHERE id = '` + work + `'`)
	r.comesDue(id)
	at, today := "/partner/activities/"+id, time.Now().Format(time.DateOnly)
	report := map[string]string{"actual_delivery_date": today, "teachers_attended": "7", "leaders_attended": "2", "actual_outcome": "A budget was agreed", "actual_observations": "Well attended"}
	upload := func(page string) {
		r.kept(r.fills("partner", "/activities/"+id+"/evidence", map[string]string{"another_page": "yes", "pages": stageFile(t, r.tokens["partner"], "form.pdf", "application/pdf", paperPDF(page))}), "uploaded")
	}
	r.kept(r.fills("partner", at+"/start", nil), "Activity started")
	r.refused(r.press("cceo", "/partner-oversight/verify?activity_id="+id, "", nil), "not waiting for verification")
	upload("first")
	r.kept(r.fills("partner", at+"/submit", report), "Submitted to Impact Assessment")

	back, verify := "/partner-oversight/return?activity_id="+id, "/partner-oversight/verify?activity_id="+id
	r.declined(r.press("cceo1", back, "", map[string]string{"comment": "Not mine"}))
	r.refused(r.fills("cceo", back, map[string]string{"comment": ""}), "Say why the work is going back")
	r.kept(r.fills("cceo", back, map[string]string{"comment": "The form names another school"}), "")
	upload("second")
	r.kept(r.fills("partner", at+"/submit", report), "Submitted to Impact Assessment")
	r.refused(r.fills("cceo", verify, map[string]string{"salesforce_id": ""}), "Enter the Salesforce Activity ID")
	r.kept(r.fills("cceo", verify, map[string]string{"salesforce_id": "TS-700601"}), "Verified and confirmed")
	r.refused(r.press("cceo", verify, "", map[string]string{"salesforce_id": "TS-700602"}), "not waiting for verification")
	r.is(`SELECT salesforce_activity_id || ' ' || ia_verification_status FROM activity WHERE id = '`+id+`'`, "TS-700601 confirmed")
}

// Work past its day is asked about once by the officer's own lead.
func TestPastDueWorkIsAskedAbout(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-602"
	school := r.newSchool("cceo", code, "Past Due Primary School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	visit := r.plansVisit("cceo", code)
	ask := "/dashboard/notify-past-due/" + visit + "/"
	r.refused(r.press("pl1", ask, "", nil), "only while it is still past due")
	r.put(`UPDATE activity SET planned_date = current_date - 3, scheduled_date = now() - interval '3 days' WHERE id = '` + visit + `'`)
	r.refused(r.press("pl2", ask, "", nil), "Only the officer's Programme Lead")
	r.declined(r.press("cd", ask, "", nil))
	r.kept(r.fills("pl1", ask, nil), "Sent to")
	r.told("cceo", "pl_activity_overdue_reminder", visit, 1)
	risk := "/team-planning-oversight/detail?activity_id=" + visit
	r.declined(r.press("cceo", risk, "", map[string]string{"risk": "overdue"}))
	r.kept(r.fills("pl1", risk, map[string]string{"note": "The school is waiting"}), "")
	r.is(`SELECT count(*) FROM team_action WHERE related_activity_id = '`+visit+`'`, "1")
	r.refused(r.fills("pl1", risk, map[string]string{"note": "Still waiting"}), "Already sent")
	r.is(`SELECT count(*) FROM team_action WHERE related_activity_id = '`+visit+`'`, "1")
}

// What an Admin settles: old notices, a policy question, and an activity whose
// type could not be told.
func TestAnAdminSettlesOldRecordsAndMappings(t *testing.T) {
	r := asPeople(t)
	r.put(`INSERT INTO admin_system_incident (id, created_at, updated_at, reference, signature, title, category, severity, status, affected_route, affected_component, affected_roles, detail,
  samples, occurrence_count, first_detected_at, last_detected_at, reopened_count, resolved_at)
VALUES ('rest-inc', now(), now(), 'INC-REST', 'rest', 'Old outage', 'outage', 'low', 'resolved', '', '', '[]', '{}', '[]', 1, now() - interval '60 days', now() - interval '60 days', 0, now() - interval '50 days')`)
	clear(t, `DELETE FROM admin_system_incident WHERE id = 'rest-inc'`)
	fix := "/data-repair/long_resolved_incidents/apply"
	r.declined(r.press("cd", fix, "", map[string]string{"reason": "x"}))
	r.opensDrawer("admin", fix, "INC-REST: Old outage")
	r.refused(r.fills("admin", fix, nil), "requires a reason")
	r.kept(r.fills("admin", fix, map[string]string{"reason": "Closed long ago"}), "verification found none left")
	r.is(`SELECT status FROM admin_system_incident WHERE id = 'rest-inc'`, "closed")
	r.logged("admin", "long_resolved_incidents", "admin_ops.repair.applied")

	work := r.one(`SELECT a.id FROM activity a WHERE a.deleted_at IS NULL AND a.activity_type = 'school_visit' ORDER BY a.id LIMIT 1`)
	was := r.one(`SELECT COALESCE(catalogue_item_id, '') FROM activity WHERE id = '` + work + `'`)
	r.put(`INSERT INTO activity_catalogue_review_queue (id, created_at, updated_at, review_kind, source_model, source_record_id, source_value, candidate_codes, status, resolution_note)
VALUES ('rest-map', now(), now(), 'historical_mapping', 'activities.Activity', '` + work + `', 'a visit', '{}', 'needs_review', '')`)
	clear(t, `DELETE FROM activity_catalogue_review_queue WHERE id = 'rest-map'`, `UPDATE activity SET catalogue_item_id = NULLIF('`+was+`', '') WHERE id = '`+work+`'`)
	settle := "/settings/activity-catalogue/reviews/rest-map/resolve"
	item := r.one(`SELECT stable_code FROM activity_catalogue_item WHERE workflow_kind = 'school_visit' AND status = 'active' ORDER BY stable_code LIMIT 1`)
	r.declined(r.press("ia", settle, "", map[string]string{"stable_code": item, "resolution_note": "x"}))
	r.refused(r.press("admin", settle, "", map[string]string{"stable_code": item}), "resolution note is required")
	r.kept(r.fills("admin", settle, map[string]string{"stable_code": item, "resolution_note": "The register says so"}), "Mapped to")
	r.is(`SELECT i.stable_code FROM activity a JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id WHERE a.id = '`+work+`'`, item)
	r.logged("admin", "rest-map", "activity_catalogue_review_resolved")

	r.put(`INSERT INTO document_comment (id, created_at, updated_at, author_id, author_role, author_country, body, status, response, document_id, version_id)
SELECT 'rest-note', now(), now(), '` + userIDOf(t, "cceo@edify.org") + `', 'CCEO', 'Uganda', 'Does this cover weekends?', 'submitted', '', document_id, id FROM document_version ORDER BY id LIMIT 1`)
	clear(t, `DELETE FROM document_comment WHERE id = 'rest-note'`)
	reply := "/policy-compliance/comments/rest-note"
	r.declined(r.press("cceo1", reply, "", map[string]string{"response": "Yes"}))
	r.refused(r.fills("hr", reply, map[string]string{"response": ""}), "Write a response")
	r.kept(r.fills("hr", reply, map[string]string{"response": "Yes, it does", "resolve": "on"}), "Response sent")
	r.is(`SELECT status || ' ' || response FROM document_comment WHERE id = 'rest-note'`, "resolved Yes, it does")
	r.told("cceo", "documents.comment_response", "rest-note", 1)
}

// A sample that did not hold up keeps its activity out of the figures until
// somebody says what was corrected.
func TestADisputedSampleIsResolved(t *testing.T) {
	r := asPeople(t)
	work := r.one(`SELECT a.id FROM activity a JOIN school s ON s.id = a.school_id WHERE a.deleted_at IS NULL AND s.deleted_at IS NULL AND a.delivery_type = 'staff' ORDER BY a.id LIMIT 1`)
	mine := []string{`DELETE FROM ia_verification_sample WHERE id = 'rest-sample'`, `DELETE FROM ia_verification_history WHERE id = 'rest-hist'`}
	clear(t, mine...)
	r.put(`INSERT INTO ia_verification_history (id, created_at, updated_at, verified_by, verified_at, analytics_included, activity_id)
VALUES ('rest-hist', now(), now(), 'somebody', now(), true, '`+work+`')`,
		`INSERT INTO ia_verification_sample (id, created_at, updated_at, subject_type, method, status, outcome_note, original_verifier, activity_id, sampled_at, sampled_by)
VALUES ('rest-sample', now(), now(), 'activity', 'desk', 'pending', '', 'somebody', '`+work+`', now(), 'test')`)
	at := "/ia/samples/rest-sample/"
	counted := `SELECT bool_and(analytics_included)::text FROM ia_verification_history WHERE activity_id = '` + work + `'`
	r.refused(r.press("ia", at+"resolve", "", map[string]string{"note": "Too soon"}), "Only a disputed activity sample")
	r.refused(r.fills("ia", at+"outcome", map[string]string{"status": "disputed"}), "did not hold up")
	r.kept(r.fills("ia", at+"outcome", map[string]string{"status": "disputed", "note": "No register"}), "excluded from analytics")
	r.is(counted, "false")
	r.declined(r.press("cceo", at+"resolve", "", map[string]string{"note": "Found"}))
	r.refused(r.fills("ia", at+"resolve", nil), "what was corrected")
	r.kept(r.fills("ia", at+"resolve", map[string]string{"note": "The register was found"}), "counts again")
	r.is(counted, "true")
	r.refused(r.press("ia", at+"resolve", "", map[string]string{"note": "Again"}), "already resolved")
}

// Schools are matched to an officer together, and a recommended business case
// is accepted once.
func TestSchoolsAreMatchedAndACaseAccepted(t *testing.T) {
	r := asPeople(t)
	one, two := r.newSchool("cceo", "JRN-603", "Matched One School"), r.newSchool("cceo", "JRN-604", "Hilltop Second Academy")
	to := r.staffOf("cceo2")
	both := "/schools/bulk-match-staff?school_ids=" + one + "," + two
	r.declined(r.press("partner", both, "", map[string]string{"staff_id": to, "school_ids": one}))
	r.kept(r.fills("ia", both, map[string]string{"staff_id": to}), "Successfully matched 2 schools")
	r.is(`SELECT string_agg(DISTINCT account_owner_id, ',') FROM school WHERE id IN ('`+one+`', '`+two+`')`, to)

	r.put(`INSERT INTO bt_case (id, created_at, updated_at, source, environment, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id)
VALUES ('rest-case', now(), now(), 'test', 'production', 'recommended', '2027', '', '', '', '` + one + `')`)
	clear(t, `DELETE FROM bt_case WHERE id = 'rest-case'`)
	accept := "/business-transformation/cases/rest-case/triage"
	r.refused(r.press("business-transformation", accept, "", nil), "authorized Business Transformation or country owner")
	r.kept(r.fills("cd", accept, nil), "triage decision saved")
	r.is(`SELECT status || ' ' || triage_decision FROM bt_case WHERE id = 'rest-case'`, "active accept")
	r.declined(r.press("cd", accept, "", nil))
}
