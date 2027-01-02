-- Teacher online learning (docs/migration/210-teacher-online-learning-manager.md):
-- who learns online, on which intake of which course, where they teach, how
-- far they are, and what it changed in their classroom. A teacher has no
-- Edify account. Edify is not connected to TalentLMS: accounts and progress
-- are what a person confirmed or a file said, with the day it said it.
--
-- A course and a cohort carry the same id and code in every country's copy;
-- everything about a person stays in the country's own.

-- A course opened for online learning. It is one the Project Coordinator
-- already set up (project_id) or one of the training catalogue's
-- (catalogue_item_id): this row adds what online learning needs to it.
CREATE TABLE teacher_learning.course (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code varchar(48) NOT NULL UNIQUE,
  name varchar(255) NOT NULL,
  project_id varchar(30),
  catalogue_item_id varchar(30),
  focus varchar(300) NOT NULL DEFAULT '',
  -- The SSA areas the course should move, and who in Impact Assessment said so.
  interventions text[] NOT NULL DEFAULT '{}',
  validated_by varchar(30),
  validated_at timestamptz,
  -- The lowest assessment that needs no refresher, out of 100.
  pass_mark integer NOT NULL DEFAULT 50,
  active boolean NOT NULL DEFAULT true,
  origin varchar(2) NOT NULL DEFAULT '',
  revision integer NOT NULL DEFAULT 1,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT course_code_plain CHECK (code ~ '^[A-Z0-9][A-Z0-9_]*$'),
  CONSTRAINT course_pass_mark CHECK (pass_mark BETWEEN 0 AND 100)
);
CREATE UNIQUE INDEX course_project ON teacher_learning.course (project_id) WHERE project_id IS NOT NULL;
CREATE UNIQUE INDEX course_catalogue ON teacher_learning.course (catalogue_item_id) WHERE catalogue_item_id IS NOT NULL;

CREATE TABLE teacher_learning.course_target (
  course_id uuid NOT NULL REFERENCES teacher_learning.course (id),
  country_id uuid NOT NULL,
  fy varchar(16) NOT NULL,
  teachers integer NOT NULL CHECK (teachers >= 0),
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (course_id, country_id, fy)
);

CREATE TABLE teacher_learning.cohort (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code varchar(48) NOT NULL UNIQUE,
  course_id uuid NOT NULL REFERENCES teacher_learning.course (id),
  name varchar(160) NOT NULL,
  region_id uuid,
  opens_on date NOT NULL,
  closes_on date NOT NULL,
  starts_on date NOT NULL,
  ends_on date NOT NULL,
  -- 0 is no limit.
  capacity integer NOT NULL DEFAULT 0 CHECK (capacity >= 0),
  per_school integer NOT NULL DEFAULT 0 CHECK (per_school >= 0),
  waitlist boolean NOT NULL DEFAULT true,
  -- Whether a teacher of a school not in Edify may join.
  unlisted boolean NOT NULL DEFAULT true,
  status varchar(12) NOT NULL DEFAULT 'draft',
  origin varchar(2) NOT NULL DEFAULT '',
  revision integer NOT NULL DEFAULT 1,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT cohort_code_plain CHECK (code ~ '^[A-Z0-9][A-Z0-9_-]*$'),
  CONSTRAINT cohort_status CHECK (status IN ('draft', 'open', 'closed', 'archived')),
  CONSTRAINT cohort_days CHECK (closes_on >= opens_on AND ends_on >= starts_on)
);
CREATE INDEX cohort_course ON teacher_learning.cohort (course_id);

-- The countries of a cohort, and each one's places of its capacity: 0 shares
-- them. A place is given under the cohort row's lock, so two approvals at
-- once can never give one place twice. A country taken off again is dropped.
CREATE TABLE teacher_learning.cohort_country (
  cohort_id uuid NOT NULL REFERENCES teacher_learning.cohort (id),
  country_id uuid NOT NULL,
  seats integer NOT NULL DEFAULT 0 CHECK (seats >= 0),
  dropped boolean NOT NULL DEFAULT false,
  delivery varchar(8) NOT NULL DEFAULT 'here',
  sent_revision integer NOT NULL DEFAULT 0,
  problem varchar(300) NOT NULL DEFAULT '',
  counts jsonb NOT NULL DEFAULT '{}',
  counted_at timestamptz,
  PRIMARY KEY (cohort_id, country_id),
  CONSTRAINT cohort_country_delivery CHECK (delivery IN ('here', 'waiting', 'sent'))
);

