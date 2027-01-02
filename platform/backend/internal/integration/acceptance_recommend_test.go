//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/scheduler"
)

// A recommendation follows the work it asks for: it is made from a confirmed
// assessment and says why, leaves the queue when its training is planned,
// comes back when the plan is called off, is delivered when the training is
// verified, and gives way to a newer assessment. Nothing is planned or
// approved by it alone.
func TestARecommendationFollowsItsSchoolsWork(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-020"
	school := r.newSchool("cceo", code, "Amber Hills Community Primary")
	drain := func() {
		t.Helper()
		for range 20 {
			n, err := scheduler.DrainOutboxOnce(context.Background(), gateway, time.Now)
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				return
			}
		}
	}
	latest := func() string {
		return r.one(`SELECT id FROM ssa_record WHERE school_id = '` + school + `' ORDER BY date_of_ssa DESC, created_at DESC LIMIT 1`)
	}
	need := `FROM ssa_recommendation WHERE school_id = '` + school + `' AND intervention = 'financial_health'`
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	drain()
	r.is(`SELECT count(*)::text FROM ssa_recommendation WHERE school_id = '`+school+`'`, "0")
	r.kept(r.fills("ia", "/ssa/verification/"+latest()+"/verify", nil), "verified")
	drain()
	r.is(`SELECT string_agg(intervention, ' ' ORDER BY rank) FROM ssa_recommendation WHERE school_id = '`+school+`'`, "financial_health leadership learning_environment")
	r.is(`SELECT state || ' ' || score::int || ' ' || fy || ' ' || (reason <> '' AND recommended_item_id IS NOT NULL AND expires_on > current_date)::text `+need,
		"generated 2 "+r.one(`SELECT fy FROM ssa_record WHERE id = '`+latest()+`'`)+" true")
	r.is(`SELECT count(*)::text FROM activity WHERE school_id = '`+school+`'`, "0")

	training, visit := r.plansTraining("cceo", code, "financial_health")
	r.is(`SELECT state || ' ' || (planned_activity_id IN ('`+training+`', '`+visit+`'))::text `+need, "planned true")
	r.kept(r.fills("cceo", "/my-plan/"+visit+"/cancel-drawer", map[string]string{"reason": "The school asked for another term"}), "")
	r.is(`SELECT state || ' ' || (planned_activity_id IS NULL)::text `+need, "accepted true")

	training, visit = r.plansTraining("cceo", code, "financial_health")
	r.is(`SELECT state `+need, "planned")
	r.comesDue(training, visit)
	r.kept(r.fills("cceo", "/my-plan/"+visit+"/complete-drawer", map[string]string{"ssa_collected": "no", "salesforce_id": "TS-700020",
		"visit_salesforce_id": "SV-700020", "teachers_attended": "6", "leaders_attended": "2", "actual_outcome": "A budget was drafted"}), "")
	r.is(`SELECT state `+need, "planned")
	for _, id := range []string{visit, training} {
		if r.one(`SELECT status FROM activity WHERE id = '`+id+`'`) == "submitted_to_pl" {
			r.kept(r.fills("pl1", "/pl/review-queue/"+id+"/drawer", nil), "verified")
		}
	}
	r.is(`SELECT state `+need, "delivered")
}
