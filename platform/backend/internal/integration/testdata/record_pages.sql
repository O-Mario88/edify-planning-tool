-- One activity of each kind the record pages show, with everything filed
-- for it, copied from the seeded ones: a staff visit ready to close
-- (rpstaff), a partner's visit on an advance invoice (rppart), and a
-- submitted country budget (rpbudget). Every id starts "rp".
CREATE FUNCTION pg_temp.rp_copy(from_id text, changes jsonb) RETURNS void LANGUAGE sql AS $$
  INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || changes)).* FROM activity a WHERE a.id = from_id
$$;

SELECT pg_temp.rp_copy(id, '{"id": "rpstaff", "status": "ia_verified", "payment_status": "cleared", "salesforce_activity_id": "SV-000123"}')
FROM (SELECT a.id FROM activity a JOIN "user" u ON u.id = a.responsible_staff_id
  WHERE u.email = 'cceo@edify.org' AND a.delivery_type = 'staff' AND a.activity_type = 'school_visit' AND a.school_id IS NOT NULL AND a.id NOT LIKE 'rp%' ORDER BY a.id LIMIT 1) x;
SELECT pg_temp.rp_copy(id, jsonb_build_object('id', 'rppart', 'status', 'scheduled', 'delivery_contact_name', 'Grace Nabirye',
  'assigned_partner_id', (SELECT p.id FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = 'partner@edify.org')))
FROM (SELECT id FROM activity WHERE delivery_type = 'partner' AND school_id IS NOT NULL AND id NOT LIKE 'rp%' ORDER BY id LIMIT 1) x;

INSERT INTO activity_schedule_cost_line SELECT (jsonb_populate_record(NULL::activity_schedule_cost_line, to_jsonb(l) ||
  jsonb_build_object('id', 'rpcost' || row_number() OVER (ORDER BY l.id), 'activity_id', 'rpstaff'))).*
FROM activity_schedule_cost_line l WHERE l.activity_id = (SELECT a.id FROM activity a JOIN "user" u ON u.id = a.responsible_staff_id
  WHERE u.email = 'cceo@edify.org' AND a.delivery_type = 'staff' AND a.activity_type = 'school_visit' AND a.school_id IS NOT NULL AND a.id NOT LIKE 'rp%' ORDER BY a.id LIMIT 1);

-- The partner's visit is costed at what its invoice bills.
INSERT INTO activity_schedule_cost_line SELECT (jsonb_populate_record(NULL::activity_schedule_cost_line, to_jsonb(l) ||
  '{"id": "rpcostp", "activity_id": "rppart", "label": "Partner visit", "unit_cost": 300000, "quantity": 1, "amount": 300000, "total_cost": 300000}')).*
FROM activity_schedule_cost_line l WHERE l.id = 'rpcost1';

INSERT INTO evidence_record (id, created_at, updated_at, kind, uri, original_name, mime_type, file_extension, file_size, storage_provider, uploaded_by, status,
  scan_status, quarantined, preview_status, view_count, activity_id)
VALUES ('rpev1', now(), now(), 'photo', 'evidence/rp-visit.jpg', 'Classroom visit.jpg', 'image/jpeg', 'jpg', 245760, 'local',
    (SELECT id FROM "user" WHERE email = 'cceo@edify.org'), 'accepted', 'clean', false, 'ready', 0, 'rpstaff'),
  ('rpev2', now(), now(), 'document', 'evidence/rp-hidden.pdf', 'Hidden file.pdf', 'application/pdf', 'pdf', 1024, 'local',
    (SELECT id FROM "user" WHERE email = 'cceo@edify.org'), 'accepted', 'infected', true, 'none', 0, 'rpstaff');

INSERT INTO activity_timeline_event (id, created_at, updated_at, event_name, actor_id, actor_role, description, timestamp, activity_id)
SELECT 'rpt' || n, now(), now(), name, (SELECT id FROM "user" WHERE email = who), role, said, timestamptz '2026-12-14 09:00+03' + n * interval '1 day', 'rpstaff'
FROM (VALUES (1, 'Scheduled', 'cceo@edify.org', 'CCEO', 'Visit put on the plan'), (2, 'Evidence Uploaded', 'cceo@edify.org', 'CCEO', 'Visit form uploaded'),
  (3, 'Verified', 'ia@edify.org', 'ImpactAssessment', 'Verified against the evidence')) v(n, name, who, role, said);

-- The audit rows the timeline reads, outside the chain (no seq), so that
-- taking them away leaves it whole. Their ids are new each time, as a job
-- that has since chained one keeps it.
INSERT INTO audit_log (id, action, subject_kind, subject_id, actor_id, actor_role, success, reason, payload, created_at)
SELECT 'rpa' || left(md5(random()::text || n), 20), act, 'Activity', 'rpstaff', (SELECT id FROM "user" WHERE email = who), role, true, why, said::jsonb, timestamptz '2026-12-14 09:00+03' + n * interval '1 day'
FROM (VALUES (1, 'create_activity', 'cceo@edify.org', 'CCEO', NULL, '{}'), (2, 'evidence_upload', 'cceo@edify.org', 'CCEO', 'Visit form uploaded', '{"file": "private.jpg"}'),
  (3, 'ia_return_completion', 'ia@edify.org', 'ImpactAssessment', NULL, '{"reason": "The photo is blurred"}'),
  (4, 'salesforce_id_action', 'cceo@edify.org', 'CCEO', NULL, '{"salesforceId": "SV-000123"}'),
  (5, 'ia_verify_completion', 'ia@edify.org', 'ImpactAssessment', NULL, '{}')) v(n, act, who, role, why, said);

