package clusteroversight

// What the Special Project Analytics page (internal/projectanalytics) reads
// from this one: the published SSA change rules (apps.ssa.change_rules), so
// a school that improved here improved there.

// RuleBook is change_rules.RuleBook, for another page's comparisons.
type RuleBook struct{ book ruleBook }

// NewRuleBook reads the published rules, newest first.
func NewRuleBook(published []ChangeRule) RuleBook {
	rows := make([]changeRuleRow, len(published))
	for i, r := range published {
		rows[i] = changeRuleRow{Intervention: r.Intervention, Country: r.Country, Direction: r.Direction, Threshold: r.Threshold}
	}
	return RuleBook{newRuleBook(rows)}
}

// Pair is change_rules.classify_pairs for one pair of readings: its
// classification and its movement to two places. ok is false where the two
// days are too close together to be a before and after.
func (b RuleBook) Pair(intervention, country string, before, after float64, beforeOn, afterOn string) (classification string, delta float64, ok bool) {
	if !comparable(beforeOn, afterOn) {
		return "", 0, false
	}
	classification, delta = changeBetween(before, after, b.book.rule(intervention, country))
	return classification, delta, true
}

// Mean is change_rules.school_change: a mean movement across interventions,
// judged by the mean of their thresholds.
func (b RuleBook) Mean(movement float64, interventions []string, country string) string {
	classification, _ := changeBetween(0, movement, b.book.schoolRule(interventions, country))
	return classification
}

// Improved and Declined are the two classifications a verdict turns on.
func Improved() string { return rules.Change.Improved }

// Declined is the classification of a fall.
func Declined() string { return rules.Change.Declined }
