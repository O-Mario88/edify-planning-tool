-- The students' projects, how they are judged, and the exhibition they are
-- shown at. The exhibition is the EdTech conference of the priority plan, so
-- it stays one of the events; what an exhibition has besides is kept here. No
-- student is named, and learners are counted from the schools' enrollment.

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
  CONSTRAINT innovation_stage CHECK (stage IN ('idea', 'building', 'submitted', 'judged', 'qualified', 'exhibited', 'supported'))
);
CREATE INDEX innovation_school ON edtech.innovation (school_id, registered_at);
CREATE INDEX innovation_program ON edtech.innovation (project_id, fy);

-- An exhibition's plan, its two approvals, the competition's results and what
-- it came to. An office's answer is draft until the plan is sent, and changed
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
  categories varchar(20)[] NOT NULL,
  places integer NOT NULL,
  currency varchar(3) NOT NULL,
  source varchar(255) NOT NULL,
  transport text NOT NULL,
  safeguarding text NOT NULL,
  lead varchar(10) NOT NULL DEFAULT 'draft',
  director varchar(10) NOT NULL DEFAULT 'draft',
  version integer NOT NULL DEFAULT 1,
  sent_at timestamptz,
  reminded_at timestamptz,
  results varchar(10) NOT NULL DEFAULT 'open',
  results_at timestamptz,
  came_teachers integer,
  came_parents integer,
  came_businesses integer,
  over_why text NOT NULL DEFAULT '',
  closed_by varchar(30),
  closed_at timestamptz,
  CONSTRAINT exhibition_answers CHECK (lead IN ('draft', 'waiting', 'approved', 'returned', 'changed') AND director IN ('draft', 'waiting', 'approved', 'returned', 'changed')),
  CONSTRAINT exhibition_results CHECK (results IN ('open', 'waiting', 'confirmed', 'returned')),
  CONSTRAINT exhibition_places CHECK (places >= 1)
);

-- A part of the budget, and what was spent on it once the exhibition closes.
CREATE TABLE edtech.exhibition_cost (
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  item varchar(20) NOT NULL,
  budget bigint NOT NULL,
  spent bigint,
  PRIMARY KEY (event_id, item),
  CONSTRAINT exhibition_cost_amounts CHECK (budget >= 0 AND (spent IS NULL OR spent >= 0))
);

-- learners is the enrollment of a school that came, on the day it was said.
CREATE TABLE edtech.exhibition_school (
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  school_id varchar(30) NOT NULL,
  invited_at timestamptz NOT NULL,
  registered_at timestamptz,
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

-- A judge is a member of staff, who gives their own marks, or somebody from
-- outside, whose signed sheet the Project Coordinator enters.
CREATE TABLE edtech.judge (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  user_id varchar(30) NOT NULL DEFAULT '',
  name varchar(160) NOT NULL,
  organisation varchar(160) NOT NULL DEFAULT '',
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  removed_at timestamptz
);
CREATE UNIQUE INDEX judge_once ON edtech.judge (event_id, lower(name)) WHERE removed_at IS NULL;
CREATE INDEX judge_user ON edtech.judge (user_id) WHERE removed_at IS NULL AND user_id <> '';

-- A link to a school that a judge declared: they do not judge its projects.
CREATE TABLE edtech.judge_link (
  judge_id uuid NOT NULL REFERENCES edtech.judge (id),
  school_id varchar(30) NOT NULL,
  what text NOT NULL,
  said_by varchar(30) NOT NULL,
  said_at timestamptz NOT NULL,
  PRIMARY KEY (judge_id, school_id)
);

-- A project in one exhibition's competition.
CREATE TABLE edtech.entry (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  innovation_id uuid NOT NULL REFERENCES edtech.innovation (id),
  problem text NOT NULL,
  does text NOT NULL,
  document varchar(120) NOT NULL DEFAULT '',
  document_name varchar(255) NOT NULL DEFAULT '',
  photo varchar(120) NOT NULL DEFAULT '',
  photo_name varchar(255) NOT NULL DEFAULT '',
  child_shown boolean NOT NULL DEFAULT false,
  consent varchar(120) NOT NULL DEFAULT '',
  consent_name varchar(255) NOT NULL DEFAULT '',
  submitted_by varchar(30) NOT NULL,
  submitted_at timestamptz NOT NULL,
  withdrawn_at timestamptz,
  score numeric(5, 2),
  place integer,
  qualified boolean NOT NULL DEFAULT false,
  shown boolean NOT NULL DEFAULT false,
  UNIQUE (event_id, innovation_id)
);
CREATE INDEX entry_innovation ON edtech.entry (innovation_id, submitted_at);

-- One judge's marks for one project, out of 10 for each part, and the total
-- out of 100. A void one is kept and does not count.
CREATE TABLE edtech.score (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  entry_id uuid NOT NULL REFERENCES edtech.entry (id),
  judge_id uuid NOT NULL REFERENCES edtech.judge (id),
  marks jsonb NOT NULL,
  total numeric(5, 2) NOT NULL,
  note text NOT NULL DEFAULT '',
  sheet varchar(120) NOT NULL DEFAULT '',
  sheet_name varchar(255) NOT NULL DEFAULT '',
  given_by varchar(30) NOT NULL,
  given_at timestamptz NOT NULL,
  void_at timestamptz,
  UNIQUE (entry_id, judge_id),
  CONSTRAINT score_total CHECK (total BETWEEN 0 AND 100)
);

CREATE TABLE edtech.award (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  event_id uuid NOT NULL REFERENCES edtech.exhibition (event_id),
  entry_id uuid NOT NULL REFERENCES edtech.entry (id),
  title varchar(160) NOT NULL,
  gift varchar(255) NOT NULL DEFAULT '',
  giver varchar(160) NOT NULL DEFAULT '',
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL
);
CREATE INDEX award_event ON edtech.award (event_id);

GRANT SELECT, INSERT, UPDATE ON edtech.category, edtech.innovation, edtech.exhibition, edtech.exhibition_cost, edtech.exhibition_school, edtech.exhibition_file, edtech.judge, edtech.judge_link, edtech.entry, edtech.score, edtech.award TO edify_edtech_rw;
