-- Least-privilege role and SECURITY DEFINER functions for the native Go loan
-- ledger writer (Batch 10 — replaces loans.LedgerClient HTTP relay to Django).
--
-- Enforces idempotency_key deduplication on disbursements, repayments, and
-- reversals so duplicated callbacks or retries apply each monetary effect ONCE.
--
-- The functions hold the money rules themselves, so no caller can pass them:
-- a facility never lends more than it received, a loan never pays out more
-- than was approved, a repayment never settles more than is due, and a
-- reversal takes back exactly what its repayment settled. A rule that refuses
-- raises LN001 with words for the person; everything else is a fault.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_loans_ledger_owner') THEN
        CREATE ROLE edify_loans_ledger_owner NOLOGIN NOINHERIT;
    END IF;
END $$;

GRANT USAGE ON SCHEMA public TO edify_loans_ledger_owner;
GRANT SELECT ON bt_funding_facility, bt_mfi_organization, bt_loan_purpose, bt_policy, bt_loan_disbursement_reversal,
    bt_funding_facility_tranche, bt_funding_facility_tranche_reversal, bt_funding_facility_movement,
    bt_funding_facility_movement_reversal TO edify_loans_ledger_owner;
GRANT SELECT (id, deleted_at) ON school TO edify_loans_ledger_owner;
GRANT SELECT (id, school_id, deleted_at) ON activity TO edify_loans_ledger_owner;
-- Money Edify sends a lender: one facility holds it, one row for each amount.
GRANT INSERT ON bt_funding_facility, bt_funding_facility_tranche, bt_funding_facility_tranche_reversal TO edify_loans_ledger_owner;
GRANT UPDATE (updated_at, commitment_amount, approved_amount, status) ON bt_funding_facility TO edify_loans_ledger_owner;
GRANT UPDATE (updated_at, reconciliation_status, confirmed_by, confirmed_at) ON bt_funding_facility_tranche TO edify_loans_ledger_owner;
GRANT SELECT, INSERT, UPDATE ON bt_loan_use_result, bt_purpose_asset_output TO edify_loans_ledger_owner;
GRANT SELECT, INSERT, UPDATE ON
    bt_case,
    bt_finance_referral,
    bt_mfi_loan,
    bt_funding_facility_allocation,
    bt_loan_disbursement,
    bt_loan_repayment_installment,
    bt_repayment_transaction,
    bt_repayment_allocation,
    bt_mfi_membership,
    bt_loan_purpose_allocation,
    bt_enrolment_snapshot,
    bt_loan_verification_requirement,
    bt_loan_impact_assessment
TO edify_loans_ledger_owner;
GRANT SELECT, INSERT ON bt_case_trigger, bt_loan_status_history TO edify_loans_ledger_owner;

CREATE SCHEMA IF NOT EXISTS gateway_loans_ledger AUTHORIZATION edify_loans_ledger_owner;
REVOKE ALL ON SCHEMA gateway_loans_ledger FROM PUBLIC;
GRANT USAGE ON SCHEMA gateway_loans_ledger TO edify_gateway;
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_activities_rw') THEN
        GRANT USAGE ON SCHEMA gateway_loans_ledger TO edify_activities_rw;
    END IF;
END $$;

-- Earlier shapes of functions whose arguments changed.
DROP FUNCTION IF EXISTS gateway_loans_ledger.create_referral(text, text, text, numeric, text, timestamptz, text);
DROP FUNCTION IF EXISTS gateway_loans_ledger.register_loan(text, text, text, numeric, numeric, int, text);

-- ── what the other functions share; nobody outside may call these ──────────

-- net_disbursed is what a loan paid out, less reversed payments.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.net_disbursed(p_loan_id text) RETURNS numeric
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT COALESCE(sum(d.amount), 0) FROM public.bt_loan_disbursement d
    WHERE d.loan_id = p_loan_id
      AND NOT EXISTS (SELECT 1 FROM public.bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id);
$$;

-- net_principal is the principal a loan has repaid, less reversals.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.net_principal(p_loan_id text) RETURNS numeric
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT COALESCE(sum(CASE t.kind WHEN 'reversal' THEN -a.amount ELSE a.amount END), 0)
    FROM public.bt_repayment_allocation a JOIN public.bt_repayment_transaction t ON t.id = a.transaction_id
    WHERE t.loan_id = p_loan_id AND a.component = 'principal';
$$;

-- facility_available is what a facility can still lend from one source:
-- 'original' is the money received, 'recovered' the principal schools paid
-- back into a revolving facility. Reserved money counts as used.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.facility_available(p_facility_id text, p_source text) RETURNS numeric
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
    SELECT CASE p_source
      WHEN 'original' THEN COALESCE((SELECT sum(t.amount) FROM public.bt_funding_facility_tranche t WHERE t.facility_id = p_facility_id
          AND t.reconciliation_status <> 'awaiting_lender' AND NOT EXISTS (SELECT 1 FROM public.bt_funding_facility_tranche_reversal r WHERE r.tranche_id = t.id)), 0)
      WHEN 'recovered' THEN CASE WHEN (SELECT f.revolving FROM public.bt_funding_facility f WHERE f.id = p_facility_id)
          THEN COALESCE((SELECT sum(gateway_loans_ledger.net_principal(l.id)) FROM public.bt_mfi_loan l WHERE l.facility_id = p_facility_id), 0)
          ELSE 0 END
      ELSE 0 END
    - COALESCE((SELECT sum(CASE a.status WHEN 'released' THEN u.paid ELSE GREATEST(a.amount, u.paid) END)
        FROM public.bt_funding_facility_allocation a
        CROSS JOIN LATERAL (SELECT COALESCE(sum(d.amount), 0) AS paid FROM public.bt_loan_disbursement d WHERE d.allocation_id = a.id
          AND NOT EXISTS (SELECT 1 FROM public.bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)) u
        WHERE a.facility_id = p_facility_id AND a.capital_source = p_source), 0)
    - COALESCE((SELECT sum(m.amount) FROM public.bt_funding_facility_movement m WHERE m.facility_id = p_facility_id AND m.capital_source = p_source
        AND NOT EXISTS (SELECT 1 FROM public.bt_funding_facility_movement_reversal r WHERE r.movement_id = m.id)), 0);
$$;

-- note_status writes one line of a loan's status history.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.note_status(
    p_loan_id text, p_dimension text, p_before text, p_after text, p_reason text, p_actor text
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF p_before = p_after THEN
        RETURN;
    END IF;
    INSERT INTO public.bt_loan_status_history (
        id, loan_id, dimension, previous_value, new_value, reason, changed_by, effective_at, created_at, updated_at
    ) VALUES (
        'lsh_' || substr(md5(p_loan_id || p_dimension || p_after || random()::text || clock_timestamp()::text), 1, 22),
        p_loan_id, p_dimension, p_before, p_after, p_reason, p_actor, NOW(), NOW(), NOW()
    );
