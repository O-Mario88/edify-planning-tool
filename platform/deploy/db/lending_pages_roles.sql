-- What the lending pages read (internal/lending): the lender's Home, the loan
-- register, a loan's own page, and Business Transformation's Home and partner
-- pages. The loans are only read here: every write goes through gateway_loans_ledger
-- (loans_ledger_roles.sql), but for the messages and history of a loan, which
-- edify_activities_rw already adds.
--
-- Run as the owner of the tables. Safe to run again.
GRANT SELECT ON
  bt_mfi_loan, bt_mfi_organization, bt_mfi_membership, bt_loan_purpose, bt_loan_purpose_allocation,
  bt_loan_status_history, bt_loan_disbursement, bt_loan_disbursement_reversal,
  bt_loan_repayment_installment, bt_repayment_transaction, bt_repayment_allocation, bt_repayment_snapshot,
  bt_loan_verification_requirement, bt_loan_use_result, bt_purpose_asset_output, bt_enrolment_snapshot,
  bt_funding_facility, bt_funding_facility_tranche, bt_funding_facility_tranche_reversal
TO edify_gateway, edify_activities_rw;

-- Who works for a lender (internal/lending people.go): Business Transformation
-- joins an account to its lender, and takes it off when the person leaves.
GRANT INSERT (id, created_at, updated_at, mfi_id, user_id, role, officer_reference, active),
      UPDATE (role, officer_reference, active, updated_at)
  ON bt_mfi_membership TO edify_activities_rw;

-- School support beside the loans (internal/lending support.go, follow.go,
-- quarter.go): how a school's finances and its papers stand. A school's
-- officer records a requirement, Impact Assessment confirms it, and Business
-- Transformation or the Country Director lists what the country asks for.
-- Nothing is deleted. Who was asked, and the words on a quarter, are in
-- org_structure (migration 0007).
GRANT SELECT ON
  bt_compliance_requirement, bt_school_compliance_assessment, bt_financial_practice_assessment, bt_policy, bt_case,
  bt_loan_impact_assessment, cluster_activity_attendance, activity_catalogue_item
TO edify_gateway, edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, status, registration_number, expiry_date, evidence_reference, follow_up_action,
              responsible_person, assessed_by, assessed_at, ia_status, ia_note, case_id, requirement_id),
      UPDATE (status, registration_number, expiry_date, assessed_by, assessed_at, ia_status, ia_note, ia_verified_by,
              ia_verified_at, updated_at)
  ON bt_school_compliance_assessment TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, country_code, code, label, description, evidence_description, effective_from,
              active, applicability_rule, renewal_months, responsible_authority, school_type)
  ON bt_compliance_requirement TO edify_activities_rw;
