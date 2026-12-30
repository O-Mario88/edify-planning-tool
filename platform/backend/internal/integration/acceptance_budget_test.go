//go:build integration

package integration

import (
	"testing"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
)

// The month's budget and the year's work plan: the Country Director sends
// each, the Regional Vice President returns or approves it, and an approved
// one is locked.
func TestTheBudgetAndTheWorkPlanAreReturnedThenApproved(t *testing.T) {
	r := asPeople(t)
	month := "?fy=" + fyNow() + "&month=" + time.Now().Format("1")
	r.declined(r.press("pl1", "/country-budget/submit"+month, "", nil))
	// A month with no costed work asks for nothing, so it is not sent.
	r.refused(r.press("cd", "/country-budget/submit"+month, "", nil), "UGX 0")
	work := stage(t, "activity", map[string]any{"activity_type": "school_visit", "fy": fyNow(), "delivery_type": "staff", "status": "scheduled",
		"planned_date": time.Now(), "school_id": r.newest("school", "deleted_at IS NULL")})
	stage(t, "activity_schedule_cost_line", map[string]any{"activity_id": work, "fiscal_year": fyNow(), "month": time.Now().Month(), "planned_date": time.Now(), "amount": 62000,
		"catalogue_id": "test"})
	r.kept(r.fills("cd", "/country-budget/submit"+month, nil), "sent to the RVP for approval")
	budget := r.newest("monthly_work_plan_budget", `fy = '`+fyNow()+`'`)
	month += "&budget_id=" + budget
	r.declined(r.press("cd", "/country-budget/submit"+month, "", nil))
	r.declined(r.press("cd", "/country-budget/return"+month, "", map[string]string{"reason": "Budget too high"}))
	r.refused(r.press("rvp", "/country-budget/return"+month, "", nil), "reason")
	r.kept(r.fills("rvp", "/country-budget/return"+month, map[string]string{"reason": "Budget too high", "comment": "Cut the second trip"}), "returned for correction")
	r.told("cd", "country_budget_returned", budget, 1)
	r.declined(r.press("rvp", "/country-budget/approve"+month, "", nil))
	r.kept(r.fills("cd", "/country-budget/submit"+month, nil), "sent to the RVP for approval")
	r.kept(r.fills("rvp", "/country-budget/approve"+month, nil), "")
	r.declined(r.press("rvp", "/country-budget/return"+month, "", map[string]string{"reason": "Too late"}))
	r.is(`SELECT status FROM monthly_work_plan_budget WHERE id = '`+budget+`'`, "approved_by_rvp")

	const fy = "?fy=2026"
	r.declined(r.press("pl1", "/work-plan/submit-to-rvp"+fy, "", nil))
	r.kept(r.fills("cd", "/work-plan/submit-to-rvp"+fy, nil), "submitted to the RVP")
	year := r.newest("country_annual_budget", `fy = '2026'`)
	decide := func(who, step string, with map[string]string) *screensv1.SaveDrawerResponse {
		return r.press(who, "/work-plan/rvp-decision/"+step+fy+"&budget_id="+year, "", with)
	}
	r.declined(decide("pl1", "approve", nil))
	r.declined(decide("cd", "approve", nil))
	r.declined(decide("rvp", "return", nil))
	r.kept(decide("rvp", "return", map[string]string{"note": "Add the training weeks"}), "returned to the Country Director")
	r.declined(decide("rvp", "approve", nil))
	r.kept(r.fills("cd", "/work-plan/submit-to-rvp"+fy, nil), "submitted to the RVP")
	annual := "/rvp/annual/" + year
	r.declined(r.press("cd", annual+"/approve", "", nil))
	r.kept(r.fills("rvp", annual+"/return", map[string]string{"note": "One more look"}), "returned")
	r.kept(r.fills("cd", "/work-plan/submit-to-rvp"+fy, nil), "submitted to the RVP")
	r.kept(r.fills("rvp", annual+"/approve", nil), "baseline locked")
	r.declined(r.press("rvp", annual+"/return", "", map[string]string{"note": "Too late"}))
	r.declined(r.press("cd", "/work-plan/submit-to-rvp"+fy, "", nil))
}
