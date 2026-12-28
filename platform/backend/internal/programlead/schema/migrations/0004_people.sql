-- Coaching, and the way a competency gap is answered. HR's appraisal and the
-- professional development requests stay where they are: a need names the
-- request that answered it.

CREATE TABLE program_lead.competency (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  label varchar(80) NOT NULL,
  focus varchar(255) NOT NULL,
  place integer NOT NULL,
  retired_at timestamptz,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX competency_label ON program_lead.competency (region_id, (lower(label))) WHERE retired_at IS NULL;

CREATE TABLE program_lead.need (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  staff_user_id varchar(30) NOT NULL,
  competency_id uuid NOT NULL REFERENCES program_lead.competency (id),
  gap text NOT NULL,
  proposed text NOT NULL,
  observation_id uuid,
  status varchar(14) NOT NULL DEFAULT 'recommended',
  supervisor_id varchar(30),
  agreed_by varchar(30),
  agreed_at timestamptz,
  answer text NOT NULL DEFAULT '',
  scheduled_on date,
  request_id varchar(30),
  attended_on date,
  applied text NOT NULL DEFAULT '',
  outcome text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  -- When the day of it was last pointed out.
  reminded_on date,
  closed_at timestamptz,
  CONSTRAINT need_status CHECK (status IN ('recommended', 'agreed', 'declined', 'scheduled', 'attended', 'applied', 'improved', 'more_coaching'))
);
CREATE INDEX need_country ON program_lead.need (country_id, created_at);
CREATE INDEX need_staff ON program_lead.need (staff_user_id);

CREATE TABLE program_lead.coaching (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  kind varchar(12) NOT NULL,
  title varchar(200) NOT NULL DEFAULT '',
  objective text NOT NULL,
  gap text NOT NULL DEFAULT '',
  competency_id uuid REFERENCES program_lead.competency (id),
  need_id uuid REFERENCES program_lead.need (id),
  status varchar(10) NOT NULL DEFAULT 'active',
  next_on date,
  review_on date,
  outcome text NOT NULL DEFAULT '',
  coach_id varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  -- When the day of it was last pointed out.
  reminded_on date,
  closed_at timestamptz,
  CONSTRAINT coaching_kind CHECK (kind IN ('individual', 'group', 'country', 'region', 'peer')),
  CONSTRAINT coaching_status CHECK (status IN ('active', 'achieved', 'stopped'))
);
CREATE INDEX coaching_region ON program_lead.coaching (region_id, status);

CREATE TABLE program_lead.coaching_person (
  coaching_id uuid NOT NULL REFERENCES program_lead.coaching (id),
  user_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  PRIMARY KEY (coaching_id, user_id)
);
CREATE INDEX coaching_person_user ON program_lead.coaching_person (user_id);

CREATE TABLE program_lead.coaching_session (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  coaching_id uuid NOT NULL REFERENCES program_lead.coaching (id),
  held_on date NOT NULL,
  approach varchar(16) NOT NULL,
  actions text NOT NULL,
  resources text NOT NULL DEFAULT '',
  responsible varchar(255) NOT NULL DEFAULT '',
  progress text NOT NULL DEFAULT '',
  -- private is read only by the coach and the people coached.
  private text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT coaching_session_approach CHECK (approach IN ('one_to_one', 'joint_visit', 'demonstration', 'observation', 'online', 'workshop'))
);
CREATE INDEX coaching_session_of ON program_lead.coaching_session (coaching_id, held_on);

GRANT SELECT, INSERT, UPDATE ON program_lead.competency, program_lead.need, program_lead.coaching TO edify_program_lead_rw;
GRANT SELECT, INSERT ON program_lead.coaching_person, program_lead.coaching_session TO edify_program_lead_rw;
