package projectspage

import "testing"

// A project with one visit closed, one planned and two called off is half
// done, not a quarter.
func TestWorkCalledOffIsNotLeftToFinish(t *testing.T) {
	d := &dashboard{acts: []act{
		{projectID: "p", status: "closed"}, {projectID: "p", status: "scheduled"},
		{projectID: "p", status: "cancelled"}, {projectID: "p", status: "deferred"},
	}}
	if got := d.countsBy()["p"]; got != (counts{total: 2, closed: 1}) {
		t.Errorf("%+v", got)
	}
}
