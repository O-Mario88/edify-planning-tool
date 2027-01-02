package orgstructure

import "slices"

// planned are the regional activities only some positions plan, by their
// catalogue codes. One that is not here, such as a refresher training or an
// activity an administrator adds, is any planning position's.
var planned = map[string][]string{
	OTC: {
		"REGIONAL_TEACHER_MEETING", "REGIONAL_TEACHER_CONSULTATION", "REGIONAL_TEACHER_FOLLOW_UP", "REGIONAL_ONLINE_ORIENTATION", "REGIONAL_COURSE_INDUCTION", "REGIONAL_LMS_ONBOARDING", "REGIONAL_VIRTUAL_WORKSHOP", "REGIONAL_WEBINAR",
		"REGIONAL_TEACHER_COACHING", "REGIONAL_TEACHER_MENTORING", "REGIONAL_TECHNICAL_SUPPORT", "REGIONAL_CURRICULUM_REVIEW", "REGIONAL_COURSE_DEVELOPMENT", "REGIONAL_FACILITATOR_MEETING", "REGIONAL_TECHNICAL_PARTNER_MEETING",
		"REGIONAL_CLUB_MENTOR_TRAINING", "REGIONAL_CLUB_SUPPORT", "REGIONAL_INNOVATION_SESSION", "REGIONAL_PROGRESS_REVIEW", "REGIONAL_TEACHER_FEEDBACK", "REGIONAL_LEARNING_EVALUATION",
	},
	RPL: {
		"REGIONAL_STRATEGY_MEETING", "REGIONAL_PLANNING_MEETING", "REGIONAL_LEARNING_EXCHANGE", "REGIONAL_COUNTRY_REVIEW", "REGIONAL_COUNTRY_SUPPORT", "REGIONAL_DEPARTMENT_REVIEW", "REGIONAL_PARTNER_REVIEW", "REGIONAL_STAKEHOLDER_MEETING",
		"REGIONAL_PL_TRAINING", "REGIONAL_CCEO_TRAINING", "REGIONAL_TRAINING_OF_TRAINERS", "REGIONAL_STAFF_ORIENTATION", "REGIONAL_STAFF_COACHING", "REGIONAL_LEADERSHIP_COACHING", "REGIONAL_CORE_SCHOOL_VISIT", "REGIONAL_CHAMPION_SCHOOL_VISIT",
		"REGIONAL_JOINT_FIELD_VISIT", "REGIONAL_CLUSTER_SUPPORT", "REGIONAL_SSA_VERIFICATION", "REGIONAL_PARTNER_OBSERVATION", "REGIONAL_QUALITY_ASSESSMENT", "REGIONAL_RESEARCH", "REGIONAL_PROGRAM_DOCUMENTATION", "REGIONAL_DONOR_VISIT", "REGIONAL_CONFERENCE",
	},
	// These are shared with the Regional Program Lead: the same visit or
	// workshop, about technology.
	RETL: {
		"REGIONAL_COUNTRY_SUPPORT", "REGIONAL_JOINT_FIELD_VISIT", "REGIONAL_CORE_SCHOOL_VISIT", "REGIONAL_COUNTRY_REVIEW", "REGIONAL_STRATEGY_MEETING", "REGIONAL_PLANNING_MEETING", "REGIONAL_PARTNER_REVIEW", "REGIONAL_STAKEHOLDER_MEETING",
		"REGIONAL_TRAINING_OF_TRAINERS", "REGIONAL_LEARNING_EXCHANGE", "REGIONAL_DONOR_VISIT", "REGIONAL_CONFERENCE",
	},
	// A meeting with a lender is a partner review too.
	BTO: {"REGIONAL_PARTNER_REVIEW"},
}

// notOversight are the regional activities the Regional Program Lead does not
// plan, so that their plan holds oversight alone: coaching Program Leads,
// training staff, following how countries work, and the meetings and reviews
// around it (the owner, 2026-12-28). Schools, clusters and coaching a CCEO
// are the country team's.
var notOversight = []string{
	"REGIONAL_STAFF_COACHING", "REGIONAL_CORE_SCHOOL_VISIT", "REGIONAL_CHAMPION_SCHOOL_VISIT", "REGIONAL_SCHOOL_VISIT", "REGIONAL_CLASSROOM_OBSERVATION", "REGIONAL_CLUSTER_SUPPORT", "REGIONAL_SCHOOL_LEADER_MEETING", "REGIONAL_PROPRIETOR_MEETING",
	"REGIONAL_STAKEHOLDER_MEETING", "REGIONAL_DONOR_VISIT", "REGIONAL_CONFERENCE", "REGIONAL_RESEARCH", "REGIONAL_PROGRAM_DOCUMENTATION", "REGIONAL_RESOURCE_PREPARATION",
}

// notTechnology are the open activities the Regional EdTech Lead does not
// plan: reports are written on their own page, and the rest are the country
// team's.
var notTechnology = []string{
	"REGIONAL_ANNUAL_REPORT", "REGIONAL_WEEKLY_UPDATE", "REGIONAL_IMPACT_ASSESSMENT", "REGIONAL_IMPLEMENTATION_ASSESSMENT", "REGIONAL_TRAINING_VERIFICATION", "REGIONAL_SCHOOL_LEADER_MEETING", "REGIONAL_PROPRIETOR_MEETING",
	"REGIONAL_CCEO_MEETING", "REGIONAL_RESOURCE_PREPARATION", "REGIONAL_REFRESHER_TRAINING", "REGIONAL_CLASSROOM_OBSERVATION",
}

// LeadershipCoaching is the catalogue's coaching of Program Leads.
const LeadershipCoaching = "REGIONAL_LEADERSHIP_COACHING"

// ClosedActivities are the catalogue codes a position does not plan: those
// that are another's, and what is not the Regional Program Lead's or the
// Regional EdTech Lead's work.
func ClosedActivities(position string) []string {
	out := []string{}
	if position == RPL {
		out = append(out, notOversight...)
	}
	if position == RETL {
		out = append(out, notTechnology...)
	}
	for key, codes := range planned {
		if key == position {
			continue
		}
		for _, code := range codes {
			if !slices.Contains(planned[position], code) {
				out = append(out, code)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// LearningMeetings is the SQL of the meetings s that are teacher online
// learning's: its manager's, and the online sessions kept before a meeting
// named its organizer's position.
const LearningMeetings = `s.owner_position IN ('', '` + OTC + `')`

// Posts are the positions a person works in within a region: their own, and
// those whose holder lent them the permission.
func (a *Access) Posts(regionID, permission string) []string {
	out := []string{}
	add := func(x Appointment) {
		if x.RegionID == regionID && !slices.Contains(out, x.Position.Key) {
			out = append(out, x.Position.Key)
		}
	}
	for _, x := range a.Held {
		add(x)
	}
	for _, d := range a.lent {
		if d.RegionID != regionID || !slices.Contains(d.Permissions, permission) {
			continue
		}
		for _, x := range a.Structure.Appointments {
			if x.UserID == d.From && a.Structure.May(x, permission) {
				add(x)
			}
		}
	}
	return out
}
