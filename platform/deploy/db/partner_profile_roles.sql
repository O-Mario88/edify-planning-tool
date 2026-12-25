-- A Partner's page (/partners/<id>) saved through Go, with Django absent:
-- its details, whether it is active, the lender a Loan Partner is in the
-- loan workflow, and the partner engagement log (apps.partners.services,
-- loan_partner and engagement_services). Go decides who may and the words.
-- The organisation's record is changed only by these functions, so the
-- gateway still cannot write the partner table's details by itself. Only
-- purge removes a row, and only of an organisation never given work. The team's own changes are identity_roles.sql's.
--
-- Applied by apply-roles.sh and the integration TestMain. Idempotent. New
-- database objects: production needs the owner's approval at cutover.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_partner_profile_owner') THEN
    CREATE ROLE edify_partner_profile_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
END
$$;

-- What the page reads beyond the gateway's earlier grants.
GRANT SELECT (coverage_districts, onboarded_by_user_id, onboarded_at, is_certified) ON partner TO edify_gateway_ro;
GRANT SELECT (title, phone, email) ON partner_member TO edify_gateway_ro;
GRANT SELECT (id, partner_id, school_id, member_id) ON partner_school_member TO edify_gateway_ro;
GRANT SELECT (notes, follow_up_note) ON partner_engagement TO edify_gateway_ro;
GRANT SELECT (delivery_contact_name) ON activity TO edify_gateway_ro;

-- The engagement log.
GRANT SELECT (id, follow_up_done_at, shared_with_partner_at),
      INSERT (id, created_at, updated_at, author_id, author_role, country, partner_id, kind, held_on, fy, subject, notes,
              agreed_improvements, follow_up_due, follow_up_note, source_engagement_id),
      UPDATE (partner_id, kind, held_on, fy, subject, notes, agreed_improvements, follow_up_due, source_engagement_id,
              follow_up_done_at, follow_up_note, shared_with_partner_at, updated_at)
  ON partner_engagement TO edify_activities_rw;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_partner_profile_owner;
GRANT USAGE ON SCHEMA public TO edify_partner_profile_owner;
GRANT SELECT (id, deleted_at, active_status, loan_lender_id),
      UPDATE (name, notes, contact_person, email, phone, region_names, region_name, expertise_areas, partner_role,
              ssa_intervention, ssa_interventions, activity_codes, active_status, loan_lender_id, updated_at)
  ON partner TO edify_partner_profile_owner;
GRANT INSERT, DELETE ON partner TO edify_partner_profile_owner;
GRANT SELECT (partner_id), DELETE ON partner_member, partner_school_member, partner_engagement TO edify_partner_profile_owner;
GRANT SELECT (partner_id) ON partner_assignment, project_partner_assignment, partner_hold, partner_activity_allowance,
  partner_assignment_withdrawal, activity_schedule_cost_line TO edify_partner_profile_owner;
GRANT SELECT (assigned_partner_id) ON activity TO edify_partner_profile_owner;
GRANT SELECT (id, name, code, deleted_at),
      INSERT (id, created_at, updated_at, source, environment, code, name, country_code, contact_name, contact_email,
              contact_phone, active, data_sharing_agreement_active, onboarded_by, onboarded_at)
  ON bt_mfi_organization TO edify_partner_profile_owner;
GRANT SELECT (code) ON bt_mfi_organization TO edify_gateway_ro;

CREATE SCHEMA IF NOT EXISTS gateway_partner_profile AUTHORIZATION edify_partner_profile_owner;
REVOKE ALL ON SCHEMA gateway_partner_profile FROM PUBLIC;

SET ROLE edify_partner_profile_owner;

-- onboard: an organisation of the name alone, inactive and without a login.
CREATE OR REPLACE FUNCTION gateway_partner_profile.add(p_partner varchar, p_name varchar, p_by varchar, p_now timestamptz) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  INSERT INTO public.partner (id, created_at, updated_at, name, partner_role, active_status, trains_on, coverage_districts, contract_status,
    is_certified, region_names, expertise_areas, ssa_interventions, activity_codes, notes, contact_person, email, phone, user_setup_status, environment, source,
    onboarded_by_user_id, onboarded_at)
  VALUES (p_partner, p_now, p_now, p_name, 'delivery', false, '{}', '{}', 'pending', false, '{}', '{}', '{}', '{}', '', '', '', '', 'pending', 'production', 'manual_upload',
    p_by, p_now);
$fn$;

