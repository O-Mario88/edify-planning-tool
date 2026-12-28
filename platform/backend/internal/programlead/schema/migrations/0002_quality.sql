-- Program quality: the rubrics leadership approves, and what was observed.
-- These are about the program's work. They are not a person's performance
-- rating, and nothing of HR's reads them.

CREATE TABLE program_lead.rubric (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  category varchar(24) NOT NULL,
  version integer NOT NULL,
  title varchar(200) NOT NULL,
  status varchar(10) NOT NULL DEFAULT 'draft',
  -- least is how many of its points must be rated before there is a score.
  least integer NOT NULL,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  submitted_at timestamptz,
  decided_by varchar(30),
  decided_at timestamptz,
  note text NOT NULL DEFAULT '',
  CONSTRAINT rubric_status CHECK (status IN ('draft', 'submitted', 'returned', 'approved', 'replaced')),
  CONSTRAINT rubric_least CHECK (least >= 1)
);
CREATE UNIQUE INDEX rubric_version ON program_lead.rubric (region_id, category, version);
CREATE UNIQUE INDEX rubric_in_force ON program_lead.rubric (region_id, category) WHERE status = 'approved';

CREATE TABLE program_lead.rubric_point (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  rubric_id uuid NOT NULL REFERENCES program_lead.rubric (id),
  place integer NOT NULL,
  label varchar(200) NOT NULL,
  look_for varchar(500) NOT NULL DEFAULT '',
  CONSTRAINT rubric_point_place CHECK (place BETWEEN 1 AND 20)
);
CREATE UNIQUE INDEX rubric_point_one ON program_lead.rubric_point (rubric_id, place);

CREATE TABLE program_lead.observation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  rubric_id uuid NOT NULL REFERENCES program_lead.rubric (id),
  category varchar(24) NOT NULL,
  about_kind varchar(16) NOT NULL,
  about_id varchar(64) NOT NULL,
  about_name varchar(255) NOT NULL,
  district varchar(120) NOT NULL DEFAULT '',
  activity_id varchar(30),
  staff_user_id varchar(30),
  partner_id varchar(30),
  review_id uuid,
  need_id uuid,
  observed_on date NOT NULL,
  fy varchar(4) NOT NULL,
  strengths text NOT NULL DEFAULT '',
  gaps text NOT NULL DEFAULT '',
  evidence text NOT NULL DEFAULT '',
  -- score is empty when too few points could be rated.
  score numeric(3, 2),
  rated integer NOT NULL DEFAULT 0,
  observed_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT observation_about CHECK (about_kind IN ('country', 'school', 'staff', 'cluster', 'partner', 'activity', 'district')),
  CONSTRAINT observation_score CHECK (score IS NULL OR score BETWEEN 1 AND 5)
);
CREATE INDEX observation_country ON program_lead.observation (country_id, fy, category);
CREATE INDEX observation_partner ON program_lead.observation (partner_id) WHERE partner_id IS NOT NULL;
CREATE INDEX observation_staff ON program_lead.observation (staff_user_id) WHERE staff_user_id IS NOT NULL;

CREATE TABLE program_lead.observation_rating (
  observation_id uuid NOT NULL REFERENCES program_lead.observation (id),
  point_id uuid NOT NULL REFERENCES program_lead.rubric_point (id),
  -- one to five; NULL with applies false is N/A, with applies true Unassessed.
  rating integer,
  applies boolean NOT NULL DEFAULT true,
  PRIMARY KEY (observation_id, point_id),
  CONSTRAINT observation_rating_range CHECK (rating BETWEEN 1 AND 5),
  CONSTRAINT observation_rating_na CHECK (applies OR rating IS NULL)
);

CREATE TABLE program_lead.kept_file (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  of_kind varchar(16) NOT NULL,
  of_id uuid NOT NULL,
  file_name varchar(255) NOT NULL,
  stored_name varchar(255) NOT NULL,
  content_type varchar(120) NOT NULL,
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT kept_file_kind CHECK (of_kind IN ('observation', 'review', 'practice', 'coaching', 'report'))
);
CREATE INDEX kept_file_of ON program_lead.kept_file (of_kind, of_id);

GRANT SELECT, INSERT, UPDATE ON program_lead.rubric TO edify_program_lead_rw;
GRANT SELECT, INSERT ON program_lead.rubric_point, program_lead.observation, program_lead.observation_rating, program_lead.kept_file TO edify_program_lead_rw;
