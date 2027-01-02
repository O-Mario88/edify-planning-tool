package acting

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pageaccess"
)

func appointment(t *testing.T, key string) *auth.ActingAppointment {
	t.Helper()
	role, ok := ByKey(key)
	if !ok {
		t.Fatalf("no acting role %q", key)
	}
	return &auth.ActingAppointment{RoleKey: key, ActingRole: role.ActingRole, AppointeeRole: role.AppointeeRole, Label: role.Label,
		SeatName: "Program Lead 1", SeatStaffID: "seat", SeatUserID: "seat-user", ScopeType: role.ScopeType}
}

// Every action of the existing application is answered as its own middleware
// answers it (export_acting_policy).
func TestEveryActionIsSentAsTheExistingApplicationSendsIt(t *testing.T) {
	raw, err := os.ReadFile("testdata/writes.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		View  string
		Pages []string
		May   []string
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) < 900 {
		t.Fatalf("only %d actions", len(rows))
	}
	for _, key := range []string{"acting_pl", "acting_cd"} {
		role, _ := ByKey(key)
		sent := 0
		for _, r := range rows {
			want := slices.Contains(r.May, key)
			if got := role.sends(r.View, r.Pages); got != want {
				t.Errorf("%s %s %v: sends = %v, the existing application %v", key, r.View, r.Pages, got, want)
			}
			if want {
				sent++
			}
		}
		if sent == 0 {
			t.Errorf("%s sends nothing", key)
		}
	}
}

func TestWithheld(t *testing.T) {
	for _, x := range []struct {
		key, path string
		want      bool
	}{
		{"acting_pl", "/leave/approvals", true},
		{"acting_pl", "/fund-approvals", true},
		{"acting_pl", "/fund-approvals/", true},
		{"acting_pl", "/budget?period=month", true},
		{"acting_pl", "/priorities", true}, // it draws My Performance
		{"acting_pl", "/pl/review-queue", false},
		{"acting_pl", "/my-plan", false},
		{"acting_cd", "/country-budget/", true},
		{"acting_cd", "/my-plan", true},
		{"acting_cd", "/planning-monitor/", false},
		// Not withheld: the acting role never had it, so its own refusal answers.
		{"acting_pl", "/hr/performance-cycle", false},
	} {
		if got := Withheld(appointment(t, x.key), x.path); got != x.want {
			t.Errorf("Withheld(%s, %s) = %v", x.key, x.path, got)
		}
	}
}

func TestMaySend(t *testing.T) {
	for _, x := range []struct {
		key, path string
		want      bool
	}{
		{"acting_pl", "/planning/schedule", true},
		{"acting_pl", "/pl/review-queue/x/confirm", true},
		{"acting_pl", "/team/coaching/record", true},
		{"acting_pl", "/fund-approvals/x/approve", false},
		{"acting_pl", "/training-ceilings/country/set", false},
		{"acting_pl", "/training-ceilings/set", true},
		{"acting_pl", "/settings/two-step", true},
		{"acting_cd", "/country-planning-oversight/send", true},
		{"acting_cd", "/escalations", true},
		{"acting_cd", "/settings/two-step", true},
		{"acting_cd", "/planning/schedule", false},
		{"acting_cd", "/calendar/events", false},
		{"acting_cd", "/target-distribution", false},
		// A path only Go has is delegated by nothing.
		{"acting_pl", "/edtech/programs/add", false},
		{"acting_pl", "/regional/structure/appoint", false},
	} {
		if got := MaySend(appointment(t, x.key), x.path); got != x.want {
			_, pages, known := pageaccess.View(x.path)
			t.Errorf("MaySend(%s, %s) = %v (pages %v, known %v)", x.key, x.path, got, pages, known)
		}
	}
}

func TestPresent(t *testing.T) {
	a := appointment(t, "acting_pl")
	own := auth.Principal{Account: auth.Account{UserID: "u", StaffProfileID: "s", ActiveRole: "CCEO", Roles: []string{"CCEO"}, Acting: a}}
	if got := Present(own); got.Seat != nil || got.ActiveRole != "CCEO" || got.RoleKey() != "CCEO" {
		t.Fatalf("a person working in their own role was presented: %+v", got)
	}
	acting := own
	acting.InActingAppointment = true
	got := Present(acting)
	if got.ActiveRole != "Program Lead" || got.RoleKey() != "acting_pl" || got.InActingAppointment || got.Seat != a || !got.ActsForLeader() {
		t.Fatalf("presented as %+v", got)
	}
	if got.StaffProfileID != "s" || got.UserID != "u" || got.OwnRole() != "CCEO" || got.TeamStaffID() != "seat" ||
		!slices.Equal(got.SupervisorIDs(), []string{"seat", "s"}) && !slices.Equal(got.SupervisorIDs(), []string{"s", "seat"}) {
		t.Fatalf("own work or team moved: %+v %v", got, got.SupervisorIDs())
	}
	acting.Acting = nil
	if got := Present(acting); !got.InActingAppointment {
		t.Fatal("an acting person without their appointment was let through")
	}
}
