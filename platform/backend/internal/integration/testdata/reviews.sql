-- Work waiting for Impact Assessment (a Coordinator's cluster training, a
-- CCEO's visit, a partner's visit) and hand-overs a partner decides on.
-- Every id starts "rv".
CREATE FUNCTION pg_temp.rv_copy(from_id text, changes jsonb) RETURNS void LANGUAGE sql AS $$
  INSERT INTO activity SELECT (jsonb_populate_record(NULL::activity, to_jsonb(a) || changes)).* FROM activity a WHERE a.id = from_id
$$;

CREATE TEMP TABLE rv_people AS SELECT split_part(u.email, '@', 1) who, u.id, sp.id staff FROM "user" u LEFT JOIN staff_profile sp ON sp.user_id = u.id WHERE u.email LIKE '%@edify.org';
CREATE TEMP TABLE rv_cluster AS SELECT s.cluster_id id, array_agg(s.id ORDER BY s.id) schools FROM school s
  WHERE s.deleted_at IS NULL AND s.cluster_id IS NOT NULL GROUP BY 1 HAVING count(*) >= 2 ORDER BY 1 LIMIT 1;
CREATE TEMP TABLE rv_visit AS SELECT a.id, a.school_id FROM activity a WHERE a.delivery_type = 'staff' AND a.activity_type = 'school_visit' AND a.school_id IS NOT NULL
  AND a.id !~ '^(rp|rv|up)' ORDER BY a.id LIMIT 1;

-- A Coordinator's cluster training: two of its schools, one of them there.
SELECT pg_temp.rv_copy(v.id, jsonb_build_object('id', 'rvstaff', 'status', 'awaiting_ia_verification', 'activity_type', 'cluster_training', 'school_id', NULL,
  'cluster_id', c.id, 'responsible_staff_id', p.staff, 'completed_by_id', p.id, 'teachers_attended', 12, 'leaders_attended', 3, 'other_participants', 1, 'attended_school_ids', c.schools[1:1],
  'salesforce_activity_id', 'TS-0077001', 'salesforce_record_type_snapshot', 'training', 'focus_intervention', 'leadership',
  'activity_purpose_text', 'Coach the head teachers on supervision', 'fy', '2027', 'planned_date', '2026-12-10'))
FROM rv_visit v, rv_cluster c, rv_people p WHERE p.who = 'coordinator';
INSERT INTO cluster_activity_attendance (created_at, updated_at, invited, attended, is_guest, teachers, leaders, other, activity_id, school_id, recorded_by)
SELECT now(), now(), false, true, true, 1, 0, 0, 'rvstaff', (SELECT id FROM school WHERE deleted_at IS NULL AND cluster_id IS DISTINCT FROM (SELECT id FROM rv_cluster) ORDER BY id LIMIT 1), '';
INSERT INTO evidence_record (id, created_at, updated_at, kind, uri, original_name, mime_type, file_extension, file_size, storage_provider, uploaded_by, status,
  scan_status, quarantined, preview_status, view_count, activity_id)
SELECT 'rvev' || n, now(), now(), 'document', 'evidence/rv.pdf', 'Training form.pdf', 'application/pdf', 'pdf', 4096, 'local', p.id, 'uploaded', 'clean', false, 'ready', 0, act
FROM (VALUES (1, 'rvstaff'), (2, 'rvpart')) v(n, act), rv_people p WHERE p.who = 'pl1';
INSERT INTO ia_verification (id, created_at, updated_at, activity_id, status) VALUES ('rviav', now(), now(), 'rvstaff', 'returned');
INSERT INTO ia_verification_comment (id, created_at, updated_at, comment, created_by, verification_id)
SELECT 'rvcom', now() - interval '3 days', now(), 'The attendance sheet has no signatures', id, 'rviav' FROM rv_people WHERE who = 'ia';

