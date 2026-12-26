package homecountry

import (
	"reflect"
	"testing"
	"time"
)

const rwanda = `{"code":"RW","name":"Rwanda","currency":"RWF","dialCode":"250","timeZone":"Africa/Kigali","bounds":{"minLat":-2.9,"maxLat":-1,"minLng":28.8,"maxLng":31}}`

func TestUnsetIsUganda(t *testing.T) {
	s, zone, err := load("")
	if err != nil || !reflect.DeepEqual(s, uganda) || zone.String() != "EAT" {
		t.Fatalf("got %+v, %v, %v", s, zone, err)
	}
}

func TestACountryIsReadFromItsSettings(t *testing.T) {
	s, zone, err := load(rwanda)
	if err != nil || s.Code != "RW" || s.Currency != "RWF" {
		t.Fatalf("got %+v, %v", s, err)
	}
	// Kigali is an hour behind Kampala: a day turns at a different moment.
	if got := time.Date(2026, 1, 1, 22, 30, 0, 0, time.UTC).In(zone).Day(); got != 2 {
		t.Errorf("22:30 UTC is the 2nd in Kigali, got day %d", got)
	}
	if got := time.Date(2026, 1, 1, 21, 30, 0, 0, time.UTC).In(zone).Day(); got != 1 {
		t.Errorf("21:30 UTC is still the 1st in Kigali, got day %d", got)
	}
}

func TestUnusableSettingsAreNeverUganda(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":      `RW`,
		"unknown field": `{"code":"RW","colour":"blue"}`,
		"lower case":    `{"code":"rw","name":"Rwanda","currency":"RWF","dialCode":"250","timeZone":"Africa/Kigali","bounds":{"minLat":-2.9,"maxLat":-1,"minLng":28.8,"maxLng":31}}`,
		"a quote in":    `{"code":"RW","name":"Rwanda%'s","currency":"RWF","dialCode":"250","timeZone":"Africa/Kigali","bounds":{"minLat":-2.9,"maxLat":-1,"minLng":28.8,"maxLng":31}}`,
		"no such zone":  `{"code":"RW","name":"Rwanda","currency":"RWF","dialCode":"250","timeZone":"Africa/Nowhere","bounds":{"minLat":-2.9,"maxLat":-1,"minLng":28.8,"maxLng":31}}`,
		"no borders":    `{"code":"RW","name":"Rwanda","currency":"RWF","dialCode":"250","timeZone":"Africa/Kigali"}`,
	} {
		s, _, err := load(raw)
		if err == nil || s.Code != "" {
			t.Errorf("%s: got %+v, %v", name, s, err)
		}
	}
}

func TestLocalizeLeavesUgandaAsItIs(t *testing.T) {
	const text = `{"country":"Uganda","unit":"Cost (UGX)","zone":"Africa/Kampala"}`
	if got := string(localize([]byte(text), uganda)); got != text {
		t.Errorf("Uganda's rules changed: %s", got)
	}
	s, _, _ := load(rwanda)
	if got := string(localize([]byte(text), s)); got != `{"country":"Rwanda","unit":"Cost (RWF)","zone":"Africa/Kigali"}` {
		t.Errorf("got %s", got)
	}
}
