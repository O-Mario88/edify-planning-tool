package regional

import (
	"testing"
	"time"
)

func TestTheBandsAreTheOwners(t *testing.T) {
	for pct, want := range map[float64]string{0: "Not Met", 89.99: "Not Met", 90: "Met Some Targets", 99.99: "Met Some Targets", 100: "Met Target", 100.01: "Exceeded", 119.99: "Exceeded", 120: "Far Exceeded", 340: "Far Exceeded"} {
		if got, _ := UsualBands.Rate(f(pct)); got != want {
			t.Errorf("%v%% is %q, want %q", pct, got, want)
		}
	}
	if got, _ := UsualBands.Rate(nil); got != "Not measured" {
		t.Errorf("nothing measured is %q", got)
	}
}

// One priority far ahead does not hide another far behind, and one that
// cannot be measured counts as nothing, never as zero.
func TestAPriorityCountsUpToItsLimit(t *testing.T) {
	list := []GoalState{{Standing: Standing{Pct: f(300)}, Expected: f(50)}, {Standing: Standing{Pct: f(20)}, Expected: f(50)}, {Expected: f(50)}}
	pct, due, on, measured := achieved(list, UsualBands)
	if *pct != 60 || *due != 50 || on != 1 || measured != 2 {
		t.Errorf("%v of %v, %d on course of %d", *pct, *due, on, measured)
	}
	if pct, _, _, n := achieved(list[2:], UsualBands); pct != nil || n != 0 {
		t.Errorf("nothing measured reads %v", pct)
	}
}

func TestTheReportsPeriodsHaveEnded(t *testing.T) {
	read := func(day string) map[string]string {
		d, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, p := range Ended(d) {
			if !p.Ends.Before(d) {
				t.Errorf("%s on %s ends %s", p.Kind, day, p.Ends)
			}
			out[p.Kind] = p.Starts.Format(time.DateOnly) + " " + p.Ends.Format(time.DateOnly) + " " + p.Label()
		}
		return out
	}
	for day, want := range map[string]map[string]string{
		"2026-12-30": {"daily": "2026-12-29 2026-12-29 29 December 2026", "weekly": "2026-12-21 2026-12-27 21 Dec to 27 Dec 2026", "monthly": "2026-11-01 2026-11-30 November 2026", "quarterly": "2026-07-01 2026-09-30 Quarter 4, FY2026",
			"midyear": "2025-10-01 2026-03-31 October to March, FY2026", "annual": "2025-10-01 2026-09-30 FY2026"},
		// A Monday, a month, a quarter and a half-year begin.
		"2027-03-01": {"weekly": "2027-02-22 2027-02-28 22 Feb to 28 Feb 2027", "monthly": "2027-02-01 2027-02-28 February 2027"},
		"2027-04-01": {"quarterly": "2027-01-01 2027-03-31 Quarter 2, FY2027", "midyear": "2026-10-01 2027-03-31 October to March, FY2027"},
		"2027-10-01": {"annual": "2026-10-01 2027-09-30 FY2027", "quarterly": "2027-07-01 2027-09-30 Quarter 4, FY2027"},
		"2027-01-03": {"weekly": "2026-12-21 2026-12-27 21 Dec to 27 Dec 2026"},
	} {
		got := read(day)
		for kind, w := range want {
			if got[kind] != w {
				t.Errorf("%s %s: %q, want %q", day, kind, got[kind], w)
			}
		}
	}
}
