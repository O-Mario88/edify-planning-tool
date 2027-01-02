-- Edify Global, one database per country (owner, 2026-12-26;
-- docs/migration/203-separate-country-copies.md).
--
-- A country's own database is sealed to it: one row here, written once when
-- the database is made and never by the running application, names the
-- country and the settings the copy that opens it must have been given. The
-- existing database has no row: it is Uganda's, and only a copy that was
-- told no country may open it (internal/installation).
CREATE TABLE country_registry.installation (
  only_one boolean PRIMARY KEY DEFAULT true CHECK (only_one),
  country_code varchar(2) NOT NULL CHECK (country_code ~ '^[A-Z]{2}$'),
  country_name text NOT NULL CHECK (country_name <> ''),
  settings jsonb NOT NULL,
  sealed_by text NOT NULL CHECK (sealed_by <> ''),
  sealed_at timestamptz NOT NULL DEFAULT now()
);

GRANT SELECT ON country_registry.installation TO edify_country_rw;
ALTER TABLE country_registry.installation ENABLE ROW LEVEL SECURITY;
ALTER TABLE country_registry.installation FORCE ROW LEVEL SECURITY;
CREATE POLICY installation_read ON country_registry.installation
  FOR SELECT TO edify_country_rw, edify_country_owner USING (true);
-- Written by the owner alone, when the database is made: no role the
-- application holds may insert it, and nobody may change it.
CREATE POLICY installation_seal ON country_registry.installation
  FOR INSERT TO edify_country_owner WITH CHECK (true);

-- A school is in one country at a time (owner, 2026-12-26: "attach country
-- to every school for the country they belong"): at most one row of a
-- school's has no end.
CREATE UNIQUE INDEX school_country_one_open ON country_registry.school_country (school_id)
  WHERE effective_until IS NULL;
