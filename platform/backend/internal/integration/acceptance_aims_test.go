//go:build integration

package integration

import (
	"testing"
	"time"
)

// A priority brought in for a coming year is described, agreed by someone
// else, changed only with a reason and taken out only with one.
func TestAPrioritysMeasureIsDefinedAgreedAndRemoved(t *testing.T) {
	r := asPeople(t)
	const fy = "2028"
	clear(t, `DELETE FROM hr_priority_milestone WHERE title LIKE 'Journey measure%' OR canonical_title LIKE 'Journey measure%'`)
	line := func(code string) string {
		return "J9,Journey next year,J9,Strengthen next year,J9-" + code + ",Journey measure " + code + ",10,visits,,,count,verified_activity_catalogue_progress,field_cascade,CCEO,yes,,IA verified,distinct_activity," + visitCode + "\n"
	}
	r.kept(r.fills("ia", "/target-distribution/import?fy="+fy, map[string]string{"priority_file": stageFile(t, r.tokens["ia"], "next.csv", "text/csv", []byte(heads+line("M1")+line("M2")))}), "Validated 2 priority row(s)")
	batch := r.newest("hr_priority_import_batch", `TRUE`)
	r.kept(r.fills("ia", r.link("ia", "/target-distribution?fy="+fy+"&import="+batch, batch, "commit"), nil), "committed as a draft")
	first := r.one(`SELECT id FROM hr_priority_milestone WHERE title = 'Journey measure M1'`)
	second := r.one(`SELECT id FROM hr_priority_milestone WHERE title = 'Journey measure M2'`)
	at := "/strategic-priorities/milestones/" + first + "/"
	r.refused(r.press("admin", at+"edit", "", nil), "access denied")
	r.refused(r.fills("ia", at+"edit", map[string]string{"targetValue": "-4"}), "cannot be negative")
	r.refused(r.fills("ia", at+"edit", nil), "Nothing changed")
	r.kept(r.fills("ia", at+"edit", map[string]string{"targetValue": "12"}), "")
	r.is(`SELECT target_value::int FROM hr_priority_milestone WHERE id = '`+first+`'`, "12")
	r.refused(r.press("ia", at+"allocate", "", nil), "not approved and active")
	r.refused(r.fills("cd", at+"approve", nil), "complete, defined milestone")
	r.refused(r.fills("ia", at+"define", nil), "Definition is incomplete")
	means := map[string]string{"dataSource": "activity_catalogue", "qualityGate": "IA verified", "dueDate": "2028-09-30", "responsibleRoles": "CCEO"}
	r.kept(r.fills("ia", at+"define", means), "")
	r.refused(r.press("ia", at+"approve", "", nil), "access denied")
	r.kept(r.fills("cd", at+"approve", nil), "")
	r.is(`SELECT definition_status FROM hr_priority_milestone WHERE id = '`+first+`'`, "approved")
	r.opensDrawer("ia", at+"allocate")

	out := "/strategic-priorities/milestones/" + second + "/remove"
	r.refused(r.fills("ia", out, nil), "Say why this milestone")
	r.kept(r.fills("ia", out, map[string]string{"reason": "Not funded"}), "")
	group := "/strategic-priorities/priorities/" + r.one(`SELECT priority_id FROM hr_priority_milestone WHERE id = '`+first+`'`) + "/remove"
	r.refused(r.fills("ia", group, nil), "Say why this priority")
	r.kept(r.fills("ia", group, map[string]string{"reason": "Not funded"}), "removed from FY")
}

