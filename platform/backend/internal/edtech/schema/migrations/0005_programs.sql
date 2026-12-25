-- The EdTech programs. Each is an existing project, one for each program in a
-- country; its schools are the existing enrolments. What is new is kept here:
-- a school waits until the Project Coordinator accepts it, and each person
-- has a number of places for the year.

CREATE TABLE edtech.program (
  project_id varchar(30) PRIMARY KEY,
  code varchar(4) NOT NULL,
  country_id uuid NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  ended_at timestamptz,
  CONSTRAINT program_code CHECK (code IN ('eft', 'eit', 'eic', 'olp'))
);
CREATE UNIQUE INDEX program_one ON edtech.program (country_id, code) WHERE ended_at IS NULL;

-- A school put forward for a program. An accepted one is in the project's own
-- enrolments; the answer and the first impression stay here.
CREATE TABLE edtech.request (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  school_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  reason varchar(12) NOT NULL,
  note text NOT NULL DEFAULT '',
  answers jsonb NOT NULL DEFAULT '{}',
  staff_id varchar(30) NOT NULL DEFAULT '',
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'waiting',
  decided_by varchar(30),
  decided_at timestamptz,
  decision_note text NOT NULL DEFAULT '',
  CONSTRAINT request_status CHECK (status IN ('waiting', 'accepted', 'returned', 'moved', 'withdrawn')),
  CONSTRAINT request_reason CHECK (reason IN ('ssa', 'asked', 'core', 'skills', 'unused', 'projects', 'followup', 'other', 'sorted'))
);
CREATE UNIQUE INDEX request_waiting ON edtech.request (project_id, school_id) WHERE status = 'waiting';
CREATE INDEX request_school ON edtech.request (school_id, added_at);
CREATE INDEX request_staff ON edtech.request (staff_id, project_id, fy);

-- How many schools a person may put in a program in a year. The last year's
-- number stands until a new one is given.
CREATE TABLE edtech.staff_limit (
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  staff_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  most integer NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (project_id, staff_id, fy),
  CONSTRAINT staff_limit_most CHECK (most >= 0)
);

-- A person asking for more places.
CREATE TABLE edtech.place_ask (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  staff_id varchar(30) NOT NULL,
  user_id varchar(30) NOT NULL,
  more integer NOT NULL,
  why text NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'open',
  asked_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  note text NOT NULL DEFAULT '',
  CONSTRAINT place_ask_status CHECK (status IN ('open', 'given', 'declined')),
  CONSTRAINT place_ask_more CHECK (more >= 1)
);
CREATE UNIQUE INDEX place_ask_open ON edtech.place_ask (project_id, staff_id) WHERE status = 'open';

GRANT SELECT, INSERT, UPDATE ON edtech.program, edtech.request, edtech.staff_limit, edtech.place_ask TO edify_edtech_rw;
