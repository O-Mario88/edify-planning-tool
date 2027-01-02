//go:build integration

package integration

import (
	"testing"
	"time"
)

// What a lending partner reports is checked by Impact Assessment, piece by
// piece; Business Transformation then writes what the loan changed, and
// somebody else publishes it.
func TestALoansEvidenceIsCheckedThenItsConclusionPublished(t *testing.T) {
	r := asPeople(t)
	const page = "/ia/lending-evidence/"
	mine := []string{
		`DELETE FROM bt_loan_impact_assessment WHERE loan_id = 'le-loan'`, `DELETE FROM bt_teacher_degree_beneficiary WHERE loan_id = 'le-loan'`,
		`DELETE FROM bt_purpose_asset_output WHERE allocation_id = 'le-use'`, `DELETE FROM bt_enrolment_snapshot WHERE loan_id = 'le-loan'`,
		`DELETE FROM bt_loan_purpose_allocation WHERE loan_id = 'le-loan'`, `DELETE FROM bt_loan_use_result WHERE requirement_id = 'le-req'`,
		`DELETE FROM bt_loan_verification_requirement WHERE loan_id = 'le-loan'`, `DELETE FROM bt_mfi_loan WHERE id = 'le-loan'`,
		`DELETE FROM bt_case WHERE id = 'le-case'`}
	r.put(mine...)
	clear(t, mine...)
	day := func(back int) string { return time.Now().AddDate(0, 0, -back).Format(time.DateOnly) }
	r.put(`INSERT INTO bt_case (id, created_at, updated_at, source, environment, status, opened_fy, triage_decision, triage_reason, closure_reason, school_id)
SELECT 'le-case', now(), now(), 'test', 'production', 'referred', '2027', '', '', '', s.id FROM school s JOIN region g ON g.id = s.region_id
 WHERE s.deleted_at IS NULL AND g.country = 'Uganda' AND s.id NOT IN (SELECT school_id FROM bt_case) ORDER BY s.id LIMIT 1`,
		`INSERT INTO bt_mfi_loan (id, created_at, updated_at, source, environment, external_loan_reference, assigned_officer_reference, approved_amount, disbursed_amount, disbursement_date, disbursement_confirmed_at, currency,
  repayment_frequency, status, registered_by, purpose_id, school_id, mfi_id, case_id, ia_return_reason, ia_validation_status, impact_status, salesforce_confirmation_note,
  salesforce_return_note, salesforce_return_reason, salesforce_status, default_reason)
SELECT 'le-loan', now(), now(), 'test', 'production', 'LE-1', '', 4000000, 4000000, '`+day(400)+`', now(), 'UGX', 'termly', 'active', 'test', (SELECT id FROM bt_loan_purpose WHERE active ORDER BY id LIMIT 1),
  c.school_id, (SELECT id FROM bt_mfi_organization ORDER BY id LIMIT 1), c.id, '', 'pending', 'due', '', '', '', 'confirmed', '' FROM bt_case c WHERE c.id = 'le-case'`,
		`INSERT INTO bt_loan_purpose_allocation (id, created_at, updated_at, planned_amount, reported_amount, intended_output, status, recorded_by, verification_note, loan_id, purpose_id)
SELECT 'le-use', now(), now(), 4000000, 3500000, 'Two classrooms', 'reported', 'test', '', id, purpose_id FROM bt_mfi_loan WHERE id = 'le-loan'`,
		`INSERT INTO bt_purpose_asset_output (id, created_at, updated_at, asset_type, planned_quantity, reported_quantity, reported_operational_quantity, evidence_reference, status,
  reported_by, allocation_id, area_unit, reported_completion_state, unit, verified_completion_state)
VALUES ('le-out', now(), now(), 'classroom', 3, 2, 2, 'PHOTO-9', 'reported', 'test', 'le-use', '', 'built', 'rooms', '')`,
		`INSERT INTO bt_teacher_degree_beneficiary (id, created_at, updated_at, anonymized_reference, institution, programme, started_on, completed_on, evidence_reference, status,
  reported_by, loan_id, programme_status, qualification_before)
VALUES ('le-teach', now(), now(), 'T-07', 'Kyambogo', 'BEd', '`+day(700)+`', '`+day(20)+`', 'CERT-3', 'reported', 'test', 'le-loan', 'enrolled', 'Certificate')`,
		`INSERT INTO bt_enrolment_snapshot (id, created_at, updated_at, kind, as_of_date, learner_count, cohort_definition, evidence_reference, status, reported_by, loan_id)
VALUES ('le-before', now(), now(), 'baseline', '`+day(400)+`', 210, 'All classes', 'REG-1', 'reported', 'test', 'le-loan'),
       ('le-after', now(), now(), 'follow_up', '`+day(10)+`', 245, 'All classes', 'REG-2', 'reported', 'test', 'le-loan')`,
		`INSERT INTO bt_loan_impact_assessment (id, created_at, updated_at, due_date, baseline_indicators, follow_up_indicators, classification, narrative, ia_status, ia_note, loan_id,
  evidence_references, limitations) VALUES ('le-end', now(), now(), '`+day(5)+`', '{}', '{}', 'due', '', 'pending', '', 'le-loan', '[]', '')`,
		`INSERT INTO bt_loan_impact_assessment (id, created_at, updated_at, due_date, baseline_indicators, follow_up_indicators, classification, narrative, ia_status, ia_note, loan_id,
  evidence_references, limitations) VALUES ('le-next', now(), now(), '`+day(-300)+`', '{}', '{}', 'not_due', '', 'pending', '', 'le-loan', '[]', '')`)

	// The money: no more than was reported, by Impact Assessment alone.
	use := page + "use/le-use/"
	r.shows("ia", page, use)
	r.opensDrawer("cd", use, "Impact Assessment verifies loan use.", "Two classrooms")
	r.refused(r.press("cd", use, "", map[string]string{"decision": "verified", "verifiedAmount": "1"}), "Impact Assessment verifies loan use.")
	r.refused(r.press("cceo", use, "", map[string]string{"decision": "verified", "verifiedAmount": "1"}), "permission")
	for amount, says := range map[string]string{"3500000.01": "cannot exceed", "": "required", "-4": "zero or more", "1.234": "two decimal places"} {
		r.refused(r.press("ia", use, "", map[string]string{"decision": "verified", "verifiedAmount": amount}), says)
	}
	r.refused(r.fills("ia", use, map[string]string{"decision": "returned"}), "needs to correct")
	r.kept(r.fills("ia", use, map[string]string{"decision": "returned", "note": "Send the receipts"}), "Loan use decision saved.")
	r.is(`SELECT status || ' ' || verification_note FROM bt_loan_purpose_allocation WHERE id = 'le-use'`, "returned Send the receipts")
	r.refused(r.press("ia", use, "", map[string]string{"decision": "verified", "verifiedAmount": "1"}), "no longer waiting")
	r.put(`UPDATE bt_loan_purpose_allocation SET status = 'reported' WHERE id = 'le-use'`)
	r.kept(r.fills("ia", use, map[string]string{"verifiedAmount": "3,200,000"}), "Loan use decision saved.")
	r.is(`SELECT status || ' ' || verified_amount::bigint FROM bt_loan_purpose_allocation WHERE id = 'le-use'`, "verified 3200000")
	r.logged("ia", "le-use", "bt.loan.purpose_use_returned", "bt.loan.purpose_use_verified")

	// The learners, what was bought, and the teacher.
	r.opensDrawer("ia", page+"enrolment/le-before/", "210", "Baseline as of", "REG-1")
	r.kept(r.fills("ia", page+"enrolment/le-before/", nil), "Enrolment decision saved.")
	r.kept(r.fills("ia", page+"enrolment/le-after/", map[string]string{"decision": "returned", "note": "The register is for last year"}), "Enrolment decision saved.")
	r.is(`SELECT status FROM bt_enrolment_snapshot WHERE id = 'le-after'`, "returned")
	out := page + "outputs/le-out/"
	r.refused(r.fills("ia", out, map[string]string{"verifiedQuantity": "3"}), "cannot exceed")
	r.refused(r.fills("ia", out, map[string]string{"verifiedQuantity": "1", "verifiedOperationalQuantity": "2"}), "cannot exceed")
	r.refused(r.fills("ia", page+"conclusions/le-end/", nil), "Business Transformation prepares conclusions in this country")

	// The conclusion waits for verified evidence.
	end := page + "conclusions/le-end/"
	says := map[string]string{"classification": "positive", "narrative": "More learners came", "limitations": "One school", "evidenceReferences": "REG-1\n\nPHOTO-9\n"}
	r.shows("business-transformation", "/business-transformation/impact-reports", end)
	r.refused(r.fills("business-transformation", end, says), "Verified loan use is required")
	r.put(`INSERT INTO bt_loan_verification_requirement (id, created_at, updated_at, due_date, status, loan_id) VALUES ('le-req', now(), now(), '`+day(30)+`', 'verified', 'le-loan')`,
		`INSERT INTO bt_loan_use_result (id, created_at, updated_at, finding, notes, recorded_by, verification_status, requirement_id, concern_review_note)
VALUES ('le-found', now(), now(), 'used_as_intended', '', 'test', 'confirmed', 'le-req', '')`)
	r.refused(r.fills("business-transformation", end, says), "at least one verified follow-up or purpose output")
	r.kept(r.fills("ia", out, map[string]string{"completionState": "in use"}), "Purpose output verified.")
	r.is(`SELECT concat_ws(' ', status, verified_quantity, verified_operational_quantity, verified_completion_state) FROM bt_purpose_asset_output WHERE id = 'le-out'`, "verified 2 2 in use")
	r.kept(r.fills("ia", page+"teachers/le-teach/", map[string]string{"note": "Certificate seen"}), "Teacher completion verified.")
	r.is(`SELECT status || ' ' || programme_status FROM bt_teacher_degree_beneficiary WHERE id = 'le-teach'`, "verified verified_completed")
	r.refused(r.press("business-transformation", page+"conclusions/le-next/", "", says), "before the assessment is due")

	missing := map[string]string{"classification": "positive", "narrative": "More", "limitations": "One", "evidenceReferences": " "}
	r.refused(r.press("business-transformation", end, "", missing), "requires narrative, limitations and evidence")
	r.refused(r.press("business-transformation", end, "", map[string]string{"classification": "due"}), "governed impact classification")
	r.kept(r.fills("business-transformation", end, says), "sent for verification")
	r.is(`SELECT concat_ws(' ', ia_status, classification, jsonb_array_length(evidence_references), baseline_indicators->>'learnerCount') FROM bt_loan_impact_assessment WHERE id = 'le-end'`,
		"pending positive 2 210")
	r.told("ia", "bt.loan.impact_prepared", "le-end", 1)

	// Not by the person who wrote it, nor by a director while there is an assessor.
	r.refused(r.press("business-transformation", end+"verify", "", map[string]string{"decision": "verified"}), "someone else verifies it")
	r.refused(r.press("cd", end+"verify", "", map[string]string{"decision": "verified"}), "Only Impact Assessment")
	r.refused(r.fills("ia", end, map[string]string{"decision": "returned"}), "preparer needs to correct")
	r.kept(r.fills("ia", end, map[string]string{"decision": "returned", "note": "Name the follow-up"}), "returned to its preparer")
	r.told("business-transformation", "bt.loan.impact_returned", "le-end", 1)
	r.is(`SELECT impact_status FROM bt_mfi_loan WHERE id = 'le-loan'`, "due")
	r.refused(r.press("ia", end+"verify", "", map[string]string{"decision": "verified"}), "prepares the conclusion first")
	r.opensDrawer("business-transformation", end, "Name the follow-up")
	r.kept(r.fills("business-transformation", end, map[string]string{"narrative": "More learners came by the end of the year"}), "sent for verification")
	r.kept(r.fills("ia", end, nil), "verified and published")
	r.is(`SELECT impact_status FROM bt_mfi_loan WHERE id = 'le-loan'`, "positive")
	r.refused(r.press("ia", end+"verify", "", map[string]string{"decision": "verified"}), "already verified")
	r.refused(r.press("business-transformation", end+"prepare", "", says), "already verified")
	r.logged("ia", "le-end", "bt.loan.impact_returned", "bt.loan.impact_verified")
	r.is(`SELECT count(*) FROM audit_log WHERE subject_id = 'le-end' AND action = 'bt.loan.impact_prepared'`, "2")
	r.is(`SELECT count(*) FROM notification WHERE context_id = 'le-end' AND source_event_type = 'bt.loan.impact_prepared' AND status <> 'archived'`, "0")
}
