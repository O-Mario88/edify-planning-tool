package routeplan

import (
	"context"
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	routesv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/routes/v1"
)

func dayService(router Router) *Service {
	return NewService(nil, router, func() time.Time { return time.Date(2026, 12, 29, 6, 0, 0, 0, kampala) }, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func placedStops(points ...LatLng) []SmartStopInput {
	out := []SmartStopInput{}
	for i, at := range points {
		id := string(rune('a' + i))
		out = append(out, SmartStopInput{School: school{pin: &routesv1.SchoolPin{SchoolId: id, Name: "School " + id, LocationStatus: LocationRecorded}, at: at},
			VisitMinutes: 60, AppointmentMin: -1})
	}
	return out
}

func TestADaysSettingsAreCheckedBeforeItIsPlanned(t *testing.T) {
	for _, tc := range []struct {
		start, end string
		visit, brk int
		ok         bool
	}{
		{"", "", 0, 0, true},
		{"08:00", "17:00", 60, 30, true},
		{"08:00", "09:00", 15, 0, true},
		{"08:00", "08:59", 60, 30, false},
		{"17:00", "08:00", 60, 30, false},
		{"8am", "17:00", 60, 30, false},
		{"08:00", "25:00", 60, 30, false},
		{"08:00", "17:00", 100000, 30, false},
		{"08:00", "17:00", 14, 30, false},
		{"08:00", "17:00", -5, 30, false},
		{"08:00", "17:00", 60, -1, false},
	} {
		if why := checkDay(tc.start, tc.end, tc.visit, tc.brk); (why == "") != tc.ok {
			t.Errorf("checkDay(%q, %q, %d, %d) = %q", tc.start, tc.end, tc.visit, tc.brk, why)
		}
	}
}

// The planner's hours are the ones on its screens: 08:00 to 17:00.
func TestTheUsualDayEndsWhenTheScreensSayItDoes(t *testing.T) {
	if got := clock(workEndMinutes(startMinutes())); got != "17:00" {
		t.Errorf("the usual work end is %s", got)
	}
	if got := clock(24*60 + 44); got != "00:44 next day" {
		t.Errorf("44 minutes past midnight reads %q", got)
	}
	if got := timeOnly(clock(24*60 + 44)); got != "00:44" {
		t.Errorf("stored as %q", got)
	}
}

// A day that ends at the start is late when the way back is, and the
// message says why a finish before the work end can still be too late.
func TestTheWayBackIsPartOfTheDay(t *testing.T) {
	s := dayService(&mockRoadRouter{name: "osrm"})
	start := LatLng{Lat: 0.30, Lng: 32.60}
	in := SmartOptimizeInput{Date: "2026-12-29", Mode: SmartModeFastest, WorkStart: "08:00", WorkEnd: "10:00", Start: &start, StartLabel: "Office",
		End: &start, EndLabel: "Office", Stops: placedStops(LatLng{Lat: 0.45, Lng: 32.60})}
	res := s.OptimizeSmart(context.Background(), in)
	if res.Stops[0].Conflict != "" || res.ReturnConflict == "" || res.IsRecommended || !strings.Contains(strings.Join(res.Warnings, " "), "Back at Office at "+res.ReturnArrival) {
		t.Errorf("back at %s: conflict %q, warnings %q", res.ReturnArrival, res.ReturnConflict, res.Warnings)
	}
	in.WorkEnd = "17:00"
	if res = s.OptimizeSmart(context.Background(), in); res.ReturnConflict != "" || res.ReturnArrival == "" {
		t.Errorf("a day with room: back at %q, conflict %q", res.ReturnArrival, res.ReturnConflict)
	}
	in.WorkEnd, in.BreakMinutes, in.End = "09:45", 30, nil
	if got := s.OptimizeSmart(context.Background(), in).Stops[0].Conflict; !strings.Contains(got, "no room for the 30-minute break before the 09:45 work end") {
		t.Errorf("the conflict reads %q", got)
	}
}

// The order chosen counts the way back: checked against every order there is.
func TestTheFastestOrderCountsTheWayBack(t *testing.T) {
	s := dayService(&mockRoadRouter{name: "osrm"})
	start := LatLng{Lat: 0.30, Lng: 32.60}
	pts := []LatLng{{0.31, 32.80}, {0.45, 32.61}, {0.38, 32.95}, {0.52, 32.75}, {0.24, 32.70}, {0.60, 32.90}}
	for _, back := range []*LatLng{nil, &start} {
		res := s.OptimizeSmart(context.Background(), SmartOptimizeInput{Date: "2026-12-29", Mode: SmartModeFastest, WorkEnd: "12:00",
			Start: &start, StartLabel: "Office", End: back, EndLabel: "Office", Stops: placedStops(pts...)})
		best := int64(math.MaxInt64)
		permute([]int{0, 1, 2, 3, 4, 5}, func(order []int) {
			line := []LatLng{start}
			for _, i := range order {
				line = append(line, pts[i])
			}
			if back != nil {
				line = append(line, *back)
			}
			r, _ := (&mockRoadRouter{}).RouteDetailed(context.Background(), line, RouteOptions{})
			var total int64
			for _, l := range r.Legs {
				total += l.Seconds
			}
			best = min(best, total)
		})
		if res.Totals.RoadSeconds != best {
			t.Errorf("returning %t: %d seconds, the best is %d", back != nil, res.Totals.RoadSeconds, best)
		}
	}
}

func TestARoadReportedImpassableIsNeverRecommended(t *testing.T) {
	s := dayService(&mockRoadRouter{name: "osrm"})
	in := SmartOptimizeInput{Date: "2026-12-29", Mode: SmartModeBalanced, Stops: placedStops(LatLng{0.35, 32.60}, LatLng{0.40, 32.60})}
	if !s.OptimizeSmart(context.Background(), in).IsRecommended {
		t.Fatal("the route is not recommended to begin with")
	}
	for impact, recommended := range map[string]bool{"advisory": true, "delay": true, "impassable": false} {
		in.RoadConditions = []RoadConditionAlert{{RoadName: "Sezibwa Bridge", Lat: 0.35, Lng: 32.60, RadiusMeters: 1500, Category: "bridge_damaged",
			ImpactLevel: impact, VerificationStatus: "unverified"}}
		res := s.OptimizeSmart(context.Background(), in)
		if res.IsRecommended != recommended || strings.Contains(res.RecommendationNote, "Sezibwa Bridge") == recommended {
			t.Errorf("%s: recommended %t, %q", impact, res.IsRecommended, res.RecommendationNote)
		}
	}
}

func TestAMotorcycleOnACarsRoadsSaysSo(t *testing.T) {
	for _, tc := range []struct {
		transport, provider string
		said                bool
	}{{"DRIVE", "osrm", false}, {"", "osrm", false}, {"TWO_WHEELER", "osrm", true}, {"TWO_WHEELER", "google", false}, {"TWO_WHEELER", "none", false}, {"WALK", "osrm", true}} {
		if got := transportNote(tc.transport, tc.provider); (got != "") != tc.said {
			t.Errorf("%s by %s says %q", tc.transport, tc.provider, got)
		}
	}
}

func TestDirectionsLeaveWhenTheDayDoes(t *testing.T) {
	today := time.Date(2026, 12, 29, 0, 0, 0, 0, kampala)
	at := func(h, m int) time.Time { return today.Add(time.Duration(h*60+m) * time.Minute) }
	for _, tc := range []struct {
		name       string
		day, now   time.Time
		settingOff bool
		want       string
	}{
		{"a later day", today.AddDate(0, 0, 2), at(14, 0), true, "2026-12-31 08:30"},
		{"today, before work", today, at(6, 10), false, "2026-12-29 08:30"},
		{"today, setting off early", today, at(6, 10), true, "2026-12-29 06:10"},
		{"today, after the start", today, at(11, 5), false, "2026-12-29 11:05"},
	} {
		if got := leaving(tc.day, tc.now, 8*60+30, tc.settingOff).Format("2006-01-02 15:04"); got != tc.want {
			t.Errorf("%s leaves %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestASchoolStillLeftOutSaysWhy(t *testing.T) {
	var r SmartRouteResult
	for _, code := range []string{leftForHours, leftNoRoad, leftByChoice, leftSince} {
		r.exclude(school{pin: &routesv1.SchoolPin{SchoolId: code}}, code, stillLeftReason(code), SchoolPriority{Band: "high"})
	}
	seen := map[string]bool{}
	for _, ex := range r.Excluded {
		if ex.Reason == "" || seen[ex.Reason] {
			t.Errorf("%s says %q", ex.ReasonCode, ex.Reason)
		}
		seen[ex.Reason] = true
	}
	if r.Totals.SchoolsExcluded != 4 {
		t.Errorf("%d counted as left out", r.Totals.SchoolsExcluded)
	}
}
