-- The approver's and the accountant's side of the money desk when Go saves it
-- with Django absent: the weekly request's decision and payment, the monthly
-- plan's release, hold and return, an advance's accountability and
-- reimbursement, the partner invoice and payment, and the closure that
-- follows. The owner's side is day_money_roles.sql.
--
-- The gateway holds no write on these tables. It asks hold_* for the row's
-- lock, applies the existing service's rules to what it reads under it, and
-- calls the one write that rule allows; every write checks the state it moves
-- from again and raises when it is not there. The owner is a NOLOGIN role
-- nobody is a member of.
--
-- Applied after day_money_roles.sql (apply-roles.sh, the integration
-- TestMain). Idempotent. New database objects: production needs the owner's
-- approval at cutover.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_money_desk_owner') THEN
    CREATE ROLE edify_money_desk_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
END
$$;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_money_desk_owner;
GRANT USAGE ON SCHEMA public TO edify_money_desk_owner;
GRANT SELECT, UPDATE ON weekly_fund_request, fund_request, advance_request, partner_invoice TO edify_money_desk_owner;
GRANT SELECT ON weekly_fund_request_line, fund_request_item, activity_schedule_cost_line, evidence_record,
  netsuite_expense_record TO edify_money_desk_owner;
GRANT SELECT, INSERT ON disbursement, partner_payment, finance_audit_log, activity_timeline_event,
  activity_reopen_request TO edify_money_desk_owner;
GRANT SELECT, UPDATE, DELETE ON partner_invoice_item TO edify_money_desk_owner;
GRANT SELECT, INSERT, UPDATE ON activity_closure, completed_activity_snapshot, analytics_publish_record
  TO edify_money_desk_owner;
GRANT SELECT (id, status, payment_status, ia_verification_status, deleted_at),
  UPDATE (status, payment_status, ia_verification_status, updated_at) ON activity TO edify_money_desk_owner;
GRANT SELECT (id, rule_id, activity_id, reversed_at), UPDATE (reversed_at, reversed_reason)
  ON hr_milestone_progress_credit TO edify_money_desk_owner;
GRANT SELECT (id, milestone_id) ON hr_milestone_activity_rule TO edify_money_desk_owner;
GRANT SELECT, INSERT, UPDATE ON monthly_work_plan_budget, country_strategic_activity_reserve TO edify_money_desk_owner;
GRANT SELECT, INSERT, UPDATE ON country_annual_budget TO edify_money_desk_owner;
GRANT SELECT, INSERT ON monthly_budget_submission_snapshot, rvp_approval_decision TO edify_money_desk_owner;
GRANT SELECT, INSERT ON rvp_strategy_note TO edify_money_desk_owner;
GRANT SELECT (id, name, status, deleted_at), UPDATE (status, status_changed_at, status_changed_by, status_reason, updated_at)
  ON project TO edify_money_desk_owner;
-- An applied budget amendment moves its activity's date and the period on the
-- activity's cost lines, never an amount.
GRANT SELECT ON budget_amendment TO edify_money_desk_owner, edify_activities_rw;
GRANT UPDATE (status, reviewed_by, review_note, applied_at, updated_at) ON budget_amendment TO edify_money_desk_owner;
GRANT SELECT (fy, quarter), UPDATE (scheduled_date, planned_date, fy, fiscal_year, quarter, month, week_start_date, week_end_date)
  ON activity TO edify_money_desk_owner;
GRANT UPDATE (planned_date, week_start_date, week_end_date, month, quarter, fiscal_year)
  ON activity_schedule_cost_line TO edify_money_desk_owner;
GRANT SELECT ON monthly_work_plan_budget, monthly_budget_submission_snapshot, country_strategic_activity_reserve TO edify_activities_rw;
-- What the desk's rules read, and the note a carried rate card is made with.
GRANT SELECT (project_id) ON activity_schedule_cost_line TO edify_activities_rw;
GRANT SELECT (activity_id, is_current, reference_cost, operational_cost, reference_breakdown, operational_breakdown)
  ON activity_cost_snapshot TO edify_activities_rw;
GRANT INSERT (source_note) ON cost_catalogue TO edify_activities_rw;
GRANT SELECT (source_note) ON cost_catalogue TO edify_gateway_ro;
-- Who agreed to an explained shortfall, before the accountant accepts it.
GRANT SELECT (accountability_pl_approved_by) ON advance_request TO edify_gateway_ro;
GRANT SELECT ON weekly_fund_request, weekly_fund_request_line, fund_request, fund_request_item, advance_request,
  partner_invoice, partner_invoice_item, partner_payment, activity_closure, activity_reopen_request,
  completed_activity_snapshot, analytics_publish_record TO edify_activities_rw;

GRANT USAGE ON SCHEMA gateway_day_money TO edify_money_desk_owner;
GRANT EXECUTE ON FUNCTION gateway_day_money.sync_week_advances(varchar, varchar, varchar, timestamptz),
  gateway_day_money.project_actuals(varchar[], timestamptz), gateway_day_money.settle_accounts(varchar, timestamptz),
  gateway_day_money.new_id() TO edify_money_desk_owner;
GRANT EXECUTE ON FUNCTION gateway_day_money.refile_week(varchar, date, varchar, timestamptz),
  gateway_day_money.refile_month(varchar, varchar, integer, timestamptz) TO edify_money_desk_owner;

CREATE SCHEMA IF NOT EXISTS gateway_money_desk AUTHORIZATION edify_money_desk_owner;
REVOKE ALL ON SCHEMA gateway_money_desk FROM PUBLIC;

SET ROLE edify_money_desk_owner;

-- The row's lock, held to the end of the save. False when there is no row.
CREATE OR REPLACE FUNCTION gateway_money_desk.hold(p_kind varchar, p_id varchar) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  CASE p_kind
    WHEN 'week' THEN PERFORM 1 FROM public.weekly_fund_request WHERE id = p_id FOR UPDATE;
    WHEN 'month' THEN PERFORM 1 FROM public.fund_request WHERE id = p_id FOR UPDATE;
    WHEN 'advance' THEN PERFORM 1 FROM public.advance_request WHERE id = p_id FOR UPDATE;
    WHEN 'invoice' THEN PERFORM 1 FROM public.partner_invoice WHERE id = p_id FOR UPDATE;
    WHEN 'budget' THEN PERFORM 1 FROM public.monthly_work_plan_budget WHERE id = p_id FOR UPDATE;
    WHEN 'activity' THEN PERFORM 1 FROM public.activity WHERE id = p_id FOR UPDATE;
    WHEN 'amendment' THEN PERFORM 1 FROM public.budget_amendment WHERE id = p_id FOR UPDATE;
    ELSE RAISE EXCEPTION 'money desk: no lock for %', p_kind;
  END CASE;
  RETURN FOUND;
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_money_desk.moved(p_rows bigint, p_what text) RETURNS void
  LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  IF p_rows <> 1 THEN
    RAISE EXCEPTION 'money desk: % is not in a state for this', p_what;
  END IF;
