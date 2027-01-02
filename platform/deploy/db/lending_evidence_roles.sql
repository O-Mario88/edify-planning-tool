-- Impact Assessment's checks of the lending evidence and the loan impact
-- conclusions through Go with Django absent (lending_impact.verify_*,
-- prepare_loan_impact, verify_loan_impact): exactly the columns they write,
-- and what reading the records for them takes.
--
-- Applied by apply-roles.sh and the integration TestMain. Idempotent. A new
-- grant: production needs the owner's approval at cutover.

GRANT SELECT (id), UPDATE (status, verified_amount, verified_by, verified_at, verification_note, updated_at)
  ON bt_loan_purpose_allocation TO edify_activities_rw;
GRANT SELECT (id), UPDATE (status, verified_by, verified_at, updated_at) ON bt_enrolment_snapshot TO edify_activities_rw;
GRANT SELECT (id), UPDATE (status, verified_quantity, verified_operational_quantity, verified_completion_state, verified_by, verified_at, updated_at)
  ON bt_purpose_asset_output TO edify_activities_rw;
GRANT SELECT (id), UPDATE (status, programme_status, verified_by, verified_at, updated_at) ON bt_teacher_degree_beneficiary TO edify_activities_rw;
GRANT SELECT (id), UPDATE (assessment_date, baseline_indicators, follow_up_indicators, classification, narrative, limitations, evidence_references,
              prepared_by, prepared_at, ia_status, ia_verified_by, ia_verified_at, ia_note, updated_at)
  ON bt_loan_impact_assessment TO edify_activities_rw;
GRANT UPDATE (impact_status, updated_at) ON bt_mfi_loan TO edify_activities_rw;

GRANT SELECT (cohort_definition) ON bt_enrolment_snapshot TO edify_gateway_ro;
GRANT SELECT (unit, reported_completion_state) ON bt_purpose_asset_output TO edify_gateway_ro;
GRANT SELECT (evidence_references, follow_up_indicators) ON bt_loan_impact_assessment TO edify_gateway_ro;
GRANT SELECT (verification_status) ON bt_loan_use_result TO edify_gateway_ro;
