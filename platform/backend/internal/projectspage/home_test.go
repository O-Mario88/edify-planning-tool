package projectspage

import (
	"testing"
	"time"
)

func TestTheQueuePutsWhatIsUrgentFirst(t *testing.T) {
	today := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	on := func(days int) *time.Time { at := today.AddDate(0, 0, days); return &at }
	school := "Zebra Primary"
	d := &dashboard{projects: []project{{id: "p1", name: "CCSEL", ceiling: 100}, {id: "p2", name: "ECC", ceiling: 100}},
		lines: []line{{projectID: "p1", amount: 150}, {projectID: "p2", amount: 100}}}
	list := []work{
		{id: "seen", project: "p1", status: "awaiting_ia_verification", planned: on(-9)},
		{id: "late", project: "p2", status: "scheduled", planned: on(-1), school: &school},
		{id: "due", project: "p1", status: "scheduled", planned: on(0)},
		{id: "back", project: "p1", status: "returned_by_ia", planned: on(-3)},
		{id: "bare", project: "p1", status: "completed", evidence: "none", planned: on(-20)},
		{id: "done", project: "p1", status: "completed", evidence: "accepted", planned: on(-20)},
		{id: "wrong", project: "p1", status: "completed", evidence: "rejected", planned: on(-2)},
		{id: "partner", project: "p1", status: "assigned_to_partner", delivery: "partner", planned: on(-30)},
	}
	got := d.concerns(list, today)
	want := []string{"Returned for correction", "Evidence needs correction", "Overdue activity", "Budget variance", "Partner confirmation pending", "Evidence needs attention", "IA review pending"}
	if len(got) != len(want) {
		t.Fatalf("queued %+v", got)
	}
	for i, issue := range want {
		if got[i].Issue != issue {
			t.Errorf("%d is %q, want %q", i, got[i].Issue, issue)
		}
	}
	if got[2].Title != school || got[2].Project != "ECC" || got[2].URL != "/my-plan/late" || got[0].Title != "Project activity" {
		t.Errorf("the late visit reads %+v", got[2])
	}
	if got[3].URL != "/projects/p1#budget-execution" || got[3].Detail != "Planned cost is UGX 50 over the project ceiling." {
		t.Errorf("the budget reads %+v", got[3])
	}
}
