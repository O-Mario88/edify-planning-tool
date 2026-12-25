-- What the people and admin pages show: three accounts to manage (one from a
-- school upload with no address yet, one waiting to be invited, one locked),
-- two pulse surveys, and a conversation frozen on an officer's review. Every
-- id starts "up".
INSERT INTO "user" SELECT (jsonb_populate_record(NULL::"user", to_jsonb(u) || x.changes || jsonb_build_object('created_at', now(), 'updated_at', now(), 'last_login_at', NULL))).*
FROM "user" u CROSS JOIN (VALUES
  ('{"id": "upuser1", "email": "pending.up.one@edify.org", "name": "Up One", "status": "pending_invited", "is_active": false}'::jsonb),
  ('{"id": "upuser2", "email": "up.two@edify.org", "name": "Up Two", "failed_login_count": 5, "locked_until": "2099-01-01T00:00:00Z"}')) x (changes)
WHERE u.email = 'cceo2@edify.org';
INSERT INTO staff_profile SELECT (jsonb_populate_record(NULL::staff_profile, to_jsonb(s) || '{"id": "upstaff2", "user_id": "upuser2"}')).*
FROM staff_profile s JOIN "user" u ON u.id = s.user_id WHERE u.email = 'cceo2@edify.org';

INSERT INTO hr_pulse_survey (id, created_at, updated_at, title, countries, opens_on, closes_on, status) VALUES
  ('uppulse1', now(), now(), 'December pulse', '["Uganda"]', current_date - 1, current_date + 7, 'open'),
  ('uppulse2', now(), now(), 'Old pulse', '["Uganda"]', current_date - 30, current_date - 20, 'open'),
  ('uppulse3', now(), now(), 'Elsewhere pulse', '["Kenya"]', current_date - 1, current_date + 7, 'open');

INSERT INTO hr_performance_priority (id, created_at, updated_at, sequence, outcome_statement, weight, status, employee_reflection, manager_assessment, agreed_action,
  employee_rating, manager_rating, priority_layer, is_mandatory, review_id)
SELECT 'upprio1', now(), now(), 91, 'Live wording that changed later', 40, 'not_assessed', 'We reached <b>most</b> schools', 'Good pace', 'Visit the last four', NULL, NULL, 'role', false, r.id
FROM hr_performance_review r JOIN staff_profile s ON s.id = r.staff_id JOIN "user" u ON u.id = s.user_id WHERE u.email = 'cceo@edify.org' ORDER BY r.id LIMIT 1;
INSERT INTO hr_performance_snapshot (id, created_at, updated_at, "window", data, taken_at, review_id)
SELECT 'upsnap1', now(), now(), 'mid_year', '{"priorities": [{"sequence": 91, "outcome": "Frozen outcome", "target": 40, "actual": 31, "pct": 77.5, "weight": 40}],
 "distributedPriorities": [{"milestone": "Schools visited", "scope": "Uganda", "target": 120, "actual": 90, "pct": 75.0, "unit": "schools"}], "distributedAchievement": 75.0}', now(), r.id
FROM hr_performance_review r JOIN staff_profile s ON s.id = r.staff_id JOIN "user" u ON u.id = s.user_id WHERE u.email = 'cceo@edify.org' ORDER BY r.id LIMIT 1;
