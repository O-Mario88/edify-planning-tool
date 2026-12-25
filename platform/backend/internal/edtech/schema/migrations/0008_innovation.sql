-- The students' projects and the exhibition they are shown at. The exhibition
-- is the EdTech conference of the priority plan, so it stays one of the
-- events; what an exhibition has besides is kept here. How projects are judged
-- is not. No student is named, and learners are counted from the schools'
-- enrollment.

-- Categories an administrator added to the tool's own.
CREATE TABLE edtech.category (
  code varchar(20) PRIMARY KEY,
  name varchar(80) NOT NULL,
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  ended_at timestamptz
);
CREATE UNIQUE INDEX category_name ON edtech.category (lower(name)) WHERE ended_at IS NULL;

CREATE TABLE edtech.innovation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  country_id uuid NOT NULL,
  school_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  title varchar(200) NOT NULL,
  category varchar(20) NOT NULL,
  about text NOT NULL DEFAULT '',
  mentor varchar(160) NOT NULL,
  mentor_user_id varchar(30) NOT NULL DEFAULT '',
  stage varchar(12) NOT NULL DEFAULT 'idea',
  support text NOT NULL DEFAULT '',
  registered_by varchar(30) NOT NULL,
  registered_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  ended_at timestamptz,
  ended_why text NOT NULL DEFAULT '',
  CONSTRAINT innovation_stage CHECK (stage IN ('idea', 'building', 'exhibited', 'supported'))
);
CREATE INDEX innovation_school ON edtech.innovation (school_id, registered_at);
CREATE INDEX innovation_program ON edtech.innovation (project_id, fy);

-- An exhibition's plan, its two approvals and what it came to. An office's answer is draft until the plan is sent, and changed
-- when the plan was altered after it approved in a way that it decides on.
CREATE TABLE edtech.exhibition (
  event_id uuid PRIMARY KEY REFERENCES edtech.event (id),
  theme varchar(255) NOT NULL DEFAULT '',
  purpose text NOT NULL,
  schools integer NOT NULL,
  teachers integer NOT NULL,
  parents integer NOT NULL,
  businesses integer NOT NULL,
  sponsors text NOT NULL DEFAULT '',
  currency varchar(3) NOT NULL,
  source varchar(255) NOT NULL,
  transport text NOT NULL,
  safeguarding text NOT NULL,
  lead varchar(10) NOT NULL DEFAULT 'draft',
  director varchar(10) NOT NULL DEFAULT 'draft',
  version integer NOT NULL DEFAULT 1,
  sent_at timestamptz,
  reminded_at timestamptz,
  came_teachers integer,
  came_parents integer,
  came_businesses integer,
  over_why text NOT NULL DEFAULT '',
  CONSTRAINT exhibition_answers CHECK (lead IN ('draft', 'waiting', 'approved', 'returned', 'changed') AND director IN ('draft', 'waiting', 'approved', 'returned', 'changed'))
);

-- A part of the budget, and what was spent on it once it is completed.
CREATE TABLE edtech.exhibition_cost (
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  item varchar(20) NOT NULL,
  budget bigint NOT NULL,
  spent bigint,
  PRIMARY KEY (event_id, item),
  CONSTRAINT exhibition_cost_amounts CHECK (budget >= 0 AND (spent IS NULL OR spent >= 0))
);

-- A school that was invited or came. learners is its enrollment on the day the
-- exhibition was completed.
CREATE TABLE edtech.exhibition_school (
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  school_id varchar(30) NOT NULL,
  invited_at timestamptz,
  present boolean NOT NULL DEFAULT false,
  learners integer,
  PRIMARY KEY (event_id, school_id)
);

CREATE TABLE edtech.exhibition_file (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  what varchar(200) NOT NULL,
  stored varchar(120) NOT NULL,
  name varchar(255) NOT NULL,
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL
);
CREATE INDEX exhibition_file_event ON edtech.exhibition_file (event_id);

-- A project that was shown.
CREATE TABLE edtech.exhibition_project (
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  innovation_id uuid NOT NULL REFERENCES edtech.innovation (id),
  PRIMARY KEY (event_id, innovation_id)
);
CREATE INDEX exhibition_project_innovation ON edtech.exhibition_project (innovation_id);

CREATE TABLE edtech.award (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  innovation_id uuid NOT NULL REFERENCES edtech.innovation (id),
  title varchar(160) NOT NULL,
  gift varchar(255) NOT NULL DEFAULT '',
  giver varchar(160) NOT NULL DEFAULT '',
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL
);
CREATE INDEX award_event ON edtech.award (event_id);

GRANT SELECT, INSERT, UPDATE ON edtech.category, edtech.innovation, edtech.exhibition, edtech.exhibition_cost, edtech.exhibition_school, edtech.exhibition_file, edtech.exhibition_project, edtech.award TO edify_edtech_rw;
