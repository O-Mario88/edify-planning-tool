-- What the Regional Vice President asks of the direct reports in a year. A
-- goal belongs to an existing regional strategic priority when there is one
-- (hr_strategic_priority's id); the country's own distribution is untouched.

CREATE TABLE org_structure.goal (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  fy varchar(4) NOT NULL,
  strategic_priority_id varchar(30),
  title varchar(200) NOT NULL,
  description text NOT NULL DEFAULT '',
  -- What it counts: a measure read from the platform's records, or 'manual'.
  measure varchar(40) NOT NULL,
  unit varchar(40) NOT NULL,
  target numeric(18, 2) NOT NULL,
  due_on date NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'active',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT goal_target CHECK (target > 0),
  CONSTRAINT goal_status CHECK (status IN ('active', 'withdrawn'))
);
CREATE INDEX goal_region_year ON org_structure.goal (region_id, fy);

-- One holder's share of a goal: whole for the year, split over its quarters.
CREATE TABLE org_structure.goal_share (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  goal_id uuid NOT NULL REFERENCES org_structure.goal (id),
  user_id varchar(30) NOT NULL,
  position_key varchar(40) NOT NULL,
  target numeric(18, 2) NOT NULL,
  q1 numeric(18, 2) NOT NULL,
  q2 numeric(18, 2) NOT NULL,
  q3 numeric(18, 2) NOT NULL,
  q4 numeric(18, 2) NOT NULL,
  weight numeric(6, 2) NOT NULL DEFAULT 1,
  status varchar(12) NOT NULL DEFAULT 'active',
  assigned_by varchar(30) NOT NULL,
  assigned_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT goal_share_adds_up CHECK (q1 + q2 + q3 + q4 = target),
  CONSTRAINT goal_share_positive CHECK (target > 0 AND q1 >= 0 AND q2 >= 0 AND q3 >= 0 AND q4 >= 0 AND weight > 0),
  CONSTRAINT goal_share_status CHECK (status IN ('active', 'withdrawn'))
);
CREATE UNIQUE INDEX goal_share_once ON org_structure.goal_share (goal_id, user_id) WHERE status = 'active';
CREATE INDEX goal_share_user ON org_structure.goal_share (user_id);

CREATE TABLE org_structure.goal_milestone (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  goal_id uuid NOT NULL REFERENCES org_structure.goal (id),
  title varchar(200) NOT NULL,
  due_on date NOT NULL,
  done_at timestamptz,
  done_by varchar(30),
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE INDEX goal_milestone_goal ON org_structure.goal_milestone (goal_id, due_on);

-- Progress a holder reports on a goal no record of the platform counts. It
-- counts once the RVP accepts it.
CREATE TABLE org_structure.goal_progress (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  share_id uuid NOT NULL REFERENCES org_structure.goal_share (id),
  achieved_on date NOT NULL,
  amount numeric(18, 2) NOT NULL,
  evidence text NOT NULL,
  status varchar(12) NOT NULL DEFAULT 'submitted',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  reviewed_by varchar(30),
  reviewed_at timestamptz,
  review_note text NOT NULL DEFAULT '',
  CONSTRAINT goal_progress_amount CHECK (amount > 0),
  CONSTRAINT goal_progress_status CHECK (status IN ('submitted', 'accepted', 'returned'))
);
CREATE INDEX goal_progress_share ON org_structure.goal_progress (share_id, status);

GRANT SELECT, INSERT, UPDATE ON org_structure.goal, org_structure.goal_share, org_structure.goal_milestone,
  org_structure.goal_progress TO edify_org_rw;
