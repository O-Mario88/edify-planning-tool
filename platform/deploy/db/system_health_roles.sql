-- System Health in Go (internal/systemhealth, internal/telemetry).
--
-- What the page's checks count, what the gateway notes about each request,
-- and the audit chain's own check. Reading stays by column: the page counts
-- rows and shows no record.
--
-- Idempotent. Applied after scheduler_jobs_roles.sql, which first takes every
-- table grant back from edify_scheduler_owner.

GRANT SELECT (cluster_school_count_snapshot) ON activity TO edify_gateway_ro;
GRANT SELECT (required_target_snapshot) ON daily_visit_batch TO edify_gateway_ro;
GRANT SELECT (id, cost_batch_id, responsible_user, visit_date, school_count, target_snapshot) ON daily_visit_route_batch TO edify_gateway_ro;
GRANT SELECT (source) ON school TO edify_gateway_ro;
GRANT SELECT (resolved) ON school_duplicate_candidate TO edify_gateway_ro;
GRANT SELECT (is_active) ON staff_support_capacity TO edify_gateway_ro;
GRANT SELECT (activity_id, ia_verified, accounts_cleared, finance_required) ON closure_checklist TO edify_gateway_ro;
GRANT SELECT (id, environment, seeded_demo_at) ON environment_stamp TO edify_gateway_ro;
GRANT SELECT (batch_id, code) ON route_validation_issue TO edify_gateway_ro;
GRANT SELECT (id, status, next_attempt_at, succeeded_at) ON outbox_event TO edify_gateway_ro;
GRANT SELECT (id, system, status) ON integration_sync TO edify_gateway_ro;
GRANT SELECT (role, day, active_seconds, planning_seconds) ON interaction_day TO edify_gateway_ro;
GRANT SELECT (method, route, occurred_at, duration_ms, status_code, query_count, db_ms, queue_ms) ON interaction_event TO edify_gateway_ro;
GRANT SELECT (job_name, status, started_at, error_message) ON scheduled_job_execution TO edify_gateway_ro;
GRANT SELECT (seq) ON audit_log TO edify_gateway_ro;
GRANT SELECT ON audit_chain_checkpoint TO edify_gateway_ro;

-- One line per signed-in request: whose, in which role, the route's pattern
-- and how long it took. Never an address, a search or a record.
GRANT INSERT ON interaction_event TO edify_gateway;

-- The audit chain's check (apps.audit.services.verify_chain) in the database,
-- so no Go role ever reads what an audit row says: the answer is a row number.
GRANT SELECT ON audit_log TO edify_scheduler_owner;
GRANT SELECT, INSERT, UPDATE ON audit_chain_checkpoint TO edify_scheduler_owner;

SET ROLE edify_scheduler_owner;

-- A text as stable_stringify writes it: JSON, with \b and \f as \u escapes.
CREATE OR REPLACE FUNCTION gateway_scheduler.audit_text(p text)
RETURNS text LANGUAGE sql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT COALESCE(replace(replace(to_jsonb(replace(replace(p, chr(8), chr(57344)), chr(12), chr(57345)))::text,
    chr(57344), '\u0008'), chr(57345), '\u000c'), 'null')
$fn$;

