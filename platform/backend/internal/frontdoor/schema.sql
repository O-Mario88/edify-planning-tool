-- The front door's own small database. It knows which countries there are,
-- where each country's copy runs, and which country an email address belongs
-- to. It holds no record of any country's work: an email address is kept
-- only as a keyed hash, and the regional totals are counts and sums.
CREATE SCHEMA IF NOT EXISTS door;

-- A place countries' copies can run (a server somebody set up once).
CREATE TABLE IF NOT EXISTS door.place (
  name text PRIMARY KEY CHECK (name ~ '^[a-z][a-z0-9-]{1,39}$'),
  label text NOT NULL CHECK (label <> ''),
  key_hash bytea NOT NULL UNIQUE,
  heard_at timestamptz,
  added_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS door.country (
  code varchar(2) PRIMARY KEY CHECK (code ~ '^[A-Z]{2}$'),
  name text NOT NULL UNIQUE CHECK (name <> ''),
  -- requested: asked for; building: being made; ready: made, open to its
  -- administrators only; live: open to its staff; paused: closed to
  -- everyone; failed: could not be made, and may be tried again.
  state text NOT NULL CHECK (state IN ('requested', 'building', 'ready', 'live', 'paused', 'failed')),
  place text REFERENCES door.place (name),
  settings jsonb NOT NULL,
  -- What the setup needs, places and first administrator included. Emptied
  -- once the country's database is made.
  spec jsonb,
  step text NOT NULL DEFAULT '',
  problem text NOT NULL DEFAULT '',
  -- The first administrator's link, shown to the person adding the country
  -- until the administrator has used it.
  invitation text NOT NULL DEFAULT '',
  invitation_wanted boolean NOT NULL DEFAULT false,
  gateway_url text NOT NULL DEFAULT '',
  web_url text NOT NULL DEFAULT '',
  key_hash bytea UNIQUE,
  requested_by text NOT NULL,
  requested_at timestamptz NOT NULL DEFAULT now(),
  -- Where the country's rules on keeping its data were checked, in the
  -- words of whoever opened it to staff.
  data_rules text NOT NULL DEFAULT '',
  live_at timestamptz,
  heard_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (state NOT IN ('ready', 'live') OR gateway_url <> '')
);

-- What was done to a country and by whom, never changed.
CREATE TABLE IF NOT EXISTS door.event (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  code varchar(2) NOT NULL,
  what text NOT NULL,
  actor text NOT NULL,
  at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS door.person (
  email_key bytea NOT NULL,
  code varchar(2) NOT NULL REFERENCES door.country (code),
  administrator boolean NOT NULL DEFAULT false,
  PRIMARY KEY (email_key, code)
);

-- Who may add countries, whichever country they work in.
CREATE TABLE IF NOT EXISTS door.platform_admin (
  email_key bytea PRIMARY KEY,
  added_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS door.total (
  code varchar(2) NOT NULL REFERENCES door.country (code),
  day date NOT NULL,
  figures jsonb NOT NULL,
  received_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (code, day)
);

-- What one country's copy has for another's: a meeting or a cohort they
-- share, and the counts that come back. The newest of each thing stands in
-- for the ones before it, and stays until something newer replaces it, so a
-- copy that was away gets it later, once. Its shape is fixed
-- (internal/parcels) and has no place for a participant's name.
CREATE SEQUENCE IF NOT EXISTS door.parcel_seq;
CREATE TABLE IF NOT EXISTS door.parcel (
  from_code varchar(2) NOT NULL REFERENCES door.country (code),
  to_code varchar(2) NOT NULL REFERENCES door.country (code),
  kind varchar(16) NOT NULL,
  id varchar(64) NOT NULL,
  body jsonb NOT NULL,
  seq bigint NOT NULL DEFAULT nextval('door.parcel_seq'),
  -- The newest version the other copy has taken, and what kept it from
  -- taking this one.
  taken bigint NOT NULL DEFAULT 0,
  problem varchar(300) NOT NULL DEFAULT '',
  at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (from_code, to_code, kind, id),
  CHECK (from_code <> to_code)
);
CREATE INDEX IF NOT EXISTS parcel_to ON door.parcel (to_code, seq) WHERE taken < seq;
