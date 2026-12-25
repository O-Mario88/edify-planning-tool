-- Native Go Messaging writes: read-thread (auto mark-read), reply, compose,
-- drafts, attachments, star, and archive (docs/migration/189).
--
-- Keeps edify_gateway read-only by default; all writes pass through narrow
-- SECURITY DEFINER functions owned by edify_messaging_owner (NOLOGIN NOINHERIT).
-- Preserves read-only system threads and participant-only access enforcement.
--
-- Idempotent. Applied by apply-roles.sh and integration TestMain.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_messaging_owner') THEN
    CREATE ROLE edify_messaging_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT;
  END IF;
END
$$;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_messaging_owner;
GRANT USAGE ON SCHEMA public TO edify_messaging_owner;

GRANT SELECT, INSERT, UPDATE ON messaging_messagethread TO edify_messaging_owner;
GRANT SELECT, INSERT, UPDATE ON messaging_messageparticipant TO edify_messaging_owner;
GRANT SELECT, INSERT, UPDATE ON message TO edify_messaging_owner;
GRANT SELECT, INSERT ON messaging_messageattachment TO edify_messaging_owner;
GRANT SELECT, INSERT, UPDATE, DELETE ON messaging_messagedraft TO edify_messaging_owner;
GRANT SELECT (id, name, email, active_role, is_active, status, deleted_at) ON "user" TO edify_messaging_owner;

CREATE SCHEMA IF NOT EXISTS gateway_messaging AUTHORIZATION edify_messaging_owner;
REVOKE ALL ON SCHEMA gateway_messaging FROM PUBLIC;

SET ROLE edify_messaging_owner;

-- Verifies participant access and marks the thread read for p_user_id.
CREATE OR REPLACE FUNCTION gateway_messaging.mark_thread_read(
  p_thread_id text,
  p_user_id   text,
  p_at        timestamptz
) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  UPDATE public.messaging_messageparticipant
     SET last_read_at = p_at,
         updated_at   = p_at
   WHERE thread_id = p_thread_id AND user_id = p_user_id;
  IF NOT FOUND THEN
    RETURN false;
  END IF;
  UPDATE public.message
     SET status     = 'read',
         updated_at = p_at
   WHERE thread_id = p_thread_id AND recipient_id = p_user_id AND status = 'unread';
  RETURN true;
END
$fn$;

-- The first signatures of these two are gone: they took no copies, category
-- or message id, and a thread they started had no record.
DROP FUNCTION IF EXISTS gateway_messaging.send_reply(text, text, text, timestamptz);
DROP FUNCTION IF EXISTS gateway_messaging.create_thread(text, text[], text, text, text, text, text, timestamptz);

-- Whether the person takes part in the thread, or is the Admin, who reads
-- every thread (messaging.services._require_thread_access). The record's own
-- gate is the gateway's.
CREATE OR REPLACE FUNCTION gateway_messaging.takes_part(p_thread_id text, p_user_id text) RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT EXISTS (SELECT 1 FROM public.messaging_messageparticipant mp WHERE mp.thread_id = p_thread_id AND mp.user_id = p_user_id)
      OR EXISTS (SELECT 1 FROM public."user" u WHERE u.id = p_user_id AND u.active_role = 'Admin' AND u.deleted_at IS NULL)
$fn$;

-- Sends a reply into an existing thread (messaging.services.reply) and
-- answers who else takes part. A thread with nobody else in it is a system
-- notice, which cannot be replied to. The others' copies leave their archive,
-- so the reply is seen.
CREATE OR REPLACE FUNCTION gateway_messaging.send_reply(
  p_thread_id  text,
  p_message_id text,
  p_sender_id  text,
  p_body       text,
  p_at         timestamptz
) RETURNS text[]
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_thread record;
  v_others text[];