-- A public registration link. Its code is public by nature: whoever holds it
-- may apply, and nothing else.
CREATE TABLE teacher_learning.link (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code varchar(32) NOT NULL UNIQUE,
  cohort_id uuid NOT NULL REFERENCES teacher_learning.cohort (id),
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  revoked_by varchar(30),
  revoked_at timestamptz
);
CREATE INDEX link_cohort ON teacher_learning.link (cohort_id);

-- A school teachers named that is not in Edify. It counts in no portfolio
-- until it is verified, registered and linked to an official school.
CREATE TABLE teacher_learning.prospect (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  country_id uuid NOT NULL,
  name varchar(300) NOT NULL,
  -- The name as compared: small letters, no marks, no "school".
  match_name varchar(300) NOT NULL,
  district_id varchar(30) NOT NULL DEFAULT '',
  area varchar(200) NOT NULL DEFAULT '',
  level varchar(40) NOT NULL DEFAULT '',
  contact_name varchar(200) NOT NULL DEFAULT '',
  contact_phone varchar(32) NOT NULL DEFAULT '',
  status varchar(16) NOT NULL DEFAULT 'identified',
  -- The official school it turned out to be, or became.
  school_id varchar(30),
  assigned_to varchar(30),
  next_on date,
  salesforce_ref varchar(64) NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT prospect_status CHECK (status IN ('identified', 'review', 'verification', 'assigned', 'contacted', 'interested', 'salesforce', 'added', 'linked', 'declined', 'deferred', 'existing')),
  CONSTRAINT prospect_linked CHECK ((status IN ('linked', 'existing')) = (school_id IS NOT NULL))
);
CREATE UNIQUE INDEX prospect_once ON teacher_learning.prospect (country_id, district_id, match_name);
CREATE INDEX prospect_status_of ON teacher_learning.prospect (country_id, status);

CREATE TABLE teacher_learning.prospect_event (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  prospect_id uuid NOT NULL REFERENCES teacher_learning.prospect (id),
  status varchar(16) NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30),
  at timestamptz NOT NULL
);
CREATE INDEX prospect_event_of ON teacher_learning.prospect_event (prospect_id);

-- A teacher, once in their country.
CREATE TABLE teacher_learning.teacher (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  serial bigint GENERATED ALWAYS AS IDENTITY,
  number varchar(20) NOT NULL UNIQUE,
  country_id uuid NOT NULL,
  name varchar(200) NOT NULL,
  -- Small letters.
  email varchar(254) NOT NULL DEFAULT '',
  -- With its country code.
  phone varchar(20) NOT NULL DEFAULT '',
  whatsapp varchar(20) NOT NULL DEFAULT '',
  district_id varchar(30) NOT NULL DEFAULT '',
  post varchar(24) NOT NULL DEFAULT 'teacher',
  subjects text[] NOT NULL DEFAULT '{}',
  grades text[] NOT NULL DEFAULT '{}',
  qualification varchar(24) NOT NULL DEFAULT '',
  experience integer,
  language varchar(40) NOT NULL DEFAULT '',
  smartphone boolean NOT NULL DEFAULT false,
  computer boolean NOT NULL DEFAULT false,
  internet varchar(12) NOT NULL DEFAULT '',
  online_before boolean NOT NULL DEFAULT false,
  needs text NOT NULL DEFAULT '',
  consent_at timestamptz,
  -- Whether they agreed to be written to about their learning.
  may_write boolean NOT NULL DEFAULT false,
  -- The TalentLMS account, one for every course.
  account varchar(12) NOT NULL DEFAULT '',
  account_ref varchar(120) NOT NULL DEFAULT '',
  -- Another record this one may repeat, until somebody looks.
  same_as uuid,
  -- The record that took this one's place, when both were one person. It
  -- stays, so that nothing it was named in is lost.
  merged_into uuid REFERENCES teacher_learning.teacher (id),
  source varchar(12) NOT NULL,
  created_by varchar(30),
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT teacher_reachable CHECK (email <> '' OR phone <> ''),
  CONSTRAINT teacher_account CHECK (account IN ('', 'stated', 'created', 'existing', 'active'))
);
CREATE UNIQUE INDEX teacher_email ON teacher_learning.teacher (country_id, email) WHERE email <> '' AND merged_into IS NULL;
CREATE UNIQUE INDEX teacher_phone_alone ON teacher_learning.teacher (country_id, phone) WHERE email = '' AND merged_into IS NULL;
CREATE INDEX teacher_phone ON teacher_learning.teacher (country_id, phone) WHERE phone <> '';
CREATE INDEX teacher_name ON teacher_learning.teacher (country_id, lower(name));
CREATE UNIQUE INDEX teacher_account_ref ON teacher_learning.teacher (country_id, account_ref) WHERE account_ref <> '' AND merged_into IS NULL;

