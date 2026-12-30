package regional

import (
	"net/url"
	"testing"
	"time"
)

// A period's days, its row among the tallies and the one read by default.
func TestThePeriodsOfTheRegionsNumbers(t *testing.T) {
	for _, x := range []struct {
		kind         string
		at, key      int
		starts, ends string
	}{{"month", 0, 10, "2026-10-01", "2026-10-31"}, {"month", 4, 2, "2027-02-01", "2027-02-28"}, {"month", 11, 9, "2027-09-01", "2027-09-30"},
		{"quarter", 0, 101, "2026-10-01", "2026-12-31"}, {"quarter", 3, 104, "2027-07-01", "2027-09-30"}, {"year", 0, 200, "2026-10-01", "2027-09-30"}} {
		p := spanOf(x.kind, x.at, "2027")
		if p.key() != x.key || p.starts.Format(time.DateOnly) != x.starts || p.ends.Format(time.DateOnly) != x.ends {
			t.Errorf("%s %d is %d, %s to %s", x.kind, x.at, p.key(), p.starts.Format(time.DateOnly), p.ends.Format(time.DateOnly))
		}
	}
	day := func(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }
	for _, x := range []struct{ today, query, name string }{
		{"2026-12-30", "", "November 2026"}, {"2026-10-05", "", "October 2026"}, {"2027-01-01", "", "December 2026"}, {"2027-12-01", "", "September 2027"},
		{"2026-12-30", "period=quarter", "Quarter 1, FY2027"}, {"2027-04-01", "period=quarter", "Quarter 2, FY2027"}, {"2026-12-30", "period=year", "FY2027"},
		{"2026-12-30", "month=2", "February 2027"}, {"2026-12-30", "month=13", "November 2026"}, {"2026-12-30", "period=quarter&quarter=4", "Quarter 4, FY2027"}, {"2026-12-30", "period=week", "November 2026"}} {
		q, _ := url.ParseQuery(x.query)
		if got := (&view{query: q, fy: "2027", today: day(x.today)}).readSpan().name; got != x.name {
			t.Errorf("on %s %q reads %s, want %s", x.today, x.query, got, x.name)
		}
	}
}

// What was achieved stands with its part of the plan, also above it.
func TestWhatWasAchievedShowsItsPartOfThePlan(t *testing.T) {
	for _, x := range []struct {
		done, planned int
		want          string
	}{{742, 810, "742 (91.6%)"}, {0, 12, "0 (0%)"}, {5, 0, "5"}, {1236, 1000, "1,236 (123.6%)"}} {
		if got := withPart(x.done, x.planned); got != x.want || !numeric(got) {
			t.Errorf("%d of %d reads %q, want %q", x.done, x.planned, got, x.want)
		}
	}
	visits := deeds[0]
	if planned, done := visits.pair(tally{VisitsPlanned: 9, Visits: 3}, false); planned != "9" || done != none {
		t.Errorf("a period to come reads %s and %s", planned, done)
	}
	columns, groups := pairs(deeds)
	span := int32(0)
	for _, g := range groups {
		span += g.Span
	}
	if int(span) != len(columns)+1 {
		t.Errorf("the headings span %d columns of %d", span, len(columns)+1)
	}
}
