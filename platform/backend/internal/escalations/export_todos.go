package escalations

import (
	"time"
)

// What the To-Do list reads of an escalation already in hand.

// Overdue is _is_overdue: open and at least its severity's days old.
func Overdue(status, severity string, created, now time.Time) bool {
	return overdue(status, severity, created, now)
}

// SLADays is how many days an escalation of a severity may sit open.
func SLADays(severity string) int { return slaDays(severity) }

// CategoryLabel is a category's words, or the value itself when it has none.
func CategoryLabel(category string) string {
	if label, ok := lookup(rules.Categories, category); ok {
		return label
	}
	return category
}

// AddresseeLabel is who a level is, or "Country Director" for no level.
func AddresseeLabel(level string) string {
	if label, ok := lookup(rules.AddresseeLabels, level); ok {
		return label
	}
	return "Country Director"
}
