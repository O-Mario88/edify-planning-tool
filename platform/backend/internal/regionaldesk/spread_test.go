package regionaldesk

import (
	"math"
	"testing"
)

func TestSpreadAddsUpToTheTarget(t *testing.T) {
	for _, target := range []float64{0, 1, 2, 3, 4, 7, 100, 1201, 0.5, 33.33, 99999.99} {
		q := Spread(target)
		if sum := q[0] + q[1] + q[2] + q[3]; math.Abs(sum-target) > 0.0001 {
			t.Errorf("%v spreads to %v, which is %v", target, q, sum)
		}
		if target == math.Trunc(target) {
			for _, x := range q {
				if x != math.Trunc(x) {
					t.Errorf("%v spreads to parts of a school: %v", target, q)
				}
			}
		}
	}
}