END;
$$;

-- paid_out brings a loan's own record in line with the money it paid out:
-- its amount, date and state, the check of how the money was used, and the
-- impact assessment that follows.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.paid_out(p_loan_id text, p_actor text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_before text;
    v_case   text;
    v_days   int;
    v_first  date;
    v_check  int;
    v_impact text;
BEGIN
    SELECT l.status, l.case_id, p.follow_up_days INTO v_before, v_case, v_days
    FROM public.bt_mfi_loan l JOIN public.bt_loan_purpose p ON p.id = l.purpose_id WHERE l.id = p_loan_id;
    SELECT min(d.disbursed_on) INTO v_first FROM public.bt_loan_disbursement d WHERE d.loan_id = p_loan_id
      AND NOT EXISTS (SELECT 1 FROM public.bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id);
    v_impact := CASE WHEN v_first + v_days <= CURRENT_DATE THEN 'due' ELSE 'not_due' END;
    UPDATE public.bt_mfi_loan SET
        disbursed_amount = gateway_loans_ledger.net_disbursed(p_loan_id),
        disbursement_date = v_first,
        disbursement_confirmed_at = COALESCE(disbursement_confirmed_at, NOW()),
        status = CASE status WHEN 'processing' THEN 'disbursed' ELSE status END,
        impact_status = CASE impact_status WHEN 'not_due' THEN v_impact ELSE impact_status END,
        updated_at = NOW()
    WHERE id = p_loan_id;
    IF v_before = 'processing' THEN
        PERFORM gateway_loans_ledger.note_status(p_loan_id, 'lifecycle', v_before, 'disbursed', 'The loan was paid out', p_actor);
    END IF;
    -- The year that holds the payout: it starts in October.
    SELECT p.loan_use_verification_days INTO v_check FROM public.bt_policy p
    WHERE p.active AND p.fy = (EXTRACT(YEAR FROM v_first)::int + CASE WHEN EXTRACT(MONTH FROM v_first) >= 10 THEN 1 ELSE 0 END)::text LIMIT 1;
    IF NOT EXISTS (SELECT 1 FROM public.bt_loan_verification_requirement WHERE loan_id = p_loan_id) THEN
        INSERT INTO public.bt_loan_verification_requirement (id, loan_id, due_date, status, created_at, updated_at)
        VALUES ('lvr_' || substr(md5(p_loan_id), 1, 22), p_loan_id, v_first + COALESCE(v_check, 60), 'needs_scheduling', NOW(), NOW());
    END IF;
    IF NOT EXISTS (SELECT 1 FROM public.bt_loan_impact_assessment WHERE loan_id = p_loan_id) THEN
        INSERT INTO public.bt_loan_impact_assessment (
            id, loan_id, due_date, baseline_indicators, follow_up_indicators, classification, narrative, ia_status, ia_note,
            evidence_references, limitations, created_at, updated_at
        ) VALUES (
            'lia_' || substr(md5(p_loan_id), 1, 22), p_loan_id, v_first + v_days, '{}', '{}', v_impact, '', 'pending', '', '[]', '', NOW(), NOW()
        );
    END IF;
    UPDATE public.bt_case SET status = 'monitoring', updated_at = NOW()
    WHERE id = v_case AND status IN ('recommended', 'triage', 'active');
END;
$$;

-- ── the lender's workflow ──────────────────────────────────────────────────

CREATE OR REPLACE FUNCTION gateway_loans_ledger.create_referral(
    p_case_id text, p_mfi_id text, p_purpose_id text,
    p_amount numeric, p_currency text, p_intended_use text, p_consent timestamptz, p_actor text
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id text := 'ref_' || substr(md5(p_case_id || ':' || p_mfi_id || ':' || clock_timestamp()::text), 1, 22);
BEGIN
    INSERT INTO public.bt_finance_referral (
        id, case_id, mfi_id, purpose_id, requested_amount, currency,
        intended_use, consent_recorded_at, status, referred_by, referred_at,
        decision_reason, source, environment, created_at, updated_at
    ) VALUES (
        v_id, p_case_id, p_mfi_id, p_purpose_id, p_amount, p_currency,
        COALESCE(p_intended_use, ''), p_consent, 'sent', p_actor, NOW(),
        '', 'gateway', 'production', NOW(), NOW()
    );
    RETURN v_id;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.register_loan(
    p_referral_id text, p_external_ref text, p_officer_ref text,
    p_approved numeric, p_requested numeric, p_currency text, p_term_months int, p_frequency text, p_actor text
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id         text;
    v_actor      text := COALESCE(NULLIF(p_actor, ''), 'system');
    v_school_id  text;
    v_mfi_id     text;
    v_case_id    text;
    v_purpose_id text;
BEGIN
    SELECT c.school_id, r.mfi_id, r.case_id, r.purpose_id
      INTO v_school_id, v_mfi_id, v_case_id, v_purpose_id
    FROM public.bt_finance_referral r JOIN public.bt_case c ON c.id = r.case_id
    WHERE r.id = p_referral_id AND r.deleted_at IS NULL FOR UPDATE OF r;
    IF v_school_id IS NULL THEN
        RAISE EXCEPTION 'loans: referral % not found', p_referral_id;
    END IF;
    SELECT l.id INTO v_id FROM public.bt_mfi_loan l
    WHERE l.referral_id = p_referral_id AND l.external_loan_reference = p_external_ref AND l.deleted_at IS NULL
    LIMIT 1;
    IF v_id IS NOT NULL THEN
        -- Registering it again only hands it to another officer, before it is paid out.
        UPDATE public.bt_mfi_loan SET assigned_officer_reference = p_officer_ref, updated_at = NOW()
        WHERE id = v_id AND status = 'processing' AND COALESCE(p_officer_ref, '') NOT IN ('', assigned_officer_reference);
        RETURN v_id;
    END IF;
    v_id := 'ln_' || substr(md5(p_referral_id || ':' || p_external_ref || ':' || clock_timestamp()::text), 1, 22);
    INSERT INTO public.bt_mfi_loan (
        id, referral_id, school_id, mfi_id, case_id, purpose_id, external_loan_reference,
        assigned_officer_reference, requested_amount, approved_amount, approved_at, term_months,
        currency, repayment_frequency, status, registered_by, submitted_by, submitted_at,
        salesforce_status, salesforce_confirmation_note, salesforce_return_note, salesforce_return_reason,
        ia_validation_status, ia_return_reason, impact_status, default_reason,
        source, environment, created_at, updated_at
    ) VALUES (
        v_id, p_referral_id, v_school_id, v_mfi_id, v_case_id, v_purpose_id, p_external_ref,
        COALESCE(p_officer_ref, ''), NULLIF(p_requested, 0), p_approved, NOW(), NULLIF(p_term_months, 0),
        p_currency, p_frequency, 'processing', v_actor, v_actor, NOW(),
        'pending', '', '', '',
        'pending', '', 'not_due', '',
        'gateway', 'production', NOW(), NOW()
    );
    UPDATE public.bt_finance_referral SET status = 'approved', mfi_decided_by = COALESCE(mfi_decided_by, v_actor),
        mfi_decided_at = COALESCE(mfi_decided_at, NOW()), updated_at = NOW()
    WHERE id = p_referral_id AND status NOT IN ('approved', 'declined', 'withdrawn');
    PERFORM gateway_loans_ledger.note_status(v_id, 'lifecycle', '', 'processing', 'The lender registered the loan', v_actor);
    PERFORM gateway_loans_ledger.note_status(v_id, 'salesforce', '', 'pending', 'Salesforce confirmation required', v_actor);
    RETURN v_id;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.reserve_facility(
    p_facility_id text, p_loan_id text, p_amount numeric, p_key text, p_actor text
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id        text;
    v_facility  public.bt_funding_facility%ROWTYPE;
    v_loan      public.bt_mfi_loan%ROWTYPE;
    v_original  numeric;
    v_recovered numeric;
    v_source    text;
BEGIN
    -- One reservation at a time reads and changes a facility's balance.
    SELECT * INTO v_facility FROM public.bt_funding_facility WHERE id = p_facility_id FOR UPDATE;
    SELECT * INTO v_loan FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF v_facility.id IS NULL OR v_loan.id IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The facility or the loan was not found.';
    END IF;
    SELECT id INTO v_id FROM public.bt_funding_facility_allocation WHERE idempotency_key = p_key LIMIT 1;
    IF v_id IS NOT NULL THEN
        RETURN v_id;
    END IF;
    IF v_facility.status <> 'active' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This facility is not open for lending.';
    ELSIF v_facility.mfi_id <> v_loan.mfi_id THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This facility belongs to another lender.';
    ELSIF v_facility.currency <> v_loan.currency THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The facility and the loan are in different currencies.';
    ELSIF v_loan.status <> 'processing' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Money can be set aside only before the loan is paid out.';
    ELSIF p_amount IS NULL OR p_amount <= 0 OR v_loan.approved_amount IS NULL OR p_amount > v_loan.approved_amount THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The amount set aside must be above zero and no more than the approved amount.';
    ELSIF EXISTS (SELECT 1 FROM public.bt_funding_facility_allocation WHERE loan_id = p_loan_id) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan already has money set aside.';
    END IF;
    v_original := gateway_loans_ledger.facility_available(p_facility_id, 'original');
    v_recovered := gateway_loans_ledger.facility_available(p_facility_id, 'recovered');
    v_source := CASE WHEN v_original >= p_amount THEN 'original' WHEN v_recovered >= p_amount THEN 'recovered' END;
    IF v_source IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = format('%s has %s %s left to lend. Record the money received first, or choose another source.',
            v_facility.name, v_facility.currency, trim(to_char(GREATEST(v_original, v_recovered, 0), 'FM999,999,999,999,990')));
    END IF;
    v_id := 'fal_' || substr(md5(p_facility_id || ':' || p_loan_id || ':' || p_key), 1, 22);
    INSERT INTO public.bt_funding_facility_allocation (
        id, facility_id, loan_id, amount, status, idempotency_key,
        reserved_by, reserved_at, release_reason, capital_source,
        created_at, updated_at
    ) VALUES (
        v_id, p_facility_id, p_loan_id, p_amount, 'reserved', p_key,
        COALESCE(NULLIF(p_actor, ''), 'system'), NOW(), '', v_source,
        NOW(), NOW()
    );
    UPDATE public.bt_mfi_loan SET facility_id = p_facility_id, updated_at = NOW() WHERE id = p_loan_id;
    RETURN v_id;
END;
$$;

-- post_disbursement records money a lender paid out. Without an allocation
-- it is the lender's own money, which only add_loan may say.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.post_disbursement(
    p_loan_id text, p_key text, p_ext_ref text, p_bank_ref text,
    p_amount numeric, p_seq int, p_disbursed date, p_value date, p_actor text
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id    text;
    v_loan  public.bt_mfi_loan%ROWTYPE;
    v_alloc public.bt_funding_facility_allocation%ROWTYPE;
    v_paid  numeric;
BEGIN
    SELECT * INTO v_loan FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF v_loan.id IS NULL THEN
        RAISE EXCEPTION 'loans: loan % not found', p_loan_id;
    END IF;
    SELECT id INTO v_id FROM public.bt_loan_disbursement WHERE idempotency_key = p_key LIMIT 1;
    IF v_id IS NOT NULL THEN
        RETURN v_id;
    END IF;
    SELECT * INTO v_alloc FROM public.bt_funding_facility_allocation
    WHERE loan_id = p_loan_id AND status <> 'released' FOR UPDATE;
    IF v_alloc.id IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'No money is set aside for this loan. Choose the facility it is paid from first.';
    END IF;
    v_paid := gateway_loans_ledger.net_disbursed(p_loan_id);
    IF p_amount IS NULL OR p_amount <= 0 OR v_paid + p_amount > LEAST(v_alloc.amount, v_loan.approved_amount) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The payment is more than was approved and set aside for this loan.';
    ELSIF p_disbursed > CURRENT_DATE + 1 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'A payment cannot be dated in the future.';
    END IF;
    v_id := 'dsb_' || substr(md5(p_loan_id || ':' || p_key), 1, 22);
    INSERT INTO public.bt_loan_disbursement (
        id, loan_id, allocation_id, sequence, external_reference, idempotency_key,
        amount, disbursed_on, value_date, bank_reference, confirmed_by, confirmed_at,
        capital_source, created_at, updated_at
    ) VALUES (
        v_id, p_loan_id, v_alloc.id, p_seq, p_ext_ref, p_key,
        p_amount, p_disbursed, p_value, COALESCE(p_bank_ref, ''), p_actor, NOW(),
        v_alloc.capital_source, NOW(), NOW()
    );
    IF v_paid + p_amount = v_alloc.amount THEN
        UPDATE public.bt_funding_facility_allocation SET status = 'consumed', updated_at = NOW() WHERE id = v_alloc.id;
    END IF;
    PERFORM gateway_loans_ledger.paid_out(p_loan_id, p_actor);
    RETURN v_id;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.post_schedule(
    p_loan_id text, p_version int, p_rows jsonb, p_actor text
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_item jsonb;
BEGIN
    PERFORM 1 FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'loans: loan % not found', p_loan_id;
    ELSIF EXISTS (SELECT 1 FROM public.bt_loan_repayment_installment WHERE loan_id = p_loan_id AND schedule_version = p_version) THEN
        RETURN;
    ELSIF (SELECT COALESCE(sum((x->>'principal')::numeric), 0) FROM jsonb_array_elements(p_rows) x) <> gateway_loans_ledger.net_disbursed(p_loan_id) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The repayment schedule must return exactly what was paid out.';
    END IF;
    FOR v_item IN SELECT * FROM jsonb_array_elements(p_rows) LOOP
        INSERT INTO public.bt_loan_repayment_installment (
            id, loan_id, schedule_version, installment_number, due_date,
            principal_due, interest_due, fee_due, created_by, created_at, updated_at
        ) VALUES (
            'ins_' || substr(md5(p_loan_id || ':' || p_version::text || ':' || (v_item->>'number')), 1, 22),
            p_loan_id, p_version, (v_item->>'number')::int, (v_item->>'due_date')::date,
            (v_item->>'principal')::numeric, (v_item->>'interest')::numeric, (v_item->>'fee')::numeric,
            COALESCE(NULLIF(p_actor, ''), 'system'), NOW(), NOW()
        );
    END LOOP;
    UPDATE public.bt_mfi_loan SET maturity_date = (SELECT max((x->>'due_date')::date) FROM jsonb_array_elements(p_rows) x), updated_at = NOW()
    WHERE id = p_loan_id;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.post_repayment(
    p_loan_id text, p_key text, p_ext_ref text, p_evidence text,
    p_amount numeric, p_received date, p_value date, p_allocs jsonb, p_actor text
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id     text;
    v_before text;
    v_after  text;
    v_item   jsonb;
BEGIN
    SELECT status INTO v_before FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF v_before IS NULL THEN
        RAISE EXCEPTION 'loans: loan % not found', p_loan_id;
    END IF;
    SELECT id INTO v_id FROM public.bt_repayment_transaction WHERE idempotency_key = p_key LIMIT 1;
    IF v_id IS NOT NULL THEN
        RETURN v_id;
    END IF;
    IF gateway_loans_ledger.net_disbursed(p_loan_id) <= 0 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan has not been paid out yet.';
    ELSIF p_amount IS NULL OR p_amount <= 0
       OR (SELECT COALESCE(sum((x->>'amount')::numeric), 0) FROM jsonb_array_elements(p_allocs) x) > p_amount THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The payment is split into more than was received.';
    ELSIF p_received > CURRENT_DATE + 1 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'A payment cannot be dated in the future.';
    ELSIF p_value < (SELECT min(d.value_date) FROM public.bt_loan_disbursement d WHERE d.loan_id = p_loan_id
        AND NOT EXISTS (SELECT 1 FROM public.bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'A payment cannot be dated before the loan was paid out.';
    ELSIF EXISTS (SELECT 1 FROM public.bt_repayment_transaction WHERE loan_id = p_loan_id AND external_reference = p_ext_ref) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'A payment with this reference is already recorded for this loan.';
    END IF;
    v_id := 'rep_' || substr(md5(p_loan_id || ':' || p_key), 1, 22);
    INSERT INTO public.bt_repayment_transaction (
        id, loan_id, kind, external_reference, idempotency_key,
        amount, received_on, value_date, evidence_reference,
        posted_by, posted_at, reason, created_at, updated_at
    ) VALUES (
        v_id, p_loan_id, 'payment', p_ext_ref, p_key,
        p_amount, p_received, p_value, COALESCE(p_evidence, ''),
        p_actor, NOW(), '', NOW(), NOW()
    );
    FOR v_item IN SELECT * FROM jsonb_array_elements(p_allocs) LOOP
        INSERT INTO public.bt_repayment_allocation (
            id, transaction_id, installment_id, component, amount, created_at, updated_at
        ) VALUES (
            'ral_' || substr(md5(v_id || ':' || (v_item->>'installment_id') || ':' || (v_item->>'component')), 1, 22),
            v_id, v_item->>'installment_id', v_item->>'component', (v_item->>'amount')::numeric, NOW(), NOW()
        );
    END LOOP;
    IF EXISTS (
        SELECT 1 FROM public.bt_repayment_allocation mine JOIN public.bt_loan_repayment_installment i ON i.id = mine.installment_id
        WHERE mine.transaction_id = v_id AND (i.loan_id <> p_loan_id OR mine.component <> 'penalty' AND
          (SELECT sum(CASE t.kind WHEN 'reversal' THEN -a.amount ELSE a.amount END) FROM public.bt_repayment_allocation a
             JOIN public.bt_repayment_transaction t ON t.id = a.transaction_id
           WHERE a.installment_id = i.id AND a.component = mine.component)
          > CASE mine.component WHEN 'principal' THEN i.principal_due WHEN 'interest' THEN i.interest_due ELSE i.fee_due END)) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The payment settles more than an installment asks for. Open the loan again and retry.';
    END IF;
    v_after := CASE WHEN gateway_loans_ledger.net_principal(p_loan_id) >= gateway_loans_ledger.net_disbursed(p_loan_id) THEN 'repaid'
        WHEN v_before = 'disbursed' THEN 'active' ELSE v_before END;
    UPDATE public.bt_mfi_loan SET status = v_after, last_repayment_data_date = GREATEST(COALESCE(last_repayment_data_date, p_value), p_value),
        updated_at = NOW() WHERE id = p_loan_id;
    PERFORM gateway_loans_ledger.note_status(p_loan_id, 'lifecycle', v_before, v_after,
        CASE v_after WHEN 'repaid' THEN 'The last of the loan was repaid' ELSE 'Repayment began' END, p_actor);
    RETURN v_id;
END;
$$;

-- reverse_repayment takes a payment back with everything it settled. The
-- original stays, and the reversal counts from today.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.reverse_repayment(
    p_tx_id text, p_key text, p_reason text, p_ext_ref text, p_evidence text, p_actor text
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id     text;
    v_tx     public.bt_repayment_transaction%ROWTYPE;
    v_before text;
    v_after  text;
    v_on     date;
BEGIN
    SELECT * INTO v_tx FROM public.bt_repayment_transaction WHERE id = p_tx_id;
    IF v_tx.id IS NULL THEN
        RAISE EXCEPTION 'loans: transaction % not found', p_tx_id;
    END IF;
    SELECT status INTO v_before FROM public.bt_mfi_loan WHERE id = v_tx.loan_id FOR UPDATE;
    SELECT id INTO v_id FROM public.bt_repayment_transaction WHERE idempotency_key = p_key LIMIT 1;
    IF v_id IS NOT NULL THEN
        RETURN v_id;
    END IF;
    IF v_tx.kind <> 'payment' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Only a payment can be reversed.';
    ELSIF EXISTS (SELECT 1 FROM public.bt_repayment_transaction WHERE reversal_of_id = p_tx_id) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This payment is already reversed.';
    ELSIF COALESCE(trim(p_reason), '') = '' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Say why the payment is reversed.';
    END IF;
    v_on := GREATEST(CURRENT_DATE, v_tx.value_date);
    v_id := 'rev_' || substr(md5(p_tx_id || ':' || p_key), 1, 22);
    INSERT INTO public.bt_repayment_transaction (
        id, loan_id, kind, external_reference, idempotency_key,
        amount, received_on, value_date, evidence_reference,
        posted_by, posted_at, reason, reversal_of_id, created_at, updated_at
    ) VALUES (
        v_id, v_tx.loan_id, 'reversal', p_ext_ref, p_key,
        v_tx.amount, v_on, v_on, COALESCE(p_evidence, ''),
        p_actor, NOW(), p_reason, p_tx_id, NOW(), NOW()
    );
    INSERT INTO public.bt_repayment_allocation (id, transaction_id, installment_id, component, amount, created_at, updated_at)
    SELECT 'ral_' || substr(md5(v_id || ':' || a.installment_id || ':' || a.component), 1, 22), v_id, a.installment_id, a.component, a.amount, NOW(), NOW()
    FROM public.bt_repayment_allocation a WHERE a.transaction_id = p_tx_id;
    v_after := CASE v_before WHEN 'repaid' THEN 'active' ELSE v_before END;
    UPDATE public.bt_mfi_loan SET status = v_after, updated_at = NOW() WHERE id = v_tx.loan_id;
    PERFORM gateway_loans_ledger.note_status(v_tx.loan_id, 'lifecycle', v_before, v_after, 'A repayment was reversed: ' || p_reason, p_actor);
    RETURN v_id;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.set_officer_reference(
    p_mfi_id text, p_user_id text, p_ref text
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    UPDATE public.bt_mfi_membership
    SET officer_reference = p_ref, updated_at = NOW()
    WHERE mfi_id = p_mfi_id AND user_id = p_user_id;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.set_purpose_plan(
    p_loan_id text, p_lines jsonb, p_actor text
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_item jsonb;
BEGIN
    FOR v_item IN SELECT * FROM jsonb_array_elements(p_lines) LOOP
        INSERT INTO public.bt_loan_purpose_allocation (
            id, loan_id, purpose_id, planned_amount, intended_output, status, recorded_by, verification_note, created_at, updated_at
        ) VALUES (
            'pal_' || substr(md5(p_loan_id || ':' || (v_item->>'purpose_id')), 1, 22),
            p_loan_id, v_item->>'purpose_id', (v_item->>'amount')::numeric,
            COALESCE(v_item->>'intended_output', ''), 'planned', COALESCE(NULLIF(p_actor, ''), 'system'), '', NOW(), NOW()
        )
        ON CONFLICT (id) DO UPDATE
        SET planned_amount = EXCLUDED.planned_amount, intended_output = EXCLUDED.intended_output, updated_at = NOW()
        WHERE bt_loan_purpose_allocation.status = 'planned';
    END LOOP;
END;
$$;

CREATE OR REPLACE FUNCTION gateway_loans_ledger.record_enrolment_baseline(
    p_loan_id text, p_learners int, p_as_of date, p_cohort text, p_evidence text, p_actor text
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    INSERT INTO public.bt_enrolment_snapshot (
        id, loan_id, kind, learner_count, as_of_date, cohort_definition,
        evidence_reference, status, reported_by, created_at, updated_at
    ) VALUES (
        'enr_' || substr(md5(p_loan_id || ':baseline:' || p_as_of::text), 1, 22),
        p_loan_id, 'baseline', p_learners, p_as_of, COALESCE(p_cohort, ''),
        COALESCE(p_evidence, ''), 'reported', COALESCE(NULLIF(p_actor, ''), 'system'), NOW(), NOW()
    )
    ON CONFLICT DO NOTHING;
END;
$$;

-- ── a loan the lender has already given ────────────────────────────────────

-- add_loan records a loan that was approved and paid out, whole or not at
-- all: the school's support record if it has none, the loan with its true
-- dates, where the money came from, the payout, the schedule, what it is for
-- and how many learners the school had. Everything the record can work out is
-- worked out here.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.add_loan(p jsonb, p_actor text) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_id       text := 'ln_' || substr(md5(p_actor || random()::text || clock_timestamp()::text), 1, 22);
    v_mfi      text := p->>'mfi_id';
    v_school   text := p->>'school_id';
    v_ref      text := p->>'reference';
    v_facility text := NULLIF(p->>'facility_id', '');
    v_amount   numeric := (p->>'amount')::numeric;
    v_approved date := (p->>'approved_on')::date;
    v_paid     date := (p->>'paid_on')::date;
    v_case     text;
    v_new_case boolean := false;
    -- A loan of the lender's that was being processed is now paid out.
    v_waiting  text := NULLIF(p->>'loan_id', '');
    v_referral text;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM public.bt_mfi_organization WHERE id = v_mfi AND active AND deleted_at IS NULL) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Your organization is not active. Ask Edify to open it.';
    END IF;
    PERFORM 1 FROM public.school WHERE id = v_school AND deleted_at IS NULL;
    IF NOT FOUND THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Choose the school again.';
    ELSIF v_amount IS NULL OR v_amount <= 0 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The amount must be above zero.';
    ELSIF v_paid > CURRENT_DATE + 1 OR v_approved > v_paid THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'A loan is approved before it is paid out, and neither can be in the future.';
    ELSIF EXISTS (SELECT 1 FROM public.bt_mfi_loan WHERE mfi_id = v_mfi AND external_loan_reference = v_ref AND id IS DISTINCT FROM v_waiting) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'You already have a loan with this number.';
    END IF;
    IF v_waiting IS NOT NULL THEN
        PERFORM 1 FROM public.bt_mfi_loan WHERE id = v_waiting AND mfi_id = v_mfi AND school_id = v_school AND status = 'processing' AND deleted_at IS NULL FOR UPDATE;
        IF NOT FOUND THEN
            RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan is not waiting to be paid out.';
        ELSIF EXISTS (SELECT 1 FROM public.bt_loan_disbursement WHERE loan_id = v_waiting)
            OR EXISTS (SELECT 1 FROM public.bt_funding_facility_allocation WHERE loan_id = v_waiting)
            OR EXISTS (SELECT 1 FROM public.bt_loan_repayment_installment WHERE loan_id = v_waiting) THEN
            RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan already has its own plan. Pay it out from its application.';
        END IF;
        IF EXISTS (SELECT 1 FROM public.bt_loan_purpose_allocation a WHERE a.loan_id = v_waiting
            AND a.purpose_id NOT IN (SELECT x->>'purpose_id' FROM jsonb_array_elements(p->'purposes') x)) THEN
            RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan was agreed for something else. Keep what it is for as it was agreed.';
        END IF;
        v_id := v_waiting;
    END IF;
    -- A school has one open support record; two loans at once share it.
    PERFORM pg_advisory_xact_lock(hashtext('bt-case:' || v_school));
    SELECT id INTO v_case FROM public.bt_case WHERE school_id = v_school AND deleted_at IS NULL AND status <> 'closed'
    ORDER BY created_at LIMIT 1 FOR UPDATE;
    IF v_case IS NULL THEN
        v_new_case := true;
        v_case := 'cas_' || substr(md5(v_id), 1, 22);
        INSERT INTO public.bt_case (id, school_id, status, opened_fy, triage_decision, triage_reason, closure_reason, source, environment, created_at, updated_at)
        VALUES (v_case, v_school, 'monitoring', (EXTRACT(YEAR FROM v_paid)::int + CASE WHEN EXTRACT(MONTH FROM v_paid) >= 10 THEN 1 ELSE 0 END)::text,
            '', '', '', 'gateway', 'production', NOW(), NOW());
    END IF;
    -- The school Edify sent the lender for this loan, when it accepted it.
    SELECT r.id INTO v_referral FROM public.bt_finance_referral r WHERE r.case_id = v_case AND r.mfi_id = v_mfi AND r.status = 'accepted' AND r.deleted_at IS NULL
        AND NOT EXISTS (SELECT 1 FROM public.bt_mfi_loan l WHERE l.referral_id = r.id) ORDER BY r.created_at LIMIT 1;
    IF v_waiting IS NOT NULL THEN
        UPDATE public.bt_mfi_loan SET purpose_id = p#>>'{purposes,0,purpose_id}', external_loan_reference = v_ref, approved_amount = v_amount,
            approved_at = (v_approved + time '09:00') AT TIME ZONE (p->>'zone'), term_months = (p->>'term_months')::int,
            installment_amount = NULLIF((p->>'installment')::numeric, 0), repayment_frequency = p->>'frequency', submitted_by = p_actor, submitted_at = NOW(), updated_at = NOW()
        WHERE id = v_id;
    ELSE
    INSERT INTO public.bt_mfi_loan (
        id, school_id, mfi_id, case_id, referral_id, purpose_id, external_loan_reference, assigned_officer_reference,
        requested_amount, approved_amount, approved_at, processing_date, term_months, installment_amount,
        currency, repayment_frequency, status, registered_by, submitted_by, submitted_at,
        salesforce_status, salesforce_confirmation_note, salesforce_return_note, salesforce_return_reason,
        ia_validation_status, ia_return_reason, impact_status, default_reason,
        source, environment, created_at, updated_at
    ) VALUES (
        v_id, v_school, v_mfi, v_case, v_referral, p#>>'{purposes,0,purpose_id}', v_ref, COALESCE(p->>'officer', ''),
        v_amount, v_amount, (v_approved + time '09:00') AT TIME ZONE (p->>'zone'), v_approved, (p->>'term_months')::int, NULLIF((p->>'installment')::numeric, 0),
        p->>'currency', p->>'frequency', 'processing', p_actor, p_actor, NOW(),
        'pending', '', '', '',
        'pending', '', 'not_due', '',
        'gateway', 'production', NOW(), NOW()
    );
    IF v_new_case THEN
        INSERT INTO public.bt_case_trigger (id, case_id, trigger_type, source_id, source_snapshot, triggered_by, created_at, updated_at)
        VALUES ('ctr_' || substr(md5(v_id), 1, 22), v_case, 'mfi_loan_import', v_id, jsonb_build_object('loanId', v_id, 'reference', v_ref), p_actor, NOW(), NOW());
    END IF;
    PERFORM gateway_loans_ledger.note_status(v_id, 'lifecycle', '', 'processing', 'The lender recorded a loan it had given', p_actor);
    PERFORM gateway_loans_ledger.note_status(v_id, 'salesforce', '', 'pending', 'Salesforce confirmation required', p_actor);
    END IF;
    PERFORM gateway_loans_ledger.set_purpose_plan(v_id, p->'purposes', p_actor);
    PERFORM gateway_loans_ledger.record_enrolment_baseline(v_id, (p->>'learners')::int, v_paid, 'All enrolled learners when the loan was paid out', '', p_actor);
    IF v_facility IS NOT NULL THEN
        PERFORM gateway_loans_ledger.reserve_facility(v_facility, v_id, v_amount, 'allocation:' || v_id, p_actor);
        PERFORM gateway_loans_ledger.post_disbursement(v_id, 'disbursement:' || v_id || ':1', v_ref, '', v_amount, 1, v_paid, v_paid, p_actor);
    ELSE
        INSERT INTO public.bt_loan_disbursement (
            id, loan_id, allocation_id, sequence, external_reference, idempotency_key, amount, disbursed_on, value_date, bank_reference,
            confirmed_by, confirmed_at, capital_source, created_at, updated_at
        ) VALUES (
            'dsb_' || substr(md5(v_id), 1, 22), v_id, NULL, 1, v_ref, 'disbursement:' || v_id || ':1', v_amount, v_paid, v_paid, '',
            p_actor, NOW(), 'lender_own', NOW(), NOW()
        );
        PERFORM gateway_loans_ledger.paid_out(v_id, p_actor);
    END IF;
    PERFORM gateway_loans_ledger.post_schedule(v_id, 1, p->'schedule', p_actor);
    RETURN v_id;
END;
$$;

-- ── what the lender and Edify do to a loan after it is recorded ────────────

-- send_back returns a loan to its lender with what to correct, before it is
-- in Salesforce.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.send_back(p_loan_id text, p_reason text, p_actor text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_before text;
BEGIN
    SELECT salesforce_status INTO v_before FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF v_before IS DISTINCT FROM 'pending' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Only a loan that waits for its Salesforce number can be sent back.';
    ELSIF COALESCE(trim(p_reason), '') = '' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Say what the lender has to correct.';
    END IF;
    UPDATE public.bt_mfi_loan SET salesforce_status = 'returned', salesforce_return_reason = left(trim(p_reason), 255), salesforce_return_note = trim(p_reason),
        salesforce_returned_by = p_actor, salesforce_returned_at = NOW(), updated_at = NOW() WHERE id = p_loan_id;
    PERFORM gateway_loans_ledger.note_status(p_loan_id, 'salesforce', v_before, 'returned', trim(p_reason), p_actor);
END;
$$;

-- correct_loan changes what does not move money: the lender's own number, the
-- responsible officer and what the loan is for. A returned loan waits for
-- Salesforce again.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.correct_loan(p_loan_id text, p_reference text, p_officer text, p_purposes jsonb, p_note text, p_actor text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_loan public.bt_mfi_loan%ROWTYPE;
BEGIN
    SELECT * INTO v_loan FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF v_loan.id IS NULL THEN
        RAISE EXCEPTION 'loans: loan % not found', p_loan_id;
    ELSIF v_loan.salesforce_status = 'confirmed' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan is already in Salesforce. Ask Edify to change it.';
    ELSIF EXISTS (SELECT 1 FROM public.bt_mfi_loan WHERE mfi_id = v_loan.mfi_id AND external_loan_reference = p_reference AND id <> p_loan_id) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'You already have a loan with this number.';
    END IF;
    UPDATE public.bt_mfi_loan SET external_loan_reference = p_reference, assigned_officer_reference = COALESCE(p_officer, assigned_officer_reference),
        salesforce_status = 'pending', submitted_by = p_actor, submitted_at = NOW(), updated_at = NOW() WHERE id = p_loan_id;
    PERFORM gateway_loans_ledger.set_purpose_plan(p_loan_id, p_purposes, p_actor);
    PERFORM gateway_loans_ledger.note_status(p_loan_id, 'salesforce', v_loan.salesforce_status, 'pending', COALESCE(NULLIF(trim(p_note), ''), 'The lender corrected the loan'), p_actor);
END;
$$;

-- set_status is a person's decision about a loan, with the reason: default,
-- back from default, or a loan that was never paid out.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.set_status(p_loan_id text, p_status text, p_reason text, p_actor text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_before text;
BEGIN
    SELECT status INTO v_before FROM public.bt_mfi_loan WHERE id = p_loan_id AND deleted_at IS NULL FOR UPDATE;
    IF COALESCE(trim(p_reason), '') = '' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Give the reason.';
    ELSIF NOT (p_status = 'defaulted' AND v_before IN ('disbursed', 'active') OR p_status = 'active' AND v_before = 'defaulted'
            OR p_status = 'canceled' AND v_before = 'processing' AND gateway_loans_ledger.net_disbursed(p_loan_id) = 0) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The loan cannot change to that from where it is.';
    END IF;
    UPDATE public.bt_mfi_loan SET status = p_status, updated_at = NOW(),
        default_classified_at = CASE p_status WHEN 'defaulted' THEN CURRENT_DATE ELSE default_classified_at END,
        default_reason = CASE p_status WHEN 'defaulted' THEN trim(p_reason) ELSE default_reason END WHERE id = p_loan_id;
    PERFORM gateway_loans_ledger.note_status(p_loan_id, 'lifecycle', v_before, p_status, trim(p_reason), p_actor);
END;
$$;

-- record_use keeps what somebody saw at the school of what the loan paid for.
-- Impact Assessment confirms it with the visit it was seen on. Keys: activity,
-- finding, notes, edtech_working, seen: [{allocation_id, planned, seen, working}].
CREATE OR REPLACE FUNCTION gateway_loans_ledger.record_use(p_loan_id text, p jsonb, p_actor text) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_need public.bt_loan_verification_requirement%ROWTYPE;
    v_visit text := NULLIF(p->>'activity', '');
    v_id   text;
    v_item jsonb;
BEGIN
    IF gateway_loans_ledger.net_disbursed(p_loan_id) <= 0 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This loan has not been paid out yet.';
    END IF;
    SELECT * INTO v_need FROM public.bt_loan_verification_requirement WHERE loan_id = p_loan_id FOR UPDATE;
    IF v_need.status = 'verified' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The use of this loan is already verified.';
    ELSIF v_visit IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.activity a JOIN public.bt_mfi_loan l ON l.school_id = a.school_id
            WHERE a.id = v_visit AND a.deleted_at IS NULL AND l.id = p_loan_id) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Choose a visit to this school.';
    ELSIF v_visit IS NOT NULL AND EXISTS (SELECT 1 FROM public.bt_loan_verification_requirement WHERE activity_id = v_visit AND loan_id <> p_loan_id) THEN
        -- One visit confirms one loan; a second at the same school is confirmed by itself.
        v_visit := NULL;
    END IF;
    IF v_need.id IS NULL THEN
        v_need.id := 'req_' || substr(md5(p_loan_id), 1, 22);
        INSERT INTO public.bt_loan_verification_requirement (id, loan_id, due_date, status, assigned_by, created_at, updated_at)
        VALUES (v_need.id, p_loan_id, CURRENT_DATE, 'needs_scheduling', p_actor, NOW(), NOW());
    END IF;
    SELECT id INTO v_id FROM public.bt_loan_use_result WHERE requirement_id = v_need.id;
    IF v_id IS NULL THEN
        v_id := 'use_' || substr(md5(p_loan_id), 1, 22);
        INSERT INTO public.bt_loan_use_result (id, requirement_id, finding, notes, edtech_asset_operational, recorded_by, verification_status, concern_review_note, created_at, updated_at)
        VALUES (v_id, v_need.id, p->>'finding', COALESCE(p->>'notes', ''), (p->>'edtech_working')::boolean, p_actor, 'provisional', '', NOW(), NOW());
    ELSE
        UPDATE public.bt_loan_use_result SET finding = p->>'finding', notes = COALESCE(p->>'notes', ''), edtech_asset_operational = (p->>'edtech_working')::boolean,
            recorded_by = p_actor, verification_status = 'provisional', ia_verified_at = NULL, concern_reviewed_by = NULL, concern_reviewed_at = NULL,
            concern_review_note = '', updated_at = NOW() WHERE id = v_id;
    END IF;
    UPDATE public.bt_loan_verification_requirement SET status = 'awaiting_verification', activity_id = COALESCE(v_visit, activity_id), updated_at = NOW() WHERE id = v_need.id;
    FOR v_item IN SELECT * FROM jsonb_array_elements(COALESCE(p->'seen', '[]'::jsonb)) LOOP
        INSERT INTO public.bt_purpose_asset_output (id, allocation_id, asset_type, planned_quantity, reported_quantity, reported_operational_quantity, unit, area_unit,
            evidence_reference, status, reported_by, reported_completion_state, verified_completion_state, created_at, updated_at)
        SELECT 'out_' || substr(md5(a.id), 1, 22), a.id, q.code, (v_item->>'planned')::int, (v_item->>'seen')::int, (v_item->>'working')::int, '', '',
            COALESCE(v_visit, ''), 'reported', p_actor, '', '', NOW(), NOW()
        FROM public.bt_loan_purpose_allocation a JOIN public.bt_loan_purpose q ON q.id = a.purpose_id WHERE a.id = v_item->>'allocation_id' AND a.loan_id = p_loan_id
        ON CONFLICT (id) DO UPDATE SET reported_quantity = EXCLUDED.reported_quantity, reported_operational_quantity = EXCLUDED.reported_operational_quantity,
            evidence_reference = EXCLUDED.evidence_reference, reported_by = EXCLUDED.reported_by, updated_at = NOW()
        WHERE bt_purpose_asset_output.status = 'reported';
    END LOOP;
    RETURN v_id;
END;
$$;

-- record_money keeps an amount Edify sent a lender. It can be lent once the
-- lender says it arrived.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.record_money(p_mfi_id text, p_amount numeric, p_currency text, p_country text, p_sent_on date, p_reference text, p_source text, p_actor text) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    v_facility text;
    v_id       text := 'trn_' || substr(md5(p_mfi_id || ':' || p_reference || ':' || clock_timestamp()::text), 1, 22);
BEGIN
    IF p_amount IS NULL OR p_amount <= 0 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The amount must be above zero.';
    ELSIF p_sent_on > CURRENT_DATE + 1 THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'The money cannot be dated in the future.';
    ELSIF NOT EXISTS (SELECT 1 FROM public.bt_mfi_organization WHERE id = p_mfi_id AND deleted_at IS NULL) THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Choose the lender again.';
    END IF;
    PERFORM pg_advisory_xact_lock(hashtext('bt-money:' || p_mfi_id));
    SELECT id INTO v_facility FROM public.bt_funding_facility WHERE mfi_id = p_mfi_id AND currency = p_currency AND status IN ('approved', 'active')
    ORDER BY starts_on, id LIMIT 1 FOR UPDATE;
    IF v_facility IS NULL THEN
        v_facility := 'fac_' || substr(md5(p_mfi_id || ':' || p_currency), 1, 22);
        INSERT INTO public.bt_funding_facility (id, mfi_id, external_reference, name, country_code, currency, commitment_amount, approved_amount, revolving, starts_on, status,
            agreement_reference, facility_type, funding_source, created_by, approved_by, approved_at, geographic_restrictions, interest_structure, permitted_purpose_codes,
            reporting_conditions, school_eligibility_restrictions, created_at, updated_at)
        VALUES (v_facility, p_mfi_id, 'EDIFY-' || p_currency, 'Money from Edify', p_country, p_currency, p_amount, p_amount, true, p_sent_on, 'active',
            '', '', p_source, p_actor, p_actor, NOW(), '{}', '{}', '[]', '{}', '{}', NOW(), NOW());
    ELSE
        IF EXISTS (SELECT 1 FROM public.bt_funding_facility_tranche WHERE facility_id = v_facility AND external_reference = p_reference) THEN
            RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Money with this reference is already recorded for this lender.';
        END IF;
        UPDATE public.bt_funding_facility f SET updated_at = NOW(), status = 'active', commitment_amount = GREATEST(f.commitment_amount, p_amount
            + COALESCE((SELECT sum(t.amount) FROM public.bt_funding_facility_tranche t WHERE t.facility_id = f.id
                AND NOT EXISTS (SELECT 1 FROM public.bt_funding_facility_tranche_reversal r WHERE r.tranche_id = t.id)), 0)) WHERE f.id = v_facility;
    END IF;
    INSERT INTO public.bt_funding_facility_tranche (id, facility_id, external_reference, idempotency_key, amount, received_on, value_date, evidence_reference,
        payment_reference, source_account, currency, exchange_rate, reconciliation_status, confirmed_by, confirmed_at, created_at, updated_at)
    VALUES (v_id, v_facility, p_reference, v_id, p_amount, p_sent_on, p_sent_on, '', p_reference, left(p_source, 255), p_currency, 1, 'awaiting_lender', p_actor, NOW(), NOW(), NOW());
    RETURN v_id;
END;
$$;

-- answer_money is the lender's word on it: it arrived, or it did not and why.
CREATE OR REPLACE FUNCTION gateway_loans_ledger.answer_money(p_tranche_id text, p_mfi_ids text[], p_arrived boolean, p_reason text, p_actor text) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM 1 FROM public.bt_funding_facility_tranche t JOIN public.bt_funding_facility f ON f.id = t.facility_id
    WHERE t.id = p_tranche_id AND f.mfi_id = ANY(p_mfi_ids) AND t.reconciliation_status = 'awaiting_lender' FOR UPDATE OF t;
    IF NOT FOUND THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'This money is already answered for.';
    ELSIF NOT p_arrived AND COALESCE(trim(p_reason), '') = '' THEN
        RAISE EXCEPTION USING ERRCODE = 'LN001', MESSAGE = 'Say what is wrong.';
    END IF;
    UPDATE public.bt_funding_facility_tranche SET reconciliation_status = CASE WHEN p_arrived THEN 'confirmed' ELSE 'disputed' END,
        confirmed_by = CASE WHEN p_arrived THEN p_actor ELSE confirmed_by END, confirmed_at = NOW(), updated_at = NOW() WHERE id = p_tranche_id;
    IF NOT p_arrived THEN
        INSERT INTO public.bt_funding_facility_tranche_reversal (id, tranche_id, idempotency_key, reason, reversed_by, reversed_at, created_at, updated_at)
        VALUES ('trv_' || substr(md5(p_tranche_id), 1, 22), p_tranche_id, 'answer:' || p_tranche_id, trim(p_reason), p_actor, NOW(), NOW(), NOW());
    END IF;
END;
$$;

DO $$
DECLARE
    v_fn regprocedure;
BEGIN
    FOR v_fn IN SELECT p.oid::regprocedure FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = 'gateway_loans_ledger' LOOP
        EXECUTE format('ALTER FUNCTION %s OWNER TO edify_loans_ledger_owner', v_fn);
        EXECUTE format('REVOKE ALL ON FUNCTION %s FROM PUBLIC', v_fn);
        IF (SELECT proname FROM pg_proc WHERE oid = v_fn) IN ('net_disbursed', 'net_principal', 'note_status', 'paid_out') THEN
            EXECUTE format('REVOKE ALL ON FUNCTION %s FROM edify_gateway', v_fn);
            CONTINUE;
        END IF;
        EXECUTE format('GRANT EXECUTE ON FUNCTION %s TO edify_gateway', v_fn);
        IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_activities_rw') THEN
            EXECUTE format('GRANT EXECUTE ON FUNCTION %s TO edify_activities_rw', v_fn);
        END IF;
    END LOOP;
END $$;
