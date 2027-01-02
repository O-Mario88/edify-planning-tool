package orgstructure

import (
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
)

func TestShortIDComesBackWhole(t *testing.T) {
	const id = "8db77dcb-7090-461f-9310-b818e788f80e"
	s := ShortID(id)
	if len(s) > 30 || LongID(s) != id {
		t.Errorf("%q is %d long and comes back as %q", s, len(s), LongID(s))
	}
	for _, other := range []string{"", "cmy2xkn1y00oix3fcedal", "not-an-id"} {
		if ShortID(other) != other || LongID(other) != other {
			t.Errorf("%q changed", other)
		}
	}
}

func sample() (*Structure, Region) {
	uganda, kenya := Country{ID: "u", Code: "UG", Name: "Uganda"}, Country{ID: "k", Code: "KE", Name: "Kenya"}
	r := Region{ID: "r1", Name: "East", Countries: []Country{uganda, kenya}}
	other := Region{ID: "r2", Name: "West", Countries: []Country{{ID: "g", Code: "GH", Name: "Ghana"}}}
	at := func(key, user string, working bool, in ...Country) Appointment {
		p, _ := PositionOf(key)
		return Appointment{ID: key, UserID: user, RegionID: r.ID, Position: p, Kind: Substantive, Working: working, Countries: in}
	}
	return &Structure{Regions: []Region{r, other}, Appointments: []Appointment{
		at(RVP, "vp", true, uganda, kenya), at(HRD, "hr", true, uganda, kenya), at(CD, "cd", true, uganda), at(BTO, "gone", false, uganda, kenya),
	}}, r
}

// Access is what the position allows, in its own countries of its own
// region, for an account that still holds the role.
func TestAccessIsTheIntersection(t *testing.T) {
	s, r := sample()
	as := func(user string) *Access { return s.Access(auth.Principal{UserID: user, ActiveRole: roleOf(s, user)}) }
	for _, c := range []struct {
		user, permission string
		want             int
	}{
		{"vp", Countries, 2}, {"vp", HRSensitive, 0}, {"vp", StructureManage, 0},
		{"hr", HumanResources, 2}, {"hr", HRSensitive, 0}, {"hr", Budget, 0}, {"hr", TasksAssign, 0},
		{"cd", Countries, 1}, {"cd", DirectReports, 0},
		{"gone", Business, 0}, {"stranger", Countries, 0},
	} {
		if got := len(as(c.user).Countries(r.ID, c.permission)); got != c.want {
			t.Errorf("%s has %s in %d countries, want %d", c.user, c.permission, got, c.want)
		}
	}
	// Another region is closed until an administrator grants it to the person;
	// then every position but the two Country Directors' reads its field there,
	// and nobody leads, assigns or reads people outside their region.
	for _, user := range []string{"vp", "hr", "cd", "gone"} {
		if got := as(user).Regions(Countries, Budget, HumanResources, Business); len(got) > 1 || len(got) == 1 && got[0].ID != r.ID {
			t.Errorf("%s reads %v without a grant", user, got)
		}
		if as(user).Reaches("GH") && user != "gone" {
			t.Errorf("%s reaches a country of another region without a grant", user)
		}
	}
	for i := range s.Appointments {
		s.Appointments[i].Elsewhere = []string{"r2"}
	}
	for _, c := range []struct {
		user, permission string
		want             bool
	}{
		{"vp", Countries, true}, {"vp", Budget, true}, {"hr", HumanResources, true},
		{"vp", DirectReports, false}, {"vp", Performance, false}, {"vp", PrioritiesSet, false}, {"vp", TasksAssign, false}, {"vp", HRSensitive, false},
		{"hr", Budget, false}, {"hr", HRSensitive, false}, {"hr", Recommend, false}, {"cd", Countries, false}, {"gone", Business, false}, {"stranger", Countries, false},
	} {
		if got := as(c.user).May("r2", c.permission); got != c.want {
			t.Errorf("%s has %s in another region: %v, want %v", c.user, c.permission, got, c.want)
		}
	}
	if as("vp").Leads("r2") {
		t.Error("the Regional Vice President leads another region")
	}
	if got := as("vp").Regions(Countries); len(got) != 2 || got[0].ID != r.ID {
		t.Errorf("the Regional Vice President's regions are %v, want their own first", got)
	}
	if !as("vp").Leads(r.ID) || as("hr").Leads(r.ID) {
		t.Error("only the Regional Vice President leads the region")
	}
}

func roleOf(s *Structure, user string) string {
	for _, a := range s.Appointments {
		if a.UserID == user {
			return a.Position.Role
		}
	}
	return "CCEO"
}

// The seven report to the Regional Vice President unless an administrator
// named someone else, and never to themselves.
func TestWhoReportsToWhom(t *testing.T) {
	s, r := sample()
	for _, a := range s.Reports(r.ID) {
		if a.Position.Key == RVP {
			t.Fatal("the Regional Vice President is their own direct report")
		}
		if got := s.SupervisorOf(a); got != "vp" {
			t.Errorf("%s reports to %q", a.UserID, got)
		}
	}
	if len(ReportingPositions()) != 7 {
		t.Errorf("%d positions report to the Regional Vice President, want 7", len(ReportingPositions()))
	}
	// No position may approve or pay: such a permission does not exist.
	for _, p := range Permissions {
		if p.Key == "regional.approve_payment" || p.Key == "regional.disburse" {
			t.Errorf("%s is offered", p.Key)
		}
	}
}
