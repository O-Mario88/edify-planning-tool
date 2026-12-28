-- Good practices, the reports to the Regional Vice President, what the
-- analytics recommended, and what the region configures.

CREATE TABLE program_lead.practice (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  category varchar(24) NOT NULL,
  title varchar(200) NOT NULL,
  school_id varchar(30),
  place varchar(255) NOT NULL DEFAULT '',
  team varchar(255) NOT NULL,
  background text NOT NULL,
  challenge text NOT NULL,
  intervention text NOT NULL,
  evidence text NOT NULL,
  outcome text NOT NULL,
  lessons text NOT NULL,
  applies_to text NOT NULL,
  -- shared is who may read it: the region's leaders, or every country.
  shared varchar(10) NOT NULL DEFAULT 'region',
  consent boolean NOT NULL DEFAULT false,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  withdrawn_at timestamptz,
  CONSTRAINT practice_shared CHECK (shared IN ('region', 'countries'))
);
CREATE INDEX practice_region ON program_lead.practice (region_id, created_at);

CREATE TABLE program_lead.practice_use (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  practice_id uuid NOT NULL REFERENCES program_lead.practice (id),
  country_id uuid NOT NULL,
  why text NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'recommended',
  result text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  answered_by varchar(30),
  answered_at timestamptz,
  CONSTRAINT practice_use_status CHECK (status IN ('recommended', 'accepted', 'declined', 'adopted'))
);
CREATE UNIQUE INDEX practice_use_one ON program_lead.practice_use (practice_id, country_id);

CREATE TABLE program_lead.report (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid,
  kind varchar(12) NOT NULL,
  fy varchar(4) NOT NULL,
  period_start date NOT NULL,
  period_end date NOT NULL,
  version integer NOT NULL DEFAULT 1,
  status varchar(10) NOT NULL DEFAULT 'draft',
  parts jsonb NOT NULL DEFAULT '{}',
  -- figures and cutoff are kept when it is submitted, and never changed.
  figures jsonb,
  cutoff timestamptz,
  -- The countries whose Country Directors the Regional Vice President let
  -- read an approved regional report.
  shared_with uuid[] NOT NULL DEFAULT '{}',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  submitted_at timestamptz,
  decided_by varchar(30),
  decided_at timestamptz,
  CONSTRAINT report_kind CHECK (kind IN ('weekly', 'monthly', 'country', 'quarterly', 'mid_year', 'annual', 'visit')),
  CONSTRAINT report_status CHECK (status IN ('draft', 'submitted', 'clarify', 'returned', 'approved', 'replaced')),
  CONSTRAINT report_kept CHECK (status = 'draft' OR (figures IS NOT NULL AND cutoff IS NOT NULL)),
  CONSTRAINT report_about CHECK ((kind IN ('country', 'visit')) = (country_id IS NOT NULL))
);
CREATE UNIQUE INDEX report_one ON program_lead.report (region_id, kind, (coalesce(country_id, region_id)), period_start, version);
CREATE INDEX report_status ON program_lead.report (region_id, status);

CREATE TABLE program_lead.report_event (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  report_id uuid NOT NULL REFERENCES program_lead.report (id),
  what varchar(12) NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL
);
CREATE INDEX report_event_report ON program_lead.report_event (report_id, at);

-- A recommendation is worked out by the analytics from the figures it is
-- sent. It changes nothing: a person acts on it or sets it aside.
CREATE TABLE program_lead.recommendation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  condition varchar(40) NOT NULL,
  about_kind varchar(16) NOT NULL,
  about_id varchar(64) NOT NULL,
  about_name varchar(255) NOT NULL,
  problem text NOT NULL,
  action text NOT NULL,
  outcome text NOT NULL,
  answers varchar(60) NOT NULL,
  priority varchar(8) NOT NULL,
  evidence jsonb NOT NULL,
  fy varchar(4) NOT NULL,
  period_start date NOT NULL,
  period_end date NOT NULL,
  made_at timestamptz NOT NULL,
  seen_at timestamptz NOT NULL,
  engine varchar(20) NOT NULL,
  status varchar(10) NOT NULL DEFAULT 'open',
  settled_by varchar(30),
  settled_at timestamptz,
  settled_note text NOT NULL DEFAULT '',
  CONSTRAINT recommendation_priority CHECK (priority IN ('high', 'medium', 'low')),
  CONSTRAINT recommendation_status CHECK (status IN ('open', 'acted', 'set_aside', 'passed'))
);
CREATE UNIQUE INDEX recommendation_open ON program_lead.recommendation (region_id, condition, about_kind, about_id, fy) WHERE status = 'open';
CREATE INDEX recommendation_country ON program_lead.recommendation (country_id, status);

-- What a country expects of its staff and of its schools in a year. A
-- country with none has no coverage percentage: another country's rules are
-- never applied to it.
CREATE TABLE program_lead.planning_rule (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  country_id uuid NOT NULL,
  fy varchar(4) NOT NULL,
  cceo_visits integer NOT NULL,
  lead_visits integer NOT NULL,
  core_staff_visits integer NOT NULL,
  core_partner_visits integer NOT NULL,
  client_visits integer NOT NULL,
  why text NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  replaced_at timestamptz,
  CONSTRAINT planning_rule_amounts CHECK (cceo_visits >= 0 AND lead_visits >= 0 AND core_staff_visits >= 0 AND core_partner_visits >= 0 AND client_visits >= 0)
);
CREATE UNIQUE INDEX planning_rule_in_force ON program_lead.planning_rule (country_id, fy) WHERE replaced_at IS NULL;

-- The areas the position is judged on and their weights, in force only after
-- the HR Director and the Regional Vice President both agreed.
CREATE TABLE program_lead.weighting (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  fy varchar(4) NOT NULL,
  version integer NOT NULL,
  weights jsonb NOT NULL,
  status varchar(10) NOT NULL DEFAULT 'proposed',
  proposed_by varchar(30) NOT NULL,
  proposed_at timestamptz NOT NULL,
  hr_by varchar(30),
  hr_at timestamptz,
  rvp_by varchar(30),
  rvp_at timestamptz,
  note text NOT NULL DEFAULT '',
  CONSTRAINT weighting_status CHECK (status IN ('proposed', 'approved', 'declined', 'replaced')),
  CONSTRAINT weighting_both CHECK (status <> 'approved' OR (hr_at IS NOT NULL AND rvp_at IS NOT NULL))
);
CREATE UNIQUE INDEX weighting_version ON program_lead.weighting (region_id, fy, version);
CREATE UNIQUE INDEX weighting_in_force ON program_lead.weighting (region_id, fy) WHERE status = 'approved';
CREATE UNIQUE INDEX weighting_waiting ON program_lead.weighting (region_id, fy) WHERE status = 'proposed';

GRANT SELECT, INSERT, UPDATE ON program_lead.practice, program_lead.practice_use, program_lead.report, program_lead.recommendation, program_lead.planning_rule, program_lead.weighting TO edify_program_lead_rw;
GRANT SELECT, INSERT ON program_lead.report_event TO edify_program_lead_rw;
