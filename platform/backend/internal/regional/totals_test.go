package regional

import (
	"math"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

func near(p *float64, want float64) bool { return p != nil && math.Abs(*p-want) < 0.00005 }

// 100 schools averaging 8 and 10 averaging 6 are 110 schools averaging
// 7.8182. The two averages put together would say 7.
func TestARegionsAverageWeighsEachCountryByItsSchools(t *testing.T) {
	two := []orgstructure.Country{{ID: "large"}, {ID: "small"}, {ID: "nothing assessed"}}
	all := total(map[string]Programme{"large": {Schools: 200, Assessed: 100, SSA: ptr(8.0)}, "small": {Schools: 40, Assessed: 10, SSA: ptr(6.0)}, "nothing assessed": {Schools: 60}}, two)
	if !near(all.SSA, 860.0/110) || all.Assessed != 110 || all.Schools != 300 {
		t.Errorf("average %v of %d schools of %d", all.SSA, all.Assessed, all.Schools)
	}
	if none := total(map[string]Programme{"small": {Schools: 40}}, two[1:2]); none.SSA != nil {
		t.Errorf("a region nobody assessed has an average of %v", *none.SSA)
	}
	p := together(map[string]Pulse{"large": {Compared: 100, Improved: 70, Declined: 10, Before: ptr(7.0), Now: ptr(8.0)}, "small": {Compared: 10, Declined: 10, Before: ptr(8.0), Now: ptr(6.0)}}, two)
	if !near(p.Now, 860.0/110) || !near(p.Before, 780.0/110) || !near(p.change(), 80.0/110) || p.Improved != 70 || p.Declined != 20 {
		t.Errorf("compared: before %v, now %v, change %v", p.Before, p.Now, p.change())
	}
}

// Without a school assessed in both years there is no change, and no change
// of 0 either.
func TestNoComparableSchoolIsNoChange(t *testing.T) {
	p := together(map[string]Pulse{"a": {Schools: 40}}, []orgstructure.Country{{ID: "a"}})
	if p.change() != nil || p.progress() != nil || p.coverage() == nil || *p.coverage() != 0 {
		t.Errorf("change %v, progress %v, coverage %v", p.change(), p.progress(), p.coverage())
	}
}

// An achievement above its target stays above 100, and the bands meet where
// they should.
func TestTheBandsMeetAtNinetyAndAHundred(t *testing.T) {
	for _, c := range []struct {
		pct  float64
		want string
	}{{89.99, "Not Met"}, {90, "Met Some Targets"}, {99.99, "Met Some Targets"}, {100, "Met Target"}, {100.01, "Exceeded"}, {119.99, "Exceeded"}} {
		if got, _ := UsualBands.Rate(&c.pct); got != c.want {
			t.Errorf("%v is %q, want %q", c.pct, got, c.want)
		}
	}
	if s := share(210, 200); s == nil || *s != 105 {
		t.Errorf("210 of 200 is %v", s)
	}
}