-- A CCEO's visit twice over, whose completion its Program Lead verifies.
SELECT pg_temp.rv_copy(v.id, jsonb_build_object('id', x.id, 'status', x.status, 'responsible_staff_id', p.staff, 'salesforce_activity_id', x.salesforce,
  'completed_by_id', p.id, 'planned_date', '2026-12-11', 'ssa_collection_expected', true, 'fy', '2027'))
FROM rv_visit v, rv_people p, (VALUES ('rvvisit', 'awaiting_ia_verification', 'SV-0077002'), ('rvagain', 'scheduled', NULL)) x(id, status, salesforce) WHERE p.who = 'cceo';

-- A partner's visit, back from the field.
SELECT pg_temp.rv_copy(id, jsonb_build_object('id', 'rvpart', 'status', 'awaiting_ia_verification', 'delivery_contact_name', 'Grace Nabirye', 'salesforce_activity_id', NULL,
  'actual_outcome', 'Six lessons observed', 'expected_outcome', 'Observe six lessons', 'pl_review_note', 'Add the head teacher''s name', 'fy', '2027',
  'planned_date', '2026-12-12', 'actual_delivery_date', '2026-12-14', 'teachers_attended', 6, 'leaders_attended', 1, 'other_participants', 0, 'expected_participants', 8,
  'assigned_partner_id', (SELECT pa.id FROM partner pa JOIN rv_people p ON p.id = pa.user_id WHERE p.who = 'partner')))
FROM (SELECT id FROM activity WHERE delivery_type = 'partner' AND school_id IS NOT NULL AND activity_type = 'school_visit' AND id !~ '^(rp|rv|up)' ORDER BY id LIMIT 1) x;
INSERT INTO ia_verification_history (id, created_at, updated_at, activity_id, verified_by, verified_at, notes, analytics_included)
SELECT 'rvhis', now(), now(), 'rvpart', id, timestamptz '2026-12-15 10:00+03', 'Checked by phone', true FROM rv_people WHERE who = 'ia';

-- What the partner was handed: a school to decide on, one it sent back, one
-- it dated, one only staff may visit, and a cluster's.
INSERT INTO partner_assignment SELECT (jsonb_populate_record(NULL::partner_assignment, to_jsonb(o) || x.changes ||
  jsonb_build_object('partner_id', (SELECT pa.id FROM partner pa JOIN rv_people p ON p.id = pa.user_id WHERE p.who = 'partner'), 'scheduled_activity_id', NULL,
    'recommendation_reason', 'Lowest score in Leadership', 'focus_intervention', 'leadership', 'notes', 'Ask for the timetable', 'updated_at', now(), 'created_at', now()))).*
FROM (SELECT * FROM partner_assignment WHERE id NOT LIKE 'rv%' ORDER BY id LIMIT 1) o,
  (SELECT jsonb_build_object('id', 'rvas1', 'status', 'assigned') || jsonb_build_object('school_id', (SELECT id FROM school WHERE deleted_at IS NULL AND school_type = 'client' AND operational_status <> 'closed' ORDER BY id LIMIT 1)) changes
   UNION ALL SELECT jsonb_build_object('id', 'rvas2', 'status', 'returned', 'return_reason', 'The road is closed', 'return_reason_category', 'distance')
   UNION ALL SELECT jsonb_build_object('id', 'rvas3', 'status', 'partner_scheduled')
   UNION ALL SELECT jsonb_build_object('id', 'rvas4', 'status', 'assigned', 'school_id', 'rvchamp')
   UNION ALL SELECT jsonb_build_object('id', 'rvas5', 'status', 'assigned', 'school_id', NULL, 'cluster_id', (SELECT id FROM rv_cluster), 'expected_activity_type', 'cluster_training')) x;
INSERT INTO school SELECT (jsonb_populate_record(NULL::school, to_jsonb(s) || '{"id": "rvchamp", "school_id": "RV-CHAMP", "name": "Review Champion School", "school_type": "champion"}')).*
FROM school s WHERE s.id = (SELECT school_id FROM rv_visit);
