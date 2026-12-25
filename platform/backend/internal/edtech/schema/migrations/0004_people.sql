-- Staff skills in education technology, the training content and its
-- reviews, the stories told with consent, and the events and their pledges.

CREATE TABLE edtech.skill_mark (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  staff_id varchar(30) NOT NULL,
  country_id uuid,
  skill varchar(20) NOT NULL,
  level integer NOT NULL,
  seen text NOT NULL,
  coaching text NOT NULL DEFAULT '',
  round integer NOT NULL DEFAULT 0,
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  CONSTRAINT skill_mark_level CHECK (level BETWEEN 1 AND 5),
  CONSTRAINT skill_mark_round CHECK (round BETWEEN 0 AND 3)
);
CREATE INDEX skill_mark_staff ON edtech.skill_mark (staff_id, skill, at);

CREATE TABLE edtech.content (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  catalogue_item_id varchar(30) NOT NULL DEFAULT '',
  title varchar(200) NOT NULL,
  version integer NOT NULL DEFAULT 1,
  changes text NOT NULL DEFAULT '',
  document_id varchar(30) NOT NULL DEFAULT '',
  file_name varchar(255) NOT NULL DEFAULT '',
  stored_name varchar(120) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'review',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT content_status CHECK (status IN ('review', 'returned', 'approved', 'replaced')),
  CONSTRAINT content_one UNIQUE (region_id, title, version)
);

CREATE TABLE edtech.content_review (
  content_id uuid NOT NULL REFERENCES edtech.content (id),
  part varchar(12) NOT NULL,
  decision varchar(12) NOT NULL,
  note text NOT NULL DEFAULT '',
  by_user_id varchar(30) NOT NULL,
  at timestamptz NOT NULL,
  PRIMARY KEY (content_id, part),
  CONSTRAINT content_review_part CHECK (part IN ('technical', 'local', 'mission')),
  CONSTRAINT content_review_decision CHECK (decision IN ('approved', 'returned'))
);

CREATE TABLE edtech.story (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  school_id varchar(30) NOT NULL,
  title varchar(200) NOT NULL,
  words text NOT NULL,
  told_on date NOT NULL,
  child_shown boolean NOT NULL,
  consent_by varchar(160) NOT NULL,
  consent_file varchar(120) NOT NULL,
  consent_name varchar(255) NOT NULL,
  photo_file varchar(120) NOT NULL DEFAULT '',
  photo_name varchar(255) NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'pl',
  withdrawn_reason text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT story_status CHECK (status IN ('returned', 'pl', 'ia', 'lead', 'stories', 'approved', 'withdrawn'))
);
CREATE INDEX story_country ON edtech.story (country_id, status);

CREATE TABLE edtech.event (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL,
  country_id uuid NOT NULL,
  kind varchar(16) NOT NULL,
  title varchar(200) NOT NULL,
  held_on date NOT NULL,
  venue varchar(255) NOT NULL DEFAULT '',
  expected integer NOT NULL DEFAULT 0,
  attended integer,
  schools integer,
  outcome text NOT NULL DEFAULT '',
  status varchar(12) NOT NULL DEFAULT 'planned',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  CONSTRAINT event_kind CHECK (kind IN ('conference', 'demonstration', 'partner', 'fundraising')),
  CONSTRAINT event_status CHECK (status IN ('planned', 'held', 'cancelled'))
);
CREATE INDEX event_country ON edtech.event (country_id, held_on);

CREATE TABLE edtech.pledge (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  event_id uuid NOT NULL REFERENCES edtech.event (id),
  giver varchar(160) NOT NULL,
  gift varchar(255) NOT NULL DEFAULT '',
  promised bigint NOT NULL,
  currency varchar(3) NOT NULL,
  due_on date NOT NULL,
  received bigint NOT NULL DEFAULT 0,
  received_on date,
  note text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT pledge_amounts CHECK (promised >= 0 AND received >= 0)
);
CREATE INDEX pledge_event ON edtech.pledge (event_id);

GRANT SELECT, INSERT, UPDATE ON edtech.content, edtech.content_review, edtech.story, edtech.event, edtech.pledge TO edify_edtech_rw;
GRANT SELECT, INSERT ON edtech.skill_mark TO edify_edtech_rw;
