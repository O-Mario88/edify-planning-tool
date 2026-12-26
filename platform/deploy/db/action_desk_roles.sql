-- The pages' remaining actions saved through Go, with Django absent
-- (internal/desk): what they write beyond the gateway's earlier grants. Go
-- decides who may and the words. The protected records (a school, who holds
-- it, an activity's price) are changed only by the narrow functions here, so
-- the gateway still cannot write those tables by itself.
--
-- Applied by apply-roles.sh and the integration TestMain. Idempotent. New
-- database objects: production needs the owner's approval at cutover.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_action_desk_owner') THEN
    CREATE ROLE edify_action_desk_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
END
$$;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_action_desk_owner;
GRANT USAGE ON SCHEMA public TO edify_action_desk_owner;

CREATE SCHEMA IF NOT EXISTS gateway_desk AUTHORIZATION edify_action_desk_owner;
REVOKE ALL ON SCHEMA gateway_desk FROM PUBLIC;

-- ── A school's closing and reopening (apps.schools.lifecycle_service) ──────

GRANT SELECT (reason, closed_by, enrollment_source, reopened_by, reopening_reason) ON school_closure TO edify_gateway_ro;
GRANT SELECT ON cluster_service_district TO edify_gateway_ro;
GRANT SELECT, UPDATE (operational_status, closed_at, closure_effective_date, reopened_at, enrollment, last_enrollment_date, deleted_at, updated_at)
  ON school TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON school_closure TO edify_action_desk_owner;
GRANT SELECT, DELETE ON cluster_activity_attendance TO edify_action_desk_owner;
GRANT SELECT, UPDATE (expected_participants, responsible_staff_id, updated_at) ON activity TO edify_action_desk_owner;
GRANT SELECT, UPDATE ON core_activity_slot TO edify_action_desk_owner;
GRANT SELECT (activity_id, status) ON advance_request TO edify_action_desk_owner;
GRANT SELECT (actor_id, created_at, action, success, subject_kind, payload) ON audit_log TO edify_action_desk_owner;
GRANT SELECT (id, program_lead_user_id) ON planning_oversight_follow_up TO edify_action_desk_owner;
GRANT SELECT, UPDATE (resolved_at, action_required) ON notification TO edify_action_desk_owner;
GRANT SELECT, UPDATE (status, resolved_at, updated_at) ON data_quality_issue TO edify_action_desk_owner;

SET ROLE edify_action_desk_owner;

