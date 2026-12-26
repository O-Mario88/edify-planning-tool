-- Everything people.sql put there and what the pages then wrote about it.
DELETE FROM hr_performance_snapshot WHERE id LIKE 'up%';
DELETE FROM hr_performance_priority WHERE id LIKE 'up%';
DELETE FROM hr_performance_review WHERE id LIKE 'up%';
DELETE FROM core_activity_slot WHERE core_plan_id = 'upplan1';
DELETE FROM core_plan WHERE id = 'upplan1';
DELETE FROM hr_pulse_response WHERE survey_id LIKE 'uppulse%';
DELETE FROM hr_pulse_survey WHERE id LIKE 'uppulse%';
DELETE FROM user_invitation WHERE user_id LIKE 'upuser%';
DELETE FROM refresh_token WHERE user_id LIKE 'upuser%';
DELETE FROM login_event WHERE user_id LIKE 'upuser%';
DELETE FROM staff_geography_assignment WHERE staff_id IN (SELECT id FROM staff_profile WHERE user_id LIKE 'upuser%');
DELETE FROM staff_supervisor_assignment WHERE supervisee_id IN (SELECT id FROM staff_profile WHERE user_id LIKE 'upuser%')
  OR supervisor_id IN (SELECT id FROM staff_profile WHERE user_id LIKE 'upuser%');
DELETE FROM staff_profile WHERE user_id LIKE 'upuser%';
DELETE FROM "user" WHERE id LIKE 'upuser%';
