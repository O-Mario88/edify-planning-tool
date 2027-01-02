package leaveapprovals

import (
	"testing"
)

// Each count stands beside its own label, and each check says its result in
// words: the request with a plan item and no activity must not read as the
// other way round.
func TestTheRequestsCountsStandBesideTheirOwnLabels(t *testing.T) {
	c := selected{leave: leave{staffName: "Ann K.", status: "approved"},
		impact:    impact{activities: 1, planning: 2, partner: 3, funds: 4, due: 5},
		conflicts: []conflict{{kind: "public_holiday"}}}
	got := map[string]string{}
	for _, item := range detail(c).GetPanel().GetItems() {
		for _, row := range item.GetRows().GetRows() {
			got[row.GetLabel()] = row.GetValue()
		}
	}
	for label, want := range map[string]string{"Activities": "1", "Plan Items": "2", "Partner Work": "3", "Fund Requests": "4",
		"My Plan Due": "5", "Holiday Overlap Check": "Check", "Blackout Overlap Check": "Clear", "Planning": "Will Transfer"} {
		if got[label] != want {
			t.Errorf("%s reads %q, want %q", label, got[label], want)
		}
	}
}
