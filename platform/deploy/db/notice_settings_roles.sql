-- Phone and computer notifications (docs/migration/202-phone-notifications.md):
-- each person's notification settings (the Go-owned schema notice_settings),
-- a device turned on or off through Go, and a phone copy held back until a
-- person's quiet hours end. Applied by apply-roles.sh after
-- notification_roles.sql and outbox_roles.sql, to a development, test or
-- staging database; production needs the owner's approval at cutover.
--
--   edify_notice_settings_owner  NOLOGIN. Owns notice_settings; migrations run
--                                as it. No privilege on any existing table.
--   edify_notice_settings_rw     NOLOGIN. The gateway's reads and writes on
--                                the schema's two tables.
--   edify_push_device_owner      NOLOGIN, nobody a member. Owns the three
--                                functions that change a device's row.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_notice_settings_owner') THEN
    CREATE ROLE edify_notice_settings_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_notice_settings_rw') THEN
    CREATE ROLE edify_notice_settings_rw NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_push_device_owner') THEN
    CREATE ROLE edify_push_device_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT;
  END IF;
END
$$;

CREATE SCHEMA IF NOT EXISTS notice_settings AUTHORIZATION edify_notice_settings_owner;
REVOKE ALL ON SCHEMA public FROM edify_notice_settings_owner;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_notice_settings_owner;
GRANT edify_notice_settings_owner TO CURRENT_USER;
GRANT USAGE ON SCHEMA notice_settings TO edify_notice_settings_rw;
GRANT edify_notice_settings_rw TO edify_gateway;

-- What the list of a person's own devices shows, and the notices a phone
-- copy is worded from. The endpoint and keys are granted in
-- activities_roles.sql.
GRANT SELECT (device_label, user_agent, created_at, last_seen_at, last_success_at, last_error)
  ON notification_push_subscription TO edify_notice_settings_rw;
GRANT SELECT (email_enabled, email_muted_categories) ON notification_preference TO edify_notice_settings_rw;
GRANT SELECT (sender_id) ON notification TO edify_notice_settings_rw;

-- ── A device turned on or off ──
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_push_device_owner;
GRANT USAGE ON SCHEMA public TO edify_push_device_owner;
GRANT SELECT (id, is_active, deleted_at) ON "user" TO edify_push_device_owner;
GRANT SELECT (id, user_id, endpoint_hash, revoked_at),
      INSERT (id, created_at, updated_at, user_id, kind, endpoint, endpoint_hash, p256dh, auth, user_agent, device_label,
              last_seen_at, failure_count, last_error, revoked_reason),
      UPDATE (updated_at, user_id, kind, endpoint, p256dh, auth, user_agent, device_label, last_seen_at, failure_count,
              last_error, revoked_at, revoked_reason)
  ON notification_push_subscription TO edify_push_device_owner;

CREATE SCHEMA IF NOT EXISTS gateway_push_devices AUTHORIZATION edify_push_device_owner;
REVOKE ALL ON SCHEMA gateway_push_devices FROM PUBLIC;
SET ROLE edify_push_device_owner;

-- push.subscribe and push.register_app: one device is one row, named by its
-- address; turning it on again refreshes it, and another person turning it
-- on takes it over. out_new is true when this person was not already told
-- here, so the device gets its first message.
CREATE OR REPLACE FUNCTION gateway_push_devices.turn_on(
  p_new_id varchar, p_user varchar, p_kind varchar, p_endpoint text, p_p256dh varchar, p_auth varchar,
  p_user_agent varchar, p_label varchar, p_at timestamptz
) RETURNS TABLE (out_id varchar, out_new boolean)
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_hash varchar := encode(sha256(convert_to(p_endpoint, 'UTF8')), 'hex');
  held record;
