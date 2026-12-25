package regional

import (
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

func f(v float64) *float64 { return &v }

// The region's performance is Σ Pi ÷ n over the direct reports with a
// result: someone with none is left out, never counted as zero.
func TestTheRegionLeavesOutWhoHasNoResult(t *testing.T) {
	one := func(Result) float64 { return 1 }
	for name, c := range map[string]struct {
		list []Result
		want *float64
		n    int
	}{
		"nobody":              {nil, nil, 0},
		"no results":          {[]Result{{}, {}}, nil, 0},
		"two of three":        {[]Result{{Pct: f(80)}, {}, {Pct: f(40)}}, f(60), 2},
		"zero is still a one": {[]Result{{Pct: f(0)}, {Pct: f(100)}}, f(50), 2},
	} {
		got, n := weighted(c.list, one)
		if n != c.n || (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %v of %d, want %v of %d", name, got, n, c.want, c.n)
		}
	}
	double := func(r Result) float64 {
		if *r.Pct == 90 {
			return 2
		}
		return 1
	}
	if got, _ := weighted([]Result{{Pct: f(90)}, {Pct: f(30)}}, double); *got != 70 {
		t.Errorf("weighted 2 to 1: %v, want 70", *got)
	}
}

// A record counts once between the holders of one goal: the officer over
// the region is credited with the countries no Country Director holds.
func TestARecordCountsForOneHolder(t *testing.T) {
	uganda, kenya := orgstructure.Country{ID: "u", Name: "Uganda"}, orgstructure.Country{ID: "k", Name: "Kenya"}
	at := func(key, user string, in ...orgstructure.Country) orgstructure.Appointment {
		p, _ := orgstructure.PositionOf(key)
		return orgstructure.Appointment{UserID: user, RegionID: "r", Position: p, Working: true, Countries: in}
	}
	st := &orgstructure.Structure{Regions: []orgstructure.Region{{ID: "r", Countries: []orgstructure.Country{uganda, kenya}}},
		Appointments: []orgstructure.Appointment{at(orgstructure.RPL, "lead", uganda, kenya), at(orgstructure.CD, "director", uganda)}}
	lead := Share{ID: "1", GoalID: "g", UserID: "lead", Position: orgstructure.RPL}
	director := Share{ID: "2", GoalID: "g", UserID: "director", Position: orgstructure.CD}
	both := []Share{lead, director}
	if got := orgstructure.IDs(Credited(st, "r", "schools_visited", both, lead)); len(got) != 1 || got[0] != "k" {
		t.Errorf("the regional officer is credited with %v, want Kenya only", got)
	}
	if got := orgstructure.IDs(Credited(st, "r", "schools_visited", both, director)); len(got) != 1 || got[0] != "u" {
		t.Errorf("the Country Director is credited with %v, want Uganda only", got)
	}
	if got := Credited(st, "r", "schools_visited", []Share{lead}, lead); len(got) != 2 {
		t.Errorf("alone, the regional officer is credited with %d countries, want 2", len(got))
	}
}
