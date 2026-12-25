-- What is decided about education technology: which projects are EdTech ones,
-- who approves for the organization, the country EdTech plans, the regional
-- strategy, the reports, and every decision taken on them.

CREATE TABLE edtech.project (
  project_id varchar(30) PRIMARY KEY,
  is_edtech boolean NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL
);

-- People who approve and hold no regional position: the Chief Operating
-- Officer and the development team's approver of stories. An administrator
-- appoints them for a time; they read only what is put to them.
CREATE TABLE edtech.approver (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind varchar(12) NOT NULL,
  user_id varchar(30) NOT NULL,
  starts_on date NOT NULL,
  ends_on date,
  ended_at timestamptz,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT approver_kind CHECK (kind IN ('coo', 'stories')),
  CONSTRAINT approver_dates CHECK (ends_on IS NULL OR ends_on >= starts_on)
);
CREATE INDEX approver_user ON edtech.approver (user_id);

-- A plan (one country and year), a strategy (one region and year) or a
-- report (one region and period), in numbered versions. Once approved it is
-- never written again: a change is the next version.
CREATE TABLE edtech.document (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind varchar(12) NOT NULL,
  region_id uuid NOT NULL,
  country_id uuid,
  fy varchar(4) NOT NULL,
  version integer NOT NULL DEFAULT 1,
  title varchar(200) NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'draft',
  period varchar(12) NOT NULL DEFAULT '',
  period_start date,
  period_end date,
  due_on date,
  parts jsonb NOT NULL DEFAULT '{}',
  figures jsonb,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  submitted_by varchar(30),
  submitted_at timestamptz,
  waiting_since timestamptz,
  reminded_at timestamptz,
  settled_at timestamptz,
  CONSTRAINT document_kind CHECK (kind IN ('plan', 'strategy', 'report')),
  CONSTRAINT document_status CHECK (status IN ('draft', 'returned', 'lead', 'rvp', 'coo', 'approved', 'replaced')),
  CONSTRAINT document_country CHECK ((kind = 'plan') = (country_id IS NOT NULL)),
  CONSTRAINT document_version CHECK (version >= 1)
);
CREATE UNIQUE INDEX document_one ON edtech.document (kind, region_id, (coalesce(country_id, region_id)), fy, period, (coalesce(period_start, date '2000-01-01')), version);
CREATE UNIQUE INDEX document_open ON edtech.document (kind, region_id, (coalesce(country_id, region_id)), fy, period, (coalesce(period_start, date '2000-01-01')))
  WHERE status IN ('draft', 'returned', 'lead', 'rvp', 'coo');
CREATE UNIQUE INDEX document_in_force ON edtech.document (kind, region_id, (coalesce(country_id, region_id)), fy, period, (coalesce(period_start, date '2000-01-01')))
  WHERE status = 'approved';
CREATE INDEX document_waiting ON edtech.document (status, waiting_since);

CREATE TABLE edtech.plan_line (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  document_id uuid NOT NULL REFERENCES edtech.document (id),
  priority varchar(40) NOT NULL,
  work varchar(20) NOT NULL,
  what varchar(255) NOT NULL,
  school_type varchar(12) NOT NULL DEFAULT '',
  quarter integer NOT NULL,
  schools integer NOT NULL DEFAULT 0,
  target integer NOT NULL DEFAULT 0,
  budget bigint NOT NULL DEFAULT 0,
  currency varchar(3) NOT NULL DEFAULT '',
  removed_at timestamptz,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT plan_line_quarter CHECK (quarter BETWEEN 1 AND 4),
  CONSTRAINT plan_line_amounts CHECK (schools >= 0 AND target >= 0 AND budget >= 0)
);
CREATE INDEX plan_line_document ON edtech.plan_line (document_id);

-- What was done on a line the platform cannot count by itself.
CREATE TABLE edtech.plan_progress (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  line_id uuid NOT NULL REFERENCES edtech.plan_line (id),
  done integer NOT NULL,
  note text NOT NULL,
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT plan_progress_done CHECK (done >= 0)
);
CREATE INDEX plan_progress_line ON edtech.plan_progress (line_id, at);

-- Every decision and move on a record of this schema, kept for good.
CREATE TABLE edtech.decision (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  subject_kind varchar(20) NOT NULL,
  subject_id uuid NOT NULL,
  stage varchar(12) NOT NULL,
  decision varchar(20) NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  by_role varchar(64) NOT NULL DEFAULT '',
  at timestamptz NOT NULL
);
CREATE INDEX decision_subject ON edtech.decision (subject_kind, subject_id, at);

-- A country's number for a priority: proposed by the Country Director or the
-- coordinator, agreed by Impact Assessment. The last agreed one counts.
CREATE TABLE edtech.target (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  country_id uuid NOT NULL,
  fy varchar(4) NOT NULL,
  priority varchar(40) NOT NULL,
  school_type varchar(12) NOT NULL DEFAULT '',
  value integer NOT NULL,
  why text NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'proposed',
  proposed_by varchar(30) NOT NULL,
  proposed_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  note text NOT NULL DEFAULT '',
  CONSTRAINT target_status CHECK (status IN ('proposed', 'agreed', 'declined', 'replaced')),
  CONSTRAINT target_value CHECK (value >= 0)
);
CREATE UNIQUE INDEX target_agreed ON edtech.target (country_id, fy, priority, school_type) WHERE status = 'agreed';
CREATE UNIQUE INDEX target_proposed ON edtech.target (country_id, fy, priority, school_type) WHERE status = 'proposed';

CREATE TABLE edtech.milestone (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid,
  fy varchar(4) NOT NULL,
  title varchar(200) NOT NULL,
  priority varchar(40) NOT NULL DEFAULT '',
  owner_user_id varchar(30) NOT NULL,
  due_on date NOT NULL,
  done_at timestamptz,
  done_note text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE INDEX milestone_region ON edtech.milestone (region_id, fy, due_on);

-- The month's meeting about a country, its figures frozen when it is held.
CREATE TABLE edtech.review (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  month date NOT NULL,
  meeting_on date NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'planned',
  figures jsonb,
  attended text NOT NULL DEFAULT '',
  decisions text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  held_by varchar(30),
  held_at timestamptz,
  CONSTRAINT review_status CHECK (status IN ('planned', 'held')),
  CONSTRAINT review_one UNIQUE (country_id, month)
);

-- The tasks a review or a suggestion made: existing extra assignments.
CREATE TABLE edtech.task (
  assignment_id varchar(30) PRIMARY KEY,
  country_id uuid NOT NULL,
  review_id uuid REFERENCES edtech.review (id),
  suggestion_key varchar(120) NOT NULL DEFAULT '',
  reminded_at timestamptz,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE INDEX task_review ON edtech.task (review_id);

-- A form sent twice makes one record: each form carries its own key.
CREATE TABLE edtech.sent_form (
  form_key varchar(64) PRIMARY KEY,
  user_id varchar(30) NOT NULL,
  path varchar(400) NOT NULL,
  at timestamptz NOT NULL
);

GRANT SELECT, INSERT, UPDATE ON edtech.project, edtech.approver, edtech.document, edtech.plan_line, edtech.target, edtech.milestone, edtech.review, edtech.task TO edify_edtech_rw;
GRANT SELECT, INSERT ON edtech.plan_progress, edtech.decision, edtech.sent_form TO edify_edtech_rw;
