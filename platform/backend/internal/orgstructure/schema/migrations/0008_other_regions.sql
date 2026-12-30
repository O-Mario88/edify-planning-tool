-- A regional role reads its own region (owner, 30 December 2026: "Own
-- region, exceptions by grant"). This is the exception: another region an
-- administrator lets one appointed person read. It gives reading only.

CREATE TABLE org_structure.other_region (
  appointment_id uuid NOT NULL REFERENCES org_structure.appointment (id),
  region_id uuid NOT NULL REFERENCES org_structure.region (id),
  granted boolean NOT NULL,
  set_by varchar(30) NOT NULL,
  set_at timestamptz NOT NULL,
  PRIMARY KEY (appointment_id, region_id)
);

GRANT SELECT, INSERT, UPDATE ON org_structure.other_region TO edify_org_rw;
