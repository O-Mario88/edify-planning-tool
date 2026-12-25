-- The regional organization (docs/migration/192-rvp-direct-reports.md):
-- regions, the countries in each, who holds which position over what, the
-- authority lent for a while, and what the positions' configurable
-- permissions are. The positions themselves, and what each may do by
-- default, are internal/orgstructure's; a row here changes a default.

CREATE TABLE org_structure.region (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name varchar(120) NOT NULL,
  code varchar(12) NOT NULL,
  active boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL,
  created_by varchar(30) NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT region_name_said CHECK (btrim(name) <> ''),
  CONSTRAINT region_code_plain CHECK (code ~ '^[A-Z0-9][A-Z0-9-]*$')
);
CREATE UNIQUE INDEX region_code_once ON org_structure.region (code);

-- A country's region over time. The country is country_registry.country's id.
CREATE TABLE org_structure.region_country (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  country_id uuid NOT NULL,
  starts_on date NOT NULL,
  ends_on date,
  added_by varchar(30) NOT NULL,
  added_at timestamptz NOT NULL,
  removed_by varchar(30),
  CONSTRAINT region_country_days CHECK (ends_on IS NULL OR ends_on >= starts_on)
);
CREATE UNIQUE INDEX region_country_open_once ON org_structure.region_country (country_id) WHERE ends_on IS NULL;
CREATE INDEX region_country_region ON org_structure.region_country (region_id);

-- Who holds a position. Ended, never removed: reporting history is kept.
CREATE TABLE org_structure.appointment (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  position_key varchar(40) NOT NULL,
  user_id varchar(30) NOT NULL,
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  kind varchar(12) NOT NULL DEFAULT 'substantive',
  department varchar(80) NOT NULL DEFAULT '',
  -- NULL reports to the region's RVP, whoever that is.
  supervisor_user_id varchar(30),
  functional_supervisor_user_id varchar(30),
  starts_on date NOT NULL,
  ends_on date,
  reason text NOT NULL DEFAULT '',
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  ended_by varchar(30),
  ended_at timestamptz,
  end_reason text NOT NULL DEFAULT '',
  CONSTRAINT appointment_kind CHECK (kind IN ('substantive', 'acting', 'temporary')),
  CONSTRAINT appointment_days CHECK (ends_on IS NULL OR ends_on >= starts_on),
  CONSTRAINT appointment_cover_ends CHECK (kind = 'substantive' OR ends_on IS NOT NULL),
  CONSTRAINT appointment_not_own_supervisor CHECK (supervisor_user_id IS NULL OR supervisor_user_id <> user_id),
  CONSTRAINT appointment_not_own_functional CHECK (functional_supervisor_user_id IS NULL OR functional_supervisor_user_id <> user_id)
);
CREATE INDEX appointment_user ON org_structure.appointment (user_id, starts_on);
CREATE INDEX appointment_region ON org_structure.appointment (region_id, position_key);

-- The countries of a position held over some of the region's countries. A
-- position without a row here covers the whole region.
CREATE TABLE org_structure.appointment_country (
  appointment_id uuid NOT NULL REFERENCES org_structure.appointment (id),
  country_id uuid NOT NULL,
  PRIMARY KEY (appointment_id, country_id)
);

-- What one holder may do beyond, or short of, their position.
CREATE TABLE org_structure.appointment_permission (
  appointment_id uuid NOT NULL REFERENCES org_structure.appointment (id),
  permission varchar(60) NOT NULL,
  granted boolean NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (appointment_id, permission)
);

-- A position's permissions where an administrator changed the default.
CREATE TABLE org_structure.position_permission (
  position_key varchar(40) NOT NULL,
  permission varchar(60) NOT NULL,
  granted boolean NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (position_key, permission)
);

-- A position's weight in the region's performance, where it is not 1.
CREATE TABLE org_structure.position_weight (
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  position_key varchar(40) NOT NULL,
  weight numeric(6, 2) NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (region_id, position_key),
  CONSTRAINT position_weight_not_negative CHECK (weight >= 0)
);

-- Authority one person lends another for a while.
CREATE TABLE org_structure.delegation (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  from_user_id varchar(30) NOT NULL,
  to_user_id varchar(30) NOT NULL,
  permissions text[] NOT NULL,
  starts_on date NOT NULL,
  ends_on date NOT NULL,
  reason text NOT NULL,
  created_by varchar(30) NOT NULL,
  created_at timestamptz NOT NULL,
  revoked_by varchar(30),
  revoked_at timestamptz,
  CONSTRAINT delegation_days CHECK (ends_on >= starts_on),
  CONSTRAINT delegation_two_people CHECK (from_user_id <> to_user_id),
  CONSTRAINT delegation_of_something CHECK (cardinality(permissions) > 0)
);
CREATE INDEX delegation_to ON org_structure.delegation (to_user_id, starts_on);
CREATE INDEX delegation_from ON org_structure.delegation (from_user_id);

GRANT SELECT, INSERT, UPDATE ON org_structure.region, org_structure.region_country, org_structure.appointment,
  org_structure.appointment_permission, org_structure.position_permission, org_structure.position_weight,
  org_structure.delegation TO edify_org_rw;
GRANT SELECT, INSERT ON org_structure.appointment_country TO edify_org_rw;
