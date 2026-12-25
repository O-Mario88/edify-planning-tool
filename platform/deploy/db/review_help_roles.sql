-- What the Impact Assessment review pages, a partner's assignment page, the
-- help manager and the last role dashboards read and save.
-- Applied by apply-roles.sh to a development, test or staging database,
-- after upload_people_roles.sql; never to production without the owner's
-- approval at cutover.
--
-- Grants only. No table, column, index, constraint or row of the existing
-- schema is touched, and nothing here may delete a row.

-- ── Reading ────────────────────────────────────────────────────────────────

-- The review workspace: why the work was sent back before.
GRANT SELECT (id, verification_id, comment, created_by, created_at) ON ia_verification_comment TO edify_gateway_ro;
-- A hand-over: why the school was chosen, and the assessment it came from.
GRANT SELECT (recommendation_reason, source_ssa_id) ON partner_assignment TO edify_gateway_ro;
