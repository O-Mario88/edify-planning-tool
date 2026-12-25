package programroom_test

import (
	"slices"
	"testing"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/programroom"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

func TestNotHeldIsWhatTheRegionLeavesOut(t *testing.T) {
	want := regional.NotInPlanStatuses()
	if got := slices.Sorted(slices.Values(programroom.NotHeld)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("%v, not %v", got, want)
	}
}

func TestARoomCountsASchoolOnce(t *testing.T) {
	two := 2
	for _, c := range []struct {
		room    programroom.Room
		schools []string
		ok      bool
		more    int
	}{
		{programroom.Room{}, []string{"a", "b", "c"}, true, 3},
		{programroom.Room{Most: &two}, []string{"a", "a", "b"}, true, 2},
		{programroom.Room{Most: &two, Held: []string{"a"}}, []string{"a", "b"}, true, 1},
		{programroom.Room{Most: &two, Held: []string{"a"}}, []string{"b", "c"}, false, 2},
		// More held than a lowered limit allows: what is held stays.
		{programroom.Room{Most: &two, Held: []string{"a", "b", "c"}}, []string{"b"}, true, 0},
		{programroom.Room{Most: &two, Held: []string{"a", "b", "c"}}, []string{"d"}, false, 1},
	} {
		if ok, more := c.room.Takes(c.schools); ok != c.ok || more != c.more {
			t.Errorf("%v takes %v: %v %d", c.room.Held, c.schools, ok, more)
		}
	}
}

func TestTheYearStartsInOctoberInKampala(t *testing.T) {
	for at, want := range map[string]string{"2026-09-30T20:59:00Z": "2026", "2026-09-30T21:01:00Z": "2027", "2026-12-25T00:00:00Z": "2027"} {
		day, _ := time.Parse(time.RFC3339, at)
		if got := programroom.Year(day); got != want {
			t.Errorf("%s: %s, not %s", at, got, want)
		}
	}
}