// What a lead asks of the team outside the plan: guidance on the priorities, a
// follow-up on someone's week, a recovery plan, a ceiling on training days and
// a meeting with a partner. Each reaches the person, is answered once and is
// closed by whoever opened it.
func TestALeadsAsksAreAnsweredAndClosed(t *testing.T) {
	r := asPeople(t)
	today, ahead := time.Now().Format(time.DateOnly), time.Now().AddDate(0, 0, 9).Format(time.DateOnly)
	clear(t, `DELETE FROM cce_team_guidance_receipt WHERE guidance_id IN (SELECT id FROM cce_team_guidance WHERE title LIKE 'Journey%')`,
		`DELETE FROM cce_team_guidance WHERE title LIKE 'Journey%'`, `DELETE FROM partner_engagement WHERE subject LIKE 'Journey%'`)

	const guidance = "/priorities/guidance"
	words := map[string]string{"title": "Journey guidance", "instruction": "Visit the lowest schools first", "audience": "some", "recipients": r.staffOf("cceo"), "review_on": today}
	r.refused(r.press("cceo", guidance+"/new", "", words), "do not have permission")
	r.kept(r.fills("pl1", guidance+"/new", words), "")
	at := guidance + "/" + r.newest("cce_team_guidance", `title = 'Journey guidance'`)
	r.lacks("cceo", "/my-performance", "Journey guidance")
	r.declined(r.press("pl2", at+"/edit", "", words))
	r.kept(r.fills("pl1", at+"/edit", map[string]string{"instruction": "Visit the three lowest schools first"}), "")
	r.kept(r.fills("pl1", at+"/issue", nil), "")
	r.shows("cceo", "/my-performance", "Journey guidance")
	r.declined(r.press("cceo2", at+"/acknowledge", "", map[string]string{"response": "Mine"}))
	r.kept(r.fills("cceo", at+"/acknowledge", map[string]string{"response": "From Monday"}), "")
	r.declined(r.press("cceo", at+"/acknowledge", "", map[string]string{"response": "Again"}))
	r.opensDrawer("pl1", at+"/review")
	r.kept(r.fills("pl1", at+"/review", map[string]string{"note": "All three visited", "review_note": "All three visited", "outcome": "All three visited"}), "")
	words["title"], words["issue"] = "Journey second", "on"
	r.kept(r.fills("pl1", guidance+"/new", words), "")
	r.kept(r.fills("pl1", guidance+"/"+r.newest("cce_team_guidance", `title = 'Journey second'`)+"/withdraw", map[string]string{"reason": "Overtaken"}), "")
	r.lacks("cceo", "/my-performance", "Journey second")

	person := "/staff-activity/people/" + r.one(`SELECT id FROM "user" WHERE email = 'cceo@edify.org'`) + "/follow-up"
	r.declined(r.fills("pl1", person, map[string]string{"trigger": "planning_not_done"}))
	r.declined(r.press("pl2", person, "", map[string]string{"trigger": "planning_not_done", "note": "x", "due_date": ahead, "priority": "normal"}))
	r.kept(r.fills("cd", person, map[string]string{"trigger": "planning_not_done", "note": "Journey: no plan next week"}), "")
	r.opensDrawer("pl1", "/staff-activity/follow-ups", "Waiting on you")
	item := "/staff-activity/follow-ups/" + r.one(`SELECT id FROM staff_usage_follow_up WHERE note LIKE 'Journey%'`)
	r.declined(r.press("pl2", item, "", map[string]string{"step": "acknowledge"}))
	r.kept(r.fills("pl1", item, map[string]string{"step": "acknowledge"}), "")
	r.kept(r.fills("pl1", item, map[string]string{"step": "resolve", "note": "Planned together"}), "")
	r.opensDrawer("cd", item, "Planned together")
	r.declined(r.press("pl1", item, "", map[string]string{"step": "resolve", "note": "Again"}))

	late := map[string]string{"staff_user_id": r.one(`SELECT id FROM "user" WHERE email = 'cceo@edify.org'`), "area": "school_visits", "month": "1", "note": "Journey"}
	r.kept(r.fills("pl1", "/team-targets/catchup", late), "submitted for approval")
	clear(t, `DELETE FROM target_catchup_plan WHERE note = 'Journey'`)
	plan := "/team-targets/catchup/" + r.newest("target_catchup_plan", `TRUE`) + "/action"
	r.refused(r.press("pl2", plan, "", map[string]string{"action": "approve"}), "Not your catch-up plan")
	r.kept(r.fills("pl1", plan, map[string]string{"action": "approve"}), "")
	r.declined(r.press("pl1", plan, "", map[string]string{"action": "approve"}))

	course := ""
	for _, item := range r.drawer("pl1", "/training-ceilings/set").GetItems() {
		if f := item.GetField(); f.GetName() == "training_id" {
			course = f.GetOptions()[1].GetValue()
		}
	}
	ceiling := map[string]string{"staff_id": r.staffOf("cceo"), "training_id": course, "ceiling": "6"}
	r.declined(r.press("cceo", "/training-ceilings/set", "", ceiling))
	r.kept(r.fills("pl1", "/training-ceilings/set", ceiling), "")
	limit := "/training-ceilings/" + r.newest("training_ceiling", `staff_id = '`+r.staffOf("cceo")+`'`)
	r.declined(r.press("pl2", limit+"/edit", "", map[string]string{"ceiling": "9"}))
	r.kept(r.fills("pl1", limit+"/edit", map[string]string{"ceiling": "9"}), "")
	r.kept(r.fills("pl1", limit+"/remove", nil), "")
	r.kept(r.fills("ia", "/training-ceilings/country/set", map[string]string{"training_id": course, "ceiling": "40"}), "")
	whole := "/training-ceilings/country/" + r.newest("training_country_ceiling", `TRUE`)
	r.kept(r.fills("ia", whole+"/edit", map[string]string{"ceiling": "45"}), "")
	r.kept(r.fills("ia", whole+"/remove", nil), "")

	met := map[string]string{"partner_id": r.one(`SELECT id FROM partner WHERE deleted_at IS NULL ORDER BY id LIMIT 1`), "kind": "review_meeting", "held_on": today, "subject": "Journey review", "agreed_improvements": "Send reports early", "follow_up_due": ahead}
	r.declined(r.press("cceo", "/partner-engagements/new", "", met))
	r.kept(r.fills("pl1", "/partner-engagements/new", met), "")
	r.opensDrawer("pl1", "/partner-engagements/"+r.newest("partner_engagement", `subject = 'Journey review'`))
}
