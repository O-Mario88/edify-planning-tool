-- What is seen in schools. The Project Coordinator records it and Impact
-- Assessment confirms it; only what is confirmed counts. The devices and the
-- checks on them stay the existing application's records.

CREATE TABLE edtech.readiness (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  school_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  assessed_on date NOT NULL,
  areas jsonb NOT NULL,
  safe_use integer NOT NULL,
  maintainer varchar(160) NOT NULL DEFAULT '',
  maintenance_plan text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT '',
  photo varchar(120) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'pending',
  recorded_by varchar(30) NOT NULL,
  recorded_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  return_reason text NOT NULL DEFAULT '',
  CONSTRAINT readiness_status CHECK (status IN ('pending', 'confirmed', 'returned')),
  CONSTRAINT readiness_safe_use CHECK (safe_use BETWEEN 0 AND 2)
);
CREATE INDEX readiness_school ON edtech.readiness (school_id, assessed_on);
CREATE INDEX readiness_country ON edtech.readiness (country_id, status, assessed_on);
CREATE UNIQUE INDEX readiness_day ON edtech.readiness (school_id, assessed_on);

-- Teachers seen using, or not using, what they were trained in. Nobody is
-- named: teachers are counted.
CREATE TABLE edtech.observation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  school_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  observed_on date NOT NULL,
  round integer NOT NULL,
  observed integer NOT NULL,
  applying integer NOT NULL,
  lesson varchar(255) NOT NULL DEFAULT '',
  coaching text NOT NULL DEFAULT '',
  photo varchar(120) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'pending',
  recorded_by varchar(30) NOT NULL,
  recorded_at timestamptz NOT NULL,
  decided_by varchar(30),
  decided_at timestamptz,
  return_reason text NOT NULL DEFAULT '',
  CONSTRAINT observation_status CHECK (status IN ('pending', 'confirmed', 'returned')),
  CONSTRAINT observation_round CHECK (round IN (1, 2)),
  CONSTRAINT observation_counts CHECK (observed >= 1 AND applying >= 0 AND applying <= observed)
);
CREATE INDEX observation_school ON edtech.observation (school_id, observed_on);
CREATE INDEX observation_country ON edtech.observation (country_id, status, observed_on);

CREATE TABLE edtech.fault (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  school_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  deployment_id varchar(30) NOT NULL DEFAULT '',
  what text NOT NULL,
  units integer NOT NULL DEFAULT 1,
  photo varchar(120) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'open',
  vendor_id uuid,
  sent_at timestamptz,
  fixed_on date,
  fix_note text NOT NULL DEFAULT '',
  reported_by varchar(30) NOT NULL,
  reported_at timestamptz NOT NULL,
  closed_by varchar(30),
  closed_at timestamptz,
  CONSTRAINT fault_status CHECK (status IN ('open', 'vendor', 'fixed', 'closed')),
  CONSTRAINT fault_units CHECK (units >= 1)
);
CREATE INDEX fault_school ON edtech.fault (school_id);
CREATE INDEX fault_country ON edtech.fault (country_id, status);

-- What was decided about a suggestion, by the suggestion's own key: the same
-- need is not asked again until the day it is quiet to.
CREATE TABLE edtech.suggestion (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  suggestion_key varchar(120) NOT NULL,
  rule varchar(24) NOT NULL,
  country_id uuid NOT NULL,
  school_id varchar(30) NOT NULL DEFAULT '',
  outcome varchar(12) NOT NULL,
  reason text NOT NULL DEFAULT '',
  planned_on date,
  quiet_until date NOT NULL,
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT suggestion_outcome CHECK (outcome IN ('scheduled', 'passed_on', 'dismissed'))
);
CREATE INDEX suggestion_key ON edtech.suggestion (suggestion_key, quiet_until);
CREATE INDEX suggestion_school ON edtech.suggestion (school_id);

CREATE TABLE edtech.rule (
  code varchar(24) PRIMARY KEY,
  is_on boolean NOT NULL,
  amount integer NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  CONSTRAINT rule_amount CHECK (amount BETWEEN 0 AND 1000)
);

GRANT SELECT, INSERT, UPDATE ON edtech.readiness, edtech.observation, edtech.fault, edtech.rule TO edify_edtech_rw;
GRANT SELECT, INSERT ON edtech.suggestion TO edify_edtech_rw;
