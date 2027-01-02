//go:build integration

package integration

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// monthSeries are the Regional Vice President's figures for this month:
// planned, completed and verified.
func (r recordPages) monthSeries(fy string) (out [3]float64) {
	r.Helper()
	page, err := pageOf(r.tokens["rvp"], "/dashboard", map[string]string{"view": "operations", "fy": fy})
	if err != nil {
		r.Fatal(err)
	}
	for _, block := range page.GetBlocks() {
		chart := block.GetChart()
		if chart.GetTitle() != "Regional Performance Overview" {
			continue
		}
		month := slices.Index(chart.GetCategories(), time.Now().In(eastAfrica).Format("Jan"))
		if month < 0 || len(chart.GetSeries()) != 3 {
			r.Fatalf("the chart has another shape: %v", chart)
		}
		for i, series := range chart.GetSeries() {
			out[i] = series.GetValues()[month]
		}
		return out
	}
	r.Fatal("the regional dashboard holds no performance overview")
	return out
}

// Journey 19 of the acceptance list: work saved in the country reaches the
// Regional Vice President's figures once at each step, agrees with the
// country's own records, and can be followed down from the dashboard.
func TestACountrysWorkReachesTheRegionalDashboard(t *testing.T) {
	r := asPeople(t)
	const code = "JRN-119"
	school := r.newSchool("cceo", code, "Sunrise Valley Nursery and Primary School")
	r.kept(r.scores("cceo", school, nil), "SSA score saved")
	r.kept(r.fills("ia", "/ssa/verification/"+r.one(`SELECT id FROM ssa_record WHERE school_id = '`+school+`'`)+"/verify", nil), "verified")

	fy := r.one(`SELECT CASE WHEN extract(month FROM current_date) >= 10 THEN extract(year FROM current_date) + 1 ELSE extract(year FROM current_date) END::int::text`)
	before := r.monthSeries(fy)
	step := func(what string, planned, completed, verified float64) {
		t.Helper()
		got := r.monthSeries(fy)
		if want := [3]float64{before[0] + planned, before[1] + completed, before[2] + verified}; got != want {
			t.Errorf("after %s the region reads %v, want %v", what, got, want)
		}
	}
	training, visit := r.plansTraining("cceo", code, "financial_health")
	r.comesDue(training, visit)
	step("planning", 2, 0, 0)
	r.kept(r.fills("cceo", "/my-plan/"+visit+"/complete-drawer", map[string]string{"ssa_collected": "no", "salesforce_id": "TS-700119",
		"visit_salesforce_id": "SV-700119", "teachers_attended": "6", "leaders_attended": "2", "actual_outcome": "A budget was drafted"}), "")
	step("completion", 2, 2, 0)
	for _, id := range []string{visit, training} {
		if r.one(`SELECT status FROM activity WHERE id = '`+id+`'`) == "submitted_to_pl" {
			r.kept(r.fills("pl1", "/pl/review-queue/"+id+"/drawer", nil), "verified")
		}
	}
	step("review", 2, 2, 2)

	// The figures are the country's records, not a copy that can drift.
	now := r.monthSeries(fy)
	month := `FROM activity WHERE deleted_at IS NULL AND fy = '` + fy + `' AND date_trunc('month', planned_date) = date_trunc('month', current_date) AND status <> ALL('{cancelled,rejected,deferred,not_planned}')`
	r.is(`SELECT count(*)::text `+month, strconv.Itoa(int(now[0])))
	r.is(`SELECT count(*)::text `+month+` AND status IN ('ia_verified', 'verified', 'closed')`, strconv.Itoa(int(now[2])))

	// Down from the region to the country, and to the work itself.
	r.shows("rvp", "/dashboard?view=operations&fy="+fy, "Region Performance Ranking", "Country Directors Performance")
	r.shows("rvp", r.link("rvp", "/dashboard?view=operations&fy="+fy, "/country-map"), "Uganda")
	records := r.link("cd", "/country-planning-oversight?view=execution", "/country-planning-oversight/execution/records/", "period=month")
	page, err := r.get("cd", records)
	if err != nil || !strings.Contains(page, "Sunrise Valley") {
		t.Errorf("the country's list lacks the work (%v): %s", err, shorten(page))
	}
}
