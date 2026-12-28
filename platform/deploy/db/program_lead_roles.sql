-- The Regional Program Lead's records' schema (docs/migration/220-regional-program-lead.md) and
-- the roles around it. Applied by apply-roles.sh to a development, test or
-- staging database; never to production.
--
--   edify_program_lead_owner  NOLOGIN. Owns program_lead. Migrations run as this role
--                       (schemactl migrate does SET ROLE); it holds no
--                       privilege on any existing table.
--   edify_program_lead_rw     NOLOGIN. The gateway's reads and writes on the
--                       schema's tables, granted table by table by the
--                       migrations.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_program_lead_owner') THEN
    CREATE ROLE edify_program_lead_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_program_lead_rw') THEN
    CREATE ROLE edify_program_lead_rw NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
END
$$;

CREATE SCHEMA IF NOT EXISTS program_lead AUTHORIZATION edify_program_lead_owner;

REVOKE ALL ON SCHEMA public FROM edify_program_lead_owner;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_program_lead_owner;

GRANT edify_program_lead_owner TO CURRENT_USER;

GRANT USAGE ON SCHEMA program_lead TO edify_program_lead_rw;
GRANT edify_program_lead_rw TO edify_gateway;

