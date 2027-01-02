-- Country Program Reviews: the meeting is the region's shared one
-- (org_structure.online_session) when it has one; kept here are the figures
-- the country was reviewed on, what was said of each, and what was agreed.

CREATE TABLE program_lead.review (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  rhythm varchar(10) NOT NULL,
  fy varchar(4) NOT NULL,
  period_start date NOT NULL,
  period_end date NOT NULL,
  held_on date NOT NULL,
  meeting_id uuid,
  activity_id varchar(30),
  status varchar(12) NOT NULL DEFAULT 'planned',
  purpose text NOT NULL DEFAULT '',
  summary text NOT NULL DEFAULT '',
  decisions text NOT NULL DEFAULT '',
  -- pack is what the review opened with, frozen when it was completed.
  pack jsonb,
  previous_id uuid REFERENCES program_lead.review (id),
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  started_at timestamptz,
  completed_at timestamptz,
  -- When the day of it was last pointed out.
  reminded_on date,
  closed_at timestamptz,
  CONSTRAINT review_rhythm CHECK (rhythm IN ('weekly', 'monthly', 'quarterly', 'mid_year', 'annual', 'visit')),
  CONSTRAINT review_status CHECK (status IN ('planned', 'scheduled', 'in_progress', 'completed', 'closed', 'cancelled')),
  CONSTRAINT review_period CHECK (period_end >= period_start)
);
CREATE INDEX review_country ON program_lead.review (country_id, held_on);
CREATE INDEX review_region ON program_lead.review (region_id, held_on);

CREATE TABLE program_lead.review_line (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  review_id uuid NOT NULL REFERENCES program_lead.review (id),
  area varchar(24) NOT NULL,
  comment text NOT NULL,
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL
);
CREATE INDEX review_line_review ON program_lead.review_line (review_id);

GRANT SELECT, INSERT, UPDATE ON program_lead.review TO edify_program_lead_rw;
GRANT SELECT, INSERT ON program_lead.review_line TO edify_program_lead_rw;
