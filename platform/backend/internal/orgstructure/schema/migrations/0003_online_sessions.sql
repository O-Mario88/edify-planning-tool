-- Online training sessions the Online Training Coordinator runs for schools
-- of one country or several. The course is the existing activity catalogue's
-- item and the school the existing school; neither is copied here.

CREATE TABLE org_structure.online_session (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  catalogue_item_id varchar(30) NOT NULL,
  fy varchar(4) NOT NULL,
  title varchar(200) NOT NULL,
  starts_at timestamptz NOT NULL,
  minutes integer NOT NULL,
  facilitator varchar(160) NOT NULL DEFAULT '',
  join_link varchar(500) NOT NULL DEFAULT '',
  ssa_intervention varchar(60) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'planned',
  outcome text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  closed_by varchar(30),
  closed_at timestamptz,
  CONSTRAINT online_session_status CHECK (status IN ('planned', 'completed', 'cancelled')),
  CONSTRAINT online_session_length CHECK (minutes BETWEEN 10 AND 720)
);
CREATE INDEX online_session_region ON org_structure.online_session (region_id, starts_at);

CREATE TABLE org_structure.online_session_country (
  session_id uuid NOT NULL REFERENCES org_structure.online_session (id),
  country_id uuid NOT NULL,
  PRIMARY KEY (session_id, country_id)
);

-- One row per school invited: who came from it, who finished, what they
-- thought of it and what is still owed to it.
CREATE TABLE org_structure.online_session_school (
  session_id uuid NOT NULL REFERENCES org_structure.online_session (id),
  school_id varchar(30) NOT NULL,
  country_id uuid NOT NULL,
  teachers_attended integer,
  leaders_attended integer,
  completed integer,
  evaluation numeric(3, 1),
  follow_up text NOT NULL DEFAULT '',
  follow_up_due date,
  follow_up_done_at timestamptz,
  recorded_by varchar(30),
  recorded_at timestamptz,
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  PRIMARY KEY (session_id, school_id),
  CONSTRAINT online_school_counts CHECK (coalesce(teachers_attended, 0) >= 0 AND coalesce(leaders_attended, 0) >= 0
    AND coalesce(completed, 0) >= 0 AND coalesce(completed, 0) <= coalesce(teachers_attended, 0) + coalesce(leaders_attended, 0)),
  CONSTRAINT online_school_evaluation CHECK (evaluation IS NULL OR evaluation BETWEEN 1 AND 5)
);
CREATE INDEX online_school_school ON org_structure.online_session_school (school_id);

GRANT SELECT, INSERT, UPDATE ON org_structure.online_session, org_structure.online_session_school TO edify_org_rw;
GRANT SELECT, INSERT ON org_structure.online_session_country TO edify_org_rw;
