package activities

// PartnerDatingBlock is why a partner cannot date a hand-over at the school
// (its visit gate's partner_reason, with the reason a closed school is given
// when it is dated), or "": a project's hand-over goes past the school's type.
func PartnerDatingBlock(name, schoolType, standing string, project bool) string {
	switch {
	case in(rules.ClosedStatuses, standing):
		return rules.ClosedSchoolMessage
	case project:
		return ""
	}
	return partnerNeverDates(&school{Name: name, Type: schoolType})
}
