-- The Vice President's follow-ups, rating bands and automatic reports
-- (docs/migration/224-regional-vice-president-audit.md).

-- A follow-up that starts from a problem the figures show. The task keeps the
-- work; this keeps the problem: its figure when it was asked about, the
-- figure to reach, and whether it was solved or only closed.
CREATE TABLE org_structure.gap (
  task_id varchar(30) PRIMARY KEY REFERENCES org_structure.task (task_id),
  country_id uuid,
  issue varchar(40) NOT NULL,
  ask varchar(20) NOT NULL CHECK (ask IN ('explain', 'correct', 'follow')),
  finding text NOT NULL,
  unit varchar(20) NOT NULL DEFAULT '',
  higher boolean NOT NULL,
  before numeric(16,2),
  wanted numeric(16,2),
  latest numeric(16,2),
  latest_on date,
  outcome varchar(10) NOT NULL DEFAULT '' CHECK (outcome IN ('', 'watching', 'solved', 'closed')),
  outcome_note text NOT NULL DEFAULT '',
  settled_by varchar(30),
  settled_at timestamptz,
  told_at timestamptz,
  created_at timestamptz NOT NULL
);
CREATE INDEX gap_open ON org_structure.gap (issue, country_id) WHERE outcome IN ('', 'watching');

-- How a region rates achievement. A share under met_some is Not Met; from it
-- up to 100, Met Some Targets; 100, Met Target; above it, Exceeded; and from
-- far on, Far Exceeded. credit is the most one priority counts towards a
-- total, so that one far ahead never hides another far behind.
CREATE TABLE org_structure.rating_band (
  region_id uuid PRIMARY KEY REFERENCES org_structure.region (id),
  met_some numeric(5,2) NOT NULL CHECK (met_some > 0 AND met_some < 100),
  far numeric(6,2) NOT NULL CHECK (far > 100 AND far <= 1000),
  credit numeric(6,2) NOT NULL CHECK (credit >= 100 AND credit <= 200),
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL
);

-- A report the platform wrote for a period: its sections as they stood that
-- day. The Vice President comments and approves; only an approved one is
-- sent on.
CREATE TABLE org_structure.briefing (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  kind varchar(12) NOT NULL CHECK (kind IN ('daily', 'weekly', 'monthly', 'quarterly', 'midyear', 'annual')),
  fy varchar(16) NOT NULL,
  starts_on date NOT NULL,
  ends_on date NOT NULL,
  sections jsonb NOT NULL,
  comment text NOT NULL DEFAULT '',
  status varchar(10) NOT NULL DEFAULT 'review' CHECK (status IN ('review', 'approved')),
  made_at timestamptz NOT NULL,
  approved_by varchar(30),
  approved_at timestamptz,
  UNIQUE (region_id, kind, starts_on)
);
CREATE TABLE org_structure.briefing_reader (
  briefing_id uuid NOT NULL REFERENCES org_structure.briefing (id),
  user_id varchar(30) NOT NULL,
  sent_at timestamptz NOT NULL,
  PRIMARY KEY (briefing_id, user_id)
);

GRANT SELECT, INSERT, UPDATE ON org_structure.gap, org_structure.rating_band, org_structure.briefing, org_structure.briefing_reader TO edify_org_rw;