-- Where they teach, over time: ended, never removed.
CREATE TABLE teacher_learning.teacher_school (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  teacher_id uuid NOT NULL REFERENCES teacher_learning.teacher (id),
  school_id varchar(30),
  prospect_id uuid REFERENCES teacher_learning.prospect (id),
  starts_on date NOT NULL,
  ends_on date,
  -- When a prospective school became this official one.
  linked_at timestamptz,
  by_user_id varchar(30),
  CONSTRAINT teacher_school_one CHECK (school_id IS NOT NULL OR prospect_id IS NOT NULL),
  CONSTRAINT teacher_school_days CHECK (ends_on IS NULL OR ends_on >= starts_on)
);
CREATE UNIQUE INDEX teacher_school_now ON teacher_learning.teacher_school (teacher_id) WHERE ends_on IS NULL;
CREATE INDEX teacher_school_school ON teacher_learning.teacher_school (school_id) WHERE school_id IS NOT NULL;
CREATE INDEX teacher_school_prospect ON teacher_learning.teacher_school (prospect_id) WHERE prospect_id IS NOT NULL;

-- One teacher on one cohort: the application, their TalentLMS onboarding
-- and their learning, each its own field so none is read as another.
CREATE TABLE teacher_learning.application (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  reference varchar(24) NOT NULL UNIQUE,
  cohort_id uuid NOT NULL REFERENCES teacher_learning.cohort (id),
  country_id uuid NOT NULL,
  teacher_id uuid NOT NULL REFERENCES teacher_learning.teacher (id),
  link_id uuid REFERENCES teacher_learning.link (id),
  -- Sent with the form: the same form sent twice is one application.
  form_key varchar(64) UNIQUE,
  status varchar(12) NOT NULL DEFAULT 'received',
  decided_by varchar(30),
  decided_at timestamptz,
  note text NOT NULL DEFAULT '',
  onboarding varchar(12) NOT NULL DEFAULT '',
  onboarded_on date,
  onboarded_by varchar(30),
  exported_at timestamptz,
  -- Learning, as the last file or person said it.
  started_on date,
  last_active_on date,
  percent integer CHECK (percent IS NULL OR percent BETWEEN 0 AND 100),
  score numeric(5, 1) CHECK (score IS NULL OR score BETWEEN 0 AND 100),
  completed_on date,
  completion_confirmed_by varchar(30),
  certificate_no varchar(80) NOT NULL DEFAULT '',
  certified_on date,
  -- The day the progress was true, which is not the day it was entered.
  progress_as_of date,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT application_once UNIQUE (cohort_id, teacher_id),
  CONSTRAINT application_status CHECK (status IN ('received', 'review', 'correction', 'approved', 'waitlisted', 'declined', 'withdrawn')),
  CONSTRAINT application_onboarding CHECK (onboarding IN ('', 'awaiting', 'exported', 'created', 'existing', 'enrolled', 'invited', 'activated', 'correction', 'failed')),
  CONSTRAINT application_onboards_approved CHECK (onboarding = '' OR status IN ('approved', 'withdrawn')),
  CONSTRAINT application_certified CHECK (certified_on IS NULL OR completed_on IS NOT NULL)
);
CREATE INDEX application_teacher ON teacher_learning.application (teacher_id);
CREATE INDEX application_queue ON teacher_learning.application (country_id, status, onboarding);

