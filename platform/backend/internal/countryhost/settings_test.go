package countryhost

import (
	"slices"
	"strings"
	"testing"
)

func environ(change ...string) []string {
	return append([]string{"EDIFY_ENV=test", "EDIFY_DOOR_URL=https://door.test/", "EDIFY_DOOR_PLACE_KEY=" + strings.Repeat("k", 32), "EDIFY_PUBLIC_URL=https://edify.test",
		"EDIFY_HOST_KEY=" + strings.Repeat("m", 32), "EDIFY_HOST_DATABASE_URL=postgres://a@db/postgres", "EDIFY_HOST_BLANK_DATABASE=edify_blank",
		"EDIFY_HOST_GATEWAY=/bin/gateway", "EDIFY_HOST_SCHEDULER=/bin/scheduler"}, change...)
}

func TestLoad(t *testing.T) {
	s, err := Load(environ("EDIFY_COPY_EDIFY_EVIDENCE_STORAGE_DIR=/files/{country}", "EDIFY_COPY_SMTP_HOST=mail"))
	if err != nil {
		t.Fatal(err)
	}
	if s.DoorURL != "https://door.test" || s.Advertise != "http://127.0.0.1" || s.Shared["SMTP_HOST"] != "mail" {
		t.Errorf("read as %+v", s)
	}
	for change, words := range map[string]string{
		"EDIFY_HOST_KEY=short":                               "at least 32",
		"EDIFY_DOOR_URL=":                                    "EDIFY_DOOR_URL is required",
		"EDIFY_PUBLIC_URL=edify.test":                        "must be a base address",
		"EDIFY_HOST_FIRST_PORT=65000":                        "must leave room",
		"EDIFY_COPY_EDIFY_EVIDENCE_STORAGE_DIR=/files":       "must have {country}",
		"EDIFY_COPY_EDIFY_OBJECT_STORAGE_BUCKET=edify-files": "must have {country}",
		"EDIFY_COPY_EDIFY_JWT_SECRET=x":                      "cannot be shared",
		"EDIFY_COPY_EDIFY_DATABASE_URL=x":                    "cannot be shared",
	} {
		if _, err := Load(environ(change)); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: %v", change, err)
		}
	}
}

// Every two-letter code has ports and secrets of its own.
func TestNoTwoCountriesShareAPortOrASecret(t *testing.T) {
	s, err := Load(environ())
	if err != nil {
		t.Fatal(err)
	}
	var ports []int
	keys := map[string]bool{}
	for a := 'A'; a <= 'Z'; a++ {
		for b := 'A'; b <= 'Z'; b++ {
			code := string([]rune{a, b})
			gateway, web := s.ports(code)
			ports = append(ports, gateway, web)
			keys[s.CopyKey(code)] = true
		}
	}
	slices.Sort(ports)
	if n := len(slices.Compact(ports)); n != 2*26*26 || len(keys) != 26*26 {
		t.Errorf("%d ports and %d keys for 676 countries", n, len(keys))
	}
}
