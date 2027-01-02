package routeplan

import (
	"slices"
	"testing"
	"time"
)

func codes(list []leftOut) map[string]string {
	out := map[string]string{}
	for _, x := range list {
		out[x.SchoolID] = x.ReasonCode
	}
	return out
}

func ids(list []school) []string {
	out := []string{}
	for _, sc := range list {
		out = append(out, sc.pin.SchoolId)
	}
	return out
}

// What a save keeps as left out, and what stays news: a school taken off the
// route or without GPS is known; one planned while the page was open is not.
func TestASaveKeepsWhatItLeftOut(t *testing.T) {
	planned := []school{
		makeTestSchool("on", "1", "On", 0.31, 32.58, LocationRecorded, "a1"),
		makeTestSchool("removed", "2", "Removed", 0.32, 32.58, LocationRecorded, "a2"),
		makeTestSchool("late", "3", "Late", 0.33, 32.58, LocationRecorded, "a3"),
		makeTestSchool("nogps", "4", "No GPS", 0, 0, LocationMissing, "a4"),
		makeTestSchool("news", "5", "News", 0.34, 32.58, LocationRecorded, "a5"),
	}
	st := settingsOf(saveRouteHTTPRequest{
		WorkStart: "07:30", WorkEnd: "16:15", VisitLength: 45, LockedIDs: []string{"on", "removed"},
		Stops:   []SmartStopOutput{{SchoolID: "on"}},
		LeftOut: []leftOut{{"removed", "left_out"}, {"late", leftForHours}, {"elsewhere", "left_out"}},
	}, planned)
	if st.WorkStart != "07:30" || st.WorkEnd != "16:15" || st.VisitMinutes != 45 || !slices.Equal(st.Locked, []string{"on"}) {
		t.Errorf("settings: %+v", st)
	}
	kept := codes(st.LeftOut)
	if len(kept) != 3 || kept["removed"] != leftByChoice || kept["late"] != leftForHours || kept["nogps"] != "missing_gps" {
		t.Errorf("left out: %v", kept)
	}

	left, since := againstPlan([]string{"on"}, planned, &st)
	if !slices.Equal(ids(since), []string{"news"}) {
		t.Errorf("planned since the save: %v", ids(since))
	}
	if got := codes(left); len(got) != 4 || got["news"] != leftSince || got["removed"] != leftByChoice {
		t.Errorf("not on the route: %v", got)
	}
}

func TestASchoolGivenGPSAfterTheSaveSaysSo(t *testing.T) {
	st := &routeSettings{WorkStart: "08:00", LeftOut: []leftOut{{"s", "missing_gps"}}}
	left, since := againstPlan(nil, []school{makeTestSchool("s", "1", "S", 0.31, 32.58, LocationRecorded, "a")}, st)
	if len(since) != 0 || codes(left)["s"] != leftGPSAdded {
		t.Errorf("left %v since %v", left, ids(since))
	}
}

// The phone saves an order only, so a school it could not place is not news.
func TestAPhoneSavedDayDoesNotCallASchoolWithNoGPSNew(t *testing.T) {
	planned := []school{
		makeTestSchool("nogps", "1", "No GPS", 0, 0, LocationMissing, "a1"),
		makeTestSchool("news", "2", "News", 0.31, 32.58, LocationRecorded, "a2"),
	}
	if _, since := againstPlan([]string{"x"}, planned, nil); !slices.Equal(ids(since), []string{"news"}) {
		t.Errorf("planned since the save: %v", ids(since))
	}
}

// The field day's order wins: the phone may have saved after the web, and a
// day that has started keeps the order it started with.
func TestTheFieldDaysOrderIsTheSavedOrder(t *testing.T) {
	plan := &SavedRouteSummary{SchoolIDs: []string{"a", "b"}}
	if got := savedOrder(fieldDay{order: []string{"b", "a"}}, plan); !slices.Equal(got, []string{"b", "a"}) {
		t.Errorf("order: %v", got)
	}
	if got := savedOrder(fieldDay{}, plan); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("order: %v", got)
	}
	if savedOrder(fieldDay{}, nil) != nil {
		t.Error("nothing is saved")
	}
}

func TestAReopenedRouteKeepsItsOrderUnderItsMode(t *testing.T) {
	svc := &Service{router: &mockRoadRouter{name: "osrm"}, name: "osrm", now: func() time.Time { return time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC) }}
	stops := []SmartStopInput{}
	for i, lat := range []float64{0.30, 0.60, 0.31, 0.61} {
		id := string(rune('a' + i))
		stops = append(stops, SmartStopInput{School: makeTestSchool(id, id, id, lat, 32.58, LocationRecorded, "v"+id), AppointmentMin: -1})
	}
	in := SmartOptimizeInput{Mode: SmartModeBalanced, Stops: stops, KeepOrder: true}
	got := []string{}
	res := svc.OptimizeSmart(t.Context(), in)
	for _, st := range res.Stops {
		got = append(got, st.SchoolID)
	}
	if !slices.Equal(got, []string{"a", "b", "c", "d"}) || res.Mode != SmartModeBalanced {
		t.Errorf("order %v mode %s", got, res.Mode)
	}
	in.KeepOrder = false
	if free := svc.OptimizeSmart(t.Context(), in); free.Stops[1].SchoolID == "b" {
		t.Error("the test's order is already the best one, so it shows nothing")
	}
}
