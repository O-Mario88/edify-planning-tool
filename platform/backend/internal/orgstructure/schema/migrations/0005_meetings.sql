-- One regional meeting, whoever's it is: an online session grown to hold any
-- dated regional activity (a meeting, an orientation, a workshop, a country
-- visit, a coaching session), online, in person or both, in one country or
-- several (docs/migration/210-teacher-online-learning-manager.md). It is one
-- record with one activity in its organizer's plan; who came is kept by
-- country. The id is the same in every country's copy.

ALTER TABLE org_structure.online_session
  ADD COLUMN kind varchar(24) NOT NULL DEFAULT 'training',
  ADD COLUMN mode varchar(8) NOT NULL DEFAULT 'online',
  ADD COLUMN owner_user_id varchar(30) NOT NULL DEFAULT '',
  ADD COLUMN owner_position varchar(48) NOT NULL DEFAULT '',
  ADD COLUMN owner_name varchar(160) NOT NULL DEFAULT '',
  ADD COLUMN owner_contact varchar(254) NOT NULL DEFAULT '',
  -- Where the organizer works: another country's copy, or '' for this one.
  ADD COLUMN origin varchar(2) NOT NULL DEFAULT '',
  ADD COLUMN activity_id varchar(30),
  ADD COLUMN ends_on date,
  ADD COLUMN time_zone varchar(64) NOT NULL DEFAULT '',
  ADD COLUMN purpose text NOT NULL DEFAULT '',
  ADD COLUMN description text NOT NULL DEFAULT '',
  ADD COLUMN expected text NOT NULL DEFAULT '',
  ADD COLUMN priority_id varchar(36) NOT NULL DEFAULT '',
  ADD COLUMN milestone_id varchar(36) NOT NULL DEFAULT '',
  ADD COLUMN project_id varchar(30) NOT NULL DEFAULT '',
  -- A course and a cohort by their codes, which every country shares.
  ADD COLUMN course_code varchar(48) NOT NULL DEFAULT '',
  ADD COLUMN cohort_code varchar(48) NOT NULL DEFAULT '',
  ADD COLUMN platform varchar(48) NOT NULL DEFAULT '',
  ADD COLUMN access_notes text NOT NULL DEFAULT '',
  ADD COLUMN venue varchar(255) NOT NULL DEFAULT '',
  ADD COLUMN district_id varchar(30) NOT NULL DEFAULT '',
  ADD COLUMN travel_notes text NOT NULL DEFAULT '',
  ADD COLUMN materials text NOT NULL DEFAULT '',
  ADD COLUMN agenda text NOT NULL DEFAULT '',
  -- Whom it is for: the rule each country's copy invites by.
  ADD COLUMN audience jsonb NOT NULL DEFAULT '{}',
  -- Minutes before the start at which people are reminded.
  ADD COLUMN reminders integer[] NOT NULL DEFAULT '{10080,4320,1440,60,15}',
  ADD COLUMN series_id uuid,
  ADD COLUMN series_place integer NOT NULL DEFAULT 1,
  ADD COLUMN repeats varchar(16) NOT NULL DEFAULT '',
  -- Goes up when the day, the time, the place or the link changes, and
  -- everybody invited is told again.
  ADD COLUMN revision integer NOT NULL DEFAULT 1,
  -- When the invitations were let go: nobody is written to before that.
  ADD COLUMN sent_at timestamptz,
  ADD COLUMN started_at timestamptz,
  ADD COLUMN held_from timestamptz,
  ADD COLUMN held_to timestamptz,
  ADD COLUMN notes jsonb NOT NULL DEFAULT '{}',
  ADD COLUMN covered text[] NOT NULL DEFAULT '{}',
  ADD COLUMN recording varchar(500) NOT NULL DEFAULT '',
  ADD COLUMN evidence_stored varchar(160) NOT NULL DEFAULT '',
  ADD COLUMN evidence_name varchar(255) NOT NULL DEFAULT '',
  ADD COLUMN updated_at timestamptz,
  ADD CONSTRAINT online_session_mode CHECK (mode IN ('online', 'physical', 'hybrid')),
  ADD CONSTRAINT online_session_days CHECK (ends_on IS NULL OR ends_on >= (starts_at AT TIME ZONE 'UTC')::date - 1);
CREATE UNIQUE INDEX online_session_activity ON org_structure.online_session (activity_id) WHERE activity_id IS NOT NULL;
CREATE INDEX online_session_owner ON org_structure.online_session (owner_user_id, starts_at);
CREATE INDEX online_session_series ON org_structure.online_session (series_id) WHERE series_id IS NOT NULL;
CREATE INDEX online_session_ahead ON org_structure.online_session (starts_at) WHERE status = 'planned';

-- Each country of a meeting: the part of the cost its programme accounts
-- for, and, where the country has its own copy of Edify, how far the meeting
-- has reached it and the counts it gave back. No name crosses a border.
ALTER TABLE org_structure.online_session_country
  ADD COLUMN cost_share integer NOT NULL DEFAULT 0,
  ADD COLUMN delivery varchar(8) NOT NULL DEFAULT 'here',
  ADD COLUMN sent_revision integer NOT NULL DEFAULT 0,
  ADD COLUMN tried_at timestamptz,
  ADD COLUMN problem varchar(300) NOT NULL DEFAULT '',
  ADD COLUMN counts jsonb NOT NULL DEFAULT '{}',
  ADD COLUMN counted_at timestamptz,
  ADD CONSTRAINT session_country_delivery CHECK (delivery IN ('here', 'waiting', 'sent')),
  ADD CONSTRAINT session_country_share CHECK (cost_share BETWEEN 0 AND 100);

