-- What a task given by the Regional Vice President holds beyond the existing
-- assignment (hr_extra_assignment, the one task engine): where it applies,
-- the reminders and progress said about it, and its files. And what a direct
-- report puts to the RVP: recommendations, challenges and risks.

CREATE TABLE org_structure.task (
  task_id varchar(30) PRIMARY KEY,
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  follows_task_id varchar(30),
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE INDEX task_region ON org_structure.task (region_id, created_at);

-- No row: the task is for the whole region.
CREATE TABLE org_structure.task_country (
  task_id varchar(30) NOT NULL REFERENCES org_structure.task (task_id),
  country_id uuid NOT NULL,
  PRIMARY KEY (task_id, country_id)
);

CREATE TABLE org_structure.task_event (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  task_id varchar(30) NOT NULL REFERENCES org_structure.task (task_id),
  kind varchar(20) NOT NULL,
  body text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT task_event_kind CHECK (kind IN ('assigned', 'reminder', 'progress_request', 'progress_update', 'follow_up',
    'acknowledged', 'started', 'submitted', 'returned', 'accepted', 'cancelled'))
);
CREATE INDEX task_event_task ON org_structure.task_event (task_id, at);

CREATE TABLE org_structure.task_file (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  task_id varchar(30) NOT NULL REFERENCES org_structure.task (task_id),
  file_name varchar(255) NOT NULL,
  stored_name varchar(120) NOT NULL,
  content_type varchar(120) NOT NULL,
  part varchar(12) NOT NULL,
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT task_file_part CHECK (part IN ('brief', 'evidence'))
);
CREATE INDEX task_file_task ON org_structure.task_file (task_id);

CREATE TABLE org_structure.recommendation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  country_id uuid,
  author_user_id varchar(30) NOT NULL,
  position_key varchar(40) NOT NULL,
  fy varchar(4) NOT NULL,
  kind varchar(16) NOT NULL,
  title varchar(200) NOT NULL,
  body text NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'open',
  created_at timestamptz NOT NULL,
  response text NOT NULL DEFAULT '',
  responded_by varchar(30),
  responded_at timestamptz,
  CONSTRAINT recommendation_kind CHECK (kind IN ('recommendation', 'challenge', 'risk', 'achievement')),
  CONSTRAINT recommendation_status CHECK (status IN ('open', 'accepted', 'declined', 'noted', 'done'))
);
CREATE INDEX recommendation_region ON org_structure.recommendation (region_id, fy, created_at);
CREATE INDEX recommendation_author ON org_structure.recommendation (author_user_id, fy);

GRANT SELECT, INSERT ON org_structure.task, org_structure.task_country, org_structure.task_event, org_structure.task_file TO edify_org_rw;
GRANT SELECT, INSERT, UPDATE ON org_structure.recommendation TO edify_org_rw;
