//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/actionsweep"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/planningmonitor"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Journey 16 of the acceptance list: the Country Director follows up a gap
// with a Program Lead, the lead acknowledges it and asks the officer, the
// officer plans the school, and the follow-up is seen through to its close.
func TestADirectorsFollowUpReachesTheOfficerAndCloses(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	const code = "JRN-116"
	fy := schooldirectory.OperationalFY(time.Now())
	school := r.newSchool("cceo", code, "Lakeside Gap Primary School")
	r.kept(r.scores("cceo", school, nil), "")
	r.kept(r.fills("ia", "/ssa/verification/"+r.one(`SELECT id FROM ssa_record WHERE school_id = '`+school+`'`)+"/verify", nil), "verified")
	lead, officer := r.staffOf("pl1"), r.staffOf("cceo")
	send := "/country-planning-oversight/follow-up?fy=" + fy + "&period=fy&lead=" + lead + "&owner=" + officer + "&school=" + school
	due := time.Now().AddDate(0, 0, 7).Format(time.DateOnly)
	ask := map[string]string{"issue": "training_gap", "due_date": due, "priority": "high", "instruction": "Plan the trainings"}
	r.refused(r.press("pl1", send, "", ask), "does not have permission")
	r.kept(r.fills("cd", send, ask), "Sent to")
	followUp := r.one(`SELECT id FROM planning_oversight_follow_up WHERE program_lead_staff_id = '` + lead + `' AND cceo_staff_id = '` + officer + `' ORDER BY created_at DESC LIMIT 1`)
	status := `SELECT status FROM planning_oversight_follow_up WHERE id = '` + followUp + `'`
	r.told("pl1", "planning_followup_assigned", followUp, 1)
	r.told("cceo", "planning_followup_assigned", followUp, 0)

	at := "/planning-follow-ups/" + followUp
	page := r.one(`SELECT target_route FROM notification WHERE context_id = '` + followUp + `' ORDER BY created_at LIMIT 1`)
	r.shows("pl1", page, "Plan the trainings", at+"/acknowledge", at+"/ask")
	r.refused(r.press("pl2", at+"/acknowledge", "", nil), "do not have permission")
	r.kept(r.press("pl1", at+"/acknowledge", "", nil), "")
	r.is(status, "acknowledged")
	r.kept(r.fills("pl1", at+"/ask", map[string]string{"note": "Two this week"}), "")
	r.is(status, "action_linked")
	action := `SELECT state FROM team_action WHERE school_id = '` + school + `' ORDER BY created_at DESC LIMIT 1`
	r.is(action, "open")
	r.is(`SELECT jsonb_array_length(linked_team_action_ids) FROM planning_oversight_follow_up WHERE id = '`+followUp+`'`, "1")
	r.shows("cceo", "/todos", "Lakeside Gap Primary School")

	// The officer plans the school: the action is settled, not repeated.
	r.plansTraining("cceo", code, "financial_health")
	if _, _, err := planningmonitor.SweepFollowUps(ctx, gateway, nil, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	r.is(status, "resolved_automatically")
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if _, err := actionsweep.Sweep(ctx, gateway, nil, time.Now(), today, nil); err != nil {
		t.Fatal(err)
	}
	r.is(action, "resolved")
	r.told("cd", "planning_followup_resolved", followUp, 1)
	r.lacks("cd", "/country-planning-oversight?fy="+fy, followUp)
	r.refused(r.press("cd", "/country-planning-oversight/follow-up/"+followUp+"/close", "", nil), "already closed")
	r.refused(r.press("pl1", at+"/waiting", "", map[string]string{"note": "x"}), "already closed")
	r.told("pl1", "planning_followup_assigned", followUp, 0)
}
