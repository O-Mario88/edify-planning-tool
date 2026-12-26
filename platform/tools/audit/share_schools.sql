-- Shares a made-up copy's schools between its officers, as a country's are, so
-- that a load test does not measure one officer who holds every school.
-- For a made-up copy only: it refuses a database whose name does not end in _test.
DO $$ BEGIN
  IF current_database() NOT LIKE '%\_test' THEN RAISE EXCEPTION 'a made-up copy only'; END IF;
END $$;
SET session_replication_role = replica;
CREATE TEMP TABLE share AS
WITH officers AS (
  SELECT sp.id AS staff, u.id AS account, row_number() OVER (ORDER BY u.email) - 1 AS n, count(*) OVER () AS many
  FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id WHERE u.active_role = 'CCEO' AND u.deleted_at IS NULL),
places AS (SELECT id, row_number() OVER (ORDER BY cluster_id NULLS LAST, id) - 1 AS n, count(*) OVER () AS many FROM school)
SELECT p.id AS school, o.staff, o.account FROM places p JOIN officers o ON o.n = p.n * o.many / p.many;
CREATE INDEX ON share (school);
ANALYZE share;
UPDATE school s SET account_owner_id = x.staff FROM share x WHERE x.school = s.id;
UPDATE staff_school_assignment a SET staff_id = x.staff FROM share x WHERE x.school = a.school_id;
UPDATE activity a SET responsible_staff_id = x.account FROM share x WHERE x.school = a.school_id AND a.responsible_staff_id IS NOT NULL;
VACUUM ANALYZE school; VACUUM ANALYZE staff_school_assignment; VACUUM ANALYZE activity; VACUUM ANALYZE;
