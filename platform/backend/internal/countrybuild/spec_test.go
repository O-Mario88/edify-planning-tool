package countrybuild

import (
	"strings"
	"testing"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

func rwanda() Spec {
	return Spec{Settings: homecountry.Settings{Code: "rw", Name: " Rwanda ", Currency: "rwf", TimeZone: "Africa/Kigali", DialCode: "+250",
		Bounds: homecountry.Bounds{MinLat: -2.9, MaxLat: -1, MinLng: 28.8, MaxLng: 31}},
		Places:     []Place{{"Kigali", "Gasabo", "Remera", ""}, {"kigali ", "gasabo", "Remera", ""}, {"Kigali", "Kicukiro", "", ""}},
		FirstAdmin: Person{"Test Admin", "Admin@Example.org"}}
}

func TestASpecIsTidied(t *testing.T) {
	s, err := rwanda().Clean()
	if err != nil {
		t.Fatal(err)
	}
	if s.Settings.Code != "RW" || s.Settings.Name != "Rwanda" || s.Settings.DialCode != "250" || s.Language != "en" || s.Levels.SubCounty != "Sub-county" {
		t.Errorf("not tidied: %+v", s)
	}
	if len(s.Places) != 2 || s.FirstAdmin.Email != "admin@example.org" {
		t.Errorf("places %v, admin %v", s.Places, s.FirstAdmin)
	}
}

func TestASpecThatCannotBeUsedSaysWhy(t *testing.T) {
	for want, change := range map[string]func(*Spec){
		"Uganda already has":       func(s *Spec) { s.Settings.Code = "UG" },
		"time zone must be":        func(s *Spec) { s.Settings.TimeZone = "Africa/Nowhere" },
		"Upload the country's":     func(s *Spec) { s.Places = nil },
		"needs both a region":      func(s *Spec) { s.Places[0].District = "" },
		"has a parish but no":      func(s *Spec) { s.Places[0].SubCounty, s.Places[0].Parish = "", "X" },
		"is under both":            func(s *Spec) { s.Places[1].Region = "East" },
		"first administrator's em": func(s *Spec) { s.FirstAdmin.Email = "nobody" },
		"cannot be a head office":  func(s *Spec) { s.Settings.HeadOfficeDistricts = []string{"Huye"} },
		"main language must be":    func(s *Spec) { s.Language = "fr"; s.Languages = []string{"en"} },
	} {
		s := rwanda()
		change(&s)
		if _, err := s.Clean(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func TestPlacesAreReadByTheCountrysOwnWords(t *testing.T) {
	levels := Levels{Region: "Province", District: "District", SubCounty: "Sector", Parish: "Cell"}
	got, err := PlacesFromRows([][]string{{"District", "PROVINCE", "sector"}, {"Gasabo", "Kigali", "Remera"}, {"", "", ""}}, levels)
	if err != nil || len(got) != 1 || got[0] != (Place{"Kigali", "Gasabo", "Remera", ""}) {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := PlacesFromRows([][]string{{"Town"}, {"Gasabo"}}, levels); err == nil || !strings.Contains(err.Error(), "Province and District are needed") {
		t.Errorf("got %v", err)
	}
}
