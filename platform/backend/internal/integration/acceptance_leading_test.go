//go:build integration

package integration

import (
	"testing"
	"time"
)

// What leaders say to those they lead: the Regional Lead coaches a Program
// Lead and watches a training, the lead answers and passes the critique on, a
// lead coaches an officer and follows up, and the month's report goes to the
// Regional Vice President. Nothing is read before it is shared, and nothing
// shared is rewritten.
func TestCoachingGoesFromTheRegionToTheOfficer(t *testing.T) {
	r := asPeople(t)
	const engagements, coaching, feedback, reports = "/cce-leadership/engagements", "/cce-leadership/coaching", "/cce-leadership/feedback", "/cce-leadership/reports"
	today, ahead := time.Now().Format(time.DateOnly), time.Now().AddDate(0, 0, 5).Format(time.DateOnly)
	clear(t, `DELETE FROM cce_cceo_coaching WHERE subject LIKE 'Journey%' OR source_engagement_id IN (SELECT id FROM cce_regional_engagement WHERE subject LIKE 'Journey%')`,
		`DELETE FROM cce_regional_engagement WHERE subject LIKE 'Journey%'`, `DELETE FROM cce_regional_report WHERE sections::text LIKE '%Journey%'`)

	talk := map[string]string{"kind": "pl_coaching", "program_lead_ids": "", "held_on": ahead, "subject": "Journey coaching", "notes": "Spoke about pace"}
	r.refused(r.press("cd", engagements+"/new", "", talk), "do not have permission")
	r.refused(r.fills("regional-lead", engagements+"/new", talk), "once it has happened")
	talk["held_on"] = today
	r.refused(r.fills("regional-lead", engagements+"/new", talk), "Choose the Programme Lead you met")
	talk["program_lead_ids"] = r.staffOf("pl1")
	r.kept(r.fills("regional-lead", engagements+"/new", talk), "Engagement recorded")
	id := r.newest("cce_regional_engagement", `subject = 'Journey coaching'`)
	r.lacks("pl1", coaching, "Journey coaching")
	r.kept(r.fills("regional-lead", engagements+"/"+id, map[string]string{"agreed_actions": "Two visits each week"}), "Engagement saved")
	r.kept(r.press("regional-lead", engagements+"/"+id+"/share", "", nil), "asked to acknowledge")
	r.refused(r.press("regional-lead", engagements+"/"+id, "", talk), "can no longer be changed")
	r.refused(r.press("regional-lead", engagements+"/"+id+"/share", "", nil), "already shared")
	r.shows("pl1", coaching, "Journey coaching")
	r.declined(r.press("pl2", coaching+"/"+id, "", map[string]string{"response": "Mine"}))
	r.refused(r.fills("pl1", coaching+"/"+id, nil), "Say what you will do")
	r.kept(r.fills("pl1", coaching+"/"+id, map[string]string{"response": "From Monday"}), "Coaching acknowledged")

	// The training watched.
	const code = "JRN-301"
	school := r.newSchool("cceo", code, "Observed Primary School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	training, _ := r.plansTraining("cceo", code, "financial_health")
	seen := map[string]string{"kind": "training_observation", "held_on": today, "activity_id": training, "program_lead_ids": r.staffOf("pl1"), "subject": "Journey observation",
		"recommendation": "strengthen", "feedback": "Good songs, few examples", "share_now": "on"}
	for _, score := range []string{"biblical_integration", "need_alignment", "facilitation", "participation", "application"} {
		seen["rating_"+score] = "3"
	}
	r.kept(r.press("regional-lead", engagements+"/new?kind=training_observation", "", seen), "shared with the Programme Lead")
	id = r.newest("cce_regional_engagement", `activity_id = '`+training+`'`)
	r.shows("pl1", feedback, "Observed Primary School")
	r.refused(r.press("pl1", feedback+"/"+id+"/pass", "", nil), "before passing it on")
	r.refused(r.fills("pl1", feedback+"/"+id, nil), "what you will change")
	r.kept(r.fills("pl1", feedback+"/"+id, map[string]string{"response": "More examples"}), "Regional Lead has been told")
	r.kept(r.press("pl1", feedback+"/"+id+"/pass", "", nil), "passed to the officer")
	r.refused(r.press("pl1", feedback+"/"+id+"/pass", "", nil), "already passed")
	passed := r.newest("cce_cceo_coaching", `source_engagement_id = '`+id+`'`)
	r.kept(r.fills("cceo", "/my-coaching/"+passed, map[string]string{"response": "I will prepare three"}), "")

	// The lead and the officer.
	own := map[string]string{"cceo_staff_id": r.staffOf("cceo"), "kind": "one_to_one", "held_on": today, "subject": "Journey one-to-one", "strengths": "Kind", "follow_up_due": ahead}
	r.refused(r.fills("pl1", "/team/coaching/new", own), "actions agreed before setting")
	own["agreed_actions"] = "Plan on Fridays"
	r.kept(r.fills("pl1", "/team/coaching/new", own), "Coaching recorded")
	note := "/team/coaching/" + r.newest("cce_cceo_coaching", `subject = 'Journey one-to-one'`)
	mine := "/my-coaching/" + note[len("/team/coaching/"):]
	r.lacks("cceo", "/my-coaching", "Journey one-to-one")
	r.declined(r.press("cceo", mine, "", map[string]string{"response": "Early"}))
	r.kept(r.fills("pl1", note, map[string]string{"growth_areas": "Time"}), "")
	r.kept(r.press("pl1", note+"/share", "", nil), "")
	r.shows("cceo", "/my-coaching", "Journey one-to-one")
	r.kept(r.fills("cceo", mine, map[string]string{"response": "I will plan"}), "")
	r.refused(r.press("cceo", mine, "", map[string]string{"response": "Again"}), "already acknowledged")
	r.refused(r.fills("pl1", note+"/follow-up", nil), "what you found")
	r.kept(r.fills("pl1", note+"/follow-up", map[string]string{"follow_up_note": "Done twice"}), "")
	r.refused(r.press("pl1", note+"/follow-up", "", map[string]string{"follow_up_note": "Again"}), "already closed")

	// The month's report.
	month := time.Now().AddDate(0, -1, 0).Format("2006-01")
	r.declined(r.press("rvp", reports+"/new", "", map[string]string{"period": month}))
	r.kept(r.fills("regional-lead", reports+"/new", map[string]string{"period": month}), "ready to write")
	report := reports + "/" + r.newest("cce_regional_report", `TRUE`)
	r.refused(r.fills("regional-lead", report, map[string]string{"submit": "on"}), "executive summary before")
	written := map[string]string{"executive_summary": "Journey: a good month", "submit": "on"}
	r.kept(r.fills("regional-lead", report, map[string]string{"executive_summary": "Journey: a good month"}), "saved as a draft")
	r.kept(r.fills("regional-lead", report, written), "submitted to the RVP")
	r.refused(r.press("regional-lead", report, "", written), "with the RVP")
	r.refused(r.fills("rvp", report, map[string]string{"decision": "return"}), "what the report needs")
	r.kept(r.fills("rvp", report, map[string]string{"decision": "return", "note": "Add the costs"}), "returned")
	r.opensDrawer("regional-lead", report, "Returned by the RVP: Add the costs")
	r.kept(r.fills("regional-lead", report, written), "submitted to the RVP")
	r.kept(r.fills("rvp", report, map[string]string{"decision": "acknowledge"}), "acknowledged")
	r.refused(r.press("rvp", report, "", map[string]string{"decision": "acknowledge"}), "waits for a review")
}