-- close_school's record and the school's own state. NULL: already closed.
CREATE OR REPLACE FUNCTION gateway_desk.close_school(
  p_school varchar, p_id varchar, p_type varchar, p_category varchar, p_reason text, p_effective date, p_by varchar,
  p_role varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  s public.school%ROWTYPE;
BEGIN
  SELECT * INTO s FROM public.school WHERE id = p_school AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND OR EXISTS (SELECT 1 FROM public.school_closure c WHERE c.school_id = p_school AND c.reopened_at IS NULL) THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.school_closure (id, created_at, updated_at, school_id, closure_type, reason_category, reason, effective_date,
    closed_by, closed_by_role, enrollment_at_closure, enrollment_source, enrollment_record_date, cluster_at_closure,
    cluster_name_at_closure, owner_at_closure, owner_name_at_closure, activities_cancelled, partner_assignments_withdrawn,
    budget_released, locked_activities_for_review, reopening_reason)
  VALUES (p_id, p_now, p_now, p_school, p_type, p_category, p_reason, p_effective, p_by, p_role, s.enrollment, 'school.enrollment',
    s.last_enrollment_date, s.cluster_id, '', s.account_owner_id, COALESCE(s.account_owner_name_raw, ''), 0, 0, 0, 0, '');
  UPDATE public.school SET operational_status = CASE WHEN p_type = 'permanent' THEN 'permanently_closed' ELSE 'temporarily_closed' END,
    closed_at = p_now, closure_effective_date = p_effective, updated_at = p_now WHERE id = p_school;
  RETURN p_id;
END
$fn$;

-- delete_school's tombstone: the school leaves every list, its history stays.
-- Not while work is in flight or money paid out is not accounted for. 'done',
-- or what stands in the way.
CREATE OR REPLACE FUNCTION gateway_desk.delete_school(p_school varchar, p_now timestamptz) RETURNS text
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_open integer;
BEGIN
  PERFORM 1 FROM public.school WHERE id = p_school AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND THEN
    RETURN 'gone';
  END IF;
  SELECT count(*) INTO v_open FROM public.activity WHERE school_id = p_school AND deleted_at IS NULL
    AND status NOT IN ('closed', 'completed', 'cancelled', 'rejected', 'deferred', 'not_planned');
  IF v_open > 0 THEN
    RETURN v_open::text;
  END IF;
  PERFORM 1 FROM public.advance_request r JOIN public.activity a ON a.id = r.activity_id
   WHERE a.school_id = p_school AND r.status IN ('disbursed', 'accountability_pending', 'reimbursement_submitted', 'reimbursement_disbursed');
  IF FOUND THEN
    RETURN 'money';
  END IF;
  UPDATE public.school SET deleted_at = p_now, updated_at = p_now WHERE id = p_school;
  RETURN 'done';
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_desk.count_closure(
  p_closure varchar, p_cancelled integer, p_locked integer, p_released bigint, p_withdrawn integer, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.school_closure SET activities_cancelled = p_cancelled, locked_activities_for_review = p_locked,
    budget_released = p_released, partner_assignments_withdrawn = p_withdrawn, updated_at = p_now WHERE id = p_closure;
$fn$;

-- A package slot given back, open to be scheduled again (_open_slot_again).
CREATE OR REPLACE FUNCTION gateway_desk.reopen_slots(p_activity varchar, p_school varchar, p_now timestamptz) RETURNS SETOF varchar
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.core_activity_slot SET status = 'Planned', activity_id = NULL, owner = 'unassigned', assigned_staff_id = NULL,
    assigned_partner_id = NULL, assigned_partner_name = NULL, scheduled_for = NULL, scheduled_month = NULL, scheduled_week = NULL,
    salesforce_id = NULL, evidence_uri = NULL, updated_at = p_now
  WHERE activity_id = p_activity AND (p_school = '' OR school_id = p_school)
  RETURNING core_plan_id;
$fn$;

-- release_school_invitations: the school off each session not yet held,
-- the session counted again and its package slot given back. Answers the
-- sessions, and whether their head count moved (so they are priced again).
CREATE OR REPLACE FUNCTION gateway_desk.release_invitations(p_school varchar, p_from date, p_now timestamptz)
  RETURNS TABLE (out_activity varchar, out_recounted boolean)
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  r record;
  v_total integer;
  v_code varchar;
BEGIN
  SELECT s.school_id INTO v_code FROM public.school s WHERE s.id = p_school;
  FOR r IN SELECT x.id, a.id AS activity, a.expected_participants AS held,
             COALESCE(a.teachers_per_school, 0) + COALESCE(a.leaders_per_school, 0) + COALESCE(a.other_per_school, 0) AS per
           FROM public.cluster_activity_attendance x JOIN public.activity a ON a.id = x.activity_id
           WHERE x.school_id = p_school AND x.invited AND NOT x.attended AND a.deleted_at IS NULL AND a.planned_date >= p_from
             AND a.status IN ('planned', 'scheduled', 'rescheduled', 'partner_scheduled', 'assigned_to_partner', 'awaiting_owner_approval')
  LOOP
    DELETE FROM public.cluster_activity_attendance x WHERE x.id = r.id;
    SELECT r.per * count(*) INTO v_total FROM public.cluster_activity_attendance x
     WHERE x.activity_id = r.activity AND x.invited AND NOT x.is_guest;
    out_activity := r.activity;
    out_recounted := r.held IS DISTINCT FROM v_total;
    IF out_recounted THEN
      UPDATE public.activity a SET expected_participants = v_total, updated_at = p_now WHERE a.id = r.activity;
    END IF;
    PERFORM gateway_desk.reopen_slots(r.activity, v_code, p_now);
    RETURN NEXT;
  END LOOP;
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_desk.settle_closed_school(p_school varchar, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.data_quality_issue SET status = 'resolved', resolved_at = p_now, updated_at = p_now
  WHERE school_id = p_school AND status = 'open';
$fn$;

-- reopen_school: the open closure it ends, NULL when the school is not closed.
CREATE OR REPLACE FUNCTION gateway_desk.reopen_school(
  p_school varchar, p_reason text, p_enrollment integer, p_day date, p_by varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_closure varchar;
BEGIN
  PERFORM 1 FROM public.school WHERE id = p_school AND deleted_at IS NULL FOR UPDATE;
  UPDATE public.school_closure SET reopened_at = p_now, reopened_by = p_by, reopening_reason = p_reason, updated_at = p_now
   WHERE school_id = p_school AND reopened_at IS NULL RETURNING id INTO v_closure;
  IF v_closure IS NULL THEN
    RETURN NULL;
  END IF;
  UPDATE public.school SET operational_status = 'reopened', reopened_at = p_now, closed_at = NULL, closure_effective_date = NULL,
    enrollment = p_enrollment, last_enrollment_date = p_day, updated_at = p_now WHERE id = p_school;
  -- School.save: the issues its closing settled are asked again.
  PERFORM gateway_pl_review.reconcile_school_issues(p_school, p_now);
  RETURN v_closure;
END
$fn$;

RESET ROLE;

-- ── What the actions read and no page did ──────────────────────────────────

GRANT SELECT ON hr_milestone_allocation, hr_priority_milestone, hr_strategic_priority, hr_strategic_priority_cycle TO edify_activities_rw;

-- ── A school's record, its holder and its cluster (apps.schools) ──────────

GRANT INSERT, UPDATE (school_id, name, duplicate_status, school_type, school_phone, primary_contact_name, primary_contact_phone, director_name,
    headteacher_name, shipping_address, region_id, district_id, sub_county_id, parish_id, latitude, longitude, account_owner_id,
    account_owner_name_raw, account_owner_status, core_cohort_year, core_cohort_number, core_cohort_set_at, core_cohort_set_by_id,
    cluster_id, cluster_status, planning_readiness, data_quality_score, data_quality_status, current_fy_ssa_status)
  ON school TO edify_action_desk_owner;
GRANT SELECT, INSERT, DELETE ON staff_school_assignment, school_cluster_assignment TO edify_action_desk_owner;
GRANT SELECT, INSERT ON cluster_sub_county TO edify_action_desk_owner;
GRANT SELECT ON cluster, cluster_service_district, sub_county TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON school_cluster_membership TO edify_action_desk_owner;
GRANT SELECT, INSERT ON core_plan TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON core_school_profile TO edify_action_desk_owner;
GRANT INSERT ON activity_timeline_event TO edify_action_desk_owner;
GRANT INSERT ON core_activity_slot TO edify_action_desk_owner;
GRANT SELECT ON ssa_record TO edify_action_desk_owner;
GRANT UPDATE (assessment_completed) ON core_plan TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON ssa_record TO edify_activities_rw;
GRANT SELECT, INSERT, DELETE ON ssa_score TO edify_activities_rw;
GRANT USAGE ON SCHEMA gateway_pl_review TO edify_action_desk_owner;
GRANT EXECUTE ON FUNCTION gateway_pl_review.reconcile_school_issues(varchar, timestamptz) TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON school_ownership_transfer, district_portfolio_transfer TO edify_activities_rw;

SET ROLE edify_action_desk_owner;

-- School.recompute_quality_and_readiness over a row.
CREATE OR REPLACE FUNCTION gateway_desk.graded(s public.school) RETURNS public.school
  LANGUAGE plpgsql STABLE SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  points integer := 100;
BEGIN
  IF COALESCE(s.school_phone, '') = '' THEN points := points - 15; END IF;
  IF COALESCE(s.primary_contact_name, '') = '' THEN points := points - 15; END IF;
  IF COALESCE(s.enrollment, 0) <= 0 THEN points := points - 20; END IF;
  IF COALESCE(s.account_owner_id, '') = '' OR s.account_owner_status IS DISTINCT FROM 'matched' THEN points := points - 20; END IF;
  IF COALESCE(s.cluster_id, '') = '' THEN points := points - 20; END IF;
  s.data_quality_score := GREATEST(points, 0);
  s.data_quality_status := CASE WHEN s.duplicate_status = 'potential' THEN 'Duplicate Risk'
    WHEN COALESCE(s.cluster_id, '') = '' OR points < 40 THEN 'Missing Critical Data' WHEN points >= 90 THEN 'Clean'
    WHEN points >= 70 THEN 'Needs Review' ELSE 'Needs Cleanup' END;
  s.planning_readiness := CASE WHEN COALESCE(s.cluster_id, '') = '' THEN 'requires_cluster'
    WHEN s.current_fy_ssa_status IS DISTINCT FROM 'done' THEN 'ready_for_baseline_ssa' ELSE 'ready_for_support_planning' END;
  RETURN s;
END
$fn$;

-- School.save: the fields the caller changed, by column. p_graded is a full
-- save, which also grades the record again; a save of named fields does not.
CREATE OR REPLACE FUNCTION gateway_desk.save_school(p_school varchar, p_changes jsonb, p_graded boolean, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  s public.school%ROWTYPE;
  k text;
BEGIN
  FOR k IN SELECT jsonb_object_keys(p_changes) LOOP
    IF k <> ALL (ARRAY['school_id', 'name', 'school_type', 'school_phone', 'primary_contact_name', 'primary_contact_phone',
      'director_name', 'headteacher_name', 'shipping_address', 'enrollment', 'last_enrollment_date', 'region_id', 'district_id',
      'sub_county_id', 'parish_id', 'latitude', 'longitude', 'account_owner_id', 'account_owner_name_raw', 'account_owner_status',
      'core_cohort_year', 'core_cohort_number', 'core_cohort_set_at', 'core_cohort_set_by_id', 'duplicate_status']) THEN
      RAISE EXCEPTION 'gateway_desk.save_school: % is not a field of this save', k;
    END IF;
  END LOOP;
  SELECT * INTO s FROM public.school WHERE id = p_school AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'gateway_desk.save_school: no such school';
  END IF;
  s := jsonb_populate_record(s, p_changes);
  IF p_graded THEN
    s := gateway_desk.graded(s);
  END IF;
  UPDATE public.school SET school_id = s.school_id, name = s.name, school_type = s.school_type, school_phone = s.school_phone,
    primary_contact_name = s.primary_contact_name, primary_contact_phone = s.primary_contact_phone, director_name = s.director_name,
    headteacher_name = s.headteacher_name, shipping_address = s.shipping_address, enrollment = s.enrollment,
    last_enrollment_date = s.last_enrollment_date, region_id = s.region_id, district_id = s.district_id,
    sub_county_id = s.sub_county_id, parish_id = s.parish_id, latitude = s.latitude, longitude = s.longitude,
    account_owner_id = s.account_owner_id, account_owner_name_raw = s.account_owner_name_raw,
    account_owner_status = s.account_owner_status, duplicate_status = s.duplicate_status, core_cohort_year = s.core_cohort_year,
    core_cohort_number = s.core_cohort_number, core_cohort_set_at = s.core_cohort_set_at,
    core_cohort_set_by_id = s.core_cohort_set_by_id, data_quality_score = s.data_quality_score,
    data_quality_status = s.data_quality_status, planning_readiness = s.planning_readiness, updated_at = p_now
  WHERE id = p_school;
  PERFORM gateway_pl_review.reconcile_school_issues(p_school, p_now);
END
$fn$;

-- schools.services.create_one's row, before anyone holds it.
CREATE OR REPLACE FUNCTION gateway_desk.add_school(p_id varchar, p_fields jsonb, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  s public.school%ROWTYPE;
BEGIN
  s := jsonb_populate_record(NULL::public.school, jsonb_build_object('account_owner_status', 'pending', 'duplicate_status', 'none',
    'cluster_status', 'unclustered', 'current_fy_ssa_status', 'not_done', 'salesforce_sync_status', 'not_synced',
    'created_by_ia', false, 'environment', 'production', 'source', 'manual_upload', 'operational_status', 'active') || p_fields
    || jsonb_build_object('id', p_id, 'created_at', p_now, 'updated_at', p_now, 'cluster_id', NULL));
  s := gateway_desk.graded(s);
  INSERT INTO public.school SELECT s.*;
  PERFORM gateway_pl_review.reconcile_school_issues(p_id, p_now);
END
$fn$;

-- hold_schools: one holder on the portfolio. p_ids are the new rows' ids.
CREATE OR REPLACE FUNCTION gateway_desk.hold_schools(p_schools varchar[], p_ids varchar[], p_staff varchar, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  DELETE FROM public.staff_school_assignment a WHERE a.school_id = ANY (p_schools) AND a.staff_id <> p_staff;
  INSERT INTO public.staff_school_assignment (id, created_at, updated_at, school_id, staff_id)
  SELECT x.id, p_now, p_now, x.school, p_staff FROM unnest(p_schools, p_ids) AS x (school, id)
   WHERE NOT EXISTS (SELECT 1 FROM public.staff_school_assignment a WHERE a.school_id = x.school AND a.staff_id = p_staff)
  ON CONFLICT DO NOTHING;
$fn$;

-- The school in a cluster nobody asked the holder about (School.save derives
-- it from the ground), or in none: the pointer, the projection row, the
-- coverage and the history. A person's join is gateway_cluster_membership.
-- p_ids: the projection row, the history row and the coverage row. Answers
-- the cluster it left.
CREATE OR REPLACE FUNCTION gateway_desk.place_school(
  p_school varchar, p_cluster varchar, p_adopt boolean, p_by varchar, p_role varchar, p_reason varchar, p_ids varchar[],
  p_correlation varchar, p_today date, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  s public.school%ROWTYPE;
  c public.cluster%ROWTYPE;
  v_old varchar;
  v_open record;
  v_rel varchar := '';
  v_catchment varchar;
BEGIN
  SELECT * INTO s FROM public.school WHERE id = p_school FOR UPDATE;
  v_old := s.cluster_id;
  s.cluster_id := NULLIF(p_cluster, '');
  s := gateway_desk.graded(s);
  UPDATE public.school SET cluster_id = s.cluster_id, cluster_status = CASE WHEN s.cluster_id IS NULL THEN 'unclustered' ELSE 'clustered' END,
    planning_readiness = s.planning_readiness, data_quality_score = s.data_quality_score, data_quality_status = s.data_quality_status,
    updated_at = p_now WHERE id = p_school;
  PERFORM gateway_pl_review.reconcile_school_issues(p_school, p_now);
  DELETE FROM public.school_cluster_assignment a WHERE a.school_id = p_school;
  IF s.cluster_id IS NOT NULL THEN
    SELECT * INTO c FROM public.cluster x WHERE x.id = s.cluster_id;
    INSERT INTO public.school_cluster_assignment (id, created_at, updated_at, assigned_by, cluster_id, school_id)
    VALUES (p_ids[1], p_now, p_now, p_by, s.cluster_id, p_school);
    IF p_adopt AND s.sub_county_id IS NOT NULL AND s.sub_county_id IS DISTINCT FROM c.sub_county_id
       AND NOT EXISTS (SELECT 1 FROM public.cluster_sub_county x WHERE x.cluster_id = c.id AND x.sub_county_id = s.sub_county_id)
       AND EXISTS (SELECT 1 FROM public.sub_county x WHERE x.id = s.sub_county_id AND x.district_id = c.district_id) THEN
      INSERT INTO public.cluster_sub_county (id, created_at, updated_at, cluster_id, sub_county_id)
      VALUES (p_ids[3], p_now, p_now, c.id, s.sub_county_id);
    END IF;
  END IF;
  SELECT m.id, m.cluster_id INTO v_open FROM public.school_cluster_membership m
   WHERE m.school_id = p_school AND m.ended_at IS NULL LIMIT 1 FOR UPDATE;
  IF FOUND AND v_open.cluster_id IS NOT DISTINCT FROM s.cluster_id THEN
    RETURN v_old;
  END IF;
  IF FOUND THEN
    UPDATE public.school_cluster_membership SET ended_at = p_now, ended_by = p_by, end_reason = p_reason, updated_at = p_now
     WHERE id = v_open.id;
  END IF;
  IF s.cluster_id IS NULL THEN
    RETURN v_old;
  END IF;
  SELECT x.id, x.relationship_type INTO v_catchment, v_rel FROM public.cluster_service_district x
   WHERE x.cluster_id = c.id AND x.district_id = s.district_id AND x.active AND x.effective_from <= p_today
     AND (x.effective_to IS NULL OR x.effective_to >= p_today) ORDER BY x.relationship_type LIMIT 1;
  IF NOT FOUND AND c.district_id = s.district_id THEN
    v_rel := 'primary';
  END IF;
  INSERT INTO public.school_cluster_membership (id, created_at, updated_at, started_at, ended_at, started_by, started_by_role,
    ended_by, start_reason, end_reason, relationship_type, correlation_id, catchment_id, cluster_id, cluster_district_id,
    school_id, school_district_id)
  VALUES (p_ids[2], p_now, p_now, p_now, NULL, p_by, p_role, '', p_reason, '', COALESCE(v_rel, ''), p_correlation, v_catchment,
    c.id, c.district_id, p_school, s.district_id);
  RETURN v_old;
END
$fn$;

-- CoreSchoolsService.self_heal_plans: up to 50 Core schools with a confirmed
-- assessment and no package for the year get one. Ids are deterministic, so
-- two readers write the same rows; a slot already planned is left alone.
CREATE OR REPLACE FUNCTION gateway_desk.heal_core_packages(p_fy varchar, p_by varchar, p_name varchar, p_now timestamptz) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  w record;
  v_made integer := 0;
  v_plan varchar;
BEGIN
  FOR w IN
    SELECT s.school_id AS code, r.id AS record, r.average_score AS average FROM (
      SELECT x.id, x.school_id, x.created_at FROM public.school x WHERE x.school_type = 'core' AND x.deleted_at IS NULL
         AND x.operational_status IN ('active', 'reopened')
         AND NOT EXISTS (SELECT 1 FROM public.core_plan p WHERE p.fy = p_fy AND p.school_id = x.school_id)
         AND EXISTS (SELECT 1 FROM public.ssa_record q WHERE q.school_id = x.id AND q.deleted_at IS NULL AND q.verification_status = 'confirmed')
       ORDER BY x.created_at DESC, x.id LIMIT 50) s
    CROSS JOIN LATERAL (SELECT q.id, q.average_score FROM public.ssa_record q WHERE q.school_id = s.id AND q.deleted_at IS NULL
         AND q.verification_status = 'confirmed' ORDER BY q.date_of_ssa DESC, q.created_at DESC LIMIT 1) r
  LOOP
    v_plan := gateway_desk.core_id('cplan', w.code, p_fy, '');
    INSERT INTO public.core_plan (id, created_at, updated_at, school_id, fy, status, visits_target, trainings_target, visits_completed,
      trainings_completed, assessment_completed, baseline_average, baseline_ssa_record_id, created_by_id, created_by_name)
    VALUES (v_plan, p_now, p_now, w.code, p_fy, 'Active', 4, 4, 0, 0, 0, w.average, w.record, p_by, p_name) ON CONFLICT DO NOTHING;
    IF NOT EXISTS (SELECT 1 FROM public.core_plan p WHERE p.id = v_plan) THEN
      CONTINUE;
    END IF;
    INSERT INTO public.core_school_profile (id, created_at, updated_at, school_id, core_start_fy, champion_status, status, core_plan_id)
    VALUES ('cprof-' || w.code, p_now, p_now, w.code, p_fy, 'Not Eligible', 'Active', v_plan)
    ON CONFLICT (id) DO UPDATE SET core_plan_id = EXCLUDED.core_plan_id, core_start_fy = EXCLUDED.core_start_fy, updated_at = EXCLUDED.updated_at;
    INSERT INTO public.core_activity_slot (id, created_at, updated_at, core_plan_id, school_id, intervention, activity_type, sequence_number, status, owner)
    SELECT gateway_desk.core_id('cslot', w.code, p_fy, k.short || n.seq), p_now, p_now, v_plan, w.code,
           (ARRAY['christlike_behaviour', 'exposure_to_word_of_god', 'financial_health', 'leadership'])[n.seq], k.kind, n.seq, 'Planned', 'unassigned'
      FROM (VALUES ('a', 'assessment', 1), ('v', 'visit', 4), ('t', 'training', 4)) AS k (short, kind, many)
      CROSS JOIN LATERAL generate_series(1, k.many) AS n (seq)
    ON CONFLICT DO NOTHING;
    v_made := v_made + 1;
  END LOOP;
  RETURN v_made;
END
$fn$;

-- package_year.ensure_plan: a Core school's package for a year, made from its
-- newest live one the first time work is planned into the year. A school that
-- never had a package gets none here; ids are deterministic.
CREATE OR REPLACE FUNCTION gateway_desk.ensure_core_package(p_code varchar, p_fy varchar, p_operational varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  e public.core_plan%ROWTYPE;
  v_plan varchar := gateway_desk.core_id('cplan', p_code, p_fy, '');
  v_names jsonb := '["christlike_behaviour"]';
BEGIN
  IF NOT EXISTS (SELECT 1 FROM public.school s WHERE s.school_id = p_code AND s.school_type = 'core') THEN
    RETURN NULL;
  END IF;
  SELECT * INTO e FROM public.core_plan p WHERE p.school_id = p_code
     AND p.status NOT IN ('Archived', 'archived', 'Cancelled', 'cancelled', 'Exited', 'exited') ORDER BY p.fy DESC LIMIT 1;
  IF NOT FOUND THEN
    RETURN NULL;
  END IF;
  INSERT INTO public.core_plan (id, created_at, updated_at, school_id, fy, status, visits_target, trainings_target, visits_completed,
    trainings_completed, assessment_completed, baseline_average, baseline_ssa_record_id, interventions, created_by_name)
  VALUES (v_plan, p_now, p_now, p_code, p_fy, 'Active', COALESCE(NULLIF(e.visits_target, 0), 4), COALESCE(NULLIF(e.trainings_target, 0), 4),
    0, 0, 0, COALESCE(e.follow_up_average, e.baseline_average), COALESCE(NULLIF(e.follow_up_ssa_record_id, ''), e.baseline_ssa_record_id),
    e.interventions, 'System (package for the year its work is planned in)') ON CONFLICT DO NOTHING;
  IF jsonb_typeof(e.interventions) = 'array' AND jsonb_array_length(e.interventions) > 0 THEN
    v_names := e.interventions;
  END IF;
  INSERT INTO public.core_activity_slot (id, created_at, updated_at, core_plan_id, school_id, intervention, activity_type, sequence_number, status, owner)
  SELECT gateway_desk.core_id('cslot', p_code, p_fy, k.short || n.seq), p_now, p_now, v_plan, p_code,
         v_names ->> ((n.seq - 1) % jsonb_array_length(v_names)), k.kind, n.seq, 'Planned', 'unassigned'
    FROM (VALUES ('a', 'assessment', 1), ('v', 'visit', 4), ('t', 'training', 4)) AS k (short, kind, many)
    CROSS JOIN LATERAL generate_series(1, k.many) AS n (seq)
  ON CONFLICT DO NOTHING;
  IF p_fy = p_operational THEN
    INSERT INTO public.core_school_profile (id, created_at, updated_at, school_id, core_start_fy, champion_status, status, core_plan_id)
    VALUES ('cprof-' || p_code, p_now, p_now, p_code, p_fy, 'Not Eligible', 'Active', v_plan)
    ON CONFLICT (id) DO UPDATE SET core_plan_id = EXCLUDED.core_plan_id, core_start_fy = EXCLUDED.core_start_fy, updated_at = EXCLUDED.updated_at;
  END IF;
  RETURN v_plan;
END
$fn$;

-- ChampionEligibilityService.approve and reject: the school's champion
-- status, and for a graduation the event on its first activity. The school's
-- type is save_school's.
CREATE OR REPLACE FUNCTION gateway_desk.decide_champion(p_school varchar, p_status varchar, p_by varchar, p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_code varchar;
BEGIN
  IF p_status <> ALL (ARRAY['Champion', 'Not Eligible']) THEN
    RAISE EXCEPTION 'gateway_desk.decide_champion: % is not a decision', p_status;
  END IF;
  SELECT school_id INTO v_code FROM public.school WHERE id = p_school AND deleted_at IS NULL FOR UPDATE;
  UPDATE public.core_school_profile SET champion_status = p_status
   WHERE id = (SELECT id FROM public.core_school_profile WHERE school_id = v_code ORDER BY id LIMIT 1);
  IF NOT FOUND THEN
    RETURN false;
  END IF;
  IF p_status = 'Champion' THEN
    INSERT INTO public.activity_timeline_event (id, created_at, updated_at, event_name, actor_id, actor_role, description, "timestamp", activity_id)
    SELECT 'c' || replace(gen_random_uuid()::text, '-', ''), p_now, p_now, 'Champion School Approved', p_by, 'Admin', '', p_now, a.id
      FROM public.activity a WHERE a.school_id = p_school ORDER BY a.created_at DESC, a.id LIMIT 1;
  END IF;
  RETURN true;
END
$fn$;

-- evaluate_all: the eligible schools the queue lists are Potential Champions.
CREATE OR REPLACE FUNCTION gateway_desk.mark_potential_champions(p_codes varchar[]) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.core_school_profile SET champion_status = 'Potential Champion'
   WHERE school_id = ANY(p_codes) AND champion_status <> ALL (ARRAY['Champion', 'Approved Champion', 'Potential Champion']);
$fn$;

-- A school locked for the length of a save that writes under it.
CREATE OR REPLACE FUNCTION gateway_desk.hold_school(p_school varchar) RETURNS boolean
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT true FROM public.school WHERE id = p_school FOR UPDATE;
$fn$;

-- ssa.services._recompute_readiness, and for a decided record
-- sync_core_assessment: the school's status for this year read from its
-- records, its readiness, and its Core package's assessment.
CREATE OR REPLACE FUNCTION gateway_desk.settle_ssa(p_school varchar, p_fy varchar, p_operational varchar, p_core boolean, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  s public.school%ROWTYPE;
  v_done integer;
BEGIN
  SELECT * INTO s FROM public.school WHERE id = p_school FOR UPDATE;
  s.current_fy_ssa_status := CASE
    WHEN EXISTS (SELECT 1 FROM public.ssa_record o WHERE o.school_id = s.id AND o.deleted_at IS NULL AND o.verification_status = 'confirmed' AND o.fy = p_operational) THEN 'done'
    WHEN EXISTS (SELECT 1 FROM public.ssa_record o WHERE o.school_id = s.id AND o.deleted_at IS NULL AND o.verification_status = 'pending' AND o.fy = p_operational) THEN 'partner_assigned'
    WHEN s.current_fy_ssa_status IN ('done', 'partner_assigned') THEN 'not_done'
    ELSE s.current_fy_ssa_status END;
  s := gateway_desk.graded(s);
  UPDATE public.school SET current_fy_ssa_status = s.current_fy_ssa_status, planning_readiness = s.planning_readiness,
    data_quality_score = s.data_quality_score, data_quality_status = s.data_quality_status, updated_at = p_now WHERE id = s.id;
  PERFORM gateway_pl_review.reconcile_school_issues(s.id, p_now);
  IF p_core THEN
    v_done := CASE WHEN EXISTS (SELECT 1 FROM public.ssa_record o WHERE o.school_id = s.id AND o.fy = p_fy AND o.deleted_at IS NULL
                                 AND o.verification_status = 'confirmed') THEN 1 ELSE 0 END;
    UPDATE public.core_plan c SET assessment_completed = v_done WHERE c.school_id = s.school_id AND c.fy = p_fy AND c.assessment_completed IS DISTINCT FROM v_done;
  END IF;
END
$fn$;

-- cplan_id and cslot_id: the first year's ids carry no year.
CREATE OR REPLACE FUNCTION gateway_desk.core_id(p_kind text, p_school text, p_fy text, p_slot text) RETURNS varchar
  LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT p_kind || '-' || p_school || CASE WHEN p_fy = '2026' THEN '' ELSE '-' || p_fy END || CASE WHEN p_slot = '' THEN '' ELSE '-' || p_slot END;
$fn$;

-- Open work carried to a school's new holder, still as it was read.
CREATE OR REPLACE FUNCTION gateway_desk.move_work(p_school varchar, p_owners varchar[], p_statuses varchar[], p_staff varchar, p_now timestamptz)
  RETURNS SETOF varchar
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.activity SET responsible_staff_id = p_staff, updated_at = p_now
   WHERE school_id = p_school AND deleted_at IS NULL AND status = ANY (p_statuses)
     AND (cardinality(p_owners) = 0 OR responsible_staff_id = ANY (p_owners)) RETURNING id;
$fn$;

RESET ROLE;

-- ── Clusters (apps.clusters.services, catchment and scores) ────────────────

GRANT SELECT, UPDATE (name, cluster_type, cluster_leader_name, cluster_leader_phone, responsible_staff_id, district_id, region_id,
  sub_county_id, sub_county_name, status, deleted_at, updated_at) ON cluster TO edify_action_desk_owner;
GRANT SELECT, INSERT, DELETE ON cluster_sub_county TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON cluster_service_district TO edify_action_desk_owner;
GRANT SELECT, UPDATE ON training_ceiling TO edify_action_desk_owner;

SET ROLE edify_action_desk_owner;

-- ensure_primary_catchment: the cluster's PRIMARY row is its own district.
CREATE OR REPLACE FUNCTION gateway_desk.primary_catchment(p_cluster varchar, p_id varchar, p_by varchar, p_today date, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  c record;
  r record;
BEGIN
  SELECT id, district_id INTO c FROM public.cluster WHERE id = p_cluster AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND OR c.district_id IS NULL THEN
    RETURN;
  END IF;
  SELECT x.id, x.district_id, x.effective_from INTO r FROM public.cluster_service_district x
   WHERE x.cluster_id = c.id AND x.active AND x.relationship_type = 'primary' LIMIT 1 FOR UPDATE;
  IF FOUND AND r.district_id = c.district_id THEN
    RETURN;
  END IF;
  IF FOUND THEN
    UPDATE public.cluster_service_district SET active = false, effective_to = GREATEST(p_today, r.effective_from), ended_by = p_by,
      ended_reason = 'The cluster moved to another district.', updated_at = p_now WHERE id = r.id;
  END IF;
  UPDATE public.cluster_service_district SET active = false, effective_to = p_today, ended_by = p_by,
    ended_reason = 'Became the cluster''s primary district.', updated_at = p_now
   WHERE cluster_id = c.id AND district_id = c.district_id AND active;
  INSERT INTO public.cluster_service_district (id, created_at, updated_at, relationship_type, reason, effective_from, effective_to, active,
    created_by, approved_by, approved_at, ended_by, ended_reason, cluster_id, district_id)
  VALUES (p_id, p_now, p_now, 'primary', 'The cluster''s own district.', p_today, NULL, true, p_by, p_by, p_now, '', '', c.id, c.district_id);
END
$fn$;

-- update_cluster: the profile, then what it covers (the first is primary).
CREATE OR REPLACE FUNCTION gateway_desk.save_cluster(p_cluster varchar, p_fields jsonb, p_subs varchar[], p_rows varchar[], p_primary varchar,
  p_today date, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.cluster SET name = p_fields->>'name', cluster_type = p_fields->>'type', cluster_leader_name = p_fields->>'leader',
    cluster_leader_phone = p_fields->>'phone', responsible_staff_id = p_fields->>'owner', district_id = p_fields->>'district',
    region_id = p_fields->>'region', sub_county_id = p_subs[1],
    sub_county_name = (SELECT s.name FROM public.sub_county s WHERE s.id = p_subs[1]), updated_at = p_now
   WHERE id = p_cluster AND deleted_at IS NULL;
  DELETE FROM public.cluster_sub_county WHERE cluster_id = p_cluster;
  INSERT INTO public.cluster_sub_county (id, created_at, updated_at, cluster_id, sub_county_id)
  SELECT x.row_id, p_now, p_now, p_cluster, x.sub_id FROM unnest(p_subs, p_rows) AS x (sub_id, row_id);
  PERFORM gateway_desk.primary_catchment(p_cluster, p_primary, 'system', p_today, p_now);
END
$fn$;

-- delete_cluster, once its schools have left it.
CREATE OR REPLACE FUNCTION gateway_desk.retire_cluster(p_cluster varchar, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.school SET cluster_id = NULL, cluster_status = 'unclustered' WHERE cluster_id = p_cluster AND deleted_at IS NULL;
  UPDATE public.cluster SET status = 'inactive', deleted_at = p_now, updated_at = p_now WHERE id = p_cluster AND deleted_at IS NULL;
$fn$;

-- approve_neighbouring_district and end_catchment.
CREATE OR REPLACE FUNCTION gateway_desk.serve_district(p_cluster varchar, p_district varchar, p_reason text, p_from date, p_to date,
  p_ids varchar[], p_by varchar, p_today date, p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  PERFORM 1 FROM public.cluster WHERE id = p_cluster FOR UPDATE;
  IF EXISTS (SELECT 1 FROM public.cluster_service_district x WHERE x.cluster_id = p_cluster AND x.district_id = p_district AND x.active) THEN
    RETURN false;
  END IF;
  PERFORM gateway_desk.primary_catchment(p_cluster, p_ids[1], p_by, p_today, p_now);
  INSERT INTO public.cluster_service_district (id, created_at, updated_at, relationship_type, reason, effective_from, effective_to, active,
    created_by, approved_by, approved_at, ended_by, ended_reason, cluster_id, district_id)
  VALUES (p_ids[2], p_now, p_now, 'neighbouring', p_reason, p_from, p_to, true, p_by, p_by, p_now, '', '', p_cluster, p_district);
  RETURN true;
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_desk.end_district(p_row varchar, p_reason text, p_by varchar, p_today date, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.cluster_service_district SET active = false, effective_to = GREATEST(p_today, effective_from), ended_by = p_by,
    ended_reason = p_reason, updated_at = p_now WHERE id = p_row AND active;
$fn$;

-- The training ceiling an officer's save is counted under, held to its end.
CREATE OR REPLACE FUNCTION gateway_desk.hold_ceiling(p_staff varchar, p_training varchar, p_fy varchar) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  PERFORM 1 FROM public.training_ceiling WHERE staff_id = p_staff AND training_id = p_training AND fy = p_fy FOR UPDATE;
END
$fn$;

RESET ROLE;

-- ── Special Projects (projects.services, projects.capacity) ────────────────

GRANT SELECT, INSERT ON project, activity_project_mapping, project_partner_assignment TO edify_action_desk_owner;
GRANT SELECT (id, name) ON partner TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE (max_schools, set_by, set_by_role, updated_at) ON project_staff_capacity TO edify_action_desk_owner;
GRANT SELECT ON project_school_assignment, activity_catalogue_item TO edify_action_desk_owner;
GRANT SELECT, DELETE, UPDATE (updated_at) ON partner_assignment, project_school_assignment TO edify_action_desk_owner;
GRANT SELECT, DELETE ON partner_assignment_allowed_catalogue_items TO edify_action_desk_owner;

SET ROLE edify_action_desk_owner;

-- A proposed project with its approved activities and its partners.
CREATE OR REPLACE FUNCTION gateway_desk.create_project(
  p_id varchar, p_name varchar, p_code varchar, p_category varchar, p_targets jsonb, p_start varchar, p_end varchar, p_manager varchar,
  p_ceiling bigint, p_focus varchar, p_item_rows varchar[], p_items varchar[], p_partner_rows varchar[], p_partners varchar[],
  p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  INSERT INTO public.project (id, created_at, updated_at, code, name, category, manager_staff_id, environment, source,
    measurement_start_fy, measurement_end_fy, target_interventions, budget_ceiling_ugx, status, school_focus)
  VALUES (p_id, p_now, p_now, p_code, p_name, p_category, p_manager, 'production', 'manual_upload', p_start, p_end, p_targets, p_ceiling,
    'proposed', p_focus);
  INSERT INTO public.activity_project_mapping (id, created_at, updated_at, project_id, catalogue_item_id, required_or_optional,
    eligible_school_levels, eligible_school_types, staff_delivery_allowed, partner_delivery_allowed, active)
  SELECT n.id, p_now, p_now, p_id, i.id, 'optional', '{}', '{}', i.staff_delivery_allowed, i.partner_delivery_allowed, true
    FROM unnest(p_item_rows, p_items) AS n(id, item) JOIN public.activity_catalogue_item i ON i.id = n.item;
  INSERT INTO public.project_partner_assignment (id, created_at, updated_at, project_id, partner_id)
  SELECT n.id, p_now, p_now, p_id, n.partner FROM unnest(p_partner_rows, p_partners) AS n(id, partner);
END
$fn$;

-- A staff member's allocation held for a change: how many places are used,
-- and its maximum (null when there is none).
CREATE OR REPLACE FUNCTION gateway_desk.hold_capacity(p_project varchar, p_staff varchar, OUT held integer, OUT previous integer)
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  SELECT c.max_schools INTO previous FROM public.project_staff_capacity c WHERE c.project_id = p_project AND c.staff_id = p_staff FOR UPDATE;
  SELECT count(*) INTO held FROM public.project_school_assignment a WHERE a.project_id = p_project AND a.assigned_staff_id = p_staff;
END
$fn$;

-- public is on the path because the table's own floor trigger names its
-- tables without a schema.
CREATE OR REPLACE FUNCTION gateway_desk.set_capacity(
  p_id varchar, p_project varchar, p_staff varchar, p_most integer, p_by varchar, p_role varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $fn$
BEGIN
  UPDATE public.project_staff_capacity SET max_schools = p_most, set_by = p_by, set_by_role = p_role, updated_at = p_now
   WHERE project_id = p_project AND staff_id = p_staff;
  IF NOT FOUND THEN
    INSERT INTO public.project_staff_capacity (id, created_at, updated_at, project_id, staff_id, max_schools, set_by, set_by_role)
    VALUES (p_id, p_now, p_now, p_project, p_staff, p_most, p_by, p_role);
  END IF;
END
$fn$;

-- Undoing a planning change (apps.planning.undo): the row locked while it is
-- checked, a hand-over's Core package slot given back, and the row taken
-- out. Who may, and whether anything is built on it, is the gateway's.
CREATE OR REPLACE FUNCTION gateway_desk.hold_change(p_kind varchar, p_id varchar) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  IF p_kind = 'partner' THEN
    PERFORM 1 FROM public.partner_assignment WHERE id = p_id FOR UPDATE;
  ELSIF p_kind = 'project' THEN
    PERFORM 1 FROM public.project_school_assignment WHERE id = p_id FOR UPDATE;
  ELSE
    PERFORM 1 FROM public.school s JOIN public.school_cluster_membership m ON m.school_id = s.id WHERE m.id = p_id FOR UPDATE OF s;
  END IF;
END
$fn$;

-- With p_replacement the slot passes to that hand-over's partner instead.
DROP FUNCTION IF EXISTS gateway_desk.release_held_slot(varchar, varchar, integer, timestamptz);
CREATE OR REPLACE FUNCTION gateway_desk.release_held_slot(p_assignment varchar, p_kind varchar, p_sequence integer, p_now timestamptz,
  p_replacement varchar DEFAULT NULL) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.core_activity_slot SET status = CASE WHEN n.id IS NULL THEN 'Planned' ELSE status END,
    owner = CASE WHEN n.id IS NULL THEN 'unassigned' ELSE owner END, assigned_partner_id = n.partner_id, assigned_partner_name = n.name,
    assigned_staff_id = CASE WHEN n.id IS NOT NULL THEN assigned_staff_id END, scheduled_for = CASE WHEN n.id IS NOT NULL THEN scheduled_for END,
    scheduled_month = CASE WHEN n.id IS NOT NULL THEN scheduled_month END, scheduled_week = CASE WHEN n.id IS NOT NULL THEN scheduled_week END,
    updated_at = p_now
   FROM (SELECT 1) one LEFT JOIN (SELECT r.id, r.partner_id, o.name FROM public.partner_assignment r JOIN public.partner o ON o.id = r.partner_id
     WHERE r.id = p_replacement) n ON true
   WHERE core_activity_slot.id = (SELECT x.id FROM public.partner_assignment a JOIN public.school s ON s.id = a.school_id
      JOIN public.core_activity_slot x ON x.school_id = s.school_id AND x.activity_type = p_kind AND x.sequence_number = p_sequence
       AND x.assigned_partner_id = a.partner_id JOIN public.core_plan p ON p.id = x.core_plan_id
     WHERE a.id = p_assignment AND a.scheduled_activity_id IS NULL ORDER BY p.fy DESC, x.id LIMIT 1)
     AND core_activity_slot.activity_id IS NULL AND lower(btrim(COALESCE(core_activity_slot.status, ''))) = 'assigned';
$fn$;

CREATE OR REPLACE FUNCTION gateway_desk.drop_change(p_kind varchar, p_id varchar) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  IF p_kind = 'partner' THEN
    DELETE FROM public.partner_assignment_allowed_catalogue_items WHERE partnerassignment_id = p_id;
    DELETE FROM public.partner_assignment WHERE id = p_id AND scheduled_activity_id IS NULL AND status IN ('assigned', 'pending_scheduling');
  ELSIF p_kind = 'project' THEN
    DELETE FROM public.project_school_assignment WHERE id = p_id;
  END IF;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'The change could not be undone.';
  END IF;
END
$fn$;

RESET ROLE;

GRANT SELECT, INSERT ON cluster_score_setting TO edify_activities_rw;
GRANT SELECT (id, review_on) ON partner_hold TO edify_activities_rw;

-- ── Professional Development (apps.professional_development) ───────────────

GRANT SELECT, INSERT, UPDATE ON pd_request, pd_fund_request, pd_allocation, pd_role_allocation, hr_cpd_assignment, hr_skill, hr_employee_skill
  TO edify_activities_rw;
GRANT SELECT, INSERT ON pd_evidence, pd_certificate, pd_disbursement, calendar_block TO edify_activities_rw;
GRANT SELECT ON pd_evidence, pd_certificate, pd_fund_request, pd_disbursement, pd_role_allocation TO edify_gateway_ro;

-- ── Training ceilings, fiscal years, measurement rules and priorities ──────

GRANT SELECT, INSERT, UPDATE, DELETE ON training_ceiling, training_country_ceiling TO edify_activities_rw;
GRANT SELECT, INSERT, UPDATE, DELETE ON country_report_target TO edify_activities_rw;
GRANT SELECT, INSERT, UPDATE ON fiscal_year_planning_policy, activity_intervention_mapping, hr_strategic_priority_cycle, hr_milestone_metric_definition,
  hr_priority_import_batch, hr_priority_import_row, hr_milestone_allocation_amendment TO edify_activities_rw;
GRANT SELECT, INSERT, UPDATE, DELETE ON hr_strategic_priority, hr_priority_milestone, hr_milestone_activity_rule, hr_milestone_allocation,
  hr_milestone_period_target TO edify_activities_rw;
GRANT SELECT, DELETE ON hr_strategic_priority_role_rule, hr_milestone_target_component TO edify_activities_rw;
GRANT SELECT ON hr_milestone_progress_credit TO edify_activities_rw;
GRANT SELECT (linked_milestone_id, linked_priority_id), UPDATE (linked_milestone_id, linked_priority_id) ON hr_extra_assignment TO edify_activities_rw;
GRANT SELECT, INSERT, UPDATE ON cce_team_guidance, target_catchup_plan TO edify_activities_rw;
GRANT SELECT, INSERT, UPDATE, DELETE ON cce_team_guidance_receipt TO edify_activities_rw;
GRANT SELECT ON cce_team_guidance, cce_team_guidance_receipt, target_catchup_plan, hr_priority_import_batch, hr_priority_import_row,
  hr_milestone_allocation_amendment TO edify_gateway_ro;
GRANT SELECT ON target_area TO edify_activities_rw;

-- ── Impact Assessment's decisions and partner work (internal/iadesk) ───────

GRANT SELECT, UPDATE (status, ia_verification_status, ia_confirmed_at, ia_confirmed_by, payment_status, pl_review_note, salesforce_activity_id,
  salesforce_activity_type, ssa_collection_expected, ssa_not_collected_reason, updated_at) ON activity TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE, DELETE ON activity_salesforce_reference TO edify_action_desk_owner;
GRANT SELECT, UPDATE (status, ia_actor_id, ia_action_at) ON activity_completion_verification TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE ON school_enrollment_history TO edify_action_desk_owner;
GRANT SELECT, INSERT ON school_change_log TO edify_action_desk_owner;

SET ROLE edify_action_desk_owner;

-- The row a verification decision is made on, held; false once it no longer
-- waits for one (_lock_awaiting_ia_verification).
CREATE OR REPLACE FUNCTION gateway_desk.hold_awaiting(p_activity varchar) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  waits boolean;
BEGIN
  SELECT a.status = 'awaiting_ia_verification' INTO waits FROM public.activity a WHERE a.id = p_activity AND a.deleted_at IS NULL FOR UPDATE;
  RETURN COALESCE(waits, false);
END
$fn$;

-- reserve_salesforce_id: '' once the ID is this work's, 'held:<activity>'
-- when live work has it, 'released:<activity>' when called-off work gave it up.
CREATE OR REPLACE FUNCTION gateway_desk.reserve_salesforce(
  p_activity varchar, p_id varchar, p_raw varchar, p_normalized varchar, p_kind varchar, p_source varchar, p_by varchar, p_now timestamptz)
  RETURNS text LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  holder record;
  released text := '';
  prefix varchar := CASE WHEN p_kind = 'training' THEN 'TS-' ELSE 'SVE-' END;
BEGIN
  PERFORM 1 FROM public.activity WHERE id = p_activity FOR UPDATE;
  SELECT r.id AS reference, h.id, h.status, h.deleted_at INTO holder
    FROM public.activity_salesforce_reference r JOIN public.activity h ON h.id = r.activity_id
   WHERE r.normalized_value = p_normalized AND r.activity_id <> p_activity;
  IF FOUND THEN
    IF holder.deleted_at IS NULL AND holder.status NOT IN ('cancelled', 'deferred') THEN
      RETURN 'held:' || holder.id;
    END IF;
    DELETE FROM public.activity_salesforce_reference WHERE id = holder.reference;
    UPDATE public.activity SET salesforce_activity_id = NULL, salesforce_activity_type = NULL, updated_at = p_now WHERE id = holder.id;
    released := 'released:' || holder.id;
  END IF;
  INSERT INTO public.activity_salesforce_reference (id, created_at, updated_at, raw_value, normalized_value, activity_type, expected_prefix,
    entry_source, entered_by, entered_at, activity_id)
  SELECT p_id, p_now, p_now, p_raw, p_normalized, a.activity_type, prefix, p_source, p_by, p_now, a.id FROM public.activity a WHERE a.id = p_activity
  ON CONFLICT (activity_id) DO UPDATE SET raw_value = EXCLUDED.raw_value, normalized_value = EXCLUDED.normalized_value,
    activity_type = EXCLUDED.activity_type, expected_prefix = EXCLUDED.expected_prefix, entry_source = EXCLUDED.entry_source,
    entered_by = EXCLUDED.entered_by, entered_at = EXCLUDED.entered_at, updated_at = p_now;
  UPDATE public.activity SET salesforce_activity_id = p_normalized, salesforce_activity_type = p_kind, updated_at = p_now WHERE id = p_activity;
  RETURN released;
END
$fn$;

-- Verified work. p_workspace is the staff queue's own Verify
-- (certify_activity); otherwise ia_confirm, which also settles the
-- completion's own record and the work's package slot.
CREATE OR REPLACE FUNCTION gateway_desk.verify_work(p_activity varchar, p_note text, p_workspace boolean, p_slot varchar, p_by varchar, p_now timestamptz)
  RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.activity SET status = 'ia_verified', ia_verification_status = 'confirmed', ia_confirmed_at = p_now, ia_confirmed_by = p_by,
    payment_status = CASE WHEN delivery_type <> 'partner' THEN 'pending_ia' WHEN payment_status = 'disbursed' THEN payment_status ELSE 'ia_confirmed' END,
    pl_review_note = CASE WHEN p_note = '' THEN pl_review_note ELSE p_note END, updated_at = p_now
  WHERE id = p_activity AND status = 'awaiting_ia_verification';
  IF p_workspace THEN
    RETURN;
  END IF;
  UPDATE public.activity_completion_verification SET status = 'confirmed', ia_actor_id = p_by, ia_action_at = p_now WHERE activity_id = p_activity;
  UPDATE public.core_activity_slot SET status = 'Completed', updated_at = p_now WHERE activity_id = p_activity;
  IF NOT FOUND AND p_slot <> '' THEN
    UPDATE public.core_activity_slot SET status = 'Completed', activity_id = COALESCE(NULLIF(activity_id, ''), p_activity), updated_at = p_now WHERE id = p_slot;
  END IF;
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_desk.send_work_back(p_activity varchar, p_status varchar, p_note varchar, p_workspace boolean, p_now timestamptz)
  RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  IF p_status NOT IN ('returned_by_ia', 'returned') THEN
    RAISE EXCEPTION 'not a return';
  END IF;
  UPDATE public.activity SET status = p_status, ia_verification_status = 'returned', pl_review_note = p_note, updated_at = p_now
  WHERE id = p_activity AND status = 'awaiting_ia_verification';
  IF NOT p_workspace THEN
    UPDATE public.activity_completion_verification SET status = 'returned' WHERE activity_id = p_activity;
  END IF;
END
$fn$;

-- A partner's SSA visit carries scores after all, and the school its
-- counted learners (complete_partner_ssa_support).
CREATE OR REPLACE FUNCTION gateway_desk.count_learners(
  p_activity varchar, p_school varchar, p_learners integer, p_day date, p_fy varchar, p_history varchar, p_change varchar, p_by varchar, p_now timestamptz)
  RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  before integer;
BEGIN
  SELECT enrollment INTO before FROM public.school WHERE id = p_school FOR UPDATE;
  UPDATE public.school SET enrollment = p_learners, last_enrollment_date = p_day, updated_at = p_now WHERE id = p_school;
  INSERT INTO public.school_enrollment_history (id, created_at, updated_at, fy, enrollment, recorded_at, school_id)
  VALUES (p_history, p_now, p_now, p_fy, p_learners, p_now, p_school)
  ON CONFLICT (school_id, fy) DO UPDATE SET enrollment = EXCLUDED.enrollment, recorded_at = EXCLUDED.recorded_at, updated_at = p_now;
  IF before IS DISTINCT FROM p_learners THEN
    INSERT INTO public.school_change_log (id, created_at, updated_at, field_name, old_value, new_value, changed_by, changed_at, school_id)
    VALUES (p_change, p_now, p_now, 'enrollment', before::text, p_learners::text, p_by, p_now, p_school);
  END IF;
  UPDATE public.activity SET ssa_collection_expected = true, ssa_not_collected_reason = NULL, updated_at = p_now
  WHERE id = p_activity AND (NOT ssa_collection_expected OR COALESCE(ssa_not_collected_reason, '') <> '');
END
$fn$;

RESET ROLE;

GRANT SELECT, INSERT, UPDATE ON ia_verification, ia_verification_checklist, ia_duplicate_activity, ia_verification_sample TO edify_activities_rw;
GRANT SELECT, INSERT ON ia_verification_decision, ia_verification_comment TO edify_activities_rw;
GRANT SELECT, INSERT, DELETE ON ia_returned_reason TO edify_activities_rw;
GRANT SELECT, INSERT, UPDATE ON ia_verification_history TO edify_activities_rw;
GRANT SELECT ON ia_verification, ia_verification_history, ia_verification_sample, ia_duplicate_activity TO edify_gateway_ro;

-- ── Moving, calling off and editing any staff plan (activities.services) ──

-- give_back_slots with close_gaps: the slots a called-off plan held go back
-- to their package, and the work still live takes the first slots, in the
-- order it held them; with a school's code, the slot that school alone gives
-- back. A hand-over that names its slot is renumbered with it.
GRANT UPDATE (visit_number, training_number) ON partner_assignment TO edify_action_desk_owner, edify_activities_rw;
GRANT UPDATE (schools_invited) ON activity TO edify_action_desk_owner;
GRANT SELECT, INSERT, UPDATE, DELETE ON cluster_activity_attendance TO edify_action_desk_owner;
GRANT USAGE ON SEQUENCE cluster_activity_attendance_id_seq TO edify_action_desk_owner;
-- A move shifts the plan's last day with its first. It unmarks a start through
-- the function below: the start's moment is a protected column (dbguard).
GRANT UPDATE (end_date) ON activity TO edify_activities_rw;
REVOKE UPDATE (execution_started_at) ON activity FROM edify_activities_rw;
GRANT UPDATE (execution_started_at) ON activity TO edify_action_desk_owner;
SET ROLE edify_action_desk_owner;
CREATE OR REPLACE FUNCTION gateway_desk.unmark_start(p_activity varchar) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.activity SET execution_started_at = NULL WHERE id = p_activity AND status IN ('rescheduled', 'partner_scheduled') AND deleted_at IS NULL;
$fn$;
CREATE OR REPLACE FUNCTION gateway_desk.give_back_slots(p_activity varchar, p_school varchar, p_now timestamptz) RETURNS SETOF varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_open text[] := ARRAY['', 'planned', 'not_planned', 'pending'];
  v_gone text[] := ARRAY['cancelled', 'rejected', 'deferred', 'not_planned'];
  g record;
  c public.core_activity_slot%ROWTYPE;
  v_work public.core_activity_slot[];
  v_slots public.core_activity_slot[];
  w public.core_activity_slot%ROWTYPE;
BEGIN
  IF p_school = '' AND NOT EXISTS (SELECT 1 FROM public.activity a WHERE a.id = p_activity AND a.status = ANY (v_gone)) THEN
    RETURN;
  END IF;
  FOR g IN SELECT DISTINCT x.core_plan_id AS plan, x.activity_type AS kind, x.school_id AS code
             FROM public.core_activity_slot x WHERE x.activity_id = p_activity AND (p_school = '' OR x.school_id = p_school) LOOP
    v_work := '{}';
    v_slots := '{}';
    FOR c IN SELECT * FROM public.core_activity_slot x WHERE x.core_plan_id = g.plan AND x.activity_type = g.kind
              ORDER BY x.sequence_number FOR UPDATE LOOP
      v_slots := v_slots || c;
      IF c.activity_id IS DISTINCT FROM p_activity AND NOT (lower(btrim(COALESCE(c.status, ''))) = ANY (v_open || v_gone)) THEN
        v_work := v_work || c;
      END IF;
    END LOOP;
    FOR i IN 1 .. COALESCE(array_length(v_slots, 1), 0) LOOP
      c := v_slots[i];
      IF i <= COALESCE(array_length(v_work, 1), 0) THEN
        w := v_work[i];
        CONTINUE WHEN w.id = c.id;
        UPDATE public.core_activity_slot x SET status = w.status, owner = w.owner, assigned_staff_id = w.assigned_staff_id,
          assigned_staff_name = w.assigned_staff_name, assigned_partner_id = w.assigned_partner_id,
          assigned_partner_name = w.assigned_partner_name, scheduled_month = w.scheduled_month, scheduled_week = w.scheduled_week,
          scheduled_for = w.scheduled_for, salesforce_id = w.salesforce_id, activity_id = w.activity_id, evidence_uri = w.evidence_uri,
          evidence_notes = w.evidence_notes, pl_verification_status = w.pl_verification_status,
          ia_verification_status = w.ia_verification_status, accountant_status = w.accountant_status, netsuite_status = w.netsuite_status, teachers = w.teachers, leaders = w.leaders,
          participants = w.participants, returned_reason = w.returned_reason, completed_at = w.completed_at, updated_at = p_now
         WHERE x.id = c.id;
        UPDATE public.partner_assignment p SET visit_number = CASE WHEN g.kind = 'visit' THEN c.sequence_number::text ELSE p.visit_number END,
          training_number = CASE WHEN g.kind = 'training' THEN c.sequence_number::text ELSE p.training_number END, updated_at = p_now
         WHERE p.school_id = (SELECT s.id FROM public.school s WHERE s.school_id = g.code)
           AND NOT (p.status IN ('returned_to_staff', 'returned', 'cancelled'))
           AND CASE WHEN g.kind = 'visit' THEN p.visit_number ELSE p.training_number END = w.sequence_number::text;
      ELSIF c.activity_id IS NOT NULL OR NOT (lower(btrim(COALESCE(c.status, ''))) = ANY (v_open)) THEN
        UPDATE public.core_activity_slot x SET status = 'Planned', owner = 'unassigned', assigned_staff_id = NULL, assigned_staff_name = NULL,
          assigned_partner_id = NULL, assigned_partner_name = NULL, scheduled_month = NULL, scheduled_week = NULL, scheduled_for = NULL,
          salesforce_id = NULL, activity_id = NULL, evidence_uri = NULL, evidence_notes = NULL, pl_verification_status = NULL,
          ia_verification_status = NULL, accountant_status = NULL, netsuite_status = NULL, teachers = NULL, leaders = NULL, participants = NULL,
          returned_reason = NULL, completed_at = NULL, updated_at = p_now
         WHERE x.id = c.id;
      END IF;
    END LOOP;
    RETURN NEXT g.plan;
  END LOOP;
END
$fn$;

-- set_invited_schools' rows and head count: the member schools a session now
-- invites. A row that records attendance, and a guest's, stay. Answers
-- whether the head count moved, so the session is priced again.
CREATE OR REPLACE FUNCTION gateway_desk.set_invited(p_activity varchar, p_schools varchar[], p_by varchar, p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  a public.activity%ROWTYPE;
  v_per integer;
  v_total integer;
  v_invited integer := COALESCE(array_length(p_schools, 1), 0);
BEGIN
  SELECT * INTO a FROM public.activity x WHERE x.id = p_activity FOR UPDATE;
  INSERT INTO public.cluster_activity_attendance (created_at, updated_at, invited, attended, is_guest, teachers, leaders, other,
    recorded_by, activity_id, school_id)
  SELECT p_now, p_now, true, false, false, a.teachers_per_school, a.leaders_per_school, a.other_per_school, p_by, a.id, i
    FROM unnest(p_schools) i WHERE NOT EXISTS (SELECT 1 FROM public.cluster_activity_attendance c WHERE c.activity_id = a.id AND c.school_id = i);
  UPDATE public.cluster_activity_attendance c SET invited = true, updated_at = p_now
   WHERE c.activity_id = a.id AND c.school_id = ANY (p_schools) AND NOT c.invited;
  DELETE FROM public.cluster_activity_attendance c
   WHERE c.activity_id = a.id AND c.invited AND NOT c.attended AND NOT c.is_guest AND NOT (c.school_id = ANY (p_schools));
  v_per := COALESCE(a.teachers_per_school, 0) + COALESCE(a.leaders_per_school, 0) + COALESCE(a.other_per_school, 0);
  IF v_per > 0 THEN
    SELECT v_per * count(*) INTO v_total FROM public.cluster_activity_attendance c WHERE c.activity_id = a.id AND c.invited AND NOT c.is_guest;
  ELSE
    v_total := COALESCE(NULLIF(COALESCE(a.participants_per_school, 0) * v_invited, 0), a.expected_participants);
  END IF;
  UPDATE public.activity x SET expected_participants = v_total, schools_invited = v_invited, updated_at = p_now
   WHERE x.id = a.id AND (x.expected_participants IS DISTINCT FROM v_total OR x.schools_invited IS DISTINCT FROM v_invited);
  RETURN a.expected_participants IS DISTINCT FROM v_total;
END
$fn$;

-- The schools a person's actions name only in their audit rows' payload (a
-- hand-over, a withdrawal). The payload itself stays unreadable to the
-- gateway: this returns the school id alone.
CREATE OR REPLACE FUNCTION gateway_desk.schools_acted_on(p_actors varchar[], p_from timestamptz, p_to timestamptz, p_actions varchar[], p_named varchar[])
RETURNS TABLE (actor varchar, school text)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT DISTINCT a.actor_id, COALESCE(a.payload ->> 'school_id', a.payload ->> 'schoolId')
    FROM public.audit_log a
   WHERE a.actor_id = ANY (p_actors) AND a.created_at >= p_from AND a.created_at < p_to
     AND a.action = ANY (p_actions) AND a.success AND (a.subject_kind IS NULL OR NOT a.subject_kind = ANY (p_named))
     AND COALESCE(a.payload ->> 'school_id', a.payload ->> 'schoolId') <> ''
$fn$;

-- _resolve_lead_notifications: a follow-up the Country Director closes or
-- cancels stops asking its Programme Lead.
CREATE OR REPLACE FUNCTION gateway_desk.settle_followup_notices(p_followup varchar, p_now timestamptz) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.notification n SET resolved_at = p_now, action_required = false
    FROM public.planning_oversight_follow_up f
   WHERE f.id = p_followup AND n.recipient_id = f.program_lead_user_id AND n.context_type = 'PlanningOversightFollowUp'
     AND n.context_id = f.id AND n.resolved_at IS NULL
$fn$;
RESET ROLE;

-- ── The functions are the gateway's to call, and nobody else's ─────────────

REVOKE ALL ON ALL FUNCTIONS IN SCHEMA gateway_desk FROM PUBLIC;
GRANT USAGE ON SCHEMA gateway_desk TO edify_activities_rw;
GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA gateway_desk TO edify_activities_rw;

GRANT USAGE ON SCHEMA gateway_desk TO edify_gateway_ro;
GRANT EXECUTE ON FUNCTION gateway_desk.schools_acted_on(varchar[], timestamptz, timestamptz, varchar[], varchar[]) TO edify_gateway_ro;

-- A partner's My Plan: the clusters it facilitates, and where the invoices of
-- its work and its facilitation fees stand.
GRANT SELECT (facilitator_assigned_at, facilitator_assigned_by) ON cluster TO edify_gateway_ro;
GRANT SELECT (id, partner_id, invoice_type, period_kind, period_start, period_end, status, pl_note, created_at, payable_amount)
  ON partner_invoice TO edify_gateway_ro;
GRANT SELECT (id, instalment) ON partner_invoice_item TO edify_gateway_ro;

-- What a Programme Lead and the Country Director answer a planning follow-up
-- with, and a school's owner deciding one recorded SSA recommendation
-- (internal/leaddesk).
GRANT SELECT ON planning_oversight_follow_up TO edify_activities_rw, edify_gateway_ro;
GRANT UPDATE (acknowledged_at, action_linked_at, linked_team_action_ids, linked_note, returned_at, resolved_at, resolution_note, closed_by_id)
  ON planning_oversight_follow_up TO edify_activities_rw;
GRANT UPDATE (owner_id, decided_by_id) ON ssa_recommendation TO edify_activities_rw;
GRANT SELECT (owner_id, decision_reason) ON ssa_recommendation TO edify_activities_rw;

-- One debrief's page (internal/debriefs/detail.go), read only inside the
-- reader's own scope, and what its readers do with it (internal/debriefdesk):
-- review, clarification, recommendation, leadership actions, peer solutions
-- and recurring-issue insights.
GRANT SELECT (engagement_level, what_happened, what_observed, what_improved, what_remains_weak, next_action, recommended_next_activity_type,
              recommendation_status, recommended_intervention, follow_up_owner_id, follow_up_date, review_note, reviewed_by_user_id, reviewed_at)
  ON daily_debrief TO edify_gateway_ro;
GRANT SELECT (id, severity, description, created_at) ON daily_debrief_challenge TO edify_gateway_ro;
GRANT SELECT (id, party, commitment_text, created_at) ON daily_debrief_commitment TO edify_gateway_ro;
GRANT SELECT (id, debrief_id, support_type, requested_from_role, note, status, created_at) ON daily_debrief_support_request TO edify_gateway_ro;
GRANT SELECT (assigned_by_user_id, priority, created_at, resolution) ON daily_debrief_action TO edify_gateway_ro;
GRANT SELECT (id, status, pl_classification) ON daily_debrief_peer_solution TO edify_gateway_ro;
GRANT SELECT (id) ON daily_debrief_insight TO edify_gateway_ro;
GRANT UPDATE (review_note, reviewed_by_user_id, reviewed_at, next_action, recommendation_status, recommendation_accepted_activity_id,
              recommendation_reviewed_by_user_id, recommendation_reviewed_at)
  ON daily_debrief TO edify_activities_rw;
GRANT SELECT (recommendation_accepted_activity_id) ON daily_debrief TO edify_activities_rw;
GRANT UPDATE (status, resolved_at) ON daily_debrief_commitment TO edify_activities_rw;
GRANT UPDATE (status, resolved_at, resolved_by_user_id) ON daily_debrief_support_request TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, debrief_id, issue, action, owner_user_id, assigned_by_user_id, priority, due_date, status),
      UPDATE (status, updated_at, resolution, resolved_by_user_id, resolved_at), SELECT (resolved_by_user_id, resolved_at)
  ON daily_debrief_action TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, debrief_id, author_user_id, suggestion, related_experience, status, endorsed_by_user_ids),
      UPDATE (endorsed_by_user_ids, status, pl_classification, pl_classified_by_user_id, pl_classified_at)
  ON daily_debrief_peer_solution TO edify_activities_rw;
GRANT UPDATE (status) ON daily_debrief_insight TO edify_activities_rw;

-- Quality Flags and the Data Quality Center (internal/qualitydesk): a flag
-- raised, acknowledged or resolved; an issue taken or resolved.
GRANT SELECT, INSERT, UPDATE (status, updated_at, resolution_note, resolved_at) ON cd_flag TO edify_activities_rw;
GRANT SELECT (id, issue_type, suggested_fix, status), UPDATE (assigned_to, status, resolved_at, updated_at) ON data_quality_issue TO edify_activities_rw;
GRANT SELECT (id) ON data_quality_issue TO edify_gateway_ro;

-- The performance cycle and its conversations (internal/hrdesk): the cycle
-- opened, agreements drafted from the published priorities, windows opened
-- (which freezes the figures) and closed, each person's columns, sign-off,
-- calibration, and the agreed numbers written to My Targets.
GRANT SELECT, INSERT (id, created_at, updated_at, fy, active_window, status, opened_by_id, reopening_reason),
      UPDATE (active_window, window_opened_at, window_deadline, window_closed_at, reopened_by_id, reopened_at, reopening_reason, updated_at) ON hr_performance_cycle TO edify_activities_rw;
GRANT SELECT, INSERT (id, created_at, updated_at, staff_id, fy, review_type, period, due_date, stage, status, score),
      UPDATE (stage, status, updated_at, rating, acknowledged_at, closed_at, calibration_result, calibration_note, calibrated_by_id, calibrated_at, employee_reflection_at)
  ON hr_performance_review TO edify_activities_rw;
GRANT SELECT, INSERT (id, created_at, updated_at, review_id, sequence, priority_layer, strategic_alignment, outcome_statement, metric_key, weight, target_number,
                      denominator_note, target, source_rule_id, is_mandatory, status),
      UPDATE (employee_reflection, employee_rating, manager_assessment, manager_rating, agreed_action, functional_manager_rating, updated_at)
  ON hr_performance_priority TO edify_activities_rw;
GRANT SELECT, INSERT (id, created_at, updated_at, review_id, kind, value_name),
      UPDATE (agreed_behaviour, employee_reflection, manager_evidence, functional_manager_observation, updated_at) ON hr_value_commitment TO edify_activities_rw;
GRANT SELECT, INSERT (id, created_at, updated_at, review_id, "window", data, taken_at),
      UPDATE (signed_off_at, signed_off_by_id, updated_at) ON hr_performance_snapshot TO edify_activities_rw;
GRANT SELECT, INSERT, DELETE, UPDATE (target, updated_at) ON monthly_personal_target TO edify_activities_rw;
GRANT SELECT ON hr_strategic_priority_role_rule, hr_strategic_priority, hr_priority_milestone, hr_milestone_allocation, hr_milestone_period_target, target_area
  TO edify_activities_rw;
GRANT SELECT (id, created_at, updated_at, stage, period, employee_reflection, employee_reflection_at, rating) ON hr_performance_review TO edify_gateway_ro;
GRANT SELECT (id, review_id, "window", taken_at, signed_off_at, data) ON hr_performance_snapshot TO edify_gateway_ro;
GRANT SELECT (functional_manager_observation) ON hr_value_commitment TO edify_gateway_ro;
GRANT SELECT (target_number) ON hr_performance_priority TO edify_gateway_ro;
GRANT SELECT (status, responsible_user_id, fy) ON advance_request TO edify_gateway_ro;
GRANT SELECT (user_id, status, story_date) ON mscs_story TO edify_gateway_ro;
GRANT SELECT (verified_by_user_id) ON ssa_record TO edify_gateway_ro;

-- Leave, its cover, its rules and the calendar behind it, and the answers to
-- policy comments (internal/hrdesk). A leave is never deleted from Go.
GRANT SELECT, INSERT ON leave, leave_balance, leave_type_policy, public_holiday, temporary_coverage_assignment TO edify_activities_rw;
GRANT UPDATE (status, coverage_status, coverage_notes, covering_staff_id, reviewed_by_user_id, reviewed_at, updated_at) ON leave TO edify_activities_rw;
GRANT UPDATE (used, pending, approved, remaining) ON leave_balance TO edify_activities_rw;
GRANT UPDATE (annual_entitlement, requires_attachment, approver_role, weekends_count, public_holidays_count, updated_at) ON leave_type_policy TO edify_activities_rw;
GRANT UPDATE (status, revoked_at, revoked_by_user_id, updated_at) ON temporary_coverage_assignment TO edify_activities_rw;
GRANT DELETE ON public_holiday, calendar_block TO edify_activities_rw;
GRANT SELECT ON document_comment, document_asset, document_version TO edify_activities_rw;
GRANT UPDATE (response, responded_by, responded_at, status, owner_id, resolved_at, updated_at) ON document_comment TO edify_activities_rw;
GRANT SELECT (id) ON calendar_block, public_holiday, temporary_coverage_assignment TO edify_gateway_ro;
GRANT SELECT (annual_entitlement) ON leave_type_policy TO edify_gateway_ro;
GRANT SELECT (id, author_role, author_country, status, body, response, document_id, version_id, created_at) ON document_comment TO edify_gateway_ro;
GRANT SELECT (id, title) ON document_asset TO edify_gateway_ro;
GRANT SELECT (id, version_number) ON document_version TO edify_gateway_ro;

-- The Admin's own work: work items, incidents, repairs of platform records,
-- the Activity Catalogue and its mapping review (internal/admindesk). A
-- ticket still changes only through gateway_support.transition_ticket.
GRANT SELECT, INSERT ON admin_ops_work_item TO edify_activities_rw;
GRANT UPDATE (status, scheduled_date, owner_id, next_action, verification_note, completed_at, updated_at) ON admin_ops_work_item TO edify_activities_rw;
GRANT SELECT, UPDATE (status, acknowledged_at, resolved_at, owner_id, updated_at) ON admin_system_incident TO edify_activities_rw;
GRANT SELECT ON admin_support_ticket TO edify_activities_rw;
GRANT SELECT (id, title, created_at, status, source_event_type, context_id), UPDATE (status, read_at, updated_at) ON notification TO edify_activities_rw;
GRANT SELECT (description) ON admin_support_ticket TO edify_gateway_ro;
GRANT SELECT (resolved_at) ON admin_system_incident TO edify_gateway_ro;
GRANT SELECT (id, title, created_at, status, source_event_type, context_id) ON notification TO edify_gateway_ro;
GRANT SELECT (activity_name_snapshot, cost_missing, visit_justification) ON activity TO edify_gateway_ro;
GRANT SELECT (description) ON activity_schedule_cost_line TO edify_gateway_ro;
GRANT SELECT, INSERT ON activity_catalogue_item, activity_catalogue_version, activity_catalogue_alias, activity_eligibility_rule TO edify_activities_rw;
GRANT UPDATE (status, display_name, description, training_category, ssa_indicator_label, target_audience, edited_fields, updated_by, updated_at)
  ON activity_catalogue_item TO edify_activities_rw;
GRANT SELECT, UPDATE (status, resolution_note, resolved_by, resolved_at, updated_at) ON activity_catalogue_review_queue TO edify_activities_rw;
GRANT UPDATE (catalogue_item_id, assignment_mode, catalogue_snapshot, expected_activity_type, updated_at) ON partner_assignment TO edify_activities_rw;
GRANT SELECT (description, universal_training, edited_fields, training_category, ssa_indicator_label, target_audience) ON activity_catalogue_item TO edify_gateway_ro;
GRANT SELECT (status) ON activity_catalogue_review_queue TO edify_gateway_ro;
GRANT SELECT ON activity_catalogue_item, activity_catalogue_version TO edify_action_desk_owner;
GRANT UPDATE (catalogue_item_id, catalogue_version, activity_name_snapshot, activity_type_snapshot, delivery_method_snapshot, evidence_profile_snapshot,
    salesforce_record_type_snapshot, salesforce_activity_type, costing_profile_snapshot, recommendation_reason, recommendation_source, override_reason,
    focus_intervention, purpose_intervention, secondary_focus_interventions, source_ssa_id, source_ssa_verification_state, source_score,
    source_classification, updated_at)
  ON activity TO edify_action_desk_owner;

SET ROLE edify_action_desk_owner;

-- apply_catalogue_snapshot over an activity recorded before the catalogue
-- knew it: the item's own words, and the intervention, reason and source the
-- caller worked out.
CREATE OR REPLACE FUNCTION gateway_desk.map_activity(p_activity varchar, p_item varchar, p_facts jsonb, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  i public.activity_catalogue_item%ROWTYPE;
  f public.activity%ROWTYPE;
BEGIN
  SELECT * INTO i FROM public.activity_catalogue_item WHERE id = p_item;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'gateway_desk.map_activity: no such catalogue item';
  END IF;
  SELECT s.* INTO f FROM public.activity a JOIN public.activity s ON s.id = a.follow_up_of_activity_id WHERE a.id = p_activity;
  UPDATE public.activity a SET catalogue_item_id = i.id,
    catalogue_version = (SELECT max(v.version) FROM public.activity_catalogue_version v WHERE v.catalogue_item_id = i.id),
    activity_name_snapshot = i.display_name, activity_type_snapshot = i.activity_type, delivery_method_snapshot = i.delivery_method,
    evidence_profile_snapshot = i.evidence_profile, salesforce_record_type_snapshot = i.salesforce_record_type,
    salesforce_activity_type = CASE i.salesforce_record_type WHEN 'TRAINING' THEN 'training' WHEN 'VISIT' THEN 'visit' END,
    costing_profile_snapshot = i.costing_profile, recommendation_reason = p_facts ->> 'recommendation_reason',
    recommendation_source = CASE WHEN f.id IS NULL THEN '{}'::jsonb
      ELSE COALESCE(f.recommendation_source, '{}'::jsonb) || jsonb_build_object('inheritedFromActivityId', f.id) END,
    override_reason = p_facts ->> 'override_reason', focus_intervention = NULLIF(p_facts ->> 'intervention', ''),
    purpose_intervention = NULLIF(p_facts ->> 'intervention', ''),
    secondary_focus_interventions = CASE WHEN f.id IS NULL THEN a.secondary_focus_interventions ELSE COALESCE(f.secondary_focus_interventions, '{}') END,
    source_ssa_id = CASE WHEN p_facts ? 'source_ssa_id' THEN p_facts ->> 'source_ssa_id' ELSE a.source_ssa_id END,
    source_ssa_verification_state = CASE WHEN p_facts ? 'source_ssa_id' THEN p_facts ->> 'source_ssa_verification_state' ELSE a.source_ssa_verification_state END,
    source_score = CASE WHEN p_facts ? 'source_ssa_id' THEN (p_facts ->> 'source_score')::numeric ELSE a.source_score END,
    source_classification = COALESCE(p_facts ->> 'source_classification', a.source_classification), updated_at = p_now
  WHERE a.id = p_activity;
END
$fn$;

RESET ROLE;

REVOKE ALL ON FUNCTION gateway_desk.map_activity(varchar, varchar, jsonb, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION gateway_desk.map_activity(varchar, varchar, jsonb, timestamptz) TO edify_gateway;

-- The HR programmes' records (internal/programmedesk): what a register's own
-- row opens and takes to its next step. The registers read less than this;
-- who may open one is decided by Go (people_reach, and for a confidential
-- case its owner and investigator).
GRANT SELECT ON hr_vacancy, hr_application, hr_onboarding_plan, hr_onboarding_task, hr_offboarding, hr_safety_incident, hr_relations_case,
  hr_pulse_survey, hr_pip_plan, hr_recovery_milestone, hr_recovery_check_in TO edify_activities_rw;
GRANT SELECT (phone) ON hr_candidate TO edify_activities_rw;
GRANT SELECT (description) ON hr_compliance_requirement TO edify_activities_rw;
GRANT SELECT (id, staff_id, requirement_id, status, document_url, expiry_date, verified_by_id) ON hr_employee_compliance_record TO edify_activities_rw;
GRANT UPDATE (status, approved_by_id, approved_at, closed_at, decision_reason, updated_at) ON hr_vacancy TO edify_activities_rw;
GRANT UPDATE (stage, decision_reason, interview_panel, assessment_result, reference_check_note, offer_approved_by_id, offer_accepted_at, provisioned_user_id,
              provisioned_at, updated_at) ON hr_application TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, staff_id, status, start_date, target_completion_date, probation_review_date, source_application_id),
      UPDATE (status, supervisor_confirmed_at, closed_at, updated_at) ON hr_onboarding_plan TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, plan_id, name, category, owner_role, due_date, is_completed),
      UPDATE (is_completed, completed_at, completed_by_id, updated_at) ON hr_onboarding_task TO edify_activities_rw;
GRANT UPDATE (due_date) ON hr_performance_review TO edify_activities_rw;
GRANT UPDATE (status, clearance_completed, updated_at) ON hr_offboarding TO edify_activities_rw;
GRANT UPDATE (status, corrective_action, closed_at, updated_at) ON hr_safety_incident TO edify_activities_rw;
GRANT UPDATE (status, investigator_id, findings, action_taken, appeal_note, sanction, hearing_date, closed_at, updated_at) ON hr_relations_case TO edify_activities_rw;
GRANT UPDATE (status, updated_at) ON hr_pulse_survey TO edify_activities_rw;
GRANT UPDATE (status, authorized_by_id, authorized_at, action_plan, end_date, outcome, outcome_note, escalated_case_id, closed_at, updated_at) ON hr_pip_plan TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, plan_id, description, due_date, is_complete), UPDATE (is_complete, completed_at, updated_at) ON hr_recovery_milestone TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, plan_id, held_on, note, recorded_by_id) ON hr_recovery_check_in TO edify_activities_rw;

-- Geographical Location Setup (internal/admindesk/geography.go): a district
-- added or classified, and the Secondary District Groups.
GRANT INSERT (id, created_at, updated_at, name, region_id), UPDATE (district_type, updated_at) ON district TO edify_activities_rw;
GRANT SELECT (id, name, status), INSERT (id, created_at, updated_at, name, status), UPDATE (status, approved_by, approved_at, updated_at)
  ON secondary_district_group TO edify_activities_rw;
GRANT SELECT (id, group_id, district_id), INSERT (id, created_at, updated_at, district_id, group_id), DELETE
  ON secondary_district_group_member TO edify_activities_rw;

-- The Unmatched SSA queue (internal/ssadesk/unmatched.go).
GRANT SELECT (id, scores), UPDATE (status, updated_at) ON unmatched_ssa_record TO edify_activities_rw;
