-- A Special Project's own page (/projects/<id>) saved through Go, with
-- Django absent: its details and partners, its staff priorities, the
-- schools withdrawn from it, and its deletion before any work is filed
-- (apps.projects.services.update_project, set_partners, assign_staff,
-- remove_school and delete_project). Go decides who may and the words;
-- these functions make the writes, and the only removals: an enrolment once
-- its history row is kept, a partner link, and the enrolments of a project
-- nobody has filed work against. Each decides its own condition again under
-- the row's lock.
--
-- Applied by apply-roles.sh and the integration TestMain. Idempotent. New
-- database objects: production needs the owner's approval at cutover.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_project_profile_owner') THEN
    CREATE ROLE edify_project_profile_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
END
$$;

-- What the page reads beyond the gateway's earlier grants.
GRANT SELECT (created_at, status_changed_at, status_changed_by, status_reason) ON project TO edify_gateway_ro;
GRANT SELECT (due_date) ON project_staff_assignment TO edify_gateway_ro;
GRANT SELECT (assignment_reason) ON project_school_assignment TO edify_gateway_ro;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_project_profile_owner;
GRANT USAGE ON SCHEMA public TO edify_project_profile_owner;
GRANT SELECT (id, name, code, deleted_at),
      UPDATE (name, code, category, target_interventions, intervention, measurement_start_fy, measurement_end_fy,
              budget_ceiling_ugx, school_focus, deleted_at, updated_at)
  ON project TO edify_project_profile_owner;
GRANT SELECT, UPDATE (updated_at), DELETE ON project_school_assignment TO edify_project_profile_owner;
GRANT INSERT ON project_school_enrollment_history TO edify_project_profile_owner;
GRANT SELECT (project_id, partner_id), INSERT, DELETE ON project_partner_assignment TO edify_project_profile_owner;
GRANT SELECT, INSERT,
      UPDATE (responsibility, is_active, assigned_by, assigned_by_role, start_date, due_date, notes, updated_at)
  ON project_staff_assignment TO edify_project_profile_owner;
GRANT SELECT (project_id, school_id, status, deleted_at) ON activity TO edify_project_profile_owner;
GRANT SELECT (project_id, school_id, status) ON partner_assignment TO edify_project_profile_owner;
GRANT SELECT (id, name) ON school TO edify_project_profile_owner;

CREATE SCHEMA IF NOT EXISTS gateway_project_profile AUTHORIZATION edify_project_profile_owner;
REVOKE ALL ON SCHEMA gateway_project_profile FROM PUBLIC;

SET ROLE edify_project_profile_owner;

