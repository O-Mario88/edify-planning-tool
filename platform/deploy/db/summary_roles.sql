-- Ready-made summaries (internal/readcache/summaries.go): figures a page took
-- long to work out, kept in the country's own database so that they are there
-- after a restart, on every gateway, and without Redis.
--
-- A summary is used only while nothing it was worked out from has changed.
-- That is not guessed from its age: every save writes the names of the tables
-- it changed into gateway_changes.log in its own transaction, so the note is
-- there exactly when the save is. A summary remembers the snapshot it was
-- worked out in, and stands while no transaction outside that snapshot has
-- noted one of its tables.
--
-- Everything here can be emptied at any time: the figures are worked out
-- again. No existing table, row or setting of the server is changed; each
-- table gets one more trigger, which only adds a line to the log.
--
-- Idempotent. Applied after change_feed_roles.sql, and again whenever tables
-- were added.

CREATE SCHEMA IF NOT EXISTS gateway_changes;
REVOKE ALL ON SCHEMA gateway_changes FROM PUBLIC;

CREATE TABLE IF NOT EXISTS gateway_changes.log (
  tbl text NOT NULL,
  xid xid8 NOT NULL,
  at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (tbl, xid)
);
REVOKE ALL ON gateway_changes.log FROM PUBLIC;

-- The first save of a transaction to a table adds a line; its others find it.
CREATE OR REPLACE FUNCTION gateway_changes.note() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  INSERT INTO gateway_changes.log (tbl, xid) VALUES (TG_TABLE_NAME, pg_current_xact_id()) ON CONFLICT DO NOTHING;
  RETURN NULL;
END
$fn$;
REVOKE ALL ON FUNCTION gateway_changes.note() FROM PUBLIC;

DO $do$
DECLARE
  t record;
  columns text;
BEGIN
  FOR t IN
    SELECT c.oid, n.nspname, c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
     WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND c.relpersistence = 'p'
       AND n.nspname NOT LIKE 'pg\_%' AND n.nspname NOT IN ('information_schema', 'gateway_changes', 'gateway_summaries')
       -- Written many times a minute and in no summary. A figure read from
       -- one of these is never kept (gateway_summaries.keep).
       AND c.relname NOT IN ('login_event', 'presence_time', 'interaction_event', 'delivery_task', 'django_session')
       AND NOT EXISTS (SELECT 1 FROM pg_trigger g WHERE g.tgrelid = c.oid AND g.tgname = 'edify_change_log')
     ORDER BY 2, 3
  LOOP
    columns := '';
    IF t.relname = 'user' THEN
      -- The sign-in's own bookkeeping changes at every request and is on no
      -- page's figures (the same list as catalogue.go's quiet).
      SELECT ' OF ' || string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum) INTO columns
        FROM pg_attribute a WHERE a.attrelid = t.oid AND a.attnum > 0 AND NOT a.attisdropped
         AND a.attname <> ALL (ARRAY['last_login', 'last_login_at', 'failed_login_count', 'failed_login_streak_started_at',
           'locked_until', 'last_lockout_at', 'lockout_cycle_count', 'lockout_escalated', 'last_seen_at', 'last_seen_path',
           'last_seen_action', 'last_seen_login_id', 'online_since', 'password_reset_token_hash', 'password_reset_expires',
           'updated_at']);
    END IF;
    EXECUTE format('CREATE TRIGGER edify_change_log AFTER INSERT OR UPDATE%s OR DELETE OR TRUNCATE ON %I.%I '
      'FOR EACH STATEMENT EXECUTE FUNCTION gateway_changes.note()', columns, t.nspname, t.relname);
  END LOOP;
END
$do$;

CREATE SCHEMA IF NOT EXISTS gateway_summaries;
REVOKE ALL ON SCHEMA gateway_summaries FROM PUBLIC;

CREATE TABLE IF NOT EXISTS gateway_summaries.summary (
  key text PRIMARY KEY,
  -- What it is of: "country_planning_summary" and the others in doc 207.
  name text NOT NULL,
  body bytea NOT NULL,
  tables text[] NOT NULL,
  snapshot pg_snapshot NOT NULL,
  -- The server and database the snapshot is of: in a copy it means nothing.
  home text NOT NULL,
  made_at timestamptz NOT NULL DEFAULT now(),
  took_ms integer NOT NULL
);
REVOKE ALL ON gateway_summaries.summary FROM PUBLIC;
CREATE INDEX IF NOT EXISTS summary_made ON gateway_summaries.summary (made_at);

