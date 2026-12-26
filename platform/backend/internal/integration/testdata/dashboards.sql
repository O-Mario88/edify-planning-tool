-- One of each thing the HR and Coordinator dashboards count. Days are kept
-- inside the operating year, which turns on 1 October.
SET timezone TO 'Africa/Kampala';
CREATE FUNCTION pg_temp.staff(who text) RETURNS text LANGUAGE sql AS
$$ SELECT sp.id FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE u.email = who || '@edify.org' $$;
CREATE TEMP TABLE db_year AS SELECT extract(year FROM current_date + interval '3 months')::int::text fy;

INSERT INTO hr_offboarding (id, created_at, updated_at, status, last_working_day, clearance_completed, staff_id, exit_note, exit_reason) VALUES
 ('dbleaving', now(), now(), 'Initiated', current_date + 10, false, pg_temp.staff('accountant'), '', 'end_of_contract'),
 ('dbgone', now(), now(), 'Closed', current_date, true, pg_temp.staff('ia'), '', 'resignation');
INSERT INTO hr_onboarding_plan (id, created_at, updated_at, status, staff_id, start_date, probation_review_date) VALUES
 ('dbjoined', now(), now(), 'in_progress', pg_temp.staff('coordinator'), current_date, current_date + 3);
INSERT INTO hr_vacancy (id, created_at, updated_at, country, department, role, employment_type, replacement_or_new_role, status, approved_at) VALUES
 ('dbopen', now() - interval '30 days', now(), 'Uganda', 'Programs', 'CCEO', 'full_time', 'replacement', 'open', now() - interval '20 days'),
 ('dbasked', now(), now(), 'Uganda', 'Programs', 'CCEO', 'full_time', 'new_role', 'pending_approval', NULL);
INSERT INTO hr_candidate (id, created_at, updated_at, name, email) VALUES ('dbcand1', now(), now(), 'Quagga One', 'q1@example.com'), ('dbcand2', now(), now(), 'Quagga Two', 'q2@example.com');
INSERT INTO hr_application (id, created_at, updated_at, stage, candidate_id, vacancy_id, provisioned_at) VALUES
 ('dbapp1', now(), now(), 'interview', 'dbcand1', 'dbopen', NULL), ('dbapp2', now(), now(), 'hired', 'dbcand2', 'dbopen', now());
INSERT INTO hr_pip_plan (id, created_at, updated_at, status, cause, action_plan, start_date, end_date, staff_id, plan_type) VALUES
 ('dbpip1', now(), now(), 'active', 'skill', '', current_date - 60, current_date - 1, pg_temp.staff('cceo'), 'formal'),
 ('dbpip2', now(), now(), 'extended', 'skill', '', current_date - 60, current_date + 10, pg_temp.staff('pl1'), 'informal');
INSERT INTO pd_request (id, created_at, updated_at, fy, staff_id, staff_name, country, course_name, course_category, course_type, institution, start_date, end_date,
  certification_expected, course_fee_cents, other_costs_cents, total_cost_cents, employee_contribution_cents, requested_amount_cents, funding_type, currency,
  is_exception, status, hr_is_independent_reviewer, enrollment_confirmed, bamboohr_uploaded)
SELECT 'dbpd' || n, now(), now(), fy, pg_temp.staff(who), who, 'Uganda', 'Course', 'x', 'x', 'x', current_date, current_date, false, 0, 0, 0, 0, 0, 'x', 'UGX', false, status, false, false, false
FROM db_year, (VALUES (1, 'cceo', 'submitted_to_hr'), (2, 'pl1', 'in_progress'), (3, 'cd', 'withdrawn')) v (n, who, status);
INSERT INTO hr_relations_case (id, created_at, updated_at, case_type, severity, status, description, is_confidential, country, sanction, opened_at, closed_at, subject_staff_id) VALUES
 ('dbcase1', now(), now(), 'disciplinary', 'critical', 'submitted', 'Quagga secret', true, 'Uganda', '', now() - interval '12 days', NULL, pg_temp.staff('cceo')),
 ('dbcase2', now(), now(), 'grievance', 'low', 'investigation', '', false, 'Uganda', '', now(), NULL, NULL),
 ('dbcase3', now(), now(), 'dispute', 'low', 'closed', '', false, 'Uganda', '', now(), now(), NULL);
INSERT INTO hr_safety_incident (id, created_at, updated_at, country, incident_date, location, category, severity, description, immediate_action, corrective_action, days_lost, status) VALUES
 ('dbsafe1', now(), now(), 'Uganda', current_date, '', 'road_traffic', 'high', '', '', '', 2, 'reported'),
 ('dbsafe2', now(), now(), 'Uganda', current_date, '', 'near_miss', 'low', '', '', '', 0, 'closed');
-- The newest survey has too few answers to show; the one before has enough.
INSERT INTO hr_pulse_survey (id, created_at, updated_at, title, countries, opens_on, closes_on, status) VALUES
 ('dbpulse1', now(), now(), 'Quagga new pulse', '["Uganda"]', current_date, current_date + 20, 'open'),
 ('dbpulse2', now(), now(), 'Quagga pulse', '["Uganda"]', current_date - 40, current_date - 20, 'closed');
