-- Starting a financial year in Go (internal/hrdesk/yearstart.go): the
-- scheduler's yearly job, which until now only the existing app could do.
--
-- The agreements, their priorities, the frozen figures and the notices are
-- written with what action_desk_roles.sql already grants. This file adds the
-- year's own record, the columns of the two cycles only this job writes, and
-- one narrow function for the schools' "assessed this year" columns.
--
-- Idempotent. Applied after scheduler_jobs_roles.sql, which first takes every
-- table grant back from edify_scheduler_owner.

GRANT SELECT, INSERT, UPDATE ON hr_fiscal_year_rollover TO edify_activities_rw;
GRANT INSERT (strategic_priority_cycle_id, window_opened_at, window_deadline),
      UPDATE (strategic_priority_cycle_id, status) ON hr_performance_cycle TO edify_activities_rw;

GRANT SELECT (id, cluster_id, current_fy_ssa_status, planning_readiness),
      UPDATE (current_fy_ssa_status, planning_readiness, updated_at) ON school TO edify_scheduler_owner;
GRANT SELECT (school_id, fy, verification_status, deleted_at) ON ssa_record TO edify_scheduler_owner;

SET ROLE edify_scheduler_owner;

-- A school's "assessed this year" is a copy of its assessments for the year.
-- On the first day of a year a school assessed last year still reads done:
-- this sets each school's copy to what the new year's own records say, and
-- moves a school only between the three planning states that follow from it.
-- A school already in a scheduling, money or evidence state keeps that state.
-- Answers how many schools went back to not assessed.
CREATE OR REPLACE FUNCTION gateway_scheduler.start_ssa_year(p_fy text, p_now timestamptz)
RETURNS integer
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_reset integer;
BEGIN
  IF p_fy !~ '^20\d\d$' THEN
    RAISE EXCEPTION 'a financial year is four digits' USING ERRCODE = '22023';
  END IF;
  SELECT count(*) INTO v_reset FROM public.school s
   WHERE s.current_fy_ssa_status IN ('done', 'partner_assigned')
     AND NOT EXISTS (SELECT 1 FROM public.ssa_record r WHERE r.school_id = s.id AND r.fy = p_fy AND r.deleted_at IS NULL
                        AND r.verification_status IN ('confirmed', 'pending'));
  WITH held AS (
    SELECT r.school_id, bool_or(r.verification_status = 'confirmed') AS confirmed
      FROM public.ssa_record r
     WHERE r.fy = p_fy AND r.deleted_at IS NULL AND r.verification_status IN ('confirmed', 'pending')
     GROUP BY r.school_id
  ), moved AS (
    SELECT s.id, CASE WHEN h.confirmed THEN 'done' WHEN h.school_id IS NOT NULL THEN 'partner_assigned' ELSE 'not_done' END AS status,
           CASE WHEN s.planning_readiness NOT IN ('requires_cluster', 'ready_for_baseline_ssa', 'ready_for_support_planning') THEN s.planning_readiness
                WHEN COALESCE(s.cluster_id, '') = '' THEN 'requires_cluster'
                WHEN h.confirmed THEN 'ready_for_support_planning'
                ELSE 'ready_for_baseline_ssa' END AS readiness
      FROM public.school s LEFT JOIN held h ON h.school_id = s.id
     WHERE h.school_id IS NOT NULL OR s.current_fy_ssa_status IN ('done', 'partner_assigned')
  )
  UPDATE public.school s SET current_fy_ssa_status = m.status, planning_readiness = m.readiness, updated_at = p_now
    FROM moved m
   WHERE m.id = s.id AND (s.current_fy_ssa_status, s.planning_readiness) IS DISTINCT FROM (m.status, m.readiness);
  RETURN v_reset;
END
$fn$;

REVOKE ALL ON FUNCTION gateway_scheduler.start_ssa_year(text, timestamptz) FROM PUBLIC;

RESET ROLE;

GRANT EXECUTE ON FUNCTION gateway_scheduler.start_ssa_year(text, timestamptz) TO edify_gateway;