BEGIN
  SELECT t.id, t.is_system_generated, t.context_type, t.context_id, t.participant_a_id, t.participant_b_id
    INTO v_thread FROM public.messaging_messagethread t WHERE t.id = p_thread_id FOR UPDATE;
  IF NOT FOUND OR NOT gateway_messaging.takes_part(p_thread_id, p_sender_id) THEN
    RAISE EXCEPTION 'FORBIDDEN: You are not a participant in this conversation thread.';
  END IF;

  SELECT COALESCE(array_agg(mp.user_id::text ORDER BY mp.created_at, mp.id), ARRAY[]::text[])
    INTO v_others FROM public.messaging_messageparticipant mp
   WHERE mp.thread_id = p_thread_id AND mp.user_id <> p_sender_id;
  IF cardinality(v_others) = 0 AND NOT v_thread.is_system_generated THEN
    -- A thread from before participants were rows.
    v_others := array_remove(array_remove(ARRAY[v_thread.participant_a_id, v_thread.participant_b_id]::text[], p_sender_id), NULL);
  END IF;
  IF cardinality(v_others) = 0 THEN
    RAISE EXCEPTION 'READONLY: This system conversation is read-only.';
  END IF;

  INSERT INTO public.message (created_at, updated_at, id, sender_id, recipient_id, body, context_type, context_id,
    priority, action_required, status, thread_id, is_system_generated)
  VALUES (p_at, p_at, p_message_id, p_sender_id, v_others[1], p_body, v_thread.context_type, v_thread.context_id,
    'normal', false, 'unread', p_thread_id, false);
  UPDATE public.messaging_messagethread SET last_reply_at = p_at, updated_at = p_at WHERE id = p_thread_id;
  UPDATE public.messaging_messageparticipant SET last_read_at = p_at WHERE thread_id = p_thread_id AND user_id = p_sender_id;
  UPDATE public.messaging_messageparticipant SET archived_at = NULL
   WHERE thread_id = p_thread_id AND user_id <> p_sender_id AND archived_at IS NOT NULL;
  RETURN v_others;
END
$fn$;

-- Sends a new message about a record (messaging.services.send) and answers
-- its thread: one recipient and no copies reuses the pair's thread on the
-- same record and subject; anything else starts one. Every participant must
-- be an active account.
CREATE OR REPLACE FUNCTION gateway_messaging.start_thread(
  p_thread_id     text,
  p_message_id    text,
  p_sender_id     text,
  p_to            text[],
  p_cc            text[],
  p_subject       text,
  p_body          text,
  p_category      text,
  p_priority      text,
  p_context_type  text,
  p_context_id    text,
  p_context_label text,
  p_linked        jsonb,
  p_at            timestamptz
) RETURNS text
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_pair   text[];
  v_thread text;
  v_person record;
BEGIN
  IF cardinality(p_to) = 0 OR COALESCE(p_context_type, '') = '' OR COALESCE(p_context_id, '') = '' THEN
    RAISE EXCEPTION 'gateway_messaging: a new message needs a recipient and a record';
  END IF;
  IF (SELECT count(*) FROM public."user" u WHERE u.id = ANY(p_to || p_cc) AND u.id <> p_sender_id
        AND u.deleted_at IS NULL AND u.status = 'active') <> cardinality(p_to) + cardinality(p_cc) THEN
    RAISE EXCEPTION 'gateway_messaging: a recipient is not an active account';
  END IF;

  IF cardinality(p_to) = 1 AND cardinality(p_cc) = 0 THEN
    SELECT array_agg(x ORDER BY x COLLATE "C") INTO v_pair FROM unnest(ARRAY[p_sender_id, p_to[1]]) AS x;
    PERFORM pg_advisory_xact_lock(hashtext('messaging:' || v_pair[1] || ':' || v_pair[2] || ':' || p_context_id));
    SELECT t.id INTO v_thread FROM public.messaging_messagethread t
     WHERE t.participant_a_id = v_pair[1] AND t.participant_b_id = v_pair[2]
       AND t.context_type = p_context_type AND t.context_id = p_context_id AND t.subject = p_subject
     ORDER BY t.created_at, t.id LIMIT 1;
  END IF;
  IF v_thread IS NULL THEN
    v_thread := p_thread_id;
    INSERT INTO public.messaging_messagethread (created_at, updated_at, id, subject, context_type, context_id,
      participant_a_id, participant_b_id, category, context_label, created_by, is_system_generated, last_reply_at, priority, linked_items)
    VALUES (p_at, p_at, v_thread, p_subject, p_context_type, p_context_id, v_pair[1], v_pair[2], NULLIF(p_category, ''),
      p_context_label, p_sender_id, false, p_at, p_priority, p_linked);
  ELSE
    UPDATE public.messaging_messagethread
       SET last_reply_at = p_at, updated_at = p_at,
           linked_items = CASE WHEN linked_items = '[]'::jsonb THEN p_linked ELSE linked_items END
     WHERE id = v_thread;
  END IF;

  FOR v_person IN
    SELECT p_sender_id AS who, 'to' AS kind, 0 AS n
    UNION ALL SELECT x, 'to', o FROM unnest(p_to) WITH ORDINALITY AS r (x, o)
    UNION ALL SELECT x, 'cc', 1000 + o FROM unnest(p_cc) WITH ORDINALITY AS r (x, o)
    ORDER BY 3
  LOOP
    INSERT INTO public.messaging_messageparticipant (created_at, updated_at, id, user_id, recipient_type, starred, thread_id)
    VALUES (p_at + v_person.n * interval '1 microsecond', p_at, 'mp_' || substr(md5(v_thread || ':' || v_person.who), 1, 24),
      v_person.who, v_person.kind, false, v_thread)
    ON CONFLICT (thread_id, user_id) DO NOTHING;
  END LOOP;

  INSERT INTO public.message (created_at, updated_at, id, sender_id, recipient_id, body, category, context_type, context_id,
    priority, action_required, status, thread_id, is_system_generated)
  VALUES (p_at, p_at, p_message_id, p_sender_id, p_to[1], p_body, NULLIF(p_category, ''), p_context_type, p_context_id,
    p_priority, false, 'unread', v_thread, false);
  UPDATE public.messaging_messageparticipant SET last_read_at = p_at WHERE thread_id = v_thread AND user_id = p_sender_id;
  UPDATE public.messaging_messageparticipant SET archived_at = NULL
   WHERE thread_id = v_thread AND user_id <> p_sender_id AND archived_at IS NOT NULL;
  RETURN v_thread;
