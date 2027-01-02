//go:build integration

package integration

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// paperPDF is a one-page PDF with words on it, which a reader can open.
func paperPDF(words string) []byte {
	var out bytes.Buffer
	at := []int{}
	add := func(body string) {
		at = append(at, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(at), body)
	}
	out.WriteString("%PDF-1.4\n")
	text := "BT /F1 12 Tf 72 720 Td (" + words + ") Tj ET"
	add("<</Type/Catalog/Pages 2 0 R>>")
	add("<</Type/Pages/Kids[3 0 R]/Count 1>>")
	add("<</Type/Page/Parent 2 0 R/MediaBox[0 0 595 842]/Contents 4 0 R/Resources<</Font<</F1 5 0 R>>>>>>")
	add(fmt.Sprintf("<</Length %d>>\nstream\n%s\nendstream", len(text), text))
	add("<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>")
	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(at)+1)
	for _, n := range at {
		fmt.Fprintf(&out, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&out, "trailer<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(at)+1, start)
	return out.Bytes()
}

// allScores is the eight areas at one score, but for those named.
func allScores(score string, but map[string]string) map[string]string {
	out := map[string]string{}
	for _, area := range []string{"christlike_behaviour", "exposure_to_word_of_god", "financial_health", "leadership", "government_requirement", "learning_environment",
		"teaching_environment", "enrolment"} {
		out["score_"+area] = score
	}
	for area, own := range but {
		out["score_"+area] = own
	}
	return out
}

// A partner turns an assignment down with a reason, and the officer who made
// it says once what happens next.
func TestAnAssignmentTurnedDownIsDecided(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-611"
	school := r.newSchool("cceo", code, "Turned Down Primary School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	work := r.assigns("cceo", code)
	decide := "/partner-oversight/resolve?assignment_id=" + work
	r.refused(r.press("cceo", decide, "", map[string]string{"resolution": "staff_delivery"}), "Only work a Partner has returned")
	r.kept(r.fills("partner", "/partner/assignments/"+work+"/return-drawer", map[string]string{"reason_category": "distance", "reason": "Too far from our nearest trainer"}), "")
	r.opensDrawer("cceo", decide, "Too far from our nearest trainer", "Staff will deliver the support")
	r.refused(r.press("cceo", decide, "", nil), "Choose what happens")
	r.declined(r.press("cceo1", decide, "", map[string]string{"resolution": "staff_delivery"}))
	r.kept(r.fills("cceo", decide, map[string]string{"resolution": "staff_delivery", "note": "We will go"}), "Decision recorded")
	r.kept(r.press("cceo", decide, "", map[string]string{"resolution": "support_closed"}), "Decision recorded")
	r.is(`SELECT resolution || ' ' || resolution_note FROM partner_assignment WHERE id = '`+work+`'`, "staff_delivery We will go")
	r.logged("cceo", work, "partner.assignment_return_resolved")
}

// A partner's SSA visit is completed by the officer who follows it, with the
// eight scores, the enrolment and the Salesforce ID in one save.
func TestAPartnersAssessmentIsRecorded(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-612"
	school := r.newSchool("cceo", code, "Assessed Together School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	work := r.assigns("cceo", code)
	r.kept(r.fills("partner", "/partner/assignments/"+work+"/schedule-drawer", map[string]string{"scheduled_date": nextWorkday(4)}), "scheduled")
	id := r.one(`SELECT scheduled_activity_id FROM partner_assignment WHERE id = '` + work + `'`)
	r.comesDue(id)
	complete := "/activities/" + id + "/partner-ssa-complete"
	r.refused(r.press("cceo", complete, "", nil), "Only Impact Assessment or the staff member monitoring")
	r.put(`UPDATE activity SET purpose_type = 'ssa_support' WHERE id = '` + id + `'`)
	r.refused(r.press("cceo", complete, "", nil), "must submit the completed SSA evidence")
	r.put(`UPDATE activity SET status = 'awaiting_ia_verification', actual_delivery_date = current_date, submitted_to_ia_at = now() WHERE id = '` + id + `'`)
	r.kept(r.fills("partner", "/activities/"+id+"/evidence", map[string]string{"pages": stageFile(t, r.tokens["partner"], "form.pdf", "application/pdf", paperPDF("scores"))}), "uploaded")
	r.declined(r.press("cceo1", complete, "", map[string]string{"salesforce_id": "TS-700612"}))
	r.put(`UPDATE ssa_record SET deleted_at = now() WHERE school_id = '` + school + `'`)
	given := allScores("6", map[string]string{"leadership": "11"})
	given["enrollment"], given["salesforce_id"] = "411", "TS-700612"
	r.refused(r.fills("cceo", complete, given), "10")
	given["score_leadership"] = "8"
	r.kept(r.fills("cceo", complete, given), "")
	r.is(`SELECT a.status || ' ' || a.salesforce_activity_id || ' ' || s.enrollment FROM activity a JOIN school s ON s.id = a.school_id WHERE a.id = '`+id+`'`, "ia_verified TS-700612 411")
	r.is(`SELECT count(*) || ' ' || max(c.score) FROM ssa_record r JOIN ssa_score c ON c.ssa_record_id = r.id WHERE r.deleted_at IS NULL AND r.school_id = '`+school+`'`, "8 8")
}

// The learning results of a OneTest visit are recorded from the visit.
func TestAVisitsLearningResultsAreRecorded(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-613"
	school := r.newSchool("cceo", code, "Learning Results School")
	clear(t, `DELETE FROM impact_learning_result WHERE school_id = '`+school+`'`)
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	visit := r.plansVisit("cceo", code)
	at := "/my-plan/" + visit + "/learning-results"
	r.opensDrawer("cceo", at, "recorded from a delivered OneTest visit")
	r.put(`UPDATE activity SET costing_profile_snapshot = 'ONETEST', status = 'completed', actual_delivery_date = current_date WHERE id = '` + visit + `'`)
	result := map[string]string{"grade_level": "P6", "subject": "Literacy", "learners_tested": "40", "mean_score": "52", "max_score": "100", "learners_proficient": "41"}
	r.declined(r.press("cceo1", at, "", result))
	r.refused(r.fills("cceo", at, result), "cannot exceed learners tested")
	result["learners_proficient"] = "18"
	r.kept(r.fills("cceo", at, result), "Literacy results recorded")
	r.is(`SELECT concat_ws(' ', grade_level, subject, learners_tested, learners_proficient, verification_status) FROM impact_learning_result WHERE school_id = '`+school+`'`, "P6 Literacy 40 18 pending")
}

// Scores that look wrong go back to the person who collected them.
func TestScoresAreReturnedToTheirCollector(t *testing.T) {
	r := asPeople(t)
	school := r.newSchool("cceo", "JRN-614", "Returned Scores School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	record := r.one(`SELECT id FROM ssa_record WHERE school_id = '` + school + `'`)
	r.put(`UPDATE ssa_record SET verification_status = 'pending' WHERE id = '` + record + `'`)
	at := "/ssa/verification/" + record + "/return-drawer"
	r.declined(r.press("cceo", at, "", map[string]string{"reason": "x"}))
	r.refused(r.fills("ia", at, nil), "Say what needs correcting")
	r.kept(r.fills("ia", at, map[string]string{"reason": "Leadership was scored twice"}), "")
	r.is(`SELECT verification_status FROM ssa_record WHERE id = '`+record+`'`, "returned")
}

// A Core school that has met every requirement becomes a Champion; one that
// has not cannot.
func TestACoreSchoolBecomesAChampion(t *testing.T) {
	r := asPeople(t)
	ready, short := r.newSchool("cceo", "JRN-615", "Champion Ready School"), r.newSchool("cceo", "JRN-616", "Almost There Academy")
	const both = `('JRN-615', 'JRN-616')`
	clear(t, `DELETE FROM core_activity_slot WHERE school_id IN `+both, `DELETE FROM core_school_profile WHERE school_id IN `+both, `DELETE FROM core_plan WHERE school_id IN `+both)
	r.kept(r.fills("cceo", "/schools/"+ready+"/ssa-entry", allScores("9", nil)), "SSA score saved")
	r.kept(r.fills("cceo", "/schools/"+short+"/ssa-entry", allScores("9", map[string]string{"leadership": "5"})), "SSA score saved")
	r.put(`UPDATE school SET school_type = 'core' WHERE school_id IN `+both, `UPDATE ssa_record SET verification_status = 'confirmed' WHERE school_id IN ('`+ready+`', '`+short+`')`,
		`INSERT INTO core_plan (id, created_at, updated_at, school_id, fy, status, visits_target, trainings_target, visits_completed, trainings_completed, assessment_completed)
SELECT 'rest-' || c, now(), now(), c, '`+fyNow()+`', 'Active', 4, 4, 4, 4, 1 FROM unnest(ARRAY['JRN-615', 'JRN-616']) c`,
		`INSERT INTO core_school_profile (id, created_at, updated_at, school_id, core_start_fy, champion_status, status, core_plan_id)
SELECT 'rest-' || c, now(), now(), c, '`+fyNow()+`', 'Progressing', 'active', 'rest-' || c FROM unnest(ARRAY['JRN-615', 'JRN-616']) c`,
		`INSERT INTO core_activity_slot (id, created_at, updated_at, school_id, intervention, activity_type, sequence_number, status, owner, core_plan_id)
SELECT 'rest-' || c || k || n, now(), now(), c, 'leadership', k, n, 'completed', 'staff', 'rest-' || c
  FROM unnest(ARRAY['JRN-615', 'JRN-616']) c, unnest(ARRAY['visit', 'training']) k, generate_series(1, 4) n`)
	r.opensDrawer("cceo", "/core-schools/JRN-615/champion-review", "Graduation ready")
	r.refused(r.press("cceo", "/core-schools/JRN-616/champion-approve", "", nil), "does not meet every graduation requirement")
	r.refused(r.press("cceo1", "/core-schools/JRN-615/champion-approve", "", nil), "Access Denied")
	r.kept(r.fills("cceo", "/core-schools/JRN-615/champion-approve", map[string]string{"decision": "graduate"}), "graduated to Champion")
	r.is(`SELECT s.school_type || ' ' || p.champion_status FROM school s JOIN core_school_profile p ON p.school_id = s.school_id WHERE s.id = '`+ready+`'`, "champion Champion")
	r.kept(r.fills("cceo", "/core-schools/JRN-616/champion-reject", map[string]string{"decision": "reject"}), "Candidacy proposal rejected")
	r.is(`SELECT champion_status FROM core_school_profile WHERE school_id = 'JRN-616'`, "Not Eligible")
}

// A lead asks an officer to plan for a school nothing is planned for, once;
// and another school is asked to a training already in the plan.
func TestAnUnplannedSchoolIsAskedAboutAndAnotherInvited(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-617"
	school, guest := r.newSchool("cceo", code, "Nobody Has Planned School"), r.newSchool("cceo", "JRN-618", "Late Guest Academy")
	ask := "/planning-monitor/send?gap=no_visit&school_id=" + school + "&fy=" + fyNow()
	r.refused(r.press("cd", ask, "", nil), "belongs to the Programme Lead")
	r.refused(r.press("pl2", ask, "", nil), "no longer has this gap")
	r.kept(r.fills("pl1", ask, map[string]string{"note": "Before the holidays"}), "")
	const asked = `SELECT count(*) FROM team_action WHERE school_id = '%s' AND issue_type = 'planning_school_gap'`
	r.is(fmt.Sprintf(asked, school), "1")
	r.press("pl1", ask, "", nil)
	r.is(fmt.Sprintf(asked, school), "1")

	cluster := r.one(`SELECT cluster_id FROM school WHERE id = '` + school + `'`)
	plan := map[string]string{"catalogue_item_id": r.one(`SELECT id FROM activity_catalogue_item WHERE display_name = 'Budgeting'`), "cluster_id": cluster,
		"invited_school_ids": school, "facilitating_partner_id": "staff"}
	said := ""
	for day := time.Now().AddDate(0, 0, 3); said != "yes" && day.Before(time.Now().AddDate(0, 0, 20)); day = day.AddDate(0, 0, 1) {
		plan["scheduled_date"] = day.Format(time.DateOnly)
		saved := r.fills("cceo", "/clusters/schedule-training-drawer?cluster_id="+cluster, plan)
		if said = saved.GetError(); saved.GetSaved() {
			said = "yes"
		}
	}
	if said != "yes" {
		t.Fatalf("no day took the training: %s", said)
	}
	training := r.one(`SELECT id FROM activity WHERE cluster_id = '` + cluster + `' AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1`)
	clear(t, `UPDATE activity SET deleted_at = now() WHERE id = '`+training+`'`)
	invite := "/my-plan/" + training + "/invite-school"
	r.declined(r.press("cceo1", invite, "", map[string]string{"invite_school_id": guest}))
	r.kept(r.fills("cceo", invite, map[string]string{"invite_school_id": guest}), "invited to this session")
	r.is(`SELECT string_agg(school_id, ',' ORDER BY school_id) FROM cluster_activity_attendance WHERE activity_id = '`+training+`' AND invited`, strings.Join(sorted(school, guest), ","))
}

func sorted(a, b string) []string {
	if a > b {
		return []string{b, a}
	}
	return []string{a, b}
}

// The tick bar's two forms: several schools get a visit on one day, or are
// handed to a partner, in one save.
func TestSeveralSchoolsArePlannedInOneSave(t *testing.T) {
	r := asPeople(t)
	codes := []string{"JRN-621", "JRN-622"}
	const both = `(SELECT id FROM school WHERE school_id IN ('JRN-621', 'JRN-622'))`
	for i, name := range []string{"Together Planned School", "Second Bulk Academy"} {
		r.kept(r.scores("cceo", r.newSchool("cceo", codes[i], name), nil), "SSA score saved")
	}
	clear(t, `UPDATE activity SET deleted_at = now() WHERE school_id IN `+both, `DELETE FROM partner_assignment WHERE school_id IN `+both)
	picked := "?school_ids=" + strings.Join(codes, ",")
	said := ""
	for day := 3; said != "yes" && day < 20; day++ {
		saved := r.fills("cceo", "/planning/bulk-schedule-drawer"+picked, map[string]string{"scheduled_date": time.Now().AddDate(0, 0, day).Format(time.DateOnly), "purpose_of_visit": "donor_visit",
			"activity_purpose_text": "Show the donor both schools"})
		if said = saved.GetError(); saved.GetSaved() {
			said = "yes"
		}
	}
	if said != "yes" {
		t.Fatalf("no day took the visits: %s", said)
	}
	r.is(`SELECT count(*) || ' ' || count(DISTINCT planned_date) FROM activity WHERE deleted_at IS NULL AND school_id IN `+both, "2 1")

	hand := map[string]string{"partner_id": r.one(`SELECT p.id FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = 'partner@edify.org'`), "purpose_of_visit": "in_school_training",
		"training_course_id": r.one(`SELECT id FROM activity_catalogue_item WHERE display_name = 'Budgeting'`), "focus_intervention": "financial_health"}
	r.declined(r.press("accountant", "/planning/bulk-assign-partner-drawer"+picked, "", hand))
	r.kept(r.fills("cceo", "/planning/bulk-assign-partner-drawer"+picked, hand), "")
	r.is(`SELECT string_agg(t.display_name || ' ' || a.focus_intervention, ', ') FROM partner_assignment a JOIN activity_catalogue_item t ON t.id = a.training_course_id WHERE a.school_id IN `+both,
		"Budgeting financial_health, Budgeting financial_health")
}

// The coordinator gives several project schools a visit on one day: each gets
// its own costed work under its project, and nobody else's plan takes it.
func TestSeveralProjectSchoolsArePlannedInOneSave(t *testing.T) {
	r := asPeople(t)
	page, err := r.get("coordinator", "/projects/planning")
	if err != nil {
		t.Fatal(err)
	}
	picked := []string{}
	for _, m := range regexp.MustCompile(`"pickId":"([^"]+)"`).FindAllStringSubmatch(page, -1) {
		if !slices.Contains(picked, m[1]) {
			picked = append(picked, m[1])
		}
	}
	if len(picked) < 2 {
		t.Fatalf("the page offers %d project schools to tick", len(picked))
	}
	picked = picked[:2]
	form := "/projects/planning/bulk-schedule?assignments=" + strings.Join(picked, ",")
	work := `FROM activity a JOIN project_school_assignment p ON p.school_id = a.school_id AND p.project_id = a.project_id
 WHERE a.deleted_at IS NULL AND a.created_at > now() - interval '5 minutes' AND a.purpose_type = 'donor_visit' AND p.id IN ('` + strings.Join(picked, "','") + `')`
	clear(t, `UPDATE activity SET deleted_at = now() WHERE id IN (SELECT a.id `+work+`)`)
	give := func(day int) map[string]string {
		return map[string]string{"scheduled_date": time.Now().AddDate(0, 0, day).Format(time.DateOnly), "purpose_of_visit": "donor_visit"}
	}
	r.declined(r.press("cceo2", form, "", give(3))) // not their schools
	r.declined(r.press("coordinator", form, "", map[string]string{"purpose_of_visit": "donor_visit"}))
	said := ""
	for day := 3; said != "yes" && day < 20; day++ {
		saved := r.fills("coordinator", form, give(day))
		if said = saved.GetError(); saved.GetSaved() {
			said = "yes"
		}
	}
	if said != "yes" {
		t.Fatalf("no day took the visits: %s", said)
	}
	r.is(`SELECT count(DISTINCT a.school_id) || ' ' || count(DISTINCT a.planned_date) `+work, "2 1")
}
