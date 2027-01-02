package screens

import "testing"

func TestRecordOf(t *testing.T) {
	for link, want := range map[string][2]string{
		"/schools/1026?tab=ssa":               {"schools", "1026"},
		"/clusters/cmy3nswue004e4wdjdl0h":     {"clusters", "cmy3nswue004e4wdjdl0h"},
		"/clusters/c1a2b3/profile?tab=x&fy=1": {"clusters", "c1a2b3"},
		"/activities/a1b2c3/":                 {"activities", "a1b2c3"},
		"/my-plan/a1b2c3":                     {"activities", "a1b2c3"},
		"/my-plan/smart-route":                {},
		"/my-plan/a1b2c3/cancel-drawer":       {},
		"/clusters/create-drawer":             {},
		"/schools/create-drawer":              {},
		"/activities/closure":                 {},
		"/schools/upload":                     {}, // a page of its own
		"/schools?tab=core":                   {},
		"/schools/1026/edit-drawer":           {}, // its form decides
		"/districts/d1d1":                     {},
		"https://example.org/schools/1026":    {},
		"":                                    {},
	} {
		if kind, id := recordOf(link); kind != want[0] || id != want[1] {
			t.Errorf("recordOf(%q) = %q, %q", link, kind, id)
		}
	}
}
