package activities

import "testing"

// The Core package slot a hand-over names: by its kind, else by whichever
// number it carries, and the first when the number does not read.
func TestHandOverSlot(t *testing.T) {
	cases := []struct {
		name   string
		h      datingHandOver
		kind   string
		number int
	}{
		{"none named", datingHandOver{}, "", 0},
		{"a kind and its number", datingHandOver{support: " Visit ", visitNumber: "2"}, "visit", 2},
		{"a kind alone", datingHandOver{support: "training"}, "training", 1},
		{"a visit number alone", datingHandOver{visitNumber: "3"}, "visit", 3},
		{"a training number alone", datingHandOver{trainingNumber: "4"}, "training", 4},
		{"a number that does not read", datingHandOver{trainingNumber: "T1"}, "training", 1},
		{"another kind of support", datingHandOver{support: "assessment"}, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if kind, number := c.h.slot(); kind != c.kind || number != c.number {
				t.Fatalf("slot = %q %d, want %q %d", kind, number, c.kind, c.number)
			}
		})
	}
}

// The item's mapping settles the intervention the work records; none of
// these reads the database.
func TestSettledIntervention(t *testing.T) {
	session := &followedSession{Focus: "leadership"}
	silent := &followedSession{}
	cases := []struct {
		name, mode, requested string
		followed              *followedSession
		optional              bool
		want, refusal         string
	}{
		{"standard support names one", "any_ssa_intervention", "leadership", nil, false, "leadership", ""},
		{"standard support names none", "any_ssa_intervention", "", nil, false, "", ""},
		{"standard support names nonsense", "any_ssa_intervention", "nonsense", nil, false, "", "Choose a valid canonical SSA intervention."},
		{"administrative work drops it", "administrative", "leadership", nil, false, "", ""},
		{"a follow-up takes its session's", "inherit_from_source_activity", "", session, false, "leadership", ""},
		{"a follow-up of a session with none", "inherit_from_source_activity", "", silent, true, "", ""},
		{"a follow-up that needs one", "inherit_from_source_activity", "", nil, false, "",
			"Choose the Training or support Activity being followed up, or select one current unresolved SSA intervention."},
		{"no mapping", "", "", nil, false, "", "This Catalogue item has no active intervention mapping."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			it := &item{}
			if c.mode != "" {
				it.Modes = []string{c.mode}
			}
			got, err := settledIntervention(t.Context(), nil, it, c.requested, c.followed, c.optional)
			said := ""
			if err != nil {
				said = err.Error()
			}
			if got != c.want || said != c.refusal {
				t.Fatalf("got %q, %q; want %q, %q", got, said, c.want, c.refusal)
			}
		})
	}
}
