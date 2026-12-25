-- The partners' part of the EdTech programs: how many schools a partner may
-- hold in a program in a year, what each hand-over asks for, what the partner
-- answered when it finished, and the devices it found.

CREATE TABLE edtech.partner_limit (
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  partner_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  most integer NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (project_id, partner_id, fy),
  CONSTRAINT partner_limit_most CHECK (most >= 0)
);
CREATE INDEX partner_limit_partner ON edtech.partner_limit (partner_id);

-- Every change to a limit, with why.
CREATE TABLE edtech.partner_raise (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  partner_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  before integer,
  after integer NOT NULL,
  why text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL
);
CREATE INDEX partner_raise_program ON edtech.partner_raise (project_id, fy, at);

-- What a hand-over asks of the partner, beside the hand-over itself. A
-- hand-over made elsewhere has a row once it was reminded of.
CREATE TABLE edtech.assignment (
  assignment_id varchar(30) PRIMARY KEY,
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  work varchar(12) NOT NULL DEFAULT '',
  online boolean NOT NULL DEFAULT false,
  fy varchar(4) NOT NULL,
  quarter integer NOT NULL,
  follow_ups integer NOT NULL DEFAULT 0,
  evidence text NOT NULL DEFAULT '',
  instructions text NOT NULL DEFAULT '',
  made_by varchar(30) NOT NULL,
  made_at timestamptz NOT NULL,
  partner_told_at timestamptz,
  coordinator_told_at timestamptz,
  CONSTRAINT assignment_quarter CHECK (quarter BETWEEN 1 AND 4),
  CONSTRAINT assignment_follow_ups CHECK (follow_ups >= 0),
  CONSTRAINT assignment_work CHECK (work IN ('', 'training', 'observe', 'coach', 'mentor', 'platform', 'assess', 'install', 'support', 'check'))
);
CREATE INDEX assignment_project ON edtech.assignment (project_id, fy);

-- What the partner answered for its program when it finished an activity.
CREATE TABLE edtech.answer (
  activity_id varchar(30) PRIMARY KEY,
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  school_id varchar(30) NOT NULL,
  program varchar(4) NOT NULL,
  work varchar(12) NOT NULL DEFAULT '',
  answers jsonb NOT NULL DEFAULT '{}',
  sent_by varchar(30) NOT NULL,
  sent_at timestamptz NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'sent',
  decided_by varchar(30),
  decided_at timestamptz,
  CONSTRAINT answer_status CHECK (status IN ('sent', 'confirmed', 'returned'))
);
CREATE INDEX answer_school ON edtech.answer (school_id, sent_at);

-- The devices found at a visit. listed is what the records said then; on_loan
-- is whether the line is about a loan's own items. The kind none is a school
-- with no device at all. A line taken off again before it was sent is removed.
CREATE TABLE edtech.device_report (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  activity_id varchar(30) NOT NULL,
  school_id varchar(30) NOT NULL,
  kind varchar(20) NOT NULL,
  on_loan boolean NOT NULL DEFAULT false,
  listed integer NOT NULL DEFAULT 0,
  found integer NOT NULL,
  working integer NOT NULL,
  in_use integer NOT NULL,
  damaged integer NOT NULL,
  note text NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'draft',
  sent_by varchar(30) NOT NULL,
  sent_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  UNIQUE (activity_id, kind, on_loan),
  CONSTRAINT device_report_status CHECK (status IN ('draft', 'sent', 'confirmed', 'returned', 'removed')),
  CONSTRAINT device_report_counts CHECK (listed >= 0 AND found >= 0 AND working BETWEEN 0 AND found AND in_use BETWEEN 0 AND working AND damaged >= 0)
);
CREATE INDEX device_report_school ON edtech.device_report (school_id, sent_at);

-- A staff member asking for a school back from a partner that has set no day.
CREATE TABLE edtech.take_back (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  assignment_id varchar(30) NOT NULL,
  project_id varchar(30) NOT NULL REFERENCES edtech.program (project_id),
  school_id varchar(30) NOT NULL,
  asked_by varchar(30) NOT NULL,
  why text NOT NULL,
  asked_at timestamptz NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'open',
  decided_by varchar(30),
  decided_at timestamptz,
  note text NOT NULL DEFAULT '',
  CONSTRAINT take_back_status CHECK (status IN ('open', 'done', 'declined'))
);
CREATE UNIQUE INDEX take_back_open ON edtech.take_back (assignment_id) WHERE status = 'open';

GRANT SELECT, INSERT, UPDATE ON edtech.partner_limit, edtech.partner_raise, edtech.assignment, edtech.answer, edtech.device_report, edtech.take_back TO edify_edtech_rw;
