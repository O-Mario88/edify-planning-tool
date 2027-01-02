-- The change feed (internal/readcache/outside.go): what anything other than the
-- gateway and the scheduler writes is told to the gateways, which then make
-- the pages it is on anew. A hand-made correction or a restored table is on
-- people's screens at once, not when a kept page runs out.
--
-- One trigger for each table and statement. It says the table's name and
-- nothing else, writes nothing, and does not run at all for the gateway and
-- the scheduler, which tell each other themselves. No replication slot, no
-- publication and no setting of the server is needed.
--
-- Idempotent. Applied last, and again whenever tables were added.

CREATE SCHEMA IF NOT EXISTS gateway_changes;
REVOKE ALL ON SCHEMA gateway_changes FROM PUBLIC;

CREATE OR REPLACE FUNCTION gateway_changes.tell() RETURNS trigger
  LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  PERFORM pg_notify('edify_changes', TG_TABLE_NAME);
  RETURN NULL;
END
$fn$;
REVOKE ALL ON FUNCTION gateway_changes.tell() FROM PUBLIC;

DO $do$
DECLARE t record;
BEGIN
  FOR t IN
    SELECT n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
     WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relpersistence = 'p'
       AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
       AND NOT EXISTS (SELECT 1 FROM pg_trigger g WHERE g.tgrelid = c.oid AND g.tgname = 'edify_change_feed')
     ORDER BY 1, 2
  LOOP
    EXECUTE format(
      'CREATE TRIGGER edify_change_feed AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON %I.%I FOR EACH STATEMENT '
      'WHEN (current_setting(''application_name'') NOT IN (''edify-gateway'', ''edify-scheduler'')) '
      'EXECUTE FUNCTION gateway_changes.tell()', t.nspname, t.relname);
  END LOOP;
END
$do$;