-- remove_school: the enrolment's history, then the enrolment. Answers
-- 'gone' (no such enrolment), 'work' (its project work has begun, or a
-- partner holds it) or 'ok'.
CREATE OR REPLACE FUNCTION gateway_project_profile.withdraw(
  p_enrolment varchar, p_history varchar, p_by varchar, p_reason text, p_code varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  a public.project_school_assignment%ROWTYPE;
BEGIN
  SELECT * INTO a FROM public.project_school_assignment WHERE id = p_enrolment FOR UPDATE;
  IF NOT FOUND THEN
    RETURN 'gone';
  END IF;
  IF EXISTS (SELECT 1 FROM public.activity v WHERE v.project_id = a.project_id AND v.school_id = a.school_id
               AND v.deleted_at IS NULL AND v.status NOT IN ('not_planned', 'cancelled', 'rejected', 'deferred'))
     OR EXISTS (SELECT 1 FROM public.partner_assignment h WHERE h.project_id = a.project_id AND h.school_id = a.school_id
               AND h.status IS DISTINCT FROM 'returned_to_staff') THEN
    RETURN 'work';
  END IF;
  INSERT INTO public.project_school_enrollment_history (
    id, created_at, updated_at, project_id, school_id, joined_at, removed_at, added_by, assigned_staff_id, removed_by,
    removal_reason, matched_intervention, assignment_reason, baseline_score, baseline_band, activities_delivered, snapshot)
  VALUES (
    p_history, p_now, p_now, a.project_id, a.school_id, a.created_at, p_now, COALESCE(a.assigned_by, ''),
    COALESCE(a.assigned_staff_id, ''), p_by, p_reason, COALESCE(a.matched_intervention, ''), COALESCE(a.assignment_reason, ''),
    a.baseline_score, a.baseline_band, 0,
    jsonb_build_object('projectType', a.project_type, 'participationType', a.participation_type,
      'startDate', a.start_date::text, 'supportArea', a.support_area,
      'impactClassification', a.impact_classification, 'reasonCode', p_code));
  DELETE FROM public.project_school_assignment WHERE id = a.id;
  RETURN 'ok';
END
$fn$;

-- update_project's own columns. False when the project is not there.
CREATE OR REPLACE FUNCTION gateway_project_profile.save_details(
  p_project varchar, p_name varchar, p_code varchar, p_category varchar, p_targets jsonb, p_intervention varchar,
  p_start_fy varchar, p_end_fy varchar, p_ceiling bigint, p_focus varchar, p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.project SET name = p_name, code = p_code, category = p_category, target_interventions = p_targets,
    intervention = p_intervention, measurement_start_fy = p_start_fy, measurement_end_fy = p_end_fy,
    budget_ceiling_ugx = p_ceiling, school_focus = p_focus, updated_at = p_now
   WHERE id = p_project AND deleted_at IS NULL;
  RETURN FOUND;
END
$fn$;

-- set_partners: the partners added, each with its new row's id, and the
-- partners taken off.
CREATE OR REPLACE FUNCTION gateway_project_profile.set_partners(
  p_project varchar, p_ids varchar[], p_added varchar[], p_removed varchar[], p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  DELETE FROM public.project_partner_assignment WHERE project_id = p_project AND partner_id = ANY(p_removed);
  INSERT INTO public.project_partner_assignment (id, created_at, updated_at, project_id, partner_id)
  SELECT n.id, p_now, p_now, p_project, n.partner FROM unnest(p_ids, p_added) AS n(id, partner)
  ON CONFLICT (project_id, partner_id) DO NOTHING;
$fn$;

-- assign_staff: one priority a person a year, made or brought back.
CREATE OR REPLACE FUNCTION gateway_project_profile.assign_staff(
  p_project varchar, p_ids varchar[], p_staff varchar[], p_fy varchar, p_responsibility varchar, p_by varchar,
  p_by_role varchar, p_due date, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  INSERT INTO public.project_staff_assignment (id, created_at, updated_at, project_id, staff_id, fy, responsibility,
                                               is_active, assigned_by, assigned_by_role, start_date, due_date, notes)
  SELECT n.id, p_now, p_now, p_project, n.staff, p_fy, p_responsibility, true, p_by, p_by_role, NULL, p_due, ''
    FROM unnest(p_ids, p_staff) AS n(id, staff)
  ON CONFLICT (project_id, staff_id, fy) DO UPDATE SET responsibility = EXCLUDED.responsibility, is_active = true,
    assigned_by = EXCLUDED.assigned_by, assigned_by_role = EXCLUDED.assigned_by_role, start_date = EXCLUDED.start_date,
    due_date = EXCLUDED.due_date, notes = EXCLUDED.notes, updated_at = EXCLUDED.updated_at;
$fn$;

-- delete_project: refused once work is filed against it, else its schools
-- are released and it is marked deleted. Answers {"activities": n} when
-- refused, {"released": [names]} when done, and null when it is not there.
CREATE OR REPLACE FUNCTION gateway_project_profile.remove(p_project varchar, p_now timestamptz) RETURNS jsonb
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_filed integer;
  v_released jsonb;
BEGIN
  PERFORM 1 FROM public.project WHERE id = p_project AND deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND THEN
    RETURN NULL;
  END IF;
  SELECT count(*) INTO v_filed FROM public.activity v WHERE v.project_id = p_project AND v.deleted_at IS NULL;
  IF v_filed > 0 THEN
    RETURN jsonb_build_object('activities', v_filed);
  END IF;
  SELECT COALESCE(jsonb_agg(s.name ORDER BY s.name), '[]'::jsonb) INTO v_released
    FROM public.project_school_assignment a JOIN public.school s ON s.id = a.school_id WHERE a.project_id = p_project;
  DELETE FROM public.project_school_assignment WHERE project_id = p_project;
  UPDATE public.project SET deleted_at = p_now, updated_at = p_now WHERE id = p_project;
  RETURN jsonb_build_object('released', v_released);
END
$fn$;

REVOKE ALL ON ALL FUNCTIONS IN SCHEMA gateway_project_profile FROM PUBLIC;
RESET ROLE;

GRANT USAGE ON SCHEMA gateway_project_profile TO edify_activities_rw;
GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA gateway_project_profile TO edify_activities_rw;
