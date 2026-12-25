-- What the pages about one record read beyond the pages before them: an
-- activity's own history, its files' notes, its payments and accounts, and a
-- submitted budget's frozen copy. Applied by apply-roles.sh to a
-- development, test or staging database, after decision_log_roles.sql and
-- evidence_roles.sql; never to production without the owner's approval at
-- cutover.
--
-- Everything here is reading. No table, column, index, constraint or row of
-- the existing schema is touched. The gateway may not read the audit log's
-- payload, which holds whatever each save recorded, so an activity's
-- timeline reads it through a view of the rows about activities, with only
-- the four entries the timeline prints.

-- The timeline (/activities/{id}/timeline).
GRANT SELECT (id, seq, subject_kind, subject_id, action, actor_id, actor_role, reason, payload, created_at)
  ON audit_log TO edify_audit_view_owner;
SET ROLE edify_audit_view_owner;
CREATE OR REPLACE VIEW gateway_read.activity_history AS
SELECT a.id, a.seq, a.subject_id AS activity_id, a.action, a.actor_id, a.actor_role, a.reason, a.created_at,
  CASE WHEN jsonb_typeof(a.payload) = 'object' THEN (
    SELECT COALESCE(jsonb_object_agg(e.key, e.value), '{}'::jsonb)
    FROM jsonb_each(a.payload) AS e
    WHERE e.key = ANY (ARRAY['salesforceId', 'normalized_value', 'reason', 'acting']::text[])
  ) END AS payload
FROM public.audit_log a
WHERE a.subject_kind = 'Activity';
RESET ROLE;
GRANT SELECT ON gateway_read.activity_history TO edify_gateway_ro;

-- The closure workspace (/activities/{id}/closure): the steps on record.
GRANT SELECT (id, activity_id, event_name, description, timestamp) ON activity_timeline_event TO edify_gateway_ro;
-- The evidence packet and the Accountant's evidence review: what the
-- uploader wrote with a file. Its storage address and review note stay unread.
GRANT SELECT (notes) ON evidence_record TO edify_gateway_ro;
-- An activity's finance (/accounts/activities/{id}): what was paid for it,
-- and how its spending was accounted for.
GRANT SELECT (activity_id, amount_disbursed, payment_method, payment_reference, disbursed_at) ON disbursement TO edify_gateway_ro;
GRANT SELECT (payment_method) ON partner_payment TO edify_gateway_ro;
GRANT SELECT (activity_id, reimbursement_amount, payment_method, payment_reference, payment_date) ON reimbursement_claim TO edify_gateway_ro;
GRANT SELECT (created_at, variance_reason) ON accountability_record TO edify_gateway_ro;
-- A submitted budget (/country-budget/history/{id}): its totals, and the copy
-- frozen when it was submitted.
GRANT SELECT (program_total, admin_total, regional_standard_ceiling, strategic_reserve_requested, deferred_amount, country_funding_shortfall)
  ON monthly_work_plan_budget TO edify_gateway_ro;
GRANT SELECT (monthly_budget_id, version, regional_standard_ceiling, operational_activity_requirement, strategic_reserve_requested,
  deferred_amount, country_funding_shortfall, admin_total, total_amount, staff_rows, line_items, admin_lines)
  ON monthly_budget_submission_snapshot TO edify_gateway_ro;
-- A partner invoice (/partner-invoices/{id}): its total and each activity's
-- planned and invoiced amounts.
GRANT SELECT (system_total) ON partner_invoice TO edify_gateway_ro;
GRANT SELECT (planned_amount, payable_amount) ON partner_invoice_item TO edify_gateway_ro;
