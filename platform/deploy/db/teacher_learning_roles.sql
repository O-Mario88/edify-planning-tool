-- Teacher online learning's schema
-- (docs/migration/210-teacher-online-learning-manager.md) and
-- the roles around it. Applied by apply-roles.sh to a development, test or
-- staging database; never to production.
--
--   edify_teacher_owner  NOLOGIN. Owns teacher_learning. Migrations run as this role
--                       (schemactl migrate does SET ROLE); it holds no
--                       privilege on any existing table.
--   edify_teacher_rw     NOLOGIN. The gateway's reads and writes on the
--                       schema's tables, granted table by table by the
--                       migrations.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_teacher_owner') THEN
    CREATE ROLE edify_teacher_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_teacher_rw') THEN
    CREATE ROLE edify_teacher_rw NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
END
$$;

CREATE SCHEMA IF NOT EXISTS teacher_learning AUTHORIZATION edify_teacher_owner;

REVOKE ALL ON SCHEMA public FROM edify_teacher_owner;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_teacher_owner;

GRANT edify_teacher_owner TO CURRENT_USER;

GRANT USAGE ON SCHEMA teacher_learning TO edify_teacher_rw;
GRANT edify_teacher_rw TO edify_gateway;