-- What the organisation's own login may change too. False: no such partner.
CREATE OR REPLACE FUNCTION gateway_partner_profile.save_contact(
  p_partner varchar, p_contact varchar, p_email varchar, p_phone varchar, p_notes text, p_expertise varchar[],
  p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.partner SET contact_person = p_contact, email = p_email, phone = p_phone, notes = p_notes,
    expertise_areas = p_expertise, updated_at = p_now
  WHERE id = p_partner AND deleted_at IS NULL;
  RETURN FOUND;
END
$fn$;

-- What Edify's side of the record says: its name, kind, regions and work.
CREATE OR REPLACE FUNCTION gateway_partner_profile.save_directory(
  p_partner varchar, p_name varchar, p_role varchar, p_regions varchar[], p_region varchar, p_intervention varchar,
  p_interventions varchar[], p_activities varchar[]) RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  UPDATE public.partner SET name = p_name, partner_role = p_role, region_names = p_regions, region_name = p_region,
    ssa_intervention = p_intervention, ssa_interventions = p_interventions, activity_codes = p_activities
  WHERE id = p_partner AND deleted_at IS NULL;
$fn$;

-- set_partner_status. False: it already stands so.
CREATE OR REPLACE FUNCTION gateway_partner_profile.set_active(p_partner varchar, p_active boolean, p_now timestamptz)
  RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.partner SET active_status = p_active, updated_at = p_now
  WHERE id = p_partner AND deleted_at IS NULL AND active_status <> p_active;
  RETURN FOUND;
END
$fn$;

-- purge_partner: an organisation added by mistake and never given work, with
-- its roster and its engagement log. False: work or money names it.
CREATE OR REPLACE FUNCTION gateway_partner_profile.purge(p_partner varchar) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  PERFORM 1 FROM public.partner WHERE id = p_partner FOR UPDATE;
  IF NOT FOUND
    OR EXISTS (SELECT 1 FROM public.partner_assignment x WHERE x.partner_id = p_partner)
    OR EXISTS (SELECT 1 FROM public.project_partner_assignment x WHERE x.partner_id = p_partner)
    OR EXISTS (SELECT 1 FROM public.activity x WHERE x.assigned_partner_id = p_partner)
    OR EXISTS (SELECT 1 FROM public.partner_hold x WHERE x.partner_id = p_partner)
    OR EXISTS (SELECT 1 FROM public.partner_activity_allowance x WHERE x.partner_id = p_partner)
    OR EXISTS (SELECT 1 FROM public.partner_assignment_withdrawal x WHERE x.partner_id = p_partner)
    OR EXISTS (SELECT 1 FROM public.activity_schedule_cost_line x WHERE x.partner_id = p_partner) THEN
    RETURN FALSE;
  END IF;
  DELETE FROM public.partner_school_member WHERE partner_id = p_partner;
  DELETE FROM public.partner_member WHERE partner_id = p_partner;
  DELETE FROM public.partner_engagement WHERE partner_id = p_partner;
  DELETE FROM public.partner WHERE id = p_partner;
  RETURN TRUE;
END
$fn$;

-- link_loan_lender: the lender of the partner's name that no partner holds,
-- else a new one under p_code. Answers 'taken' when a lender of that name
-- cannot be linked, else 'ok'.
CREATE OR REPLACE FUNCTION gateway_partner_profile.link_lender(
  p_partner varchar, p_name varchar, p_new varchar, p_code varchar, p_contact varchar, p_email varchar, p_phone varchar,
  p_by varchar, p_now timestamptz) RETURNS varchar
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_lender varchar;
BEGIN
  SELECT m.id INTO v_lender FROM public.bt_mfi_organization m
   WHERE upper(m.name) = upper(p_name) AND m.deleted_at IS NULL
     AND NOT EXISTS (SELECT 1 FROM public.partner x WHERE x.loan_lender_id = m.id)
   ORDER BY m.name LIMIT 1;
  IF v_lender IS NULL THEN
    IF EXISTS (SELECT 1 FROM public.bt_mfi_organization WHERE upper(name) = upper(p_name)) THEN
      RETURN 'taken';
    END IF;
    v_lender := p_new;
    INSERT INTO public.bt_mfi_organization (id, created_at, updated_at, source, environment, code, name, country_code,
      contact_name, contact_email, contact_phone, active, data_sharing_agreement_active, onboarded_by, onboarded_at)
    VALUES (p_new, p_now, p_now, 'manual_upload', 'production', p_code, p_name, 'UG', p_contact, p_email, p_phone,
      true, false, p_by, p_now);
  END IF;
  UPDATE public.partner SET loan_lender_id = v_lender WHERE id = p_partner AND loan_lender_id IS NULL;
  RETURN 'ok';
END
$fn$;

REVOKE ALL ON ALL FUNCTIONS IN SCHEMA gateway_partner_profile FROM PUBLIC;
RESET ROLE;

GRANT USAGE ON SCHEMA gateway_partner_profile TO edify_activities_rw;
GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA gateway_partner_profile TO edify_activities_rw;