INSERT INTO hr_pulse_response (id, created_at, updated_at, respondent_key, country, scores, comment, survey_id)
SELECT 'dbans' || s || n, now(), now(), 'dbkey' || s || n, 'Uganda', CASE s WHEN 1 THEN '{"purpose": 5}'::jsonb ELSE '{"purpose": 4, "support": 2, "workload": 1, "recognition": 3, "growth": 2}' END,
  'Quagga comment', 'dbpulse' || s FROM generate_series(1, 2) s, generate_series(1, 5) n WHERE s = 2 OR n < 5;
INSERT INTO hr_staff_recognition (id, created_at, updated_at, country, category, citation, awarded_on, staff_id) VALUES ('dbrec', now(), now(), 'Uganda', 'teamwork', 'Well done', current_date, pg_temp.staff('cceo'));
INSERT INTO leave (id, created_at, updated_at, type, start_date, end_date, days, status, staff_id, coverage_status) VALUES
 ('dbleave1', now(), now(), 'sick_leave', current_date::text, (current_date + 1)::text, 2, 'approved', pg_temp.staff('cceo'), 'pending'),
 ('dbleave2', now(), now(), 'annual_leave', (current_date + 30)::text, (current_date + 31)::text, 2, 'pending', pg_temp.staff('pl1'), 'pending');
INSERT INTO hr_compensation (id, created_at, updated_at, base_salary, allowances, status, staff_id, currency, medical_cover, next_review_date, other_benefits, pension_scheme) VALUES
 ('dbpay', now(), now(), 987654321, 0, 'HR Review', pg_temp.staff('cceo'), 'UGX', 'family', current_date - 5, '', '');
INSERT INTO hr_compliance_requirement (id, created_at, updated_at, country, name, description, is_mandatory) VALUES ('dbreq', now(), now(), 'Uganda', 'Quagga permit', '', true);
INSERT INTO hr_employee_compliance_record (id, created_at, updated_at, status, expiry_date, requirement_id, staff_id) VALUES
 ('dbrecord', now(), now(), 'Expired', current_date - 1, 'dbreq', pg_temp.staff('cceo'));

-- One policy as two people answered it.
INSERT INTO document_acknowledgement (id, created_at, updated_at, user_id, state, choice, statement, comment, role_at_acknowledgement, country_at_acknowledgement, active_reading_seconds, session_count,
  viewer_completed, download_initiated, print_initiated, offline_attestation, offline_attestation_note, typed_full_name, reminder_count, document_id, version_id)
SELECT 'dback' || who, now(), now(), u.id, state, '', '', '', '', '', 0, 0, false, false, false, false, '', '', 0, a.id, a.current_version_id
FROM (SELECT id, current_version_id FROM document_asset WHERE document_type = 'policy' AND current_version_id IS NOT NULL ORDER BY id LIMIT 1) a, (VALUES ('cceo', 'agreed'), ('pl1', 'pending')) v (who, state)
JOIN "user" u ON u.email = v.who || '@edify.org' ON CONFLICT DO NOTHING;
-- Work on one of the Coordinator's projects: late, today, sent back, waiting
-- on a partner and on Impact Assessment; and a visit over the CCEO's leave.
CREATE TEMP TABLE db_project AS SELECT p.id FROM project p WHERE p.manager_staff_id = pg_temp.staff('coordinator') AND p.deleted_at IS NULL ORDER BY p.name LIMIT 1;
INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object('id', v.id, 'status', v.status, 'planned_date', current_date + v.days,
   'scheduled_date', current_date + v.days + time '10:00', 'fy', y.fy, 'fiscal_year', y.fy, 'evidence_status', 'none', 'ia_verification_status', 'pending', 'salesforce_activity_id', NULL, 'salesforce_record_type_snapshot', 'NONE',
   'delivery_type', v.delivery, 'activity_purpose_text', 'Quagga purpose', 'project_id', CASE WHEN v.id = 'dbclash' THEN NULL ELSE (SELECT id FROM db_project) END,
   'responsible_staff_id', CASE WHEN v.id = 'dbclash' THEN pg_temp.staff('cceo') ELSE pg_temp.staff('coordinator') END))).*
FROM (SELECT * FROM activity WHERE delivery_type = 'staff' AND activity_type = 'school_visit' AND school_id IS NOT NULL AND id !~ '^(rp|rv|up|db)' ORDER BY id LIMIT 1) a, db_year y,
 (VALUES ('dblate', 'scheduled', -2, 'staff'), ('dbtoday', 'scheduled', 0, 'staff'), ('dbback', 'returned_by_ia', -9, 'staff'), ('dbpart', 'assigned_to_partner', 9, 'partner'),
  ('dbseen', 'awaiting_ia_verification', -5, 'staff'), ('dbdone', 'closed', -6, 'staff'), ('dbclash', 'scheduled', 1, 'staff')) v (id, status, days, delivery);
INSERT INTO notification (id, created_at, updated_at, recipient_id, title, body, target_route, action_label, action_required, priority, status, category, reminder_count)
SELECT 'dbnote' || n, '2020-01-01', now(), u.id, title, 'Quagga body', '/projects/my-plan?quagga=1', 'Look', true, priority, 'unread', 'x', 0
FROM "user" u, (VALUES (1, 'Quagga urgent', 'urgent'), (2, 'Quagga twice', 'high')) v (n, title, priority) WHERE u.email = 'coordinator@edify.org';
RESET timezone;
