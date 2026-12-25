-- What the Impact Assessment review pages, a partner's assignment page, the
-- help manager and the last role dashboards read and save.
-- Applied by apply-roles.sh to a development, test or staging database,
-- after upload_people_roles.sql; never to production without the owner's
-- approval at cutover.
--
-- Grants only. No table, column, index, constraint or row of the existing
-- schema is touched. The only rows this lets the gateway delete are a help
-- draft's own readers and pages, which its form replaces whole.

-- ── Reading ────────────────────────────────────────────────────────────────

-- The review workspace: why the work was sent back before.
GRANT SELECT (id, verification_id, comment, created_by, created_at) ON ia_verification_comment TO edify_gateway_ro;
-- A hand-over: why the school was chosen, and the assessment it came from.
GRANT SELECT (recommendation_reason, source_ssa_id) ON partner_assignment TO edify_gateway_ro;
-- The help manager: every article and where it stands, the pages each one
-- explains, and the steps it has taken.
GRANT SELECT (source_paths, published_at, author_id) ON help_center_helparticle TO edify_gateway_ro;
GRANT SELECT (id, article_id) ON help_center_helparticleroleaccess TO edify_gateway_ro;
GRANT SELECT (id, article_id, route_pattern, route_name, workflow_status, priority) ON help_center_helparticleroutecontext TO edify_gateway_ro;
GRANT SELECT (id, article_id, version, state, change_summary, reviewer_name, reviewed_at, created_at) ON help_center_helparticleversion TO edify_gateway_ro;

-- The Regional Lead's dashboard: the follow-ups they sent, newest first.
GRANT SELECT (detected_at) ON team_action TO edify_gateway_ro;
-- The HR dashboard: how long a hire takes, the cases closed this year, and a
-- pulse answer's country, so that each country's morale can be shown once
-- five people there have answered. Never who answered.
GRANT SELECT (approved_at) ON hr_vacancy TO edify_gateway_ro;
GRANT SELECT (provisioned_at) ON hr_application TO edify_gateway_ro;
GRANT SELECT (closed_at) ON hr_relations_case TO edify_gateway_ro;
GRANT SELECT (country) ON hr_pulse_response TO edify_gateway_ro;

-- ── Saving ─────────────────────────────────────────────────────────────────

-- A help draft, its revision and each step of its review.
GRANT INSERT (id, created_at, updated_at, title, slug, summary, content, search_document, category_id, feature, workflow, keywords, source_paths, state,
  version, author_id, reviewer_name, estimated_reading_minutes),
  UPDATE (title, slug, summary, content, search_document, category_id, feature, workflow, keywords, source_paths, state, version, reviewer_id, reviewer_name,
  last_reviewed_at, published_at, review_due_at, estimated_reading_minutes, updated_at) ON help_center_helparticle TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, article_id, role), DELETE ON help_center_helparticleroleaccess TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, article_id, route_pattern, route_name, workflow_status, priority), DELETE
  ON help_center_helparticleroutecontext TO edify_activities_rw;
-- A version is added once and never changed.
GRANT INSERT (id, created_at, updated_at, article_id, version, state, snapshot, change_summary, author_id, reviewer_id, reviewer_name, reviewed_at)
  ON help_center_helparticleversion TO edify_activities_rw;