CREATE TABLE teacher_learning.application_event (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  application_id uuid NOT NULL REFERENCES teacher_learning.application (id),
  what varchar(24) NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30),
  at timestamptz NOT NULL
);
CREATE INDEX application_event_of ON teacher_learning.application_event (application_id);

-- A file sent in: read, matched, put right, then applied.
CREATE TABLE teacher_learning.upload (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind varchar(16) NOT NULL,
  country_id uuid NOT NULL,
  cohort_id uuid REFERENCES teacher_learning.cohort (id),
  meeting_id uuid,
  -- The day the file's figures were true.
  as_of date NOT NULL,
  file_name varchar(255) NOT NULL,
  stored_name varchar(160) NOT NULL,
  digest varchar(64) NOT NULL,
  headers text[] NOT NULL,
  mapping jsonb NOT NULL DEFAULT '{}',
  state varchar(12) NOT NULL DEFAULT 'mapping',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  applied_by varchar(30),
  applied_at timestamptz,
  CONSTRAINT upload_kind CHECK (kind IN ('registrations', 'onboarding', 'progress', 'completion', 'assessment', 'certificates', 'activity', 'attendance')),
  CONSTRAINT upload_state CHECK (state IN ('mapping', 'checking', 'applied', 'discarded'))
);
CREATE INDEX upload_country ON teacher_learning.upload (country_id, at);
CREATE UNIQUE INDEX upload_applied_once ON teacher_learning.upload (kind, country_id, digest, as_of) WHERE state = 'applied';

CREATE TABLE teacher_learning.upload_row (
  upload_id uuid NOT NULL REFERENCES teacher_learning.upload (id),
  line integer NOT NULL,
  cells text[] NOT NULL,
  -- matched, new, unsure, unmatched, repeated, wrong, applied or left.
  state varchar(12) NOT NULL DEFAULT 'waiting',
  problem varchar(300) NOT NULL DEFAULT '',
  teacher_id uuid,
  application_id uuid,
  person_id uuid,
  likely uuid[] NOT NULL DEFAULT '{}',
  settled_by varchar(30),
  PRIMARY KEY (upload_id, line)
);

-- Every reading of a teacher's progress, for the trends.
CREATE TABLE teacher_learning.progress (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  application_id uuid NOT NULL REFERENCES teacher_learning.application (id),
  upload_id uuid REFERENCES teacher_learning.upload (id),
  as_of date NOT NULL,
  last_active_on date,
  percent integer,
  score numeric(5, 1),
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL
);
CREATE INDEX progress_of ON teacher_learning.progress (application_id, as_of);

-- A look at a teacher's classroom after a course, done on a visit the
-- officer makes anyway: it plans no visit and costs nothing of its own.
CREATE TABLE teacher_learning.observation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  application_id uuid NOT NULL UNIQUE REFERENCES teacher_learning.application (id),
  teacher_id uuid NOT NULL REFERENCES teacher_learning.teacher (id),
  country_id uuid NOT NULL,
  school_id varchar(30) NOT NULL,
  officer_id varchar(30),
  due_on date NOT NULL,
  -- The visit it was, or will be, done on.
  activity_id varchar(30),
  state varchar(8) NOT NULL DEFAULT 'wanted',
  -- 1 not yet, 2 beginning, 3 regularly, 4 helps others.
  rating integer CHECK (rating BETWEEN 1 AND 4),
  strengths text NOT NULL DEFAULT '',
  support text NOT NULL DEFAULT '',
  observed_on date,
  observed_by varchar(30),
  told_on date,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT observation_state CHECK (state IN ('wanted', 'done', 'dropped')),
  CONSTRAINT observation_done CHECK ((state = 'done') = (rating IS NOT NULL AND observed_on IS NOT NULL))
);
CREATE INDEX observation_officer ON teacher_learning.observation (officer_id, due_on) WHERE state = 'wanted';
CREATE INDEX observation_school ON teacher_learning.observation (school_id);
CREATE INDEX observation_teacher ON teacher_learning.observation (teacher_id);