CREATE OR REPLACE FUNCTION gateway_summaries.home() RETURNS text
  LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT (SELECT system_identifier FROM pg_control_system()) || ':' || (SELECT oid FROM pg_database WHERE datname = current_database())
$fn$;
REVOKE ALL ON FUNCTION gateway_summaries.home() FROM PUBLIC;

-- The summary under a key, or no row when there is none that still stands.
CREATE OR REPLACE FUNCTION gateway_summaries.find(asked text) RETURNS TABLE (body bytea, tables text[], made_at timestamptz)
  LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT s.body, s.tables, s.made_at FROM gateway_summaries.summary s
   WHERE s.key = asked AND s.made_at > now() - interval '1 day' AND s.home = gateway_summaries.home()
     AND NOT EXISTS (SELECT 1 FROM gateway_changes.log l
                      WHERE l.tbl = ANY (s.tables) AND l.xid >= pg_snapshot_xmin(s.snapshot)
                        AND NOT pg_visible_in_snapshot(l.xid, s.snapshot))
$fn$;
REVOKE ALL ON FUNCTION gateway_summaries.find(text) FROM PUBLIC;

-- The keys there may be a summary under, for a gateway that just started.
CREATE OR REPLACE FUNCTION gateway_summaries.keys() RETURNS SETOF text
  LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT key FROM gateway_summaries.summary WHERE made_at > now() - interval '1 day' AND home = gateway_summaries.home()
$fn$;
REVOKE ALL ON FUNCTION gateway_summaries.keys() FROM PUBLIC;

-- Keeps a summary worked out in `seen`. It is not kept when a table it was
-- read from is one the log does not follow. Of two, the later snapshot stays.
CREATE OR REPLACE FUNCTION gateway_summaries.keep(asked text, called text, figures bytea, read_from text[], seen text, took integer) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  IF EXISTS (SELECT 1 FROM unnest(read_from) AS r (tbl)
              WHERE NOT COALESCE((SELECT bool_and(EXISTS (SELECT 1 FROM pg_trigger g
                                                      WHERE g.tgrelid = c.oid AND g.tgname = 'edify_change_log' AND g.tgenabled <> 'D'))
                                    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
                                   WHERE c.relname = r.tbl AND c.relkind IN ('r', 'p') AND NOT c.relispartition
                                     AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'), false)) THEN
    RETURN false;
  END IF;
  INSERT INTO gateway_summaries.summary AS s (key, name, body, tables, snapshot, home, took_ms)
  VALUES (asked, called, figures, read_from, seen::pg_snapshot, gateway_summaries.home(), took)
  ON CONFLICT (key) DO UPDATE SET name = excluded.name, body = excluded.body, tables = excluded.tables,
    snapshot = excluded.snapshot, home = excluded.home, made_at = now(), took_ms = excluded.took_ms
  WHERE pg_snapshot_xmax(excluded.snapshot) >= pg_snapshot_xmax(s.snapshot) OR s.home <> excluded.home;
  RETURN FOUND;
END
$fn$;
REVOKE ALL ON FUNCTION gateway_summaries.keep(text, text, bytea, text[], text, integer) FROM PUBLIC;

-- Lets go of summaries a day old and of the log lines no summary needs.
CREATE OR REPLACE FUNCTION gateway_summaries.tidy() RETURNS void
  LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  DELETE FROM gateway_summaries.summary WHERE made_at < now() - interval '1 day';
  DELETE FROM gateway_changes.log WHERE at < now() - interval '2 days';
$fn$;
REVOKE ALL ON FUNCTION gateway_summaries.tidy() FROM PUBLIC;

GRANT USAGE ON SCHEMA gateway_summaries TO edify_gateway_ro;
GRANT EXECUTE ON FUNCTION gateway_summaries.find(text), gateway_summaries.keys(), gateway_summaries.keep(text, text, bytea, text[], text, integer),
  gateway_summaries.tidy() TO edify_gateway_ro;
