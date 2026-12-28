//go:build integration

package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1/screensv1connect"
)

// Edwin, 2026-12-26: "but block public holidays completely". Every screen that
// puts work on a day refuses a public holiday and names it; a Sunday is still
// taken, with its warning.
func TestNothingIsPlannedOnAPublicHoliday(t *testing.T) {
	r := asPeople(t)
	ctx := context.Background()
	const code = "JRN-231"
	school := r.newSchool("cceo", code, "Mulberry Close Primary School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	training, visit := r.plansTraining("cceo", code, "financial_health")

	day := time.Now().AddDate(0, 0, 24)
	// The days on either side are used below, so they must be open as well.
	for day.Weekday() != time.Wednesday || closedDay(day.AddDate(0, 0, -1)) || closedDay(day) || closedDay(day.AddDate(0, 0, 1)) {
		day = day.AddDate(0, 0, 1)
	}
	on, said := day.Format(time.DateOnly), holidayOn(t, day)
	planned := `SELECT count(*)::text FROM activity WHERE deleted_at IS NULL AND (planned_date = '` + on + `' OR planned_date <= '` + on + `' AND end_date >= '` + on + `')`
	before := r.one(planned)

	// A new visit from the Planning drawer.
	client := screensv1connect.NewPlanningDrawerServiceClient(http.DefaultClient, baseURL)
	saved, err := client.SavePlanningDrawer(ctx, authed(&screensv1.SavePlanningDrawerRequest{SchoolId: code, Kind: "schedule", Values: map[string]string{
		"purpose_of_visit": "donor_visit", "activity_type": "school_visit", "scheduled_date": on, "executor_type": "staff", "delivery_type": "staff",
		"activity_purpose_text": "Show the donor the school"}}, r.tokens["cceo"]))
	if err != nil {
		t.Fatal(err)
	}
	if saved.Msg.GetSaved() || !strings.Contains(saved.Msg.GetError(), said) {
		t.Errorf("the Planning drawer: %v %q", saved.Msg.GetSaved(), saved.Msg.GetError())
	}
	// Moving one, and moving several.
	r.refused(r.fills("cceo", "/my-plan/"+visit+"/reschedule-drawer", map[string]string{"scheduled_date": on, "reason": "The head teacher asked"}), said)
	r.refused(r.fills("cceo", "/my-plan/"+training+"/reschedule-drawer", map[string]string{"scheduled_date": on, "reason": "The head teacher asked"}), said)
	r.refused(r.fills("cceo", "/activity-selection/reschedule?ids="+visit+","+training, map[string]string{"scheduled_date": on, "reason": "The head teacher asked"}), said)
	// Several schools at once.
	r.refused(r.fills("cceo", "/planning/bulk-schedule-drawer?school_ids="+code, map[string]string{"scheduled_date": on, "purpose_of_visit": "donor_visit"}), said)
	// A cluster's training and its meeting.
	cluster := r.one(`SELECT c.id FROM cluster c WHERE c.deleted_at IS NULL AND c.responsible_staff_id IN (SELECT u.id FROM "user" u WHERE u.email = 'cceo@edify.org' UNION SELECT s.id FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = 'cceo@edify.org')
 AND EXISTS (SELECT 1 FROM school s WHERE s.cluster_id = c.id AND s.deleted_at IS NULL) ORDER BY c.id LIMIT 1`)
	invited := r.one(`SELECT id FROM school WHERE cluster_id = '` + cluster + `' AND deleted_at IS NULL ORDER BY id LIMIT 1`)
	meeting := map[string]string{"meeting_kind": "only_meeting", "focus_intervention": "leadership", "scheduled_date": on, "cluster_id": cluster,
		"invited_school_ids": invited, "facilitating_partner_id": "staff"}
	r.refused(r.fills("cceo", "/clusters/schedule-meeting-drawer?cluster_id="+cluster, meeting), said)
	// The office's own work, on the day and across it.
	offered := []string{}
	for _, o := range r.drawer("cceo", "/work-plan/add").GetItems()[0].GetField().GetOptions()[1:] {
		offered = append(offered, "'"+o.GetValue()+"'")
	}
	event := map[string]string{"catalogue_item_id": r.one(`SELECT stable_code FROM activity_catalogue_item WHERE multi_day_allowed AND stable_code IN (` + strings.Join(offered, ",") + `) ORDER BY stable_code LIMIT 1`), "scheduled_date": on,
		"venue": "Head office", "planned_school_count": "3", "expected_participants": "9", "activity_purpose_text": "Plan the term", "expected_outcome": "The term is planned"}
	r.refused(r.fills("cceo", "/work-plan/add", event), said)
	event["scheduled_date"], event["end_date"] = day.AddDate(0, 0, -1).Format(time.DateOnly), day.AddDate(0, 0, 1).Format(time.DateOnly)
	r.refused(r.fills("cceo", "/work-plan/add", event), said)

	// The Admin's own work.
	work := cuid.New()
	if _, err := admin.Exec(ctx, `INSERT INTO admin_ops_work_item (id, created_at, updated_at, reference, title, category, description, severity, status, owner_id, next_action, resolution_criteria, verification_note, affected_module, affected_route)
VALUES ($1, now(), now(), 'OPS-990201', 'Check the backups', 'support', '', 'low', 'backlog', '', '', '', '', '', '')`, work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, `DELETE FROM admin_ops_work_item WHERE id = $1`, work) })
	r.refused(r.fills("admin", "/admin-ops/work-items/"+work+"/schedule", map[string]string{"scheduled_date": on}), said)

	r.is(planned, before)
	// The day after is open, and the same move is taken.
	r.kept(r.fills("cceo", "/my-plan/"+visit+"/reschedule-drawer", map[string]string{"scheduled_date": day.AddDate(0, 0, 1).Format(time.DateOnly), "reason": "The head teacher asked"}), "")
}
