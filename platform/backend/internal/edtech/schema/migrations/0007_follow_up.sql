-- What comes after a training: the follow-ups added to a visit that was
-- planned for something else, the students' projects seen at a school, and
-- the schools the Project Coordinator says used online learning each month.

-- A program's follow-up that is made at a visit planned for something else.
-- answers is what a member of staff said of it; a partner's own are with the
-- work it hands in (edtech.answer).
CREATE TABLE edtech.follow_up (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  school_id varchar(30) NOT NULL,
  activity_id varchar(30) NOT NULL,
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  answers jsonb NOT NULL DEFAULT '{}',
  said_by varchar(30),
  said_at timestamptz,
  dropped_by varchar(30),
  dropped_at timestamptz
);
CREATE UNIQUE INDEX follow_up_one ON edtech.follow_up (activity_id, project_id) WHERE dropped_at IS NULL;
CREATE INDEX follow_up_school ON edtech.follow_up (school_id, added_at);

-- The visit a record was made at, when it was one in the plan.
ALTER TABLE edtech.observation ADD COLUMN activity_id varchar(30) NOT NULL DEFAULT '';
ALTER TABLE edtech.readiness ADD COLUMN activity_id varchar(30) NOT NULL DEFAULT '';

-- A students' project as it was seen at a school. No learner is named.
CREATE TABLE edtech.project_look (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  school_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  seen_on date NOT NULL,
  title varchar(255) NOT NULL,
  kind varchar(20) NOT NULL,
  stage varchar(20) NOT NULL,
  note text NOT NULL DEFAULT '',
  photo varchar(120) NOT NULL DEFAULT '',
  activity_id varchar(30) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'pending',
  recorded_by varchar(30) NOT NULL,
  recorded_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  return_reason text NOT NULL DEFAULT '',
  CONSTRAINT project_look_status CHECK (status IN ('pending', 'confirmed', 'returned'))
);
CREATE INDEX project_look_school ON edtech.project_look (school_id, seen_on);

-- A week's list of follow-ups, sent once to each country.
CREATE TABLE edtech.weekly_list (
  country_id uuid NOT NULL,
  week date NOT NULL,
  schools integer NOT NULL,
  at timestamptz NOT NULL,
  PRIMARY KEY (country_id, week)
);

-- A month of the online program, and what was attached to show it.
CREATE TABLE edtech.online_month (
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  month date NOT NULL,
  report varchar(120) NOT NULL DEFAULT '',
  report_name varchar(255) NOT NULL DEFAULT '',
  entered_by varchar(30) NOT NULL,
  entered_at timestamptz NOT NULL,
  PRIMARY KEY (project_id, month),
  CONSTRAINT online_month_first CHECK (date_part('day', month) = 1)
);

-- Whether one school used online learning in a month. A month with no row was
-- not entered. learners is the school's enrollment when it was entered. The
-- first month in use of a fiscal year waits for Impact Assessment; the others
-- stand as they were entered.
CREATE TABLE edtech.online_use (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id varchar(30) NOT NULL,
  school_id varchar(30) NOT NULL,
  month date NOT NULL,
  fy varchar(4) NOT NULL,
  used boolean NOT NULL,
  learners integer NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'entered',
  entered_by varchar(30) NOT NULL,
  entered_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  return_reason text NOT NULL DEFAULT '',
  UNIQUE (project_id, school_id, month),
  FOREIGN KEY (project_id, month) REFERENCES edtech.online_month (project_id, month),
  CONSTRAINT online_use_status CHECK (status IN ('entered', 'pending', 'confirmed', 'returned')),
  CONSTRAINT online_use_learners CHECK (learners >= 0)
);
CREATE INDEX online_use_school ON edtech.online_use (school_id, month);

GRANT SELECT, INSERT, UPDATE ON edtech.follow_up, edtech.project_look, edtech.weekly_list, edtech.online_month, edtech.online_use TO edify_edtech_rw;
