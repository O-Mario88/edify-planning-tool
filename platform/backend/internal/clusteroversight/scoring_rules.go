package clusteroversight

// WeightedScore is one score and the parts it weighs.
type WeightedScore struct {
	Key, Title string
	Parts      []WeightedPart
}

// WeightedPart is one part of a score, or one threshold, and its default.
type WeightedPart struct {
	Key, Label string
	Default    float64
}

// WeightedScores are the scores Cluster Scoring sets, in the page's order.
func WeightedScores() []WeightedScore {
	out := []WeightedScore{}
	for _, key := range scoreOrder {
		s := WeightedScore{Key: key, Title: rules.Scores[key].Title}
		for _, d := range rules.Scores[key].Dimensions {
			s.Parts = append(s.Parts, WeightedPart{Key: d.Key, Label: d.Label, Default: d.Weight})
		}
		out = append(out, s)
	}
	return out
}

// MaturityRules are the maturity thresholds, in the page's order.
func MaturityRules() []WeightedPart {
	out := []WeightedPart{}
	for _, key := range maturityRuleOrder {
		out = append(out, WeightedPart{Key: key, Label: maturityLabels[key], Default: rules.MaturityDefaults[key]})
	}
	return out
}
