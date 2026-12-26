-- The planned work the bulk completion tests complete, copied from the
-- seeded ones into today: visits (upv1 to upv6), a partner's visit handed in
-- with its form (uppart), and a cluster training two schools were invited to
-- (uptr1). Every id starts "up".
CREATE FUNCTION pg_temp.up_copy(from_id text, changes jsonb) RETURNS void LANGUAGE sql AS $$
  INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || jsonb_build_object('status', 'scheduled', 'planned_date', current_date,
    'scheduled_date', current_date + time '10:00', 'week_start_date', date_trunc('week', current_date)::date, 'week_end_date', date_trunc('week', current_date)::date + 6,
    'month', extract(month FROM current_date), 'fy', extract(year FROM current_date + interval '3 months')::int::text,
    'fiscal_year', extract(year FROM current_date + interval '3 months')::int::text,
    'quarter', 'Q' || extract(quarter FROM current_date + interval '3 months'), 'actual_delivery_date', NULL, 'execution_started_at', NULL,
    'ia_verification_status', 'pending', 'salesforce_activity_id', NULL, 'teachers_attended', NULL, 'leaders_attended', NULL, 'reschedule_count', 0) || changes)).*
  FROM activity a WHERE a.id = from_id
$$;

SELECT pg_temp.up_copy(x.id, jsonb_build_object('id', 'upv' || x.n) || CASE x.n
  WHEN 3 THEN '{"status": "ia_verified", "ia_verification_status": "confirmed", "salesforce_activity_id": "SV-770003"}'::jsonb
  WHEN 4 THEN '{"status": "cancelled"}'::jsonb ELSE '{}'::jsonb END)
FROM (SELECT y.id, row_number() OVER (ORDER BY y.school_id) AS n FROM (SELECT DISTINCT ON (a.school_id) a.id, a.school_id FROM activity a
  WHERE a.delivery_type = 'staff' AND a.activity_type = 'school_visit' AND a.school_id IS NOT NULL AND a.id NOT LIKE 'up%' AND a.id NOT LIKE 'rp%'
  ORDER BY a.school_id, a.id) y) x
WHERE x.n <= 6;

SELECT pg_temp.up_copy(id, '{"id": "uppart", "status": "awaiting_ia_verification", "evidence_status": "uploaded", "teachers_attended": 4}')
FROM (SELECT id FROM activity WHERE delivery_type = 'partner' AND activity_type = 'school_visit' AND school_id IS NOT NULL AND id NOT LIKE 'up%' AND id NOT LIKE 'rp%'
  AND school_id NOT IN (SELECT school_id FROM activity WHERE id LIKE 'upv%') ORDER BY id LIMIT 1) x;
INSERT INTO evidence_record (id, created_at, updated_at, kind, uri, original_name, mime_type, file_extension, file_size, storage_provider, uploaded_by, status,
  scan_status, quarantined, preview_status, view_count, activity_id)
VALUES ('upev1', now(), now(), 'document', 'evidence/up-visit.pdf', 'Visit form.pdf', 'application/pdf', 'pdf', 2048, 'local',
  (SELECT id FROM "user" WHERE email = 'partner@edify.org'), 'uploaded', 'clean', false, 'ready', 0, 'uppart');

-- The training is in a cluster that has at least two schools.
SELECT pg_temp.up_copy((SELECT id FROM activity WHERE activity_type = 'cluster_meeting' AND id NOT LIKE 'up%' ORDER BY id LIMIT 1), jsonb_build_object('id', 'uptr1',
  'activity_type', 'cluster_training', 'cluster_id', (SELECT cluster_id FROM school WHERE cluster_id IS NOT NULL AND deleted_at IS NULL AND operational_status = 'active'
    GROUP BY cluster_id HAVING count(*) >= 2 ORDER BY cluster_id LIMIT 1)));
INSERT INTO cluster_activity_attendance (created_at, updated_at, invited, attended, is_guest, teachers, leaders, other, recorded_by, activity_id, school_id)
SELECT now(), now(), true, false, false, 0, 0, 0, '', 'uptr1', s.id
FROM (SELECT id FROM school WHERE cluster_id = (SELECT cluster_id FROM activity WHERE id = 'uptr1') AND deleted_at IS NULL AND operational_status = 'active' ORDER BY id LIMIT 2) s;
INSERT INTO activity_salesforce_reference (id, created_at, updated_at, raw_value, normalized_value, activity_type, expected_prefix, entry_source, entered_by, entered_at, activity_id)
VALUES ('upsf3', now(), now(), 'SV-770003', 'SV-770003', 'school_visit', 'SV-', 'manual', (SELECT id FROM "user" WHERE email = 'ia@edify.org'), now(), 'upv3');
