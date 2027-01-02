-- What Business Transformation keeps beside the existing records: which
-- schools an assignment (hr_extra_assignment, the one task engine) was made
-- for, so that a school's page says who was asked, and the officer's own
-- words on a quarter's report. The figures of a report are never kept: they
-- are worked out from the dated records each time.

CREATE TABLE org_structure.school_ask (
  task_id varchar(30) NOT NULL,
  school_id varchar(30) NOT NULL,
  about varchar(24) NOT NULL,
  requirement_id varchar(30) NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  PRIMARY KEY (task_id, school_id),
  CONSTRAINT school_ask_about CHECK (about IN ('financial_health', 'requirement', 'edtech'))
);
CREATE INDEX school_ask_school ON org_structure.school_ask (school_id, about);

CREATE TABLE org_structure.lending_report (
  fy varchar(4) NOT NULL,
  quarter varchar(2) NOT NULL,
  words text NOT NULL,
  written_by varchar(30) NOT NULL,
  written_at timestamptz NOT NULL,
  sent_by varchar(30),
  sent_at timestamptz,
  PRIMARY KEY (fy, quarter),
  CONSTRAINT lending_report_quarter CHECK (quarter IN ('Q1', 'Q2', 'Q3', 'Q4'))
);

GRANT SELECT, INSERT ON org_structure.school_ask TO edify_org_rw;
GRANT SELECT, INSERT, UPDATE ON org_structure.lending_report TO edify_org_rw;
