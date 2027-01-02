package evidencecenter

import "testing"

// Paginator.get_page: the first page for anything not a number, the last
// for a number out of range on either side.
func TestPageOf(t *testing.T) {
	cases := []struct {
		raw   string
		total int
		want  int
	}{
		{"", 271, 1}, {"x", 271, 1}, {"2", 271, 2}, {"6", 271, 6}, {"7", 271, 6}, {"99", 271, 6},
		{"0", 271, 6}, {"-3", 271, 6}, {"1", 0, 1}, {"2", 0, 1},
	}
	for _, c := range cases {
		if got := pageOf(c.raw, c.total); got != c.want {
			t.Errorf("pageOf(%q, %d) = %d, want %d", c.raw, c.total, got, c.want)
		}
	}
}

// Each state's one action, as evidence_center_view chooses it.
func TestAction(t *testing.T) {
	staff, partner := record{id: "a1", delivery: "staff"}, record{id: "a2", delivery: "partner"}
	cases := []struct {
		tab        string
		r          record
		text, href string
		drawer     bool
	}{
		{"pending", partner, "View details", "/my-plan/a2", false}, // A partner's work is theirs to prove.
		{"pending", staff, "View details", "/my-plan/a1", false},
		{"sf_missing", staff, "Enter SF ID", "/activities/a1/salesforce-id", true},
		{"verified", partner, "View evidence packet", "/activities/a2/evidence/detail", false},
		{"submitted", partner, "View details", "/my-plan/a2", false},
	}
	for _, c := range cases {
		a := action(c.tab, c.r)
		if a.GetText() != c.text || a.GetHref() != c.href || a.GetDrawer() != c.drawer {
			t.Errorf("%s %s: got %q %q %v", c.tab, c.r.delivery, a.GetText(), a.GetHref(), a.GetDrawer())
		}
	}
}
