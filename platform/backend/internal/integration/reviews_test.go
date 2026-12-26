//go:build integration

package integration

import (
	"testing"
	"time"
)

// The pages a verifier or a partner decides one piece of work from
// (docs/migration/201-review-help-dashboards-in-go.md), and Partner
// Monitoring as a regional reader opens it.

func openReviews(t *testing.T) recordPages {
	t.Helper()
	runSQL(t, "testdata/reviews_clear.sql")
	runSQL(t, "testdata/reviews.sql")
	t.Cleanup(func() { runSQL(t, "testdata/reviews_clear.sql") })
	return asPeople(t)
}

func TestImpactAssessmentReviewsOneActivity(t *testing.T) {
	r := openReviews(t)
	const page = "/ia/verification/rvstaff/"
	r.shows("ia", page, "Review Cluster Training", "Awaiting IA Verification", "Coach the head teachers on supervision", "16 participants recorded.", "TS-0077001",
		"Training form.pdf", "visiting, not invited", "Absent", "The attendance sheet has no signatures", "Same evidence file: Training form.pdf",
		page+"verify", page+"return", "/activities/rvstaff/timeline/", "/ia/compare/?activity_id=rvstaff", "!Completion Reviews")
	r.shows("ia", "/ia/verification/", page+`"`, page+"verify")
	r.refuses(page, "cceo", "pl1", "partner", "accountant", "hr")
	// The Country Director stands in only for an officer's own work.
	r.refuses(page, "cd")

	// A CCEO's visit is its Program Lead's to verify: read here, no more.
	r.shows("ia", "/ia/verification/rvvisit/", "Completion Reviews", "Awaiting PL Verification", "Same school, date, staff and activity type", "the average score is",
		"!/ia/verification/rvvisit/verify", "!/ia/verification/rvvisit/return")
	// A partner's work has its own page.
	r.shows("ia", "/ia/verification/rvpart/", `"redirect":"/ia/partner-evidence/rvpart/"`)

	r.opensDrawer("ia", page+"verify", "Verification checklist")
	r.refused(r.press("ia", page+"return", "", map[string]string{"comment": "Too few names"}), "reason")
	r.kept(r.press("ia", page+"return", "", map[string]string{"reasons": "Attendance missing", "comment": "Too few names"}), "")
	r.is(`SELECT status FROM activity WHERE id = 'rvstaff'`, "returned_by_ia")
	r.shows("ia", page, "Too few names", "The attendance sheet has no signatures", "!"+page+"verify", "!"+page+"return")
}

func TestImpactAssessmentReviewsAPartnersWork(t *testing.T) {
	r := openReviews(t)
	const page = "/ia/partner-evidence/rvpart/"
	r.shows("ia", page, "Literacy Uganda Officer", "Observe six lessons", "Six lessons observed", "6 teachers · 1 leader · 0 others", "Pending: entered at Complete", "Not yet eligible",
		"View Uploaded Visit Form", "/api/evidence/activity/rvpart/form", "Add the head teacher's name", "Checked by phone", page+"complete", page+"return")
	r.shows("ia", "/ia/partner-evidence/", page+`"`)
	r.refuses(page, "cceo", "pl1", "cd", "partner", "accountant")
	r.refuses("/ia/partner-evidence/rvstaff/", "ia")
	r.refuses("/ia/partner-evidence/nosuch/", "ia")
}

func TestAPartnerOpensAnAssignment(t *testing.T) {
	r := openReviews(t)
	const page = "/partner/assignments/rvas1"
	r.shows("partner", page, "Awaiting Your Decision", "Lowest score in Leadership", "Ask for the timetable", "Assignment brief", page+"/return-drawer", page+"/schedule-drawer",
		`"backHref":"/partner/assigned-schools"`)
	r.refuses(page, "cceo", "pl1", "accountant")
	// Another organisation's assignment is not there.
	r.refuses("/partner/assignments/"+r.one(`SELECT id FROM partner_assignment WHERE partner_id <> (SELECT partner_id FROM partner_assignment WHERE id = 'rvas1') ORDER BY id LIMIT 1`), "partner")
	r.shows("partner", "/partner/assignments/rvas2", "Returned", "Distance: The road is closed", "!rvas2/schedule-drawer")
	r.shows("partner", "/partner/assignments/rvas3", "Scheduled: on My Plan", "/partner/my-plan", "!rvas3/schedule-drawer")
	r.shows("partner", "/partner/assignments/rvas4", "Review Champion School is a Champion school", "rvas4/return-drawer", `"reason":"Review Champion School`)
	r.shows("partner", "/partner/assignments/rvas5", "Cluster A", `"backHref":"/partner/assigned-activities"`, "handed over for a whole cluster")
	r.shows("partner", "/partner/assigned-schools", page)

	r.kept(r.press("partner", page+"/schedule-drawer", "", map[string]string{"scheduled_date": r.one(`SELECT to_char(current_date + 7, 'YYYY-MM-DD')`), "delivery_contact_name": "Literacy Uganda Officer"}), "")
	r.shows("partner", page, "Scheduled: on My Plan", "!"+page+"/return-drawer")
	r.refused(r.press("partner", "/partner/assignments/rvas4/return-drawer", "", map[string]string{"reason_category": "distance", "reason": "Too far"}), "at least 10 characters")
	r.kept(r.press("partner", "/partner/assignments/rvas4/return-drawer", "", map[string]string{"reason_category": "distance", "reason": "It is too far for our team"}), "Returned to staff")
	r.shows("partner", "/partner/assignments/rvas4", "Returned", "It is too far for our team", "!rvas4/return-drawer")
}

// A team member keeps an assignment's page for the schools given to them,
// and is offered Schedule alone.
func TestATeamMemberOpensTheirOwnSchoolsAssignment(t *testing.T) {
	r := openReviews(t)
	runSQL(t, "testdata/reviews_member.sql")
	r.tokens["member"] = token(t, "rvmember", "PartnerFieldOfficer", time.Hour)
	r.shows("member", "/partner/assignments/rvas1", "Awaiting Your Decision", "rvas1/schedule-drawer", "!rvas1/return-drawer")
	r.refuses("/partner/assignments/rvas2", "member")
}

func TestPartnerMonitoringOpensForARegionalReader(t *testing.T) {
	r := openReviews(t)
	const page = "/partner-oversight/"
	r.shows("rvp", page, "Partner Monitoring", "Literacy Uganda", "Review Champion School", "/partner-oversight/detail?assignment_id=rvas1", "!Add Partner Organisation", "!/partner-oversight/withdraw?assignment_id=rvas1")
	r.opensDrawer("rvp", page+"detail?assignment_id=rvas1", "Leadership")
	// A link the Export drawer or an email made still opens.
	r.shows("rvp", page+"?period_type=custom&start_date=2026-10-01&end_date=2026-12-31", "Partner Monitoring")

	// Two partners of one name, and more work than one page holds.
	runSQL(t, "testdata/reviews_many.sql")
	r.shows("rvp", page, "rvtwin")
	r.shows("rvp", page+"?partner=rvtwin&work=schools", "of 60", "partner_schools_page=2")
	for _, work := range []string{"schools", "core", "visits", "trainings", "clusters"} {
		for _, who := range []string{"rvp", "cd", "regional-lead", "pl1"} {
			r.shows(who, page+"?partner=rvtwin&work="+work, "Partner Monitoring")
		}
	}
}
