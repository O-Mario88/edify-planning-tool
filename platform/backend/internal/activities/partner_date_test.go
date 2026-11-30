package activities

import "testing"

// A Core school's hand-over is dated in Go only when the package plays no
// part: no slot named, and work the package does not hold for a partner.
func TestOutsideCorePackage(t *testing.T) {
	client, core := &school{Type: "client"}, &school{Type: "core"}
	cases := []struct {
		name string
		sc   *school
		h    datingHandOver
		kind string
		want bool
	}{
		{"a client school's", client, datingHandOver{support: "visit"}, "core_visit", true},
		{"a partner's SSA collection at a Core school", core, datingHandOver{}, "school_visit_ssa_collection", true},
		{"a package visit at a Core school", core, datingHandOver{}, "core_visit", false},
		{"a slot named by its kind", core, datingHandOver{support: " Visit "}, "school_visit_ssa_collection", false},
		{"a slot named by its number", core, datingHandOver{visitNumber: "2"}, "school_visit_ssa_collection", false},
		{"a training slot named", core, datingHandOver{trainingNumber: "1"}, "school_visit_ssa_collection", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.h.outsideCorePackage(c.sc, c.kind); got != c.want {
				t.Fatalf("outsideCorePackage = %v, want %v", got, c.want)
			}
		})
	}
}

// An unmeasured project's hand-over is handed on only where the SSA would
// judge its work: collection work is judged alike either way.
func TestJudgedOutsideSSA(t *testing.T) {
	cases := []struct {
		name string
		h    datingHandOver
		kind string
		want bool
	}{
		{"a measured project's support", datingHandOver{purposeOfVisit: "support"}, "school_visit", false},
		{"SSA Support under an unmeasured project", datingHandOver{outsideSSA: true, purposeOfVisit: partnerSSASupport}, "school_visit", false},
		{"an SSA collection visit under an unmeasured project", datingHandOver{outsideSSA: true, purposeOfVisit: "support"}, "school_visit_ssa_collection", false},
		{"support under an unmeasured project", datingHandOver{outsideSSA: true, purposeOfVisit: "support"}, "school_visit", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.h.judgedOutsideSSA(c.kind); got != c.want {
				t.Fatalf("judgedOutsideSSA = %v, want %v", got, c.want)
			}
		})
	}
}
