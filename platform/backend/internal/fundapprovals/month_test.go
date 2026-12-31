package fundapprovals

import (
	"testing"
	"time"
)

// December of FY2027 is December 2026; March of FY2027 is March 2027.
func TestAMonthIsLookedForInTheCalendarYearItFallsIn(t *testing.T) {
	for month, want := range map[int]string{10: "2026-10-01", 12: "2026-12-01", 1: "2027-01-01", 3: "2027-03-01", 9: "2027-09-01"} {
		if got := firstOf("2027", month).Format(time.DateOnly); got != want {
			t.Errorf("month %d of FY2027 begins %s, want %s", month, got, want)
		}
	}
}

// Three officers have work this week and one has asked for its money: that is
// one request, not three.
func TestOnlyWorkAskedForIsARequest(t *testing.T) {
	plans := []plan{{total: 10}, {total: 20}, {total: 30, req: request{id: "r", status: "submitted_to_pl", total: 30}}}
	items := strip(plans, "submitted_to_pl", "UGX").GetStrip().GetMetrics()
	if len(items) != 4 {
		t.Fatalf("%d figures", len(items))
	}
	for i, want := range []string{"1 request", "1 request", "0 requests", "0 requests"} {
		if items[i].Helper != want {
			t.Errorf("%s: %q, want %q", items[i].Label, items[i].Helper, want)
		}
	}
}