BEGIN
  IF p_kind NOT IN ('web', 'android', 'ios') OR COALESCE(p_endpoint, '') = '' OR length(p_endpoint) > 4096 THEN
    RAISE EXCEPTION 'that is not a device';
  END IF;
  IF NOT EXISTS (SELECT 1 FROM public."user" u WHERE u.id = p_user AND u.is_active AND u.deleted_at IS NULL) THEN
    RETURN;
  END IF;
  PERFORM pg_advisory_xact_lock(hashtextextended(v_hash, 0));
  SELECT s.id, s.user_id, s.revoked_at INTO held FROM public.notification_push_subscription s
   WHERE s.endpoint_hash = v_hash;
  IF FOUND THEN
    UPDATE public.notification_push_subscription s SET updated_at = p_at, user_id = p_user, kind = p_kind,
      endpoint = p_endpoint, p256dh = p_p256dh, auth = p_auth, user_agent = left(p_user_agent, 255),
      device_label = left(p_label, 64), last_seen_at = p_at, failure_count = 0, last_error = '', revoked_at = NULL,
      revoked_reason = '' WHERE s.id = held.id;
    RETURN QUERY SELECT held.id, held.user_id <> p_user OR held.revoked_at IS NOT NULL;
    RETURN;
  END IF;
  INSERT INTO public.notification_push_subscription (id, created_at, updated_at, user_id, kind, endpoint, endpoint_hash,
    p256dh, auth, user_agent, device_label, last_seen_at, failure_count, last_error, revoked_reason)
  VALUES (p_new_id, p_at, p_at, p_user, p_kind, p_endpoint, v_hash, p_p256dh, p_auth, left(p_user_agent, 255),
    left(p_label, 64), p_at, 0, '', '');
  RETURN QUERY SELECT p_new_id, true;
END
$fn$;

-- push.unsubscribe: this device, by its address, no longer wants this
-- person's notifications. The row is kept, marked revoked.
CREATE OR REPLACE FUNCTION gateway_push_devices.turn_off(p_user varchar, p_endpoint text, p_reason varchar, p_at timestamptz)
RETURNS integer LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  changed integer;
BEGIN
  UPDATE public.notification_push_subscription s SET revoked_at = p_at, revoked_reason = left(p_reason, 64)
   WHERE s.endpoint_hash = encode(sha256(convert_to(COALESCE(p_endpoint, ''), 'UTF8')), 'hex')
     AND s.user_id = p_user AND s.revoked_at IS NULL;
  GET DIAGNOSTICS changed = ROW_COUNT;
  RETURN changed;
END
$fn$;

-- The same from the list of a person's own devices, by its row.
CREATE OR REPLACE FUNCTION gateway_push_devices.turn_off_listed(p_user varchar, p_id varchar, p_at timestamptz)
RETURNS integer LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  changed integer;
BEGIN
  UPDATE public.notification_push_subscription s SET revoked_at = p_at, revoked_reason = 'turned_off'
   WHERE s.id = p_id AND s.user_id = p_user AND s.revoked_at IS NULL;
  GET DIAGNOSTICS changed = ROW_COUNT;
  RETURN changed;
END
$fn$;
REVOKE ALL ON FUNCTION gateway_push_devices.turn_on(varchar, varchar, varchar, text, varchar, varchar, varchar, varchar, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_push_devices.turn_off(varchar, text, varchar, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_push_devices.turn_off_listed(varchar, varchar, timestamptz) FROM PUBLIC;
RESET ROLE;

GRANT USAGE ON SCHEMA gateway_push_devices TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_push_devices.turn_on(varchar, varchar, varchar, text, varchar, varchar, varchar, varchar, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_push_devices.turn_off(varchar, text, varchar, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_push_devices.turn_off_listed(varchar, varchar, timestamptz) TO edify_gateway;

-- ── An event held back ──
-- A claimed event whose time has not come (quiet hours): pending again until
-- then, without using one of its attempts.
SET ROLE edify_outbox_owner;
CREATE OR REPLACE FUNCTION gateway_outbox.postpone(p_id varchar, p_until timestamptz, p_now timestamptz) RETURNS boolean
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.outbox_event e SET status = 'pending', next_attempt_at = LEAST(p_until, p_now + interval '1 day'),
    locked_by = '', locked_until = NULL, updated_at = p_now
   WHERE e.id = p_id AND e.status = 'processing';
  RETURN FOUND;
END
$fn$;
REVOKE ALL ON FUNCTION gateway_outbox.postpone(varchar, timestamptz, timestamptz) FROM PUBLIC;
RESET ROLE;
GRANT EXECUTE ON FUNCTION gateway_outbox.postpone(varchar, timestamptz, timestamptz) TO edify_gateway;