END
$fn$;

-- Adds a stored file to a message its sender has just written.
CREATE OR REPLACE FUNCTION gateway_messaging.attach(
  p_id text, p_message_id text, p_user_id text, p_file text, p_name text, p_type text, p_size integer, p_at timestamptz
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  INSERT INTO public.messaging_messageattachment (created_at, updated_at, id, message_id, file, file_name, file_type, file_size, uploaded_by)
  SELECT p_at, p_at, p_id, m.id, p_file, p_name, p_type, p_size, p_user_id
    FROM public.message m WHERE m.id = p_message_id AND m.sender_id = p_user_id AND m.created_at = p_at;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'gateway_messaging: a file joins only the message being sent';
  END IF;
END
$fn$;

-- The files of a thread the person takes part in (or one file, by its id).
CREATE OR REPLACE FUNCTION gateway_messaging.attachments(p_thread_id text, p_file_id text, p_user_id text)
RETURNS TABLE(id text, message_id text, thread_id text, file text, file_name text, file_type text, file_size integer)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT a.id::text, a.message_id::text, m.thread_id::text, a.file::text, a.file_name::text, COALESCE(a.file_type, '')::text, a.file_size
    FROM public.messaging_messageattachment a JOIN public.message m ON m.id = a.message_id
   WHERE (m.thread_id = p_thread_id OR a.id = p_file_id) AND gateway_messaging.takes_part(m.thread_id, p_user_id)
   ORDER BY a.created_at, a.id
$fn$;

-- The thread of one message, for a notice's link.
CREATE OR REPLACE FUNCTION gateway_messaging.thread_of(p_message_id text, p_user_id text) RETURNS text
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT m.thread_id::text FROM public.message m
   WHERE m.id = p_message_id AND gateway_messaging.takes_part(m.thread_id, p_user_id)
$fn$;

-- A person's own drafts: kept, read and dropped only by them.
CREATE OR REPLACE FUNCTION gateway_messaging.save_draft(
  p_id text, p_user_id text, p_subject text, p_category text, p_context_type text, p_context_id text,
  p_to jsonb, p_cc jsonb, p_body text, p_at timestamptz
) RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  INSERT INTO public.messaging_messagedraft AS d (created_at, updated_at, id, user_id, subject, category, context_type, context_id, recipient_ids, cc_ids, body)
  VALUES (p_at, p_at, p_id, p_user_id, p_subject, NULLIF(p_category, ''), p_context_type, p_context_id, p_to, p_cc, p_body)
  ON CONFLICT (id) DO UPDATE SET updated_at = excluded.updated_at, subject = excluded.subject, category = excluded.category,
    context_type = excluded.context_type, context_id = excluded.context_id, recipient_ids = excluded.recipient_ids,
    cc_ids = excluded.cc_ids, body = excluded.body
  WHERE d.user_id = p_user_id
$fn$;
CREATE OR REPLACE FUNCTION gateway_messaging.drafts(p_user_id text)
RETURNS TABLE(id text, subject text, category text, context_type text, context_id text, recipient_ids jsonb, cc_ids jsonb, body text, updated_at timestamptz)
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT d.id::text, d.subject::text, COALESCE(d.category, '')::text, COALESCE(d.context_type, '')::text, COALESCE(d.context_id, '')::text,
         d.recipient_ids, d.cc_ids, d.body, d.updated_at
    FROM public.messaging_messagedraft d WHERE d.user_id = p_user_id ORDER BY d.updated_at DESC
$fn$;
CREATE OR REPLACE FUNCTION gateway_messaging.drop_draft(p_id text, p_user_id text) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  DELETE FROM public.messaging_messagedraft WHERE id = p_id AND user_id = p_user_id;
  RETURN FOUND;
END
$fn$;

-- Updates participant-specific star / archive state strictly for p_user_id.
CREATE OR REPLACE FUNCTION gateway_messaging.update_participant_state(
  p_thread_id text,
  p_user_id   text,
  p_action    text,
  p_at        timestamptz
) RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
BEGIN
  CASE lower(trim(p_action))
    WHEN 'star' THEN
      UPDATE public.messaging_messageparticipant
         SET starred = true, updated_at = p_at
       WHERE thread_id = p_thread_id AND user_id = p_user_id;
    WHEN 'unstar' THEN
      UPDATE public.messaging_messageparticipant
         SET starred = false, updated_at = p_at
       WHERE thread_id = p_thread_id AND user_id = p_user_id;
    WHEN 'archive' THEN
      UPDATE public.messaging_messageparticipant
         SET archived_at = p_at, updated_at = p_at
       WHERE thread_id = p_thread_id AND user_id = p_user_id;
    WHEN 'unarchive' THEN
      UPDATE public.messaging_messageparticipant
         SET archived_at = NULL, updated_at = p_at
       WHERE thread_id = p_thread_id AND user_id = p_user_id;
    ELSE
      RAISE EXCEPTION 'Unknown message state action: %', p_action;
  END CASE;
  RETURN FOUND;
END
$fn$;

-- Reads messages in a thread strictly if p_user_id takes part in it.
CREATE OR REPLACE FUNCTION gateway_messaging.read_thread_messages(
  p_thread_id text,
  p_user_id   text
) RETURNS TABLE(
  id text,
  sender_id text,
  sender_name text,
  body text,
  is_system_generated boolean,
  created_at timestamptz
)
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
  SELECT m.id::text, m.sender_id::text, COALESCE(u.name, CASE WHEN m.is_system_generated THEN 'System' ELSE m.sender_id END)::text,
         m.body::text, m.is_system_generated, m.created_at
    FROM public.message m
    LEFT JOIN public."user" u ON u.id = m.sender_id
   WHERE m.thread_id = p_thread_id
     AND gateway_messaging.takes_part(p_thread_id, p_user_id)
   ORDER BY m.created_at ASC, m.id ASC;
$fn$;

REVOKE ALL ON FUNCTION gateway_messaging.mark_thread_read(text, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.takes_part(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.send_reply(text, text, text, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.start_thread(text, text, text, text[], text[], text, text, text, text, text, text, text, jsonb, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.attach(text, text, text, text, text, text, integer, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.attachments(text, text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.thread_of(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.save_draft(text, text, text, text, text, text, jsonb, jsonb, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.drafts(text) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.drop_draft(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.update_participant_state(text, text, text, timestamptz) FROM PUBLIC;
REVOKE ALL ON FUNCTION gateway_messaging.read_thread_messages(text, text) FROM PUBLIC;

RESET ROLE;

GRANT USAGE ON SCHEMA gateway_messaging TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.mark_thread_read(text, text, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.takes_part(text, text) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.send_reply(text, text, text, text, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.start_thread(text, text, text, text[], text[], text, text, text, text, text, text, text, jsonb, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.attach(text, text, text, text, text, text, integer, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.attachments(text, text, text) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.thread_of(text, text) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.save_draft(text, text, text, text, text, text, jsonb, jsonb, text, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.drafts(text) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.drop_draft(text, text) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.update_participant_state(text, text, text, timestamptz) TO edify_gateway;
GRANT EXECUTE ON FUNCTION gateway_messaging.read_thread_messages(text, text) TO edify_gateway;
