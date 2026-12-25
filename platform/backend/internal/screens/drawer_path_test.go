package screens

import (
	"context"
	"testing"
)

func TestADrawerPathMayNameARecordsStep(t *testing.T) {
	ok := []string{
		"/ia/framework/area/cmwabc123/submit",
		"/ia/framework/indicator/cmwabc123/review",
		"/cce-leadership/engagements/cmwabc123/share",
		"/staff-activity/follow-ups/cmwabc123/acknowledge",
		"/team/coaching/new?kind=field_observation",
		// The ticked schools of a bulk withdrawal, joined as the bar sends them.
		"/partner-oversight/withdraw/bulk?assignment_ids=cmwabc123,cmwdef456",
		// A cost added for one activity is keyed by its code and name.
		"/cost-settings/row/activity:standard_school_visit_ssa_collection:printed_tools_for_every_visit_of_the_term?mode=edit",
	}
	for _, path := range ok {
		if _, err := drawerPath(context.Background(), path); err != nil {
			t.Errorf("%s refused: %v", path, err)
		}
	}
	// A school may be named by its own ID, spaces and capitals included.
	if got, err := drawerPath(context.Background(), "/schools/Browser%20test%203/transfer-owner"); err != nil || got != "/schools/Browser test 3/transfer-owner" {
		t.Errorf("a school ID with spaces: %q, %v", got, err)
	}
	refused := []string{
		"https://elsewhere.example/x",
		"/a/b/c/d/e/f/g",
		"/ia/../framework",
		"/ia/Framework",
		"//host/path",
		"/cost-settings/row/:key",
	}
	for _, path := range refused {
		if _, err := drawerPath(context.Background(), path); err == nil {
			t.Errorf("%s accepted", path)
		}
	}
}
