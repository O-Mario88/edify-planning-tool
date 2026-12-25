-- The Document Library saved through Go (internal/uploadcenter Desk,
-- apps.documents.services): a response to a required policy, the reading
-- time, a new version and the lifecycle from review to publication.
--
-- Grants are column by column: what a person agreed to, a version's file and
-- a document's own words can be filed but never changed. Publishing a
-- document also refreshes the Help article that points at it, whose role
-- access is replaced (rows removed), so that one step is a narrow function
-- owned by a NOLOGIN role nobody is a member of.
--
-- Applied by apply-roles.sh and the integration TestMain. Idempotent. New
-- database objects: production needs the owner's approval at cutover.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'edify_documents_owner') THEN
    CREATE ROLE edify_documents_owner NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
  END IF;
END
$$;

-- What the viewer and the Manage page read.
GRANT SELECT (owner_id, require_reacknowledgement_on_new_version, print_allowed, help_visible, acknowledgement_due_days,
              help_article_id, help_keywords) ON document_asset TO edify_gateway_ro;
GRANT SELECT (document_id, file_extension, uri, mime_type, preview_uri, preview_error, scan_status, review_decision, uploaded_by,
              material_change, page_count, expiry_date, reviewed_at, published_at) ON document_version TO edify_gateway_ro;
GRANT SELECT (version_id, user_id, active_seconds, last_page) ON document_engagement_session TO edify_gateway_ro;

GRANT SELECT (id, title, slug, description, document_type, status, owner_id, agreement_statement, acknowledgement_reason,
              acknowledgement_required, agreement_required, comment_required, blocks_application_access,
              require_reacknowledgement_on_new_version, download_allowed, print_allowed, help_visible, required_reading_minutes,
              acknowledgement_due_days, current_version_id, help_article_id, help_keywords),
      INSERT (id, created_at, updated_at, title, slug, description, document_type, category, owner_id, country, confidentiality, status,
              acknowledgement_required, agreement_required, comment_required, agreement_statement, acknowledgement_reason,
              blocks_application_access, require_reacknowledgement_on_new_version, acknowledgement_due_days, required_reading_minutes,
              download_allowed, print_allowed, help_visible, help_category, help_keywords, created_by),
      UPDATE (status, current_version_id, updated_at) ON document_asset TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, document_id, role, country, region_id, team_lead_staff_id, partner_id, project_id, user_id)
  ON document_audience_rule TO edify_activities_rw;
GRANT SELECT (document_id, role, country, partner_id, project_id, user_id, effective_from) ON document_audience_rule TO edify_activities_rw;
GRANT SELECT (id, document_id, version_number, original_filename, file_extension, uri, mime_type, preview_status, preview_uri, preview_error,
              scan_status, review_decision, uploaded_by, material_change, page_count, effective_date, review_date, expiry_date,
              reviewed_at, published_at, superseded_at),
      INSERT (id, created_at, updated_at, document_id, version_number, uri, original_filename, mime_type, file_extension, file_size,
              checksum, effective_date, review_date, expiry_date, change_summary, material_change, uploaded_by, review_decision,
              review_note, preview_status, preview_uri, preview_error, scan_status, scan_detail),
      UPDATE (reviewed_by, reviewed_at, review_decision, review_note, published_by, published_at, superseded_at, preview_status,
              preview_uri, preview_error, preview_generated_at, page_count, updated_at)
  ON document_version TO edify_activities_rw;
GRANT SELECT (id, document_id, version_id, user_id, state, due_date, country_at_acknowledgement, active_reading_seconds, offline_attestation, created_at),
      INSERT (id, created_at, updated_at, document_id, version_id, user_id, state, choice, statement, comment, due_date,
              role_at_acknowledgement, country_at_acknowledgement, active_reading_seconds, session_count, viewer_completed,
              download_initiated, print_initiated, offline_attestation, offline_attestation_note, typed_full_name, reminder_count),
      UPDATE (choice, state, statement, comment, typed_full_name, responded_at, role_at_acknowledgement, active_reading_seconds,
              session_count, last_page_reached, viewer_completed, download_initiated, print_initiated, offline_attestation,
              offline_attestation_note, updated_at)
  ON document_acknowledgement TO edify_activities_rw;
GRANT SELECT (id, version_id, user_id, active_seconds, last_heartbeat_at, last_page, pages_viewed, finalised),
      INSERT (id, created_at, updated_at, document_id, version_id, user_id, started_at, last_heartbeat_at, active_seconds,
              pages_viewed, last_page, finalised),
      UPDATE (active_seconds, last_heartbeat_at, last_page, pages_viewed, finalised, updated_at)
  ON document_engagement_session TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, document_id, version_id, acknowledgement_id, author_id, author_role, author_country,
              body, status, response) ON document_comment TO edify_activities_rw;

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM edify_documents_owner;
GRANT USAGE ON SCHEMA public TO edify_documents_owner;
GRANT SELECT (id, title, description, document_type, help_article_id, help_keywords), UPDATE (help_article_id, updated_at)
  ON document_asset TO edify_documents_owner;
