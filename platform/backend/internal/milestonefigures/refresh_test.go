package milestonefigures

import (
	"strings"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pydecimal"
)

func TestAPeriodTargetsFiguresAreTheExistingEngines(t *testing.T) {
	dec := pydecimal.MustParse
	denominator := dec("50")
	zero := dec("0")
	cases := []struct {
		name                         string
		actual, planned              string
		denominator                  *pydecimal.Decimal
		rate, capped                 bool
		wantActual, wantAchieved, st string
	}{
		{name: "a count on its way", actual: "3", planned: "10", wantActual: "3", wantAchieved: "30", st: "in_progress"},
		{name: "a count met", actual: "10", planned: "10", wantActual: "10", wantAchieved: "100", st: "achieved"},
		{name: "nothing yet", actual: "0", planned: "10", wantActual: "0", wantAchieved: "0", st: "not_started"},
		{name: "no plan", actual: "4", planned: "0", wantActual: "4", wantAchieved: "0", st: "in_progress"},
		{name: "the database does the rounding", actual: "1", planned: "160", wantActual: "1", wantAchieved: "0.625", st: "in_progress"},
		{name: "a rate over its schools", actual: "45", planned: "90", denominator: &denominator, rate: true, wantActual: "45", wantAchieved: "100", st: "achieved"},
		{name: "a rate past its schools, capped", actual: "60", planned: "90", denominator: &denominator, rate: true, capped: true, wantActual: "60", wantAchieved: "111.11", st: "achieved"},
		{name: "a rate past its schools, not capped", actual: "60", planned: "90", denominator: &denominator, rate: true, wantActual: "60", wantAchieved: "133.33", st: "achieved"},
		{name: "a rate with no denominator", actual: "45", planned: "90", rate: true, wantActual: "45", wantAchieved: "0", st: "in_progress"},
		{name: "a rate with a zero denominator", actual: "45", planned: "90", denominator: &zero, rate: true, wantActual: "45", wantAchieved: "0", st: "in_progress"},
	}
	for _, tc := range cases {
		got := figuresFor(dec(tc.actual), dec(tc.planned), tc.denominator, tc.rate, tc.capped)
		if dec(got.Actual).Cmp(dec(tc.wantActual)) != 0 || !strings.HasPrefix(got.Achievement, tc.wantAchieved) || got.Status != tc.st {
			t.Errorf("%s: got %+v", tc.name, got)
		}
	}
}
