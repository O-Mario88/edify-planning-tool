-- Grows a made-up copy to about 15,000 schools with their year's work, to
-- measure the pages of a country of that size: each school is copied :times
-- times with its confirmed SSA records, a core package where it has one, and
-- four activities of this financial year (two done, one late, one ahead).
--   psql -v times=21 -v fy=2027 -f grow_schools.sql
-- For a made-up copy only: it refuses a database whose name does not end in _test.
\set ON_ERROR_STOP on
DO $$ BEGIN
  IF current_database() NOT LIKE '%\_test' THEN RAISE EXCEPTION 'a made-up copy only'; END IF;
END $$;
SET session_replication_role = replica;
CREATE TEMP TABLE old AS SELECT id, row_number() OVER (ORDER BY id) AS n FROM school WHERE deleted_at IS NULL;
CREATE TEMP TABLE copies AS SELECT o.id AS old, 'g' || k || '-' || o.n AS new, o.n, k FROM old o, generate_series(1, :times) k;
INSERT INTO school SELECT made.*
  FROM copies c JOIN school s ON s.id = c.old
  CROSS JOIN LATERAL jsonb_populate_record(s, jsonb_build_object('id', c.new, 'school_id', 'G' || c.k || '-' || c.n, 'name', s.name || ' ' || c.k, 'salesforce_account_id', NULL)) made;
INSERT INTO country_registry.school_country SELECT made.* FROM copies c JOIN country_registry.school_country x ON x.school_id = c.old
  CROSS JOIN LATERAL jsonb_populate_record(x, jsonb_build_object('school_id', c.new)) made ON CONFLICT DO NOTHING;
CREATE TEMP TABLE kept AS SELECT DISTINCT ON (school_id, fy) school_id, fy, id FROM ssa_record WHERE deleted_at IS NULL ORDER BY school_id, fy, date_of_ssa DESC, id;
CREATE TEMP TABLE scored AS SELECT DISTINCT ON (x.ssa_record_id, x.intervention) x.id, k.school_id, k.fy FROM ssa_score x JOIN kept k ON k.id = x.ssa_record_id ORDER BY x.ssa_record_id, x.intervention, x.id;
INSERT INTO ssa_record SELECT made.*
  FROM copies c JOIN kept k ON k.school_id = c.old JOIN ssa_record r ON r.id = k.id
  CROSS JOIN LATERAL jsonb_populate_record(r, jsonb_build_object('id', c.new || '-' || r.fy, 'school_id', c.new, 'verification_status', 'confirmed')) made;
INSERT INTO ssa_score SELECT made.*
  FROM copies c JOIN scored k ON k.school_id = c.old JOIN ssa_score x ON x.id = k.id
  CROSS JOIN LATERAL jsonb_populate_record(x, jsonb_build_object('id', left(md5(c.new || x.id), 30), 'ssa_record_id', c.new || '-' || k.fy)) made;
INSERT INTO core_plan SELECT made.* FROM copies c JOIN core_plan p ON p.school_id = c.old
  CROSS JOIN LATERAL jsonb_populate_record(p, jsonb_build_object('id', c.new || '-' || p.fy, 'school_id', c.new)) made;
-- One activity stands for all: its shape is copied, its day and state set.
INSERT INTO activity SELECT made.*
  FROM copies c JOIN school s ON s.id = c.old JOIN activity a ON a.id = (SELECT id FROM activity WHERE school_id IS NOT NULL AND deleted_at IS NULL ORDER BY id LIMIT 1)
  CROSS JOIN LATERAL (VALUES (1, 'school_visit', 'completed', current_date - 40), (2, 'training', 'completed', current_date - 20), (3, 'school_visit', 'scheduled', current_date - 5), (4, 'school_visit', 'scheduled', current_date + 30 + (c.n % 60)::int)) w(i, kind, status, day)
  CROSS JOIN LATERAL jsonb_populate_record(a, jsonb_build_object('id', c.new || '-a' || w.i, 'school_id', c.new, 'cluster_id', NULL, 'fy', :'fy', 'responsible_staff_id', s.account_owner_id, 'activity_type', w.kind, 'status', w.status,
    'planned_date', w.day, 'planned_date_before_completion', w.day, 'actual_delivery_date', CASE WHEN w.status = 'completed' THEN w.day END, 'month', extract(month FROM w.day), 'quarter', 'Q' || ((extract(month FROM w.day)::int + 2) / 3 % 4 + 1),
    'deleted_at', NULL, 'project_id', NULL, 'assigned_partner_id', NULL, 'salesforce_activity_id', NULL, 'ia_verification_status', CASE WHEN w.i = 1 THEN 'confirmed' ELSE 'pending' END)) made;
SELECT (SELECT count(*) FROM school) AS schools, (SELECT count(*) FROM activity) AS activities, (SELECT count(*) FROM ssa_score) AS scores;
VACUUM ANALYZE;