-- stable_stringify (apps/core/audit_hash.py): keys in byte order, no spaces,
-- a whole number without its decimals, any other as the shortest that reads
-- back the same.
CREATE OR REPLACE FUNCTION gateway_scheduler.audit_canonical(p jsonb)
RETURNS text LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_number numeric;
BEGIN
  CASE jsonb_typeof(p)
    WHEN 'object' THEN
      RETURN '{' || COALESCE((SELECT string_agg(gateway_scheduler.audit_text(key) || ':' || gateway_scheduler.audit_canonical(value), ',' ORDER BY key COLLATE "C")
        FROM jsonb_each(p)), '') || '}';
    WHEN 'array' THEN
      RETURN '[' || COALESCE((SELECT string_agg(gateway_scheduler.audit_canonical(value), ',' ORDER BY n)
        FROM jsonb_array_elements(p) WITH ORDINALITY AS e(value, n)), '') || ']';
    WHEN 'string' THEN
      RETURN gateway_scheduler.audit_text(p #>> '{}');
    WHEN 'number' THEN
      v_number := (p #>> '{}')::numeric;
      IF v_number = trunc(v_number) THEN
        RETURN trunc(v_number)::text;
      END IF;
      RETURN v_number::float8::text;
    WHEN 'boolean' THEN
      RETURN p::text;
    ELSE
      RETURN 'null';
  END CASE;
END
$fn$;

-- Checks up to p_rows more rows of the chain from where the last check ended,
-- and moves that mark on when every one of them holds. Answers the first row
-- that does not (null when all do), how many rows were checked, and whether
-- more wait. The marked row is checked first: a rewritten past changes it.
CREATE OR REPLACE FUNCTION gateway_scheduler.check_audit_chain(p_rows integer, p_now timestamptz)
RETURNS TABLE (broken_at bigint, checked integer, more boolean)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_from bigint;
  v_hash text;
  v_row record;
BEGIN
  broken_at := NULL; checked := 0; more := false;
  PERFORM pg_advisory_xact_lock(hashtext('edify.audit-chain-check'));
  SELECT c.verified_through_seq, c.verified_hash INTO v_from, v_hash
    FROM public.audit_chain_checkpoint c WHERE c.id = 'audit-chain-checkpoint';
  IF v_from IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.audit_log a WHERE a.seq = v_from AND a.hash = v_hash) THEN
    broken_at := v_from;
  ELSE
    FOR v_row IN SELECT a.* FROM public.audit_log a WHERE a.seq IS NOT NULL AND a.seq > COALESCE(v_from, 0) ORDER BY a.seq LIMIT p_rows LOOP
      checked := checked + 1;
      IF v_row.hash IS DISTINCT FROM encode(sha256(convert_to(COALESCE(v_hash, '') || E'\n' || '['
          || gateway_scheduler.audit_text(v_row.action) || ',' || gateway_scheduler.audit_text(v_row.subject_kind) || ','
          || gateway_scheduler.audit_text(v_row.subject_id) || ',' || gateway_scheduler.audit_text(v_row.actor_id) || ','
          || gateway_scheduler.audit_text(v_row.actor_role) || ',' || v_row.success::text || ','
          || gateway_scheduler.audit_text(v_row.reason) || ',' || gateway_scheduler.audit_text(v_row.ip_address) || ','
          || gateway_scheduler.audit_text(v_row.user_agent) || ',' || gateway_scheduler.audit_text(v_row.correlation_id) || ','
          || COALESCE(gateway_scheduler.audit_canonical(v_row.payload), 'null') || ']', 'UTF8')), 'hex') THEN
        broken_at := v_row.seq;
        EXIT;
      END IF;
      v_from := v_row.seq; v_hash := v_row.hash;
    END LOOP;
  END IF;
  INSERT INTO public.audit_chain_checkpoint AS c (id, verified_through_seq, verified_hash, verified_at, broken_at_seq)
  VALUES ('audit-chain-checkpoint', v_from, v_hash, p_now, broken_at)
  ON CONFLICT (id) DO UPDATE SET
    verified_through_seq = CASE WHEN broken_at IS NULL THEN EXCLUDED.verified_through_seq ELSE c.verified_through_seq END,
    verified_hash = CASE WHEN broken_at IS NULL THEN EXCLUDED.verified_hash ELSE c.verified_hash END,
    verified_at = CASE WHEN broken_at IS NULL THEN EXCLUDED.verified_at ELSE c.verified_at END,
    broken_at_seq = EXCLUDED.broken_at_seq;
  more := broken_at IS NULL AND EXISTS (SELECT 1 FROM public.audit_log a WHERE a.seq > COALESCE(v_from, 0));
  RETURN NEXT;
END
$fn$;

RESET ROLE;

REVOKE ALL ON FUNCTION gateway_scheduler.audit_text(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_scheduler.audit_canonical(jsonb) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_scheduler.check_audit_chain(integer, timestamptz) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION gateway_scheduler.check_audit_chain(integer, timestamptz) TO edify_gateway;