-- Who is invited, one row a person however many groups they were in.
CREATE TABLE org_structure.meeting_person (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  session_id uuid NOT NULL REFERENCES org_structure.online_session (id),
  country_id uuid NOT NULL,
  -- teacher, leader, staff, partner, facilitator or guest.
  kind varchar(16) NOT NULL,
  -- One of these says who: a teacher's record, a staff account, or a key
  -- made from the address of somebody Edify has no record of.
  teacher_id uuid,
  user_id varchar(30),
  guest_key varchar(254),
  name varchar(200) NOT NULL,
  email varchar(254) NOT NULL DEFAULT '',
  phone varchar(32) NOT NULL DEFAULT '',
  school_id varchar(30),
  school_name varchar(300) NOT NULL DEFAULT '',
  district_id varchar(30) NOT NULL DEFAULT '',
  required boolean NOT NULL DEFAULT false,
  added_late boolean NOT NULL DEFAULT false,
  answer varchar(8) NOT NULL DEFAULT '',
  answered_at timestamptz,
  answer_note text NOT NULL DEFAULT '',
  attendance varchar(8) NOT NULL DEFAULT '',
  trouble text NOT NULL DEFAULT '',
  needs_support boolean NOT NULL DEFAULT false,
  -- What an orientation left: done, again, access or support.
  outcome varchar(16) NOT NULL DEFAULT '',
  recorded_by varchar(30),
  recorded_at timestamptz,
  rating integer,
  comment text NOT NULL DEFAULT '',
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  removed_at timestamptz,
  CONSTRAINT meeting_person_kind CHECK (kind IN ('teacher', 'leader', 'staff', 'partner', 'facilitator', 'guest')),
  CONSTRAINT meeting_person_who CHECK (num_nonnulls(teacher_id, user_id, guest_key) = 1),
  CONSTRAINT meeting_person_answer CHECK (answer IN ('', 'yes', 'no', 'help')),
  CONSTRAINT meeting_person_attendance CHECK (attendance IN ('', 'present', 'partial', 'absent')),
  CONSTRAINT meeting_person_rating CHECK (rating IS NULL OR rating BETWEEN 1 AND 5)
);
CREATE UNIQUE INDEX meeting_person_teacher ON org_structure.meeting_person (session_id, teacher_id) WHERE teacher_id IS NOT NULL;
CREATE UNIQUE INDEX meeting_person_user ON org_structure.meeting_person (session_id, user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX meeting_person_guest ON org_structure.meeting_person (session_id, guest_key) WHERE guest_key IS NOT NULL;
CREATE INDEX meeting_person_of_teacher ON org_structure.meeting_person (teacher_id) WHERE teacher_id IS NOT NULL;
CREATE INDEX meeting_person_of_user ON org_structure.meeting_person (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX meeting_person_school ON org_structure.meeting_person (school_id) WHERE school_id IS NOT NULL;

-- What was sent to each person, once for each occasion: an invitation, a
-- change, a reminder. "accepted" is the provider taking the message;
-- "delivered" only ever its own delivery report.
CREATE TABLE org_structure.meeting_message (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  person_id uuid NOT NULL REFERENCES org_structure.meeting_person (id),
  occasion varchar(40) NOT NULL,
  channel varchar(8) NOT NULL,
  state varchar(12) NOT NULL DEFAULT 'waiting',
  provider_ref varchar(200) NOT NULL DEFAULT '',
  problem varchar(300) NOT NULL DEFAULT '',
  tries integer NOT NULL DEFAULT 0,
  due_at timestamptz NOT NULL,
  -- After this it is not worth sending: a reminder of a meeting begun.
  stale_at timestamptz,
  settled_at timestamptz,
  created_at timestamptz NOT NULL,
  CONSTRAINT meeting_message_once UNIQUE (person_id, occasion, channel),
  CONSTRAINT meeting_message_channel CHECK (channel IN ('email', 'sms', 'app')),
  CONSTRAINT meeting_message_state CHECK (state IN ('waiting', 'accepted', 'delivered', 'failed', 'dropped'))
);
CREATE INDEX meeting_message_due ON org_structure.meeting_message (due_at) WHERE state = 'waiting';
CREATE INDEX meeting_message_ref ON org_structure.meeting_message (provider_ref) WHERE provider_ref <> '';

-- What a meeting decided somebody will do. task_id is the regional task it
-- became, when it was given to someone as one.
CREATE TABLE org_structure.meeting_action (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  session_id uuid NOT NULL REFERENCES org_structure.online_session (id),
  country_id uuid,
  person_id uuid REFERENCES org_structure.meeting_person (id),
  what varchar(500) NOT NULL,
  kind varchar(16) NOT NULL DEFAULT 'action',
  assigned_to varchar(30) NOT NULL,
  due_on date NOT NULL,
  task_id varchar(30),
  done_at timestamptz,
  done_by varchar(30),
  done_note text NOT NULL DEFAULT '',
  told_on date,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL
);
CREATE INDEX meeting_action_session ON org_structure.meeting_action (session_id);
CREATE INDEX meeting_action_open ON org_structure.meeting_action (assigned_to, due_on) WHERE done_at IS NULL;

GRANT SELECT, INSERT, UPDATE ON org_structure.meeting_person, org_structure.meeting_message, org_structure.meeting_action, org_structure.online_session_country TO edify_org_rw;
