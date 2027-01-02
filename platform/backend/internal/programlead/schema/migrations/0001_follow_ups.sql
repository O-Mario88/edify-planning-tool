-- Follow-ups. The work itself is an assignment of the existing engine
-- (hr_extra_assignment) and a task of the region (org_structure.task), so it
-- is on To-Do, is reminded and is reviewed like every other. Kept here is
-- what the task does not say: what page and record it came from, the gap, the
-- figures as they stood, whom it was passed on from, and an escalation.

CREATE TABLE program_lead.sent_form (
  form_key varchar(64) PRIMARY KEY,
  user_id varchar(30) NOT NULL,
  path varchar(400) NOT NULL,
  at timestamptz NOT NULL
);

CREATE TABLE program_lead.follow_up (
  task_id varchar(30) PRIMARY KEY,
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  -- root is the follow-up the Regional Program Lead sent; parent the one
  -- this was passed on from. Both are empty on that first one.
  root_id varchar(30),
  parent_id varchar(30),
  ask varchar(20) NOT NULL,
  issue varchar(40) NOT NULL DEFAULT '',
  source_page varchar(300) NOT NULL DEFAULT '',
  about_kind varchar(16) NOT NULL,
  about_id varchar(64) NOT NULL,
  about_name varchar(255) NOT NULL,
  responsible varchar(255) NOT NULL DEFAULT '',
  gap text NOT NULL,
  figures jsonb NOT NULL DEFAULT '[]',
  -- origin is the record of these pages it answers: an observation, a
  -- review's line, a recommendation, a staff development need.
  origin_kind varchar(16) NOT NULL DEFAULT '',
  origin_id uuid,
  escalated_at timestamptz,
  escalated_by varchar(30),
  escalation text NOT NULL DEFAULT '',
  directed_at timestamptz,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT follow_up_ask CHECK (ask IN ('correct', 'clarify', 'update', 'intervene', 'develop', 'follow', 'refer', 'delegated')),
  CONSTRAINT follow_up_about CHECK (about_kind IN ('country', 'school', 'staff', 'cluster', 'partner', 'activity', 'district')),
  CONSTRAINT follow_up_chain CHECK ((root_id IS NULL) = (parent_id IS NULL))
);
CREATE INDEX follow_up_region ON program_lead.follow_up (region_id, created_at);
CREATE INDEX follow_up_country ON program_lead.follow_up (country_id);
CREATE INDEX follow_up_root ON program_lead.follow_up (root_id);
CREATE INDEX follow_up_parent ON program_lead.follow_up (parent_id);
CREATE INDEX follow_up_origin ON program_lead.follow_up (origin_kind, origin_id);

-- A follow-up written and not sent yet: only its author sees it.
CREATE TABLE program_lead.follow_up_draft (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id varchar(30) NOT NULL,
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  title varchar(200) NOT NULL,
  form jsonb NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  sent_as varchar(30),
  dropped_at timestamptz
);
CREATE INDEX follow_up_draft_user ON program_lead.follow_up_draft (user_id);

GRANT SELECT ON program_lead.schema_migration TO edify_program_lead_rw;
GRANT SELECT, INSERT ON program_lead.sent_form TO edify_program_lead_rw;
GRANT SELECT, INSERT, UPDATE ON program_lead.follow_up, program_lead.follow_up_draft TO edify_program_lead_rw;
