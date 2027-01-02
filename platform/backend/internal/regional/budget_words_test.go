package regional

import (
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// While no month is approved, the share paid is of what was asked for, and
// the figure says so. Countries of both kinds are added up on their own bases.
func TestBudgetUseSaysWhatItIsMeasuredAgainst(t *testing.T) {
	a, b := orgstructure.Country{ID: "a"}, orgstructure.Country{ID: "b"}
	list := map[string]Money{"a": {Currency: "UGX", Requested: 300, Paid: 100}, "b": {Currency: "UGX", Envelope: 100, Requested: 500, Paid: 50}}
	for _, c := range []struct {
		countries []orgstructure.Country
		words     string
		used      float64
	}{
		{[]orgstructure.Country{a}, "Paid out of what was requested. No budget is approved yet", 100.0 / 3},
		{[]orgstructure.Country{b}, "Paid out of what was approved", 50},
		{[]orgstructure.Country{a, b}, "Paid out of what was approved, or requested where no budget is approved yet", 37.5},
	} {
		if got := outOf(list, c.countries); got != c.words {
			t.Errorf("%q, want %q", got, c.words)
		}
		if _, _, used := sums(list, c.countries); used == nil || *used-c.used > 0.001 || c.used-*used > 0.001 {
			t.Errorf("%s: used %v, want %v", c.words, used, c.used)
		}
	}
}