END
$fn$;

-- ── the weekly request ──────────────────────────────────────────────────────

-- approve_weekly_request.
CREATE OR REPLACE FUNCTION gateway_money_desk.approve_week(p_id varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  UPDATE public.weekly_fund_request SET status = 'confirmed_for_advance', updated_at = p_now
   WHERE id = p_id AND status IN ('submitted_to_pl', 'submitted_to_cd', 'submitted_to_rvp');
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the weekly request');
  PERFORM gateway_day_money.sync_week_advances(p_id, 'confirmed_for_advance', 'advance', p_now);
END
$fn$;

-- return_weekly_request by its approver.
CREATE OR REPLACE FUNCTION gateway_money_desk.return_week(
  p_id varchar, p_status varchar, p_reason varchar, p_user varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  IF p_status NOT IN ('returned_by_pl', 'returned_by_cd') THEN
    RAISE EXCEPTION 'money desk: % is not a return', p_status;
  END IF;
  UPDATE public.weekly_fund_request
     SET status = p_status, return_reason = p_reason, returned_at = p_now, returned_by_user_id = p_user, updated_at = p_now
   WHERE id = p_id AND status IN ('submitted_to_pl', 'submitted_to_cd', 'submitted_to_rvp');
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the weekly request');
  PERFORM gateway_day_money.sync_week_advances(p_id, 'pending_responsible_confirmation', 'advance', p_now);
END
$fn$;

-- disbursement_dashboard_service.return_weekly_request: the accountant's
-- return. Answers how many advances came back with it.
CREATE OR REPLACE FUNCTION gateway_money_desk.return_week_from_accounts(
  p_id varchar, p_reason varchar, p_user varchar, p_now timestamptz) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  n bigint;
  v_moved integer;
  v_activities varchar[];
BEGIN
  UPDATE public.weekly_fund_request
     SET status = 'returned_by_accountant', confirmed_at = NULL, return_reason = p_reason, returned_at = p_now,
         returned_by_user_id = p_user, updated_at = p_now
   WHERE id = p_id AND status = 'confirmed_for_advance';
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the weekly request');
  WITH back AS (
    UPDATE public.advance_request r SET status = 'returned', last_note = p_reason, updated_at = p_now
     WHERE r.status = 'confirmed_for_advance'
       AND r.budget_line_id IN (SELECT l.activity_budget_line_id FROM public.weekly_fund_request_line l
                                 WHERE l.weekly_fund_request_id = p_id)
    RETURNING r.activity_id)
  SELECT count(*), array_agg(DISTINCT activity_id) INTO v_moved, v_activities FROM back;
  IF v_activities IS NOT NULL THEN
    PERFORM gateway_day_money.project_actuals(v_activities, p_now);
  END IF;
  RETURN v_moved;
END
$fn$;

-- funding_guard.lock_disbursable_advances: every line's advance locked, in
-- line order; answers how many are missing or not cleared for payment (0 when
-- the money may leave), or -1 when there is no line at all.
CREATE OR REPLACE FUNCTION gateway_money_desk.hold_lines(p_lines varchar[]) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  r record;
  v_wanted integer;
  v_found integer := 0;
  v_barred integer := 0;
BEGIN
  SELECT count(DISTINCT x) INTO v_wanted FROM unnest(p_lines) x WHERE x IS NOT NULL AND x <> '';
  IF v_wanted = 0 THEN
    RETURN -1;
  END IF;
  FOR r IN SELECT a.status FROM public.advance_request a WHERE a.budget_line_id = ANY (p_lines)
            ORDER BY a.budget_line_id FOR UPDATE LOOP
    v_found := v_found + 1;
    IF r.status NOT IN ('confirmed_for_advance', 'submitted_to_accountant') THEN
      v_barred := v_barred + 1;
    END IF;
  END LOOP;
  RETURN greatest(v_wanted - v_found, 0) + v_barred;
END
$fn$;

-- weekly_service.disburse: the amount shared over the lines by largest
-- remainder, so the advances sum to exactly what was paid. Answers hold_lines'
-- count; the request is written only when it is 0.
CREATE OR REPLACE FUNCTION gateway_money_desk.pay_week(
  p_id varchar, p_amount bigint, p_user varchar, p_method varchar, p_reference varchar, p_now timestamptz) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  n bigint;
  v_total bigint;
  v_lines varchar[];
  v_barred integer;
  v_activities varchar[];
BEGIN
  SELECT total_amount INTO v_total FROM public.weekly_fund_request
   WHERE id = p_id AND status = 'confirmed_for_advance' FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the weekly request is not in a state for this';
  END IF;
  IF p_amount <= 0 OR p_amount > v_total THEN
    RAISE EXCEPTION 'money desk: the amount is not within the approved total';
  END IF;
  SELECT array_agg(activity_budget_line_id::varchar) INTO v_lines
    FROM public.weekly_fund_request_line WHERE weekly_fund_request_id = p_id;
  v_barred := gateway_money_desk.hold_lines(COALESCE(v_lines, ARRAY[]::varchar[]));
  IF v_barred <> 0 THEN
    RETURN v_barred;
  END IF;
  UPDATE public.weekly_fund_request
     SET status = 'disbursed', disbursed_amount = p_amount, disbursed_at = p_now, disbursed_by_user_id = p_user,
         disburse_method = p_method, disburse_reference = p_reference, updated_at = p_now
   WHERE id = p_id;
  WITH exact AS (
    SELECT r.id, l.id AS line, l.ctid AS place,
           l.total_cost * (p_amount::double precision / v_total::double precision) AS part
      FROM public.weekly_fund_request_line l
      JOIN public.advance_request r ON r.budget_line_id = l.activity_budget_line_id
     WHERE l.weekly_fund_request_id = p_id
  ), ranked AS (
    SELECT id, floor(part)::bigint AS whole,
           row_number() OVER (ORDER BY part - floor(part) DESC, place) AS turn,
           p_amount - sum(floor(part)::bigint) OVER () AS short
      FROM exact
  ), paid AS (
    UPDATE public.advance_request r
       SET status = 'disbursed', disbursed_amount = k.whole + CASE WHEN k.turn <= k.short THEN 1 ELSE 0 END,
           disbursed_at = p_now, disbursed_by_user_id = p_user, disburse_method = p_method,
           disburse_reference = p_reference, updated_at = p_now
      FROM ranked k WHERE r.id = k.id
    RETURNING r.activity_id)
  SELECT array_agg(DISTINCT activity_id) INTO v_activities FROM paid;
  PERFORM gateway_day_money.project_actuals(v_activities, p_now);
  RETURN 0;
END
$fn$;

-- roll_up_accountability: the week is accounted once every advance under it is
-- accounted or reimbursed. Answers whether it closed.
CREATE OR REPLACE FUNCTION gateway_money_desk.close_week(p_id varchar, p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_all integer;
  v_done integer;
  v_codes varchar;
  v_first timestamptz;
  v_spent bigint;
  v_back bigint;
BEGIN
  SELECT count(*), count(*) FILTER (WHERE r.status IN ('accounted', 'reimbursed')),
         left(string_agg(DISTINCT NULLIF(r.accountability_netsuite_id, '') COLLATE "C", ', '), 128),
         min(r.accountability_submitted_at), COALESCE(sum(r.accounted_amount), 0), COALESCE(sum(r.returned_amount), 0)
    INTO v_all, v_done, v_codes, v_first, v_spent, v_back
    FROM public.weekly_fund_request_line l JOIN public.advance_request r ON r.budget_line_id = l.activity_budget_line_id
   WHERE l.weekly_fund_request_id = p_id;
  IF v_all = 0 OR v_done <> v_all THEN
    RETURN false;
  END IF;
  UPDATE public.weekly_fund_request
     SET status = 'accounted', accountability_netsuite_id = v_codes,
         accountability_submitted_at = COALESCE(accountability_submitted_at, v_first, p_now),
         accountability_reviewed_at = p_now, accounted_amount = v_spent, returned_amount = v_back, updated_at = p_now
   WHERE id = p_id;
  RETURN true;
END
$fn$;

-- ── the monthly plan ────────────────────────────────────────────────────────

-- disbursement_dashboard_service.disburse. Answers hold_lines' count.
CREATE OR REPLACE FUNCTION gateway_money_desk.pay_month(
  p_id varchar, p_amount bigint, p_user varchar, p_method varchar, p_reference varchar, p_now timestamptz) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_total bigint;
  v_key varchar;
  v_lines varchar[];
  v_barred integer;
  v_activities varchar[];
BEGIN
  SELECT total_amount, period_key INTO v_total, v_key FROM public.fund_request
   WHERE id = p_id AND period = 'monthly' AND status = 'sent_to_accountant' FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the monthly plan is not in a state for this';
  END IF;
  IF p_amount <= 0 OR p_amount > v_total THEN
    RAISE EXCEPTION 'money desk: the amount is not within the approved total';
  END IF;
  SELECT array_agg(activity_schedule_cost_line_id::varchar) INTO v_lines
    FROM public.fund_request_item WHERE fund_request_id = p_id;
  v_barred := gateway_money_desk.hold_lines(COALESCE(v_lines, ARRAY[]::varchar[]));
  IF v_barred <> 0 THEN
    RETURN v_barred;
  END IF;
  UPDATE public.fund_request
     SET status = 'disbursed', disbursed_amount = p_amount, disbursed_at = p_now, disbursed_by_user_id = p_user,
         disburse_method = NULLIF(p_method, ''), disburse_reference = NULLIF(p_reference, ''), updated_at = p_now
   WHERE id = p_id;
  -- What was paid is shared over the lines by largest remainder, as a week's
  -- is: each officer accounts for what they received, and the advances and the
  -- disbursement records both sum to exactly the amount paid.
  WITH exact AS (
    SELECT i.id AS item, i.ctid AS place, i.activity_id, i.activity_schedule_cost_line_id AS line,
           i.amount * (p_amount::double precision / v_total::double precision) AS part
      FROM public.fund_request_item i
     WHERE i.fund_request_id = p_id AND i.activity_schedule_cost_line_id IS NOT NULL
  ), ranked AS (
    SELECT item, activity_id, line, floor(part)::bigint AS whole,
           row_number() OVER (ORDER BY part - floor(part) DESC, place) AS turn,
           round(sum(part) OVER ())::bigint - sum(floor(part)::bigint) OVER () AS short
      FROM exact
  ), shared AS (
    SELECT item, activity_id, line, whole + CASE WHEN turn <= short THEN 1 ELSE 0 END AS paid FROM ranked
  ), advanced AS (
    UPDATE public.advance_request r
       SET status = 'disbursed', disbursed_amount = k.paid, disbursed_at = p_now, disbursed_by_user_id = p_user,
           disburse_method = NULLIF(p_method, ''), disburse_reference = NULLIF(p_reference, ''), updated_at = p_now
      FROM (SELECT line, sum(paid)::bigint AS paid FROM shared GROUP BY line) k WHERE r.budget_line_id = k.line
    RETURNING r.activity_id
  ), recorded AS (
    INSERT INTO public.disbursement (id, created_at, updated_at, amount_disbursed, disbursed_at, disbursed_by,
        payment_method, payment_reference, notes, activity_id, fund_request_id)
    SELECT gateway_day_money.new_id(), p_now, p_now, k.paid, p_now, p_user, p_method, p_reference,
           'Monthly fund plan ' || v_key, k.activity_id, p_id FROM shared k
    RETURNING activity_id)
  SELECT array_agg(DISTINCT activity_id) INTO v_activities FROM advanced;
  PERFORM gateway_day_money.project_actuals(v_activities, p_now);
  RETURN 0;
END
$fn$;

-- hold and release.
CREATE OR REPLACE FUNCTION gateway_money_desk.pause_month(p_id varchar, p_reason varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  IF p_reason IS NULL THEN
    UPDATE public.fund_request SET status = 'sent_to_accountant', held_reason = NULL, held_at = NULL, updated_at = p_now
     WHERE id = p_id AND period = 'monthly' AND status = 'held';
  ELSE
    UPDATE public.fund_request SET status = 'held', held_reason = p_reason, held_at = p_now, updated_at = p_now
     WHERE id = p_id AND period = 'monthly' AND status = 'sent_to_accountant';
  END IF;
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the monthly plan');
END
$fn$;

-- return_item, with sync_advances_for_period_request(to_accountant=False).
CREATE OR REPLACE FUNCTION gateway_money_desk.return_month(
  p_id varchar, p_note varchar, p_user varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  UPDATE public.fund_request
     SET status = 'returned_by_accountant', reviewed_by_user_id = p_user, reviewed_at = p_now, review_note = p_note,
         held_reason = NULL, held_at = NULL, updated_at = p_now
   WHERE id = p_id AND period = 'monthly' AND status IN ('sent_to_accountant', 'held');
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the monthly plan');
  UPDATE public.advance_request SET status = 'pending_responsible_confirmation', updated_at = p_now
   WHERE status = 'submitted_to_accountant'
     AND budget_line_id IN (SELECT i.activity_schedule_cost_line_id FROM public.fund_request_item i WHERE i.fund_request_id = p_id);
END
$fn$;

-- ── one advance ─────────────────────────────────────────────────────────────

-- pl_approve_accountability (no reason) and pl_return_accountability.
CREATE OR REPLACE FUNCTION gateway_money_desk.review_accounts(
  p_id varchar, p_user varchar, p_reason varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_status varchar;
  v_activity varchar;
BEGIN
  UPDATE public.advance_request
     SET status = CASE WHEN p_reason IS NULL AND status = 'accountability_pl_pending' THEN 'accountability_pending'
                       WHEN p_reason IS NULL THEN 'reimbursement_submitted'
                       WHEN status = 'accountability_pl_pending' THEN 'disbursed'
                       ELSE 'self_funded_pending_reimbursement' END,
         accountability_pl_approved_at = CASE WHEN p_reason IS NULL THEN p_now ELSE accountability_pl_approved_at END,
         accountability_pl_approved_by = CASE WHEN p_reason IS NULL THEN p_user ELSE accountability_pl_approved_by END,
         last_note = COALESCE(p_reason, last_note), updated_at = p_now
   WHERE id = p_id AND status IN ('accountability_pl_pending', 'reimbursement_pl_pending')
  RETURNING status, activity_id INTO v_status, v_activity;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the accountability is not in a state for this';
  END IF;
  PERFORM gateway_day_money.project_actuals(ARRAY[v_activity], p_now);
  RETURN v_status;
END
$fn$;

-- verify_return.
CREATE OR REPLACE FUNCTION gateway_money_desk.verify_return(p_id varchar, p_user varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  UPDATE public.advance_request SET return_verified_at = p_now, return_verified_by_user_id = p_user, updated_at = p_now
   WHERE id = p_id AND status = 'accountability_pending' AND COALESCE(returned_amount, 0) <> 0;
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the returned amount');
END
$fn$;

-- approve_accountability: settled, or an overspend on to reimbursement.
CREATE OR REPLACE FUNCTION gateway_money_desk.clear_accounts(p_id varchar, p_settled boolean, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE v_activity varchar;
BEGIN
  UPDATE public.advance_request
     SET status = CASE WHEN p_settled THEN 'accounted' ELSE 'reimbursement_submitted' END,
         accountability_reviewed_at = p_now, updated_at = p_now
   WHERE id = p_id AND status = 'accountability_pending'
  RETURNING activity_id INTO v_activity;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the accountability is not in a state for this';
  END IF;
  PERFORM gateway_day_money.project_actuals(ARRAY[v_activity], p_now);
  IF p_settled THEN
    PERFORM gateway_day_money.settle_accounts(v_activity, p_now);
  END IF;
END
$fn$;

-- reimburse, with the NetSuite ID the accountant types beside it. The amount
-- can only be what is due.
CREATE OR REPLACE FUNCTION gateway_money_desk.reimburse(
  p_id varchar, p_amount bigint, p_netsuite varchar, p_user varchar, p_method varchar, p_reference varchar,
  p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE v_activity varchar;
BEGIN
  UPDATE public.advance_request
     SET reimbursed_amount = p_amount, reimbursed_at = p_now, reimbursed_by_user_id = p_user, reimburse_method = p_method,
         reimburse_reference = p_reference, accountability_netsuite_id = p_netsuite, status = 'reimbursement_disbursed',
         updated_at = p_now
   WHERE id = p_id AND status = 'reimbursement_submitted' AND p_amount > 0
     AND p_amount = COALESCE(accounted_amount, 0) + COALESCE(returned_amount, 0)
       - COALESCE(disbursed_amount, CASE WHEN advance_type = 'self_funded' THEN 0 ELSE COALESCE(amount, 0) END)
  RETURNING activity_id INTO v_activity;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the claim is not in a state for this';
  END IF;
  PERFORM gateway_day_money.project_actuals(ARRAY[v_activity], p_now);
END
$fn$;

-- ── partners ────────────────────────────────────────────────────────────────

-- confirm_invoice (no reason) and return_invoice, which frees its items.
CREATE OR REPLACE FUNCTION gateway_money_desk.review_invoice(
  p_id varchar, p_user varchar, p_reason text, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  IF p_reason IS NULL THEN
    UPDATE public.partner_invoice SET status = 'confirmed_by_pl', pl_confirmed_by = p_user, pl_confirmed_at = p_now, updated_at = p_now
     WHERE id = p_id AND status = 'submitted_to_pl';
  ELSE
    UPDATE public.partner_invoice SET status = 'returned_by_pl', pl_note = p_reason, updated_at = p_now
     WHERE id = p_id AND status = 'submitted_to_pl';
  END IF;
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the invoice');
  IF p_reason IS NOT NULL THEN
    DELETE FROM public.partner_invoice_item WHERE invoice_id = p_id;
  END IF;
END
$fn$;

-- An invoice whose work was cancelled after the lead confirmed it, taken off
-- the payable list by the accountant. Its pieces are freed, so work that was
-- done can go on a new invoice. An invoice with any payment on it, or with no
-- cancelled work, is left as it is.
CREATE OR REPLACE FUNCTION gateway_money_desk.void_invoice(p_id varchar, p_reason text, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  UPDATE public.partner_invoice i SET status = 'voided', pl_note = p_reason, updated_at = p_now
   WHERE i.id = p_id AND i.status = 'confirmed_by_pl' AND btrim(p_reason) <> ''
     AND NOT EXISTS (SELECT 1 FROM public.partner_invoice_item it WHERE it.invoice_id = i.id AND it.payment_id IS NOT NULL)
     AND EXISTS (SELECT 1 FROM public.partner_invoice_item it JOIN public.activity a ON a.id = it.activity_id
                  WHERE it.invoice_id = i.id AND (a.status IN ('cancelled', 'rejected') OR a.deleted_at IS NOT NULL));
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the invoice');
  DELETE FROM public.partner_invoice_item WHERE invoice_id = p_id;
END
$fn$;

-- _pay_partner_locked's writes: the payment, the activity's payment state
-- (left alone for a facilitated session) and the finance log. The table's
-- unique constraint is the last guard against paying an instalment twice.
CREATE OR REPLACE FUNCTION gateway_money_desk.pay_partner(
  p_activity varchar, p_partner varchar, p_type varchar, p_amount bigint, p_method varchar, p_reference varchar,
  p_user varchar, p_notes text, p_facilitated boolean, p_line text, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE v_id varchar := gateway_day_money.new_id();
BEGIN
  IF p_type NOT IN ('advance', 'clearance') OR p_amount <= 0 THEN
    RAISE EXCEPTION 'money desk: not a partner payment';
  END IF;
  INSERT INTO public.partner_payment (id, created_at, updated_at, partner_name, amount_paid, payment_method,
      payment_reference, payment_date, paid_by, notes, activity_id, payment_type)
  VALUES (v_id, p_now, p_now, p_partner, p_amount, p_method, p_reference, p_now, p_user, p_notes, p_activity, p_type);
  IF NOT p_facilitated THEN
    UPDATE public.activity SET payment_status = CASE WHEN p_type = 'advance' THEN 'disbursed' ELSE 'paid' END, updated_at = p_now
     WHERE id = p_activity;
  END IF;
  INSERT INTO public.finance_audit_log (id, created_at, updated_at, event_type, actor_id, actor_role, old_value,
      new_value, "timestamp", activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'partner_payment', p_user, 'Accountant', '', p_line, p_now, p_activity);
  RETURN v_id;
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_money_desk.settle_invoice_item(p_item varchar, p_payment varchar, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.partner_invoice_item SET payment_id = p_payment, updated_at = p_now WHERE id = p_item;
$fn$;

CREATE OR REPLACE FUNCTION gateway_money_desk.settle_invoice(p_id varchar, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  UPDATE public.partner_invoice i SET status = 'paid', updated_at = p_now
   WHERE i.id = p_id AND i.status = 'confirmed_by_pl'
     AND NOT EXISTS (SELECT 1 FROM public.partner_invoice_item it WHERE it.invoice_id = i.id AND it.payment_id IS NULL);
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the invoice');
END
$fn$;

-- ── closure ─────────────────────────────────────────────────────────────────

-- AnalyticsPublishingService.publish.
CREATE OR REPLACE FUNCTION gateway_money_desk.publish(p_activity varchar, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  INSERT INTO public.analytics_publish_record (id, created_at, updated_at, status, published_at, activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'published', p_now, p_activity)
  ON CONFLICT (activity_id) DO UPDATE SET status = 'published', published_at = p_now, updated_at = p_now;
$fn$;

-- ActivityClosureService.close once eligible: the closure, the frozen figures
-- and the timeline. Answers the figures the audit row carries.
CREATE OR REPLACE FUNCTION gateway_money_desk.close_activity(p_activity varchar, p_user varchar, p_now timestamptz)
  RETURNS TABLE(budget bigint, disbursed bigint, spent bigint)
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_partner bigint;
  v_netsuite varchar;
  v_evidence integer;
BEGIN
  UPDATE public.activity SET status = 'closed', updated_at = p_now WHERE id = p_activity;
  INSERT INTO public.activity_closure (id, created_at, updated_at, closed_at, closed_by, status, activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, p_now, p_user, 'closed', p_activity)
  ON CONFLICT (activity_id) DO UPDATE SET closed_at = p_now, closed_by = p_user, status = 'closed', updated_at = p_now;
  SELECT COALESCE(sum(amount), 0) INTO budget FROM public.activity_schedule_cost_line WHERE activity_id = p_activity;
  SELECT COALESCE(sum(amount_paid), 0) INTO v_partner FROM public.partner_payment WHERE activity_id = p_activity;
  SELECT COALESCE(sum(r.disbursed_amount), 0) + COALESCE(sum(r.reimbursed_amount), 0) + v_partner,
         COALESCE(sum(r.accounted_amount), 0) + v_partner
    INTO disbursed, spent FROM public.advance_request r WHERE r.activity_id = p_activity;
  SELECT n.netsuite_expense_id INTO v_netsuite FROM public.netsuite_expense_record n WHERE n.activity_id = p_activity LIMIT 1;
  IF NOT FOUND THEN
    SELECT r.accountability_netsuite_id INTO v_netsuite FROM public.advance_request r
     WHERE r.activity_id = p_activity AND COALESCE(r.accountability_netsuite_id, '') <> '' ORDER BY r.created_at DESC LIMIT 1;
  END IF;
  SELECT count(*) INTO v_evidence FROM public.evidence_record WHERE activity_id = p_activity;
  INSERT INTO public.completed_activity_snapshot AS s (id, created_at, updated_at, final_budget_amount, disbursed_amount,
      actual_spend_amount, netsuite_expense_id, evidence_count, snapshot_taken_at, activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, budget, disbursed, spent, v_netsuite, v_evidence, p_now, p_activity)
  ON CONFLICT (activity_id) DO UPDATE SET final_budget_amount = EXCLUDED.final_budget_amount,
    disbursed_amount = EXCLUDED.disbursed_amount, actual_spend_amount = EXCLUDED.actual_spend_amount,
    netsuite_expense_id = EXCLUDED.netsuite_expense_id, evidence_count = EXCLUDED.evidence_count,
    snapshot_taken_at = p_now, updated_at = p_now;
  INSERT INTO public.activity_timeline_event (id, created_at, updated_at, event_name, actor_id, actor_role, description,
      "timestamp", activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'Closed', p_user, 'System',
      'Activity met all closure checklist conditions and is locked.', p_now, p_activity);
  RETURN NEXT;
END
$fn$;

-- ActivityReopenService.reopen's writes.
CREATE OR REPLACE FUNCTION gateway_money_desk.reopen_activity(
  p_activity varchar, p_user varchar, p_reason text, p_category varchar, p_invalid boolean, p_now timestamptz) RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE n bigint;
BEGIN
  UPDATE public.activity
     SET status = CASE WHEN p_invalid THEN 'returned_by_ia' ELSE 'ia_verified' END,
         ia_verification_status = CASE WHEN p_invalid THEN 'returned' ELSE ia_verification_status END, updated_at = p_now
   WHERE id = p_activity AND status IN ('closed', 'accountant_confirmed', 'ia_verified');
  GET DIAGNOSTICS n = ROW_COUNT;
  PERFORM gateway_money_desk.moved(n, 'the activity');
  INSERT INTO public.activity_reopen_request (id, created_at, updated_at, reopened_by, reason, category, requested_at,
      approved, activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, p_user, p_reason, p_category, p_now, true, p_activity);
  UPDATE public.activity_closure SET status = 'reopened', notes = 'Reopened by ' || p_user || '. Reason: ' || p_reason
   WHERE activity_id = p_activity;
  UPDATE public.analytics_publish_record SET status = 'recalculation_required' WHERE activity_id = p_activity;
  INSERT INTO public.activity_timeline_event (id, created_at, updated_at, event_name, actor_id, actor_role, description,
      "timestamp", activity_id)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'Reopened', p_user, 'Admin',
      'Reopened activity under category: ' || p_category || '. Reason: ' || p_reason, p_now, p_activity);
END
$fn$;

-- reverse_activity_progress: invalidated work gives back the milestone
-- progress it earned. Answers the milestones whose figures move.
CREATE OR REPLACE FUNCTION gateway_money_desk.reverse_credits(p_activity varchar, p_reason varchar, p_now timestamptz)
  RETURNS TABLE(milestone_id varchar)
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  WITH undone AS (
    UPDATE public.hr_milestone_progress_credit SET reversed_at = p_now, reversed_reason = left(p_reason, 255)
     WHERE activity_id = p_activity AND reversed_at IS NULL
    RETURNING rule_id)
  SELECT DISTINCT r.milestone_id::varchar FROM undone u JOIN public.hr_milestone_activity_rule r ON r.id = u.rule_id;
$fn$;

-- ── the country's month ─────────────────────────────────────────────────────

-- _get_or_create_budget: the month's budget, made as a draft when there is
-- none, and locked.
CREATE OR REPLACE FUNCTION gateway_money_desk.open_budget(p_country varchar, p_month varchar, p_fy varchar, p_now timestamptz)
  RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE v_id varchar;
BEGIN
  INSERT INTO public.monthly_work_plan_budget (id, created_at, updated_at, fy, month_key, country_id, generated_at, status,
      program_total, admin_total, total_amount, activity_count, submission_version, country_funding_shortfall, deferred_amount,
      operational_activity_requirement, reference_configuration_missing_count, regional_standard_ceiling, strategic_reserve_requested)
  VALUES (gateway_day_money.new_id(), p_now, p_now, p_fy, p_month, p_country, p_now, 'draft_generated', 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
  ON CONFLICT DO NOTHING;
  SELECT id INTO v_id FROM public.monthly_work_plan_budget WHERE country_id = p_country AND month_key = p_month FOR UPDATE;
  RETURN v_id;
END
$fn$;

-- send_to_rvp: the month's planned cost, frozen beside the copy the RVP
-- decides on. The figures are the save's own; the request can only be the
-- planned work's cost.
CREATE OR REPLACE FUNCTION gateway_money_desk.submit_budget(
  p_id varchar, p_figures jsonb, p_staff jsonb, p_items jsonb, p_user varchar, p_now timestamptz) RETURNS integer
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE b public.monthly_work_plan_budget;
BEGIN
  UPDATE public.monthly_work_plan_budget
     SET program_total = (p_figures ->> 'program')::bigint, total_amount = (p_figures ->> 'program')::bigint,
         operational_activity_requirement = (p_figures ->> 'program')::bigint, admin_total = 0, strategic_reserve_requested = 0,
         activity_count = (p_figures ->> 'activities')::integer, regional_standard_ceiling = (p_figures ->> 'ceiling')::bigint,
         deferred_amount = (p_figures ->> 'deferred')::bigint, country_funding_shortfall = (p_figures ->> 'shortfall')::bigint,
         reference_configuration_missing_count = (p_figures ->> 'missing')::integer, status = 'submitted_to_rvp',
         submitted_at = p_now, submitted_by_user_id = p_user, submission_version = submission_version + 1, updated_at = p_now
   WHERE id = p_id AND status IN ('draft_generated', 'cd_review', 'admin_plan_added', 'returned_by_rvp')
  RETURNING * INTO b;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the month is not in a state for this';
  END IF;
  INSERT INTO public.monthly_budget_submission_snapshot (id, created_at, updated_at, version, fy, month_key, country_id,
      program_total, admin_total, total_amount, activity_count, submitted_at, submitted_by_user_id, staff_rows, line_items,
      admin_lines, monthly_budget_id, country_funding_shortfall, deferred_amount, operational_activity_requirement,
      reference_configuration_missing_count, regional_standard_ceiling, strategic_reserve_requested)
  VALUES (gateway_day_money.new_id(), p_now, p_now, b.submission_version, b.fy, b.month_key, b.country_id, b.program_total, 0,
      b.total_amount, b.activity_count, p_now, p_user, p_staff, p_items, '[]', b.id, b.country_funding_shortfall,
      b.deferred_amount, b.operational_activity_requirement, b.reference_configuration_missing_count,
      b.regional_standard_ceiling, 0);
  RETURN b.submission_version;
END
$fn$;

-- _approve_monthly_strategic_reserve and approve (no reason) or
-- return_budget. Answers the reserve it approved, when the month asked for
-- one, or why it may not be.
CREATE OR REPLACE FUNCTION gateway_money_desk.decide_budget(
  p_id varchar, p_user varchar, p_reason text, p_note text, p_now timestamptz, OUT reserve varchar, OUT refused text)
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE b public.monthly_work_plan_budget; r public.country_strategic_activity_reserve;
BEGIN
  SELECT * INTO b FROM public.monthly_work_plan_budget WHERE id = p_id AND status = 'submitted_to_rvp' FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the month is not in a state for this';
  END IF;
  IF p_reason IS NULL THEN
    SELECT * INTO r FROM public.country_strategic_activity_reserve
     WHERE country = COALESCE(NULLIF(b.country_id, ''), 'Uganda') AND fy = b.fy AND period_key = b.month_key FOR UPDATE;
    IF FOUND THEN
      IF r.opening_reserve + r.approved_additions <> b.strategic_reserve_requested THEN
        refused := 'The monthly strategic reserve record does not match this country envelope. Reconcile it before RVP approval.';
        RETURN;
      ELSIF r.status = 'closed' THEN
        refused := 'A closed strategic reserve cannot be reused.';
        RETURN;
      ELSIF r.status <> 'approved' THEN
        UPDATE public.country_strategic_activity_reserve SET status = 'approved', approved_by = p_user, approved_at = p_now,
          updated_at = p_now WHERE id = r.id;
        reserve := r.id;
      END IF;
    ELSIF b.strategic_reserve_requested <> 0 THEN
      INSERT INTO public.country_strategic_activity_reserve (id, created_at, updated_at, country, fy, period_key, opening_reserve,
          approved_additions, cleared_savings_transferred, amount_committed, amount_disbursed, amount_returned, status,
          approved_by, approved_at, notes)
      VALUES (gateway_day_money.new_id(), p_now, p_now, COALESCE(NULLIF(b.country_id, ''), 'Uganda'), b.fy, b.month_key,
          b.strategic_reserve_requested, 0, 0, 0, 0, 0, 'approved', p_user, p_now,
          'Country monthly envelope ' || b.id || ' version ' || b.submission_version)
      RETURNING id INTO reserve;
    END IF;
  END IF;
  UPDATE public.monthly_work_plan_budget
     SET status = CASE WHEN p_reason IS NULL THEN 'approved_by_rvp' ELSE 'returned_by_rvp' END, rvp_reviewed_at = p_now,
         rvp_reviewed_by_user_id = p_user, rvp_review_note = COALESCE(left(p_note, 512), rvp_review_note), updated_at = p_now
   WHERE id = p_id;
  INSERT INTO public.rvp_approval_decision (id, created_at, updated_at, decision_type, subject_id, subject_label, action, reason,
      decided_by, amount, fy)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'monthly_budget', b.id, 'General Budget ' || b.month_key,
      CASE WHEN p_reason IS NULL THEN 'approve' ELSE 'return' END, left(COALESCE(p_reason, ''), 512), p_user, b.total_amount, b.fy);
END
$fn$;

-- The year's Work Plan sent to the RVP on its annual envelope
-- (work_plan_approval.submit_to_rvp); null once it is approved.
CREATE OR REPLACE FUNCTION gateway_money_desk.submit_annual(
  p_country varchar, p_fy varchar, p_schools integer, p_activities integer, p_staff integer, p_partner integer, p_clusters integer,
  p_monthly jsonb, p_quarterly jsonb, p_user varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  b public.country_annual_budget%ROWTYPE;
  v_program bigint;
BEGIN
  SELECT sum(x::bigint) INTO v_program FROM jsonb_array_elements_text(p_monthly) AS x;
  INSERT INTO public.country_annual_budget (id, created_at, updated_at, fy, country_id, target_schools, target_activities,
      planned_staff_visits, planned_partner_visits, core_package_schools, cluster_activities, special_project_total, admin_total,
      program_total, total_amount, monthly_phasing, quarterly_phasing, prior_year_total, status)
  SELECT gateway_day_money.new_id(), p_now, p_now, p_fy, p_country, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '[]', '[]', 0, 'draft'
   WHERE NOT EXISTS (SELECT 1 FROM public.country_annual_budget x WHERE x.country_id = p_country AND x.fy = p_fy)
  ON CONFLICT DO NOTHING;
  SELECT * INTO b FROM public.country_annual_budget x WHERE x.country_id = p_country AND x.fy = p_fy ORDER BY x.id LIMIT 1 FOR UPDATE;
  IF b.status = 'approved_by_rvp' THEN
    RETURN NULL;
  END IF;
  UPDATE public.country_annual_budget SET target_schools = p_schools, target_activities = p_activities, planned_staff_visits = p_staff,
    planned_partner_visits = p_partner, cluster_activities = p_clusters, program_total = v_program,
    total_amount = v_program + b.admin_total + b.special_project_total, monthly_phasing = p_monthly, quarterly_phasing = p_quarterly,
    rvp_review_note = '', status = 'submitted_to_rvp', submitted_at = p_now, submitted_by_user_id = p_user, updated_at = p_now
   WHERE id = b.id;
  INSERT INTO public.rvp_approval_decision (id, created_at, updated_at, decision_type, subject_id, subject_label, action, reason,
      decided_by, amount, fy)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'annual_work_plan', b.id, 'Country Work Plan FY ' || p_fy, 'submit', '', p_user,
      v_program + b.admin_total + b.special_project_total, p_fy);
  RETURN b.id;
END
$fn$;

CREATE OR REPLACE FUNCTION gateway_money_desk.hold_annual(p_id varchar) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT 1 FROM public.country_annual_budget WHERE id = p_id FOR UPDATE;
$fn$;

-- The RVP's decision on it (rvp_annual_decide): approved without a reason,
-- returned with one. Answers the note as it now stands.
CREATE OR REPLACE FUNCTION gateway_money_desk.decide_annual(p_id varchar, p_user varchar, p_reason text, p_now timestamptz) RETURNS text
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  b public.country_annual_budget%ROWTYPE;
BEGIN
  UPDATE public.country_annual_budget
     SET status = CASE WHEN p_reason IS NULL THEN 'approved_by_rvp' ELSE 'returned_by_rvp' END,
         baseline_locked_at = CASE WHEN p_reason IS NULL THEN p_now ELSE baseline_locked_at END,
         rvp_review_note = CASE WHEN p_reason IS NULL THEN rvp_review_note ELSE left(p_reason, 512) END,
         rvp_reviewed_at = p_now, rvp_reviewed_by_user_id = p_user, updated_at = p_now
   WHERE id = p_id AND status = 'submitted_to_rvp' RETURNING * INTO b;
  PERFORM gateway_money_desk.moved(CASE WHEN FOUND THEN 1 ELSE 0 END, 'annual budget');
  INSERT INTO public.rvp_approval_decision (id, created_at, updated_at, decision_type, subject_id, subject_label, action, reason,
      decided_by, amount, fy)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'annual_budget', b.id, 'Country Annual Budget FY ' || b.fy,
      CASE WHEN p_reason IS NULL THEN 'approve' ELSE 'return' END, left(COALESCE(b.rvp_review_note, ''), 512), p_user, b.total_amount, b.fy);
  RETURN COALESCE(b.rvp_review_note, '');
END
$fn$;

-- The RVP's decision on a Special Project (rvp_project_decision_view,
-- projects.apply_decision): p_status is the stage the decision moves it to,
-- null when it moves nothing. Answers the project's name and its stage before.
CREATE OR REPLACE FUNCTION gateway_money_desk.decide_project(p_id varchar, p_action varchar, p_status varchar, p_user varchar,
  p_reason text, p_now timestamptz, OUT name text, OUT was text) RETURNS record
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  SELECT x.name, x.status INTO name, was FROM public.project x WHERE x.id = p_id AND x.deleted_at IS NULL FOR UPDATE;
  IF NOT FOUND THEN
    RETURN;
  END IF;
  UPDATE public.project x SET status = p_status, status_changed_at = p_now, status_changed_by = p_user, status_reason = p_reason,
    updated_at = p_now WHERE x.id = p_id AND p_status IS NOT NULL AND x.status <> p_status;
  INSERT INTO public.rvp_approval_decision (id, created_at, updated_at, decision_type, subject_id, subject_label, action, reason,
      decided_by, amount, fy)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'special_project', p_id, left(name, 255), p_action, left(p_reason, 512), p_user, 0, '');
END
$fn$;

-- The RVP's strategy note to a Country Director (create_strategy_note).
CREATE OR REPLACE FUNCTION gateway_money_desk.strategy_note(p_user varchar, p_priority varchar, p_scope varchar, p_instruction text,
  p_outcome text, p_director varchar, p_deadline date, p_review date, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_id varchar := gateway_day_money.new_id();
BEGIN
  INSERT INTO public.rvp_strategy_note (id, created_at, updated_at, author_id, priority_label, scope, instruction, expected_outcome,
      responsible_cd_id, deadline, review_date, status)
  VALUES (v_id, p_now, p_now, p_user, p_priority, p_scope, p_instruction, p_outcome, p_director, p_deadline, p_review, 'open');
  INSERT INTO public.rvp_approval_decision (id, created_at, updated_at, decision_type, subject_id, subject_label, action, reason,
      decided_by, amount, fy)
  VALUES (gateway_day_money.new_id(), p_now, p_now, 'strategy_note', v_id, p_priority, 'create', left(p_instruction, 512), p_user, 0, '');
  RETURN v_id;
END
$fn$;

-- amendment_service.approve_amendment, return_amendment and reject_amendment.
-- An approval moves the activity and the lines it already has, then rebuilds
-- the owner's draft requests of the weeks and months left and joined; a
-- request past its draft is never rewritten.
CREATE OR REPLACE FUNCTION gateway_money_desk.review_amendment(p_id varchar, p_status varchar, p_note text, p_user varchar, p_now timestamptz)
  RETURNS void
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  m record;
  b record;
  v_week date;
  v_lines jsonb;
BEGIN
  IF p_status NOT IN ('applied', 'returned', 'rejected') THEN
    RAISE EXCEPTION 'money desk: % is not an amendment decision', p_status;
  END IF;
  SELECT * INTO m FROM public.budget_amendment WHERE id = p_id AND status IN ('submitted', 'under_review') FOR UPDATE;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'money desk: the amendment is not in a state for this';
  END IF;
  IF p_status = 'applied' THEN
    v_week := m.new_date - (EXTRACT(ISODOW FROM m.new_date)::integer - 1);
    SELECT COALESCE(jsonb_agg(l), '[]') INTO v_lines FROM public.activity_schedule_cost_line l WHERE l.activity_id = m.activity_id;
    UPDATE public.activity
       SET scheduled_date = (m.new_date + time '09:00') AT TIME ZONE 'UTC', planned_date = m.new_date,
           fy = COALESCE(NULLIF(m.new_fy, ''), fy), fiscal_year = COALESCE(NULLIF(m.new_fy, ''), fy),
           quarter = COALESCE(NULLIF(m.new_quarter, ''), quarter), month = EXTRACT(MONTH FROM m.new_date)::integer,
           week_start_date = v_week, week_end_date = v_week + 6, updated_at = p_now
     WHERE id = m.activity_id;
    UPDATE public.activity_schedule_cost_line l
       SET planned_date = m.new_date, week_start_date = v_week, week_end_date = v_week + 6,
           month = EXTRACT(MONTH FROM m.new_date)::integer, quarter = a.quarter, fiscal_year = a.fy
      FROM public.activity a WHERE a.id = m.activity_id AND l.activity_id = m.activity_id;
    SELECT v_lines || COALESCE(jsonb_agg(l), '[]') INTO v_lines FROM public.activity_schedule_cost_line l WHERE l.activity_id = m.activity_id;
    FOR b IN SELECT x.responsible_user AS owner, x.week_start_date AS week, max(x.fiscal_year) AS fy
               FROM jsonb_to_recordset(v_lines) AS x(responsible_user varchar, fiscal_year varchar, month integer, week_start_date date)
              WHERE x.responsible_user <> '' AND x.week_start_date IS NOT NULL GROUP BY 1, 2 ORDER BY 1, 2 LOOP
      PERFORM gateway_day_money.refile_week(b.owner, b.week, b.fy, p_now);
    END LOOP;
    FOR b IN SELECT DISTINCT x.responsible_user AS owner, x.fiscal_year AS fy, x.month
               FROM jsonb_to_recordset(v_lines) AS x(responsible_user varchar, fiscal_year varchar, month integer, week_start_date date)
              WHERE x.responsible_user <> '' AND x.fiscal_year <> '' AND x.month IS NOT NULL ORDER BY 1, 2, 3 LOOP
      PERFORM gateway_day_money.refile_month(b.owner, b.fy, b.month, p_now);
    END LOOP;
  END IF;
  UPDATE public.budget_amendment
     SET status = p_status, reviewed_by = p_user, review_note = p_note, updated_at = p_now,
         applied_at = CASE WHEN p_status = 'applied' THEN p_now ELSE applied_at END
   WHERE id = p_id;
END
$fn$;

-- The functions are the gateway's to call; these two only by the others.
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA gateway_money_desk FROM PUBLIC;
GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA gateway_money_desk TO edify_activities_rw;
REVOKE ALL ON FUNCTION gateway_money_desk.moved(bigint, text), gateway_money_desk.hold_lines(varchar[]) FROM edify_activities_rw;
RESET ROLE;

GRANT USAGE ON SCHEMA gateway_money_desk TO edify_activities_rw;
GRANT SELECT (id, fy, country_id, status, submitted_by_user_id) ON country_annual_budget TO edify_activities_rw;
-- The RVP's own dashboard (internal/detailpages/regional.go): what was
-- decided, and how each strategy note stands.
GRANT SELECT (id, created_at, decision_type, subject_label, action, reason, amount) ON rvp_approval_decision TO edify_gateway_ro;
GRANT SELECT (expected_outcome, review_date) ON rvp_strategy_note TO edify_gateway_ro;
GRANT SELECT (category) ON project TO edify_gateway_ro;