INSERT INTO netsuite_expense_record (id, created_at, updated_at, netsuite_expense_id, expense_date, amount_entered, entered_by, activity_id)
VALUES ('rpns1', now(), now(), 'NS-4471', '2026-12-18', 110000, (SELECT id FROM "user" WHERE email = 'accountant@edify.org'), 'rpstaff');
INSERT INTO disbursement (id, created_at, updated_at, amount_disbursed, disbursed_at, disbursed_by, payment_method, payment_reference, activity_id)
VALUES ('rpdis1', now(), now(), 120000, timestamptz '2026-12-15 10:00+03', (SELECT id FROM "user" WHERE email = 'accountant@edify.org'), 'Mobile Money', 'MM-7781', 'rpstaff');
INSERT INTO accountability_record (id, created_at, updated_at, staff_id, amount_disbursed, actual_spend, variance, variance_reason, netsuite_expense_id, status, submitted_at, activity_id)
VALUES ('rpacc1', now(), now(), (SELECT id FROM "user" WHERE email = 'cceo@edify.org'), 120000, 110000, 10000, 'Transport cost less', 'NS-4471', 'cleared', now(), 'rpstaff');
INSERT INTO finance_audit_log (id, created_at, updated_at, event_type, actor_id, actor_role, new_value, timestamp, activity_id)
VALUES ('rpfin1', now(), now(), 'disbursement_recorded', (SELECT id FROM "user" WHERE email = 'accountant@edify.org'), 'Accountant', '120,000 paid by Mobile Money', now(), 'rpstaff');

INSERT INTO partner_invoice (id, created_at, updated_at, partner_id, invoice_type, period_kind, period_start, period_end, system_total, entered_total, payable_amount,
  stored_name, original_name, mime_type, file_size, status, submitted_by, pl_note, program_lead_staff_id)
SELECT 'rpinv000001', timestamptz '2026-12-10 09:00+03', now(), p.id, 'advance', 'month', '2026-12-01', '2026-12-31', 300000, 300000, 150000,
  '', '', '', 0, 'submitted_to_pl', p.user_id, '', (SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = 'pl1@edify.org')
FROM partner p JOIN "user" u ON u.id = p.user_id WHERE u.email = 'partner@edify.org';
INSERT INTO partner_invoice_item (id, created_at, updated_at, instalment, planned_amount, payable_amount, category, activity_id, invoice_id)
VALUES ('rpitem1', now(), now(), 'advance', 300000, 150000, 'Visits', 'rppart', 'rpinv000001');

INSERT INTO monthly_work_plan_budget (id, created_at, updated_at, fy, month_key, generated_at, status, program_total, admin_total, total_amount, activity_count, submitted_at,
  submitted_by_user_id, submission_version, country_funding_shortfall, deferred_amount, operational_activity_requirement, reference_configuration_missing_count,
  regional_standard_ceiling, strategic_reserve_requested)
VALUES ('rpbudget', now(), now(), '2026', '2026-05', now(), 'submitted_to_rvp', 9000000, 0, 9000000, 12, timestamptz '2026-04-25 15:30+03',
  (SELECT id FROM "user" WHERE email = 'cd@edify.org'), 2, 0, 500000, 8000000, 0, 9500000, 1000000);
INSERT INTO monthly_budget_submission_snapshot (id, created_at, updated_at, version, fy, month_key, program_total, admin_total, total_amount, activity_count, staff_rows,
  line_items, admin_lines, monthly_budget_id, country_funding_shortfall, deferred_amount, operational_activity_requirement, reference_configuration_missing_count,
  regional_standard_ceiling, strategic_reserve_requested)
SELECT 'rpsnap' || v, now(), now(), v, '2026', '2026-05', 9000000, 0, total, 12,
  jsonb_build_array(jsonb_build_object('name', 'Officer ' || v, 'activity_count', 12, 'reference_total_fmt', 'UGX 9.5M', 'total_fmt', 'UGX 8.0M')),
  jsonb_build_array(jsonb_build_object('label', 'School visit transport', 'category', 'staff_visits', 'staff', 'Officer ' || v, 'school_id', s.id, 'school', s.name,
    'planned_date', '2026-05-12', 'reference_amount_fmt', '—', 'operational_amount_fmt', 'UGX 120K', 'difference_fmt', '—')),
  '[]', 'rpbudget', 0, 500000, 8000000, 0, 9500000, 1000000
FROM (VALUES (1, 7000000), (2, 9000000)) x(v, total), (SELECT id, name FROM school WHERE deleted_at IS NULL ORDER BY id LIMIT 1) s;
