-- The EdTech records' schema (docs/migration/193-regional-edtech-lead.md) and
-- the roles around it. Applied by apply-roles.sh to a development, test or
-- staging database; never to production.
--
--   edify_edtech_owner  NOLOGIN. Owns edtech. Migrations run as this role
--                       (schemactl migrate does SET ROLE); it holds no
--                       privilege on any existing table.
--   edify_edtech_rw     NOLOGIN. The gateway's reads and writes on the
--                       schema's tables, granted table by table by the
--                       migrations.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_edtech_owner') THEN
    CREATE ROLE edify_edtech_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_edtech_rw') THEN
    CREATE ROLE edify_edtech_rw NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
END
$$;

CREATE SCHEMA IF NOT EXISTS edtech AUTHORIZATION edify_edtech_owner;

REVOKE ALL ON SCHEMA public FROM edify_edtech_owner;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_edtech_owner;

GRANT edify_edtech_owner TO CURRENT_USER;

GRANT USAGE ON SCHEMA edtech TO edify_edtech_rw;
GRANT edify_edtech_rw TO edify_gateway;

-- Equipment that a loan paid for names the loan
-- (docs/migration/198-edtech-equipment-and-results.md). The rest of the row
-- is granted in activities_roles.sql.
GRANT INSERT (loan_id), UPDATE (loan_id) ON impact_edtech_deployment TO edify_edtech_rw;
