package debriefs

import (
	"reflect"
	"testing"
)

func stored(theme, kind string, mentions, staff, schools float64, ids []any, places []any, sources ...string) map[string]any {
	list := []any{}
	for _, id := range sources {
		list = append(list, map[string]any{"debrief_id": id, "excerpt": "x"})
	}
	return map[string]any{"theme": theme, "label": theme, "kind": kind, "mentions": mentions, "unique_staff": staff,
		"schools_affected": schools, "activities_affected": 1.0, "school_ids": ids, "districts_affected": places,
		"confidence": "high", "sources": list}
}

// Two teams raising one theme are one cluster: a school or district both name
// counts once, and neither team's staff are counted twice.
func TestTheCountryReportMergesItsTeamsThemes(t *testing.T) {
	m := newMerge()
	m.add(stored("praise", "positive", 1, 1, 1, []any{"s9"}, nil, "d9"), "Ann", true)
	m.add(stored("roads", "challenge", 3, 2, 2, []any{"s1", "s2"}, []any{"Mukono"}, "d1", "d2", "d3"), "Ann", true)
	m.add(stored("roads", "challenge", 2, 1, 2, []any{"s2", "s3"}, []any{"Jinja", "Mukono"}, "d4"), "Ben", true)
	m.add(stored("roads", "challenge", 1, 1, 1, []any{"s4"}, nil, "d5"), directTeam, false)
	got := m.clusters()
	if len(got) != 2 || got[0]["theme"] != "roads" {
		t.Fatalf("clusters = %v, want the challenge first", got)
	}
	roads := got[0]
	for key, want := range map[string]any{
		"mentions": 6, "unique_staff": 4, "schools_affected": 4, "activities_affected": 3,
		"districts_affected": []string{"Jinja", "Mukono"}, "pl_teams": []string{"Ann", "Ben", directTeam},
	} {
		if !reflect.DeepEqual(roads[key], want) {
			t.Errorf("%s = %v, want %v", key, roads[key], want)
		}
	}
	if n := len(roads["sources"].([]any)); n != 4 {
		t.Errorf("sources = %d, want two of each team's", n)
	}
	if _, kept := roads["school_ids"]; kept {
		t.Error("the country report names its schools by id")
	}
}