GRANT SELECT (id, slug), INSERT ON help_center_helpcategory TO edify_documents_owner;
GRANT SELECT (id, slug, version), INSERT,
      UPDATE (title, summary, content, category_id, keywords, state, published_at, last_reviewed_at, feature, workflow, version, updated_at)
  ON help_center_helparticle TO edify_documents_owner;
GRANT SELECT, INSERT, DELETE ON help_center_helparticleroleaccess TO edify_documents_owner;

CREATE SCHEMA IF NOT EXISTS gateway_documents AUTHORIZATION edify_documents_owner;
REVOKE ALL ON SCHEMA gateway_documents FROM PUBLIC;

SET ROLE edify_documents_owner;

-- help_sync.sync_help_mapping: the article that points at a published
-- document, made or refreshed, open to exactly the roles given.
CREATE OR REPLACE FUNCTION gateway_documents.sync_help(
  p_document varchar, p_article varchar, p_category varchar, p_slug varchar, p_category_name varchar, p_content jsonb,
  p_roles varchar[], p_reviewed timestamptz, p_now timestamptz)
  RETURNS TABLE(article_id varchar, was_created boolean)
  LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $fn$
DECLARE
  v_doc record;
  v_category varchar;
  v_slug varchar;
  v_n integer := 1;
BEGIN
  SELECT d.title, d.description, d.document_type, d.help_article_id, d.help_keywords INTO v_doc
    FROM public.document_asset d WHERE d.id = p_document;
  IF NOT FOUND THEN
    RAISE EXCEPTION 'gateway_documents: no such document';
  END IF;
  v_slug := lower(replace(p_category_name, ' ', '-'));
  SELECT c.id INTO v_category FROM public.help_center_helpcategory c WHERE c.slug = v_slug;
  IF v_category IS NULL THEN
    v_category := p_category;
    INSERT INTO public.help_center_helpcategory (id, created_at, updated_at, name, slug, description, icon, sort_order)
    VALUES (p_category, p_now, p_now, p_category_name, v_slug,
      'Organisational policies, manuals and approved training resources, published from the Document Library.', '', 50);
  END IF;
  article_id := v_doc.help_article_id;
  was_created := article_id IS NULL;
  IF was_created THEN
    article_id := p_article;
    v_slug := 'doc-' || left(p_slug, 160);
    WHILE EXISTS (SELECT 1 FROM public.help_center_helparticle a WHERE a.slug = v_slug) LOOP
      v_n := v_n + 1;
      v_slug := 'doc-' || left(p_slug, 150) || '-' || v_n;
    END LOOP;
    INSERT INTO public.help_center_helparticle (id, created_at, updated_at, title, slug, summary, content, search_document, category_id,
      feature, workflow, keywords, source_paths, state, version, reviewer_name, last_reviewed_at, published_at, estimated_reading_minutes)
    VALUES (p_article, p_now, p_now, left(v_doc.title, 180), v_slug, left(v_doc.description, 2000), p_content, '', v_category,
      'document_library', v_doc.document_type, COALESCE(v_doc.help_keywords, '[]'::jsonb), '[]'::jsonb, 'published', 1, '', p_reviewed, p_now, 3);
    UPDATE public.document_asset SET help_article_id = p_article, updated_at = p_now WHERE id = p_document;
  ELSE
    UPDATE public.help_center_helparticle a SET title = left(v_doc.title, 180), summary = left(v_doc.description, 2000),
      content = p_content, category_id = v_category, keywords = COALESCE(v_doc.help_keywords, '[]'::jsonb), state = 'published',
      published_at = p_now, last_reviewed_at = p_reviewed, feature = 'document_library', workflow = v_doc.document_type,
      version = COALESCE(a.version, 1) + 1, updated_at = p_now
    WHERE a.id = v_doc.help_article_id;
  END IF;
  -- Help is never open to more roles than the document is.
  DELETE FROM public.help_center_helparticleroleaccess r WHERE r.article_id = sync_help.article_id AND NOT (r.role = ANY(p_roles));
  INSERT INTO public.help_center_helparticleroleaccess (id, created_at, updated_at, role, article_id)
  SELECT 'c' || substr(md5(sync_help.article_id || ':' || wanted), 1, 24), p_now, p_now, wanted, sync_help.article_id
    FROM unnest(p_roles) AS wanted
   WHERE NOT EXISTS (SELECT 1 FROM public.help_center_helparticleroleaccess r
                      WHERE r.article_id = sync_help.article_id AND r.role = wanted);
  RETURN NEXT;
END
$fn$;

REVOKE ALL ON ALL FUNCTIONS IN SCHEMA gateway_documents FROM PUBLIC;
RESET ROLE;

GRANT USAGE ON SCHEMA gateway_documents TO edify_activities_rw;
GRANT EXECUTE ON FUNCTION
  gateway_documents.sync_help(varchar, varchar, varchar, varchar, varchar, jsonb, varchar[], timestamptz, timestamptz)
TO edify_activities_rw;
