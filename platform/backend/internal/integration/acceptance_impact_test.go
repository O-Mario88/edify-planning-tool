//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The impact office's year: the measures are written by one person and agreed
// by another, a school's results count once someone else confirms them, and a
// report is frozen, reviewed, released, answered and given to donors in that
// order.
func TestAnImpactReportGoesFromTheMeasureToTheDonor(t *testing.T) {
	r := asPeople(t)
	clear(t, `DELETE FROM impact_report_release WHERE report_id IN (SELECT id FROM impact_report WHERE title LIKE 'Journey%')`,
		`DELETE FROM impact_report_recommendation WHERE report_id IN (SELECT id FROM impact_report WHERE title LIKE 'Journey%')`,
		`DELETE FROM impact_report WHERE title LIKE 'Journey%' AND supersedes_id IS NOT NULL`, `DELETE FROM impact_report WHERE title LIKE 'Journey%'`,
		`DELETE FROM impact_edtech_check WHERE deployment_id IN (SELECT id FROM impact_edtech_deployment WHERE notes = 'Journey')`,
		`DELETE FROM impact_edtech_deployment WHERE notes = 'Journey'`, `DELETE FROM impact_learning_result WHERE notes = 'Journey'`,
		`DELETE FROM impact_discipleship_record WHERE notes = 'Journey'`, `DELETE FROM impact_indicator_definition WHERE name LIKE 'Journey%'`,
		`DELETE FROM impact_outcome_area_domain WHERE area_id IN (SELECT id FROM impact_outcome_area WHERE name LIKE 'Journey%')`,
		`DELETE FROM impact_outcome_area WHERE name LIKE 'Journey%'`)
	const framework, evidence = "/ia/framework/", "/ia/school-evidence/"
	today, ahead := time.Now().Format(time.DateOnly), time.Now().AddDate(0, 0, 3).Format(time.DateOnly)

	// The framework: an area, an indicator and what a loan's purpose is
	// measured by.
	area := map[string]string{"name": "Journey leadership", "definition": "Schools are led well", "interventions": "leadership", "change_reason": "First version"}
	r.declined(r.press("cd", framework+"areas/new", "", area))
	r.refused(r.fills("ia", framework+"areas/new", map[string]string{"name": "Journey leadership"}), "needs a name and a definition")
	r.kept(r.fills("ia", framework+"areas/new", area), "saved as a draft")
	areaID := r.newest("impact_outcome_area", `name = 'Journey leadership'`)
	r.kept(r.fills("ia", framework+"areas/"+areaID+"/", map[string]string{"definition": "Schools are led well, by trained leaders"}), "")
	r.declined(r.press("cd", framework+"area/"+areaID+"/review", "", map[string]string{"decision": "approve"}))
	r.kept(r.fills("ia", framework+"area/"+areaID+"/submit", nil), "submitted for review")
	r.declined(r.press("ia", framework+"area/"+areaID+"/review", "", map[string]string{"decision": "approve"}))
	r.kept(r.fills("cd", framework+"area/"+areaID+"/review", map[string]string{"decision": "approve"}), "approved")
	measure := map[string]string{"name": "Journey leaders trained", "level": "outcome", "outcome_area": areaID, "source": "activity", "unit": "points", "calculation": "Average score"}
	r.kept(r.fills("ia", framework+"indicators/new", map[string]string{"name": "Journey leaders trained", "level": "outcome", "outcome_area": areaID, "source": "ssa", "unit": "points", "calculation": "Average score"}), "saved as a draft")
	measureID := r.newest("impact_indicator_definition", `name = 'Journey leaders trained'`)
	r.declined(r.fills("ia", framework+"indicators/"+measureID+"/", measure))
	r.kept(r.fills("ia", framework+"indicator/"+measureID+"/submit", map[string]string{"change_reason": "New measure"}), "submitted for review")
	r.refused(r.fills("cd", framework+"indicator/"+measureID+"/review", map[string]string{"decision": "return"}), "what has to change")
	r.kept(r.fills("cd", framework+"indicator/"+measureID+"/review", map[string]string{"decision": "return", "note": "Say the denominator"}), "returned to its author")
	r.kept(r.fills("ia", framework+"indicators/"+measureID+"/", map[string]string{"denominator": "Schools with two assessments"}), "")
	purpose := framework + "purposes/" + r.one(`SELECT id FROM bt_loan_purpose WHERE active ORDER BY id LIMIT 1`) + "/"
	r.refused(r.fills("ia", purpose, map[string]string{"impact_indicators": "Enrolment"}), "are all required")
	r.kept(r.fills("ia", purpose, map[string]string{"impact_indicators": "Enrolment", "required_evidence": "Land title", "verification_method": "Visit"}), "saved as draft")

	// A school's results: recorded by one person, confirmed by another.
	school := r.one(`SELECT school_id FROM school WHERE deleted_at IS NULL ORDER BY school_id LIMIT 1`)
	result := map[string]string{"school_id": school, "assessed_on": ahead, "grade_level": "P3", "subject": "Literacy", "learners_tested": "30", "mean_score": "55", "max_score": "100", "notes": "Journey"}
	r.refused(r.fills("ia", evidence+"learning/new", result), "future")
	result["assessed_on"] = today
	r.kept(r.fills("ia", evidence+"learning/new", result), "once someone else confirms it")
	learning := evidence + "learning/" + r.newest("impact_learning_result", `notes = 'Journey'`) + "/"
	r.refused(r.fills("cd", learning, map[string]string{"decision": "return"}), "what the recorder needs to correct")
	r.kept(r.fills("cd", learning, map[string]string{"decision": "return", "reason": "The class is wrong"}), "returned to the recorder")
	r.kept(r.fills("ia", learning, map[string]string{"grade_level": "P4"}), "sent for verification")
	r.kept(r.fills("cd", learning, map[string]string{"decision": "confirm"}), "confirmed")
	r.is(`SELECT grade_level || '/' || verification_status FROM impact_learning_result WHERE notes = 'Journey'`, "P4/confirmed")
	r.kept(r.fills("ia", evidence+"discipleship/new", map[string]string{"school_id": school, "observed_on": today, "devotions_per_week": "3", "learners_enrolled": "300", "learners_in_groups": "100", "notes": "Journey"}), "once someone else")
	r.kept(r.fills("cd", evidence+"discipleship/"+r.newest("impact_discipleship_record", `notes = 'Journey'`)+"/", map[string]string{"decision": "confirm"}), "confirmed")
	r.kept(r.fills("ia", evidence+"edtech/new", map[string]string{"school_id": school, "asset_type": "tablet", "quantity": "10", "deployed_on": today, "funding": "grant", "notes": "Journey"}), "once someone else")
	kit := evidence + "edtech/" + r.newest("impact_edtech_deployment", `notes = 'Journey'`)
	r.declined(r.press("ia", kit+"/check", "", map[string]string{"checked_on": today, "units_functional": "9"}))
	r.kept(r.fills("cd", kit+"/", map[string]string{"decision": "confirm"}), "confirmed")
	r.refused(r.fills("ia", kit+"/check", map[string]string{"checked_on": today, "units_functional": "12"}), "cannot exceed the 10")
	r.kept(r.fills("ia", kit+"/check", map[string]string{"checked_on": today, "units_functional": "9"}), "once someone else")

	// The report.
	project := r.one(`SELECT project_id FROM project_school_assignment ORDER BY project_id LIMIT 1`)
	enrolled := r.one(`SELECT id FROM project_school_assignment WHERE project_id = '` + project + `' ORDER BY id LIMIT 1`)
	clear(t, `UPDATE project_school_assignment SET follow_up_due_on = NULL WHERE id = '`+enrolled+`'`)
	if _, err := admin.Exec(context.Background(), `UPDATE project_school_assignment SET follow_up_due_on = '2027-02-01' WHERE id = $1`, enrolled); err != nil {
		t.Fatal(err)
	}
	report := map[string]string{"title": "Journey report", "fy": "2027", "programme_areas": "training", "project": project, "methodology": "Before and after", "limitations": "Few schools"}
	r.kept(r.fills("ia", "/ia/impact-reports/new", report), "Draft saved")
	id := r.newest("impact_report", `title = 'Journey report'`)
	at := "/ia/impact-reports/" + id + "/"
	page := func(who, step string) *screensv1.SaveDrawerResponse { return r.press(who, at, at+step, nil) }
	r.refused(page("ia", "submit"), "before submitting")
	r.kept(r.fills("ia", at+"edit", map[string]string{"findings": "Leaders improved"}), "")
	advice := map[string]string{"text": "Train more leaders", "owner_role": "CountryDirector", "due_date": ahead}
	r.kept(r.fills("ia", at+"recommendations/new", advice), "Recommendation added")
	advice["text"] = "One too many"
	r.kept(r.fills("ia", at+"recommendations/new", advice), "Recommendation added")
	extra := r.one(`SELECT id FROM impact_report_recommendation WHERE report_id = '` + id + `' AND text = 'One too many'`)
	r.kept(r.press("ia", at+"recommendations/"+extra+"/remove", "", nil), "")
	advised := at + "recommendations/" + r.one(`SELECT id FROM impact_report_recommendation WHERE report_id = '`+id+`'`)
	r.refused(page("cd", "release/leadership"), "not available")
	r.kept(page("ia", "submit"), "frozen")
	r.declined(r.press("ia", at+"edit", "", report))
	r.declined(r.press("ia", at+"review", "", map[string]string{"decision": "approve"}))
	r.refused(r.fills("cd", at+"review", map[string]string{"decision": "return"}), "what the author needs to change")
	r.kept(r.fills("cd", at+"review", map[string]string{"decision": "approve", "note": "Sound"}), "Report reviewed")
	r.declined(r.press("cd", advised, "", map[string]string{"status": "accepted"}))
	r.declined(r.press("cd", at+"release/donor", "", nil))
	r.kept(page("cd", "release/leadership"), "Released to country leadership")
	r.refused(r.fills("cd", advised, map[string]string{"status": "rejected"}), "rejected or deferred")
	r.kept(r.fills("cd", advised, map[string]string{"status": "in_progress", "response": "From January"}), "Response recorded")
	r.kept(r.fills("cd", at+"release/donor", map[string]string{"note": "For the donor"}), "an RVP approves it")
	donor := at + "releases/" + r.newest("impact_report_release", `report_id = '`+id+`' AND audience = 'donor'`)
	r.declined(r.press("cd", donor, "", map[string]string{"decision": "approve"}))
	r.refused(r.fills("rvp", donor, map[string]string{"decision": "decline"}), "why the donor version is declined")
	r.kept(r.fills("rvp", donor, map[string]string{"decision": "approve"}), "")
	r.is(`SELECT string_agg(audience || ':' || status, ' ' ORDER BY audience) FROM impact_report_release WHERE report_id = '`+id+`'`, "donor:released leadership:released")
	for _, file := range []string{at + "annex.csv", donor + "/download"} {
		if code, rows, _ := r.file("ia", file); code != 200 || len(rows) < 2 {
			t.Errorf("%s: %d with %d rows", file, code, len(rows))
		}
	}

	// Each school's brief goes to the person who owns the school, who says when
	// it was shared and what was said.
	r.kept(r.fills("cd", at+"release/schools", nil), "")
	brief := r.newest("impact_report_release", `report_id = '`+id+`' AND audience = 'school'`)
	owner := r.one(`SELECT split_part(u.email, '@', 1) FROM impact_report_release x JOIN school s ON s.id = x.school_id JOIN staff_profile sp ON sp.id = s.account_owner_id JOIN "user" u ON u.id = sp.user_id WHERE x.id = '` + brief + `'`)
	shared := func(who, on string) *screensv1.SaveDrawerResponse {
		return r.press(who, "/impact-briefs/"+brief+"/", "/impact-briefs/"+brief+"/shared", map[string]string{"shared_on": on, "school_response": "They will train the deputy"})
	}
	r.refused(shared(owner, ahead), "cannot be in the future")
	r.declined(shared("pl4", today))
	r.kept(shared(owner, today), "")
	r.shows(owner, "/impact-briefs/"+brief+"/", "They will train the deputy")

	// A correction is a new version; the old one stays as it was.
	r.kept(page("ia", "correct"), "")
	r.refused(page("ia", "correct"), "already open")
	r.is(`SELECT string_agg(version || ':' || status, ' ' ORDER BY version) FROM impact_report WHERE title = 'Journey report'`, "1:released 2:draft")
	at = "/ia/impact-reports/" + r.newest("impact_report", `title = 'Journey report'`) + "/"
	r.kept(page("ia", "withdraw"), "")
}
