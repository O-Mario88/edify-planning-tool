package teamtargets

import (
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// One officer did 100 of 100 in the quarter and another 5 of 10: the team is
// at 75%, the average of its people, and not at the 95% of its work. Someone
// with no target is left out. The month, quarter and year ask the same way.
func TestATeamsResultIsTheAverageOfItsPeople(t *testing.T) {
	area := []targets.Area{{Key: "visits", Weight: 1}}
	person := func(target, done int) *row {
		r := &row{}
		r.MetricAreas = area
		r.Targets = targets.Series{"visits": {0, target}}
		r.Achieved = targets.Series{"visits": {0, done}}
		return r
	}
	all := team{rows: []*row{person(100, 100), person(10, 5), person(0, 3)}, areas: area, metricAreas: area}
	for name, months := range map[string][]int{"month": {2}, "quarter": {1, 2, 3}, "year": {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}} {
		if pct, done, target := all.weighted(months); pct != 75 || done != 108 || target != 110 {
			t.Errorf("%s: %d%%, %d of %d", name, pct, done, target)
		}
	}
	// 2 of 4 and 1 of 6 are 50% and 16.7%: 33% together. Rounded one by one
	// first, they would read 34%.
	two := team{rows: []*row{person(4, 2), person(6, 1)}, areas: area, metricAreas: area}
	if pct, _, _ := two.weighted([]int{2}); pct != 33 {
		t.Errorf("rounded before averaging: %d%%", pct)
	}
}
