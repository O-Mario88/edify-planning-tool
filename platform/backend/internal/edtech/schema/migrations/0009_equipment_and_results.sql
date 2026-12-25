-- What an EdTech loan is for and what was bought with it, and the enrollment
-- of a school as it was when its year's EdTech support began. The items
-- bought are School Evidence records (impact_edtech_deployment), each with
-- its loan; only the plan and the report's own file are kept here.

-- What the school plans to buy, said before the loan is paid out.
CREATE TABLE edtech.loan_item (
  loan_id varchar(30) NOT NULL,
  kind varchar(24) NOT NULL,
  planned integer NOT NULL,
  planned_by varchar(30) NOT NULL,
  planned_at timestamptz NOT NULL,
  PRIMARY KEY (loan_id, kind),
  CONSTRAINT loan_item_planned CHECK (planned >= 0)
);

-- One report of what was bought: the evidence the lender gave with it, and
-- the records it made.
CREATE TABLE edtech.loan_report (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  loan_id varchar(30) NOT NULL,
  records varchar(30)[] NOT NULL,
  stored varchar(120) NOT NULL DEFAULT '',
  name varchar(255) NOT NULL DEFAULT '',
  reported_by varchar(30) NOT NULL,
  reported_at timestamptz NOT NULL
);
CREATE INDEX loan_report_loan ON edtech.loan_report (loan_id);

-- The loans whose payment was spoken of, each once.
CREATE TABLE edtech.loan_told (
  loan_id varchar(30) PRIMARY KEY,
  told_at timestamptz NOT NULL
);

-- A supported school's enrollment in a year, kept once.
CREATE TABLE edtech.reach (
  school_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  first_on date NOT NULL,
  enrollment integer NOT NULL,
  kept_at timestamptz NOT NULL,
  PRIMARY KEY (school_id, fy),
  CONSTRAINT reach_enrollment CHECK (enrollment >= 0)
);

GRANT SELECT, INSERT, UPDATE ON edtech.loan_item, edtech.loan_report, edtech.loan_told, edtech.reach TO edify_edtech_rw;
