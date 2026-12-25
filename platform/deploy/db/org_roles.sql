-- The regional organization's schema (docs/migration/192-rvp-direct-reports.md)
-- and the roles around it. Applied by apply-roles.sh to a development, test or
-- staging database; never to production.
--
--   edify_org_owner  NOLOGIN. Owns org_structure. Migrations run as this role
--                    (schemactl migrate does SET ROLE); it holds no privilege
--                    on any existing table.
--   edify_org_rw     NOLOGIN. The gateway's reads and writes on the schema's
--                    tables, granted table by table by the migrations.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_org_owner') THEN
    CREATE ROLE edify_org_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_org_rw') THEN
    CREATE ROLE edify_org_rw NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
END
$$;

CREATE SCHEMA IF NOT EXISTS org_structure AUTHORIZATION edify_org_owner;

REVOKE ALL ON SCHEMA public FROM edify_org_owner;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_org_owner;

GRANT edify_org_owner TO CURRENT_USER;

GRANT USAGE ON SCHEMA org_structure TO edify_org_rw;
GRANT edify_org_rw TO edify_gateway;

-- A regional task is an existing extra assignment. Its page also says what
-- should be delivered, whether evidence is needed, the related priority and
-- when it was made and accepted.
GRANT SELECT (expected_output, evidence_required, linked_priority_id, verified_at, created_at) ON hr_extra_assignment TO edify_gateway_ro;
