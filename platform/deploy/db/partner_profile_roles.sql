-- A Partner's page (/partners/<id>) saved through Go, with Django absent:
-- its details, whether it is active, the lender a Loan Partner is in the
-- loan workflow, and the partner engagement log (apps.partners.services,
-- loan_partner and engagement_services). Column grants only: Go decides who
-- may and the words, and nothing here removes a row. The team's own changes
-- are identity_roles.sql's.
--
-- Applied by apply-roles.sh and the integration TestMain. Idempotent. New
-- grants: production needs the owner's approval at cutover.

-- What the page reads beyond the gateway's earlier grants.
GRANT SELECT (coverage_districts, onboarded_by_user_id, onboarded_at, is_certified) ON partner TO edify_gateway_ro;
GRANT SELECT (title, phone, email) ON partner_member TO edify_gateway_ro;
GRANT SELECT (id, partner_id, school_id, member_id) ON partner_school_member TO edify_gateway_ro;
GRANT SELECT (notes, follow_up_note) ON partner_engagement TO edify_gateway_ro;
GRANT SELECT (delivery_contact_name) ON activity TO edify_gateway_ro;

-- The organisation's record.
GRANT SELECT (id, deleted_at, active_status, loan_lender_id),
      UPDATE (name, notes, contact_person, email, phone, region_names, region_name, expertise_areas, partner_role,
              ssa_intervention, ssa_interventions, activity_codes, active_status, loan_lender_id, updated_at)
  ON partner TO edify_activities_rw;

-- The lender a Loan Partner is: found by its name, or added with a code.
GRANT SELECT (id, name, code, deleted_at),
      INSERT (id, created_at, updated_at, source, environment, code, name, country_code, contact_name, contact_email,
              contact_phone, active, data_sharing_agreement_active, onboarded_by, onboarded_at)
  ON bt_mfi_organization TO edify_activities_rw;

-- The engagement log.
GRANT SELECT (id, follow_up_done_at, shared_with_partner_at),
      INSERT (id, created_at, updated_at, author_id, author_role, country, partner_id, kind, held_on, fy, subject, notes,
              agreed_improvements, follow_up_due, follow_up_note, source_engagement_id),
      UPDATE (partner_id, kind, held_on, fy, subject, notes, agreed_improvements, follow_up_due, source_engagement_id,
              follow_up_done_at, follow_up_note, shared_with_partner_at, updated_at)
  ON partner_engagement TO edify_activities_rw;
