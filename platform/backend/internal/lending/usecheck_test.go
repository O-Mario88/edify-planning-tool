package lending

import (
	"strings"
	"testing"
	"time"
)

// A confirmed check is one of those due, not one more; and one that somebody
// saw at the school is no longer asked for.
func TestUseChecksAreCountedOnce(t *testing.T) {
	on := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	due, later := on.AddDate(0, 0, -10), on.AddDate(0, 0, 10)
	list := []Loan{
		{Status: active, UseDue: &due, UseCheck: "verified"}, {Status: active, UseDue: &due, UseCheck: "verified"},
		{Status: active, UseDue: &due, UseCheck: "awaiting_verification"}, {Status: active, UseDue: &due, UseCheck: "needs_scheduling"},
		{Status: active, UseDue: &later, UseCheck: "needs_scheduling"},
	}
	sum := Sum(list, on)
	if got := sum.UseChecked(); got != "2 of 4" {
		t.Errorf("checked: %s, want 2 of 4", got)
	}
	last := on
	words := ""
	for _, m := range agenda(lenderSums{lending: lending{Last: &last}}, list, sum, on) {
		words += m.words
	}
	if !strings.Contains(words, "1 loan's use is not checked") {
		t.Errorf("the meeting's agenda says %q", words)
	}
	if got := (Totals{}).UseChecked(); got != "—" {
		t.Errorf("nothing due: %s", got)
	}
}
