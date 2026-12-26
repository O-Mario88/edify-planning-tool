//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
)

// The Regional Vice President's dashboard draws each of its two views.
func TestTheVicePresidentsDashboardDrawsBothViews(t *testing.T) {
	r := asPeople(t)
	r.shows("rvp", "/dashboard?view=map", "Regional Vice President", "/country-map")
	r.shows("rvp", "/dashboard?view=operations", "Country Director", "Budget", "Impact")
}

// The work a Partner delivers for the officer responsible counts in a total
// read for named people, as it does for the person who monitored it.
func TestNamedPeoplesTargetsCountTheirPartnersWork(t *testing.T) {
	ctx := context.Background()
	_, staff := staffOf(t, "cceo1@edify.org")
	now := time.Now()
	fy := operationalYear(now)
	var item, partner string
	if err := admin.QueryRow(ctx, `SELECT (SELECT id FROM activity_catalogue_item ORDER BY id LIMIT 1), (SELECT id FROM partner ORDER BY id LIMIT 1)`).
		Scan(&item, &partner); err != nil {
		t.Fatal(err)
	}
	priority := stage(t, "hr_strategic_priority", map[string]any{"fy": fy, "level": "country", "title": "Visits", "status": "published"})
	metric := stage(t, "hr_milestone_metric_definition", map[string]any{"metric_key": "partner_visits", "canonical_label": "Partner visits"})
	milestone := stage(t, "hr_priority_milestone", map[string]any{"priority_id": priority, "title": "Partner visits", "active": true, "definition_status": "approved",
		"weight": 10, "target_value": 4, "target_unit": "visits", "measurement_type": "count", "metric_definition_id": metric})
	rule := stage(t, "hr_milestone_activity_rule", map[string]any{"milestone_id": milestone, "catalogue_item_id": item, "active": true, "weight": 1, "counting_basis": "ACTIVITIES_DELIVERED"})
	allocation := stage(t, "hr_milestone_allocation", map[string]any{"milestone_id": milestone, "employee_id": staff, "allocated_to_type": "employee",
		"allocated_target": 4, "weight": 10, "status": "approved"})
	achieved := func() float64 {
		t.Helper()
		contract, err := allocations.ReadPeople(ctx, gateway, []string{staff}, fy, allocations.Year(fy))
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range contract.Rows {
			for _, id := range row.Allocations {
				if id == allocation {
					actual, _ := row.Actual.Float64()
					return actual
				}
			}
		}
		return 0
	}
	before := achieved()
	visit := stage(t, "activity", map[string]any{"activity_type": "school_visit", "fy": fy, "quarter": "Q1", "delivery_type": "partner", "assigned_partner_id": partner,
		"status": "ia_verified", "responsible_staff_id": staff, "planned_date": now, "catalogue_item_id": item})
	stage(t, "hr_milestone_progress_credit", map[string]any{"activity_id": visit, "rule_id": rule, "allocation_id": allocation, "credited_value": 1})
	if after := achieved(); after != before+1 {
		t.Errorf("a partner's visit for the officer moved the total from %v to %v, want one more", before, after)
	}
}

// Impact Assessment's Operations view: the queue, the leads' teams folded
// together, the evidence decisions and the latest returns, each from the
// records behind it and none from another country.
func TestImpactAssessmentsOperationsViewCountsTheRecords(t *testing.T) {
	r := asPeople(t)
	const path = "/ia/dashboard/?view=operations"
	ctx := context.Background()
	school := stageTeamWork(t, "cceo2@edify.org", "pl1@edify.org")
	_, staff := staffOf(t, "cceo2@edify.org")
	var id string
	if err := admin.QueryRow(ctx, `SELECT id FROM school WHERE name = $1`, school).Scan(&id); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	visit := stage(t, "activity", map[string]any{"school_id": id, "activity_type": "school_visit", "fy": operationalYear(now), "quarter": "Q1", "delivery_type": "staff",
		"status": "ia_verified", "ia_verification_status": "confirmed", "responsible_staff_id": staff, "planned_date": now, "submitted_to_ia_at": now.Add(-2 * time.Hour)})
	_, checker := staffOf(t, "ia@edify.org")
	stage(t, "ia_verification_history", map[string]any{"activity_id": visit, "verified_by": checker, "verified_at": now.Add(-time.Hour), "analytics_included": true})
	stage(t, "evidence_record", map[string]any{"activity_id": visit, "kind": "resolutions", "status": "accepted", "quarantined": false})
	r.shows("ia", path, "Impact Assessment Dashboard", "Verification queue", "Eight-week activity flow", "Within 24-hour SLA: 100.0%", "lead and team, consolidated",
		"SSA coverage", "Resolutions", "School Visit verified", school, "Queue ownership", "Field quality signals", "Schools awaiting correction")
	kenyan, _, _ := twoKenyans(t, "iao")
	r.tokens["kenyan"] = token(t, kenyan.user, "ImpactAssessment", time.Hour)
	r.shows("kenyan", path, "Impact Assessment Dashboard")
	r.lacks("kenyan", path, school, "lead and team, consolidated")
}
