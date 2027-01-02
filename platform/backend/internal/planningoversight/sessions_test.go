package planningoversight

import (
	"fmt"
	"testing"
)

// One training that invites 50 schools has a row for each and is one training.
func TestAGroupTrainingIsOneTrainingHoweverManySchoolsItInvites(t *testing.T) {
	var rows []*item
	for n := range 50 {
		rows = append(rows, &item{a: &act{id: "group"}, schoolPK: fmt.Sprint(n)})
	}
	rows = append(rows, &item{a: &act{id: "at a school"}})
	if n := sessionsIn(rows); n != 2 {
		t.Errorf("%d trainings, want 2", n)
	}
}
