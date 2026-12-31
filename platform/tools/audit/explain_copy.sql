-- Splits the figures that differ on a copy of a country's data, so that each
-- can be explained. Reads only, and gives counts and totals: no person, school
-- or partner. For a local copy; run as
--   psql postgresql://localhost/uganda_copy_test -v fy=2027 -f explain_copy.sql
\set ON_ERROR_STOP on
BEGIN READ ONLY;
\pset format aligned
\pset null '-'

\echo '1. Planned work of the year: by where it is, who delivers, and where its cost comes from'
WITH planned AS (
  SELECT a.*, (a.assigned_partner_id IS NOT NULL AND a.assigned_partner_id <> '' OR a.delivery_type = 'partner' OR a.status LIKE 'partner%') AS by_partner,
    (SELECT sum(l.amount) FROM activity_schedule_cost_line l WHERE l.activity_id = a.id) AS lines
  FROM activity a
  WHERE a.deleted_at IS NULL AND a.fy = :'fy' AND (a.planned_date IS NOT NULL OR a.scheduled_date IS NOT NULL)
    AND a.status IN ('accountant_confirmed','awaiting_ia_verification','closed','completed','completion_started','evidence_accepted','evidence_uploaded','ia_verified','in_progress','partner_scheduled','planned','rescheduled','returned_by_ia','returned_by_pl','salesforce_id_required','scheduled','submitted_to_pl'))
SELECT CASE WHEN school_id IS NOT NULL THEN 'at a school' WHEN cluster_id IS NOT NULL THEN 'for a cluster' ELSE 'neither' END AS place,
  by_partner, CASE WHEN COALESCE(lines, 0) <> 0 THEN 'cost lines' WHEN COALESCE(est_cost_cents, 0) <> 0 THEN 'estimate only' ELSE 'none' END AS cost_from,
  count(*), sum(lines) AS from_lines, sum(est_cost_cents) AS estimates,
  sum(CASE WHEN COALESCE(lines, 0) <> 0 THEN lines ELSE COALESCE(est_cost_cents, 0) END) AS as_the_page_adds
FROM planned GROUP BY GROUPING SETS ((1, 2, 3), ()) ORDER BY 1, 2, 3;

\echo '2. The same by kind of activity: number, cost, and the middle and largest cost of one'
SELECT a.activity_type, a.school_id IS NOT NULL AS at_school, count(*), sum(c.total) AS cost,
  percentile_disc(0.5) WITHIN GROUP (ORDER BY c.total) AS middle, max(c.total) AS largest
FROM activity a CROSS JOIN LATERAL (SELECT COALESCE(sum(l.amount), 0) AS total FROM activity_schedule_cost_line l WHERE l.activity_id = a.id) c
WHERE a.deleted_at IS NULL AND a.fy = :'fy' AND (a.planned_date IS NOT NULL OR a.scheduled_date IS NOT NULL)
  AND a.status NOT IN ('cancelled','deferred','not_planned','rejected')
GROUP BY 1, 2 ORDER BY 4 DESC NULLS LAST;

\echo '3. All work of the year by state, with a day and without'
SELECT status, count(*) FILTER (WHERE planned_date IS NOT NULL OR scheduled_date IS NOT NULL) AS dated,
  count(*) FILTER (WHERE planned_date IS NULL AND scheduled_date IS NULL) AS undated
FROM activity WHERE deleted_at IS NULL AND fy = :'fy' GROUP BY 1 ORDER BY 2 DESC;

\echo '4. Hand-overs to Partners, by state and the year they were made'
SELECT pa.status, extract(year FROM (pa.created_at AT TIME ZONE 'Africa/Kampala') + interval '3 months')::int AS made_in, count(*),
  count(pa.scheduled_activity_id) AS has_activity, count(*) FILTER (WHERE pa.resolved_at IS NOT NULL) AS resolved,
  count(DISTINCT pa.school_id) AS schools, count(DISTINCT pa.partner_id) AS partners
FROM partner_assignment pa GROUP BY 1, 2 ORDER BY 1, 2;

\echo '5. Planned work whose day has passed and that is not finished'
SELECT status, count(*) FROM activity WHERE deleted_at IS NULL AND fy = :'fy'
  AND COALESCE(planned_date, scheduled_date::date) < current_date
  AND status IN ('planned','scheduled','rescheduled','partner_scheduled','in_progress','completion_started') GROUP BY 1 ORDER BY 2 DESC;

\echo '6. Approved work by kind (Reports)'
SELECT activity_type, count(*) FROM activity WHERE deleted_at IS NULL AND fy = :'fy'
  AND status IN ('accountant_confirmed','closed','ia_verified') GROUP BY 1 ORDER BY 2 DESC;

\echo '7. Schools assessed in the year, all records and confirmed ones'
SELECT count(DISTINCT school_id) AS schools, count(*) AS records FROM ssa_record WHERE deleted_at IS NULL AND fy = :'fy';
ROLLBACK;