-- What a teacher said of a course.
CREATE TABLE teacher_learning.feedback (
  application_id uuid PRIMARY KEY REFERENCES teacher_learning.application (id),
  useful integer NOT NULL CHECK (useful BETWEEN 1 AND 5),
  confident integer NOT NULL CHECK (confident BETWEEN 1 AND 5),
  comment text NOT NULL DEFAULT '',
  at timestamptz NOT NULL
);

CREATE TABLE teacher_learning.resource (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title varchar(200) NOT NULL,
  kind varchar(12) NOT NULL,
  course_id uuid REFERENCES teacher_learning.course (id),
  about text NOT NULL DEFAULT '',
  language varchar(40) NOT NULL DEFAULT '',
  link varchar(500) NOT NULL DEFAULT '',
  file_name varchar(255) NOT NULL DEFAULT '',
  stored_name varchar(160) NOT NULL DEFAULT '',
  content_type varchar(120) NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true,
  origin varchar(2) NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT resource_kind CHECK (kind IN ('digital', 'material')),
  CONSTRAINT resource_somewhere CHECK (link <> '' OR stored_name <> '')
);

-- A message to a teacher that is not a meeting's: approved, account ready.
-- "accepted" is the provider taking it, "delivered" only its own report.
CREATE TABLE teacher_learning.message (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  teacher_id uuid NOT NULL REFERENCES teacher_learning.teacher (id),
  occasion varchar(64) NOT NULL,
  channel varchar(8) NOT NULL,
  subject varchar(200) NOT NULL,
  body text NOT NULL,
  state varchar(12) NOT NULL DEFAULT 'waiting',
  provider_ref varchar(200) NOT NULL DEFAULT '',
  problem varchar(300) NOT NULL DEFAULT '',
  tries integer NOT NULL DEFAULT 0,
  due_at timestamptz NOT NULL,
  settled_at timestamptz,
  created_at timestamptz NOT NULL,
  CONSTRAINT message_once UNIQUE (teacher_id, occasion, channel),
  CONSTRAINT message_channel CHECK (channel IN ('email', 'sms')),
  CONSTRAINT message_state CHECK (state IN ('waiting', 'accepted', 'delivered', 'failed', 'dropped'))
);
CREATE INDEX message_due ON teacher_learning.message (due_at) WHERE state = 'waiting';

-- A suggestion somebody dealt with, so it is not made again.
CREATE TABLE teacher_learning.advice_done (
  kind varchar(24) NOT NULL,
  subject varchar(80) NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  PRIMARY KEY (kind, subject)
);

-- The regular reports, as they were sent.
CREATE TABLE teacher_learning.report (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  period varchar(12) NOT NULL,
  starts_on date NOT NULL,
  ends_on date NOT NULL,
  figures jsonb NOT NULL,
  achievements text NOT NULL DEFAULT '',
  challenges text NOT NULL DEFAULT '',
  next_steps text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  submitted_at timestamptz NOT NULL,
  read_by varchar(30),
  read_at timestamptz,
  CONSTRAINT report_period CHECK (period IN ('weekly', 'monthly', 'quarterly', 'annual')),
  CONSTRAINT report_once UNIQUE (region_id, period, starts_on)
);

GRANT SELECT, INSERT, UPDATE ON teacher_learning.course, teacher_learning.course_target, teacher_learning.cohort, teacher_learning.cohort_country,
  teacher_learning.link, teacher_learning.prospect, teacher_learning.teacher, teacher_learning.teacher_school, teacher_learning.application,
  teacher_learning.upload, teacher_learning.upload_row, teacher_learning.observation, teacher_learning.feedback, teacher_learning.resource,
  teacher_learning.message, teacher_learning.report, teacher_learning.advice_done TO edify_teacher_rw;
GRANT SELECT, INSERT ON teacher_learning.prospect_event, teacher_learning.application_event, teacher_learning.progress TO edify_teacher_rw;
