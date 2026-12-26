-- Programme Learning in Go (/ia/learning/, internal/iapages/learning*.go and
-- internal/findingdesk): the page compares confirmed assessments with the
-- verified work, loans and technology that reached the schools, and keeps
-- what Impact Assessment concludes.
--
-- Two things are granted: reading the rest of the columns the page shows,
-- and saving a finding. A finding is never deleted, and its author, country,
-- figures and the row they came from cannot be changed once it is recorded.
--
-- Idempotent.

GRANT SELECT ON impact_finding TO edify_gateway_ro;
GRANT SELECT (id, activity_id, finding, improvements, created_at) ON school_visit_feedback TO edify_gateway_ro;
GRANT SELECT (narrative, limitations) ON bt_loan_impact_assessment TO edify_gateway_ro;
GRANT SELECT (issues) ON impact_edtech_check TO edify_gateway_ro;
GRANT INSERT, UPDATE (programme, intervention, statement, contrary_evidence, limitations, recommendation, action_owner_role, follow_up_due, evidence_refs,
                      status, submitted_at, reviewed_by_id, reviewed_at, review_basis, review_note, updated_at)
  ON impact_finding TO edify_activities_rw;
