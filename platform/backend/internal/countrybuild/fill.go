package countrybuild

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/accounts"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
)

const builtBy = "country-setup"

// empty are the tables that must hold nothing in a blank database: a person,
// a school or a piece of work there would be another country's.
var empty = []string{`"user"`, "staff_profile", "school", "activity", "partner", "cluster", "ssa_record", "advance_request", "audit_log",
	"country_registry.country", "country_registry.installation", "country_registry.school_country"}

func checkBlank(ctx context.Context, tx pgx.Tx) error {
	for _, table := range empty {
		var any bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+`)`).Scan(&any); err != nil {
			return fmt.Errorf("countrybuild: checking the blank database: %w", err)
		}
		if any {
			return fmt.Errorf("%w: %s has rows", errNotBlank, table)
		}
	}
	return nil
}

// clearUganda removes the rows that are facts about Uganda, which no
// wording can make another country's: its places, its prices, and what its
// law asks of a school. The country enters its own prices in the app.
func clearUganda(ctx context.Context, tx pgx.Tx) error {
	for _, table := range []string{"parish", "sub_county", "village", "county", "geography_alias", "district", "sub_region", "region",
		"cost_setting", "cost_catalogue", "bt_compliance_requirement"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table); err != nil {
			return fmt.Errorf("countrybuild: clearing %s: %w", table, err)
		}
	}
	return nil
}

// addPlaces fills the platform's four tables of places.
func addPlaces(ctx context.Context, tx pgx.Tx, s Spec, now time.Time) error {
	var regions, districts, subs, parishes [][]any
	ids := map[string]string{}
	// add keeps one row for each place, by its path from the top.
	add := func(rows *[][]any, name, parent string, more ...any) string {
		key := parent + "\x00" + name
		if id, ok := ids[key]; ok {
			return id
		}
		id := cuid.New()
		ids[key] = id
		*rows = append(*rows, append([]any{id, now, now, name}, more...))
		return id
	}
	for _, p := range s.Places {
		region := add(&regions, p.Region, "r", s.Settings.Name)
		district := add(&districts, p.District, region, region)
		if p.SubCounty == "" {
			continue
		}
		sub := add(&subs, p.SubCounty, district, district, true)
		if p.Parish != "" {
			add(&parishes, p.Parish, sub, sub)
		}
	}
	for _, t := range []struct {
		table string
		cols  []string
		rows  [][]any
	}{
		{"region", []string{"country"}, regions},
		{"district", []string{"region_id"}, districts},
		{"sub_county", []string{"district_id", "seeded"}, subs},
		{"parish", []string{"sub_county_id"}, parishes},
	} {
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"public", t.table}, append([]string{"id", "created_at", "updated_at", "name"}, t.cols...),
			pgx.CopyFromRows(t.rows)); err != nil {
			return fmt.Errorf("countrybuild: adding the places to %s: %w", t.table, err)
		}
	}
	return nil
}

// openYears makes sure planning is open for this financial year and the
// next, under the country's own name.
func openYears(ctx context.Context, tx pgx.Tx, s Spec, now time.Time) error {
	start := now.Year()
	if now.Month() < time.October {
		start--
	}
	for y := start; y <= start+1; y++ {
		if _, err := tx.Exec(ctx, `INSERT INTO fiscal_year_planning_policy (id, created_at, updated_at, country, fy, planning_open_at, execution_start,
  execution_end, follow_up_visit_requires_prior_training, opened_by, updated_by, notes)
SELECT $1, $2, $2, $3::varchar, $4::varchar, $2, make_date($5::int, 10, 1), make_date($5::int + 1, 9, 30), false, $6::varchar, $6::varchar, 'Opened when the country was added.'
WHERE NOT EXISTS (SELECT 1 FROM fiscal_year_planning_policy WHERE country = $3::varchar AND fy = $4::varchar)`,
			cuid.New(), now, s.Settings.Name, fmt.Sprint(y+1), y, builtBy); err != nil {
			return fmt.Errorf("countrybuild: opening planning: %w", err)
		}
	}
	return nil
}

// register makes the country the only one the database knows, Active, with
// its settings and its places' registry. Its people's roles are their
// accounts', as Uganda's are in its own database.
func register(ctx context.Context, tx pgx.Tx, s Spec) error {
	if err := country.WriteFor(ctx, tx, true); err != nil {
		return err
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO country_registry.country (id, code, name, state, activated_on, roles_source, created_by, updated_by)
VALUES (gen_random_uuid(), $1, $2, 'active', current_date, $3, $4, $4) RETURNING id::text`,
		s.Settings.Code, s.Settings.Name, country.RolesFromProfile, builtBy).Scan(&id); err != nil {
		return fmt.Errorf("countrybuild: registering the country: %w", err)
	}
	for _, alias := range slices.Compact([]string{s.Settings.Code, s.Settings.Name}) {
		if _, err := tx.Exec(ctx, `INSERT INTO country_registry.country_alias (alias, country_id, created_by) VALUES ($1, $2::uuid, $3)`, alias, id, builtBy); err != nil {
			return fmt.Errorf("countrybuild: naming the country: %w", err)
		}
	}
	if err := country.WriteFor(ctx, tx, true, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO country_registry.country_config_version (id, country_id, version, default_language, languages, currency_code,
  currency_minor_units, time_zone, date_format, calendars, fy_start_month, effective_from, changed_by, change_reason)
VALUES (gen_random_uuid(), $1::uuid, 1, $2, $3, $4, $5, $6, 'j M Y', '{gregorian}', 10, $7::date, $8, 'Set when the country was added')`,
		id, s.Language, s.Languages, s.Settings.Currency, s.MinorUnits, s.Settings.TimeZone, country.LegacySince, builtBy); err != nil {
		return fmt.Errorf("countrybuild: recording the settings: %w", err)
	}
	if _, err := country.SeedGeography(ctx, tx, builtBy); err != nil {
		return err
	}
	for table, label := range map[string]string{"region": s.Levels.Region, "district": s.Levels.District, "sub_county": s.Levels.SubCounty, "parish": s.Levels.Parish} {
		if _, err := tx.Exec(ctx, `UPDATE country_registry.admin_unit_type SET local_label = $2 WHERE canonical_type = $1 AND country_id = $3::uuid`, table, label, id); err != nil {
			return fmt.Errorf("countrybuild: naming the levels: %w", err)
		}
	}
	return nil
}

// registerAdded puts places the country's administrator added since in its
// registry, under the ones they belong to.
func registerAdded(ctx context.Context, tx pgx.Tx) error {
	if err := country.WriteFor(ctx, tx, true); err != nil {
		return err
	}
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM country_registry.country`).Scan(&id); err != nil {
		return fmt.Errorf("countrybuild: finding the country: %w", err)
	}
	if err := country.WriteFor(ctx, tx, true, id); err != nil {
		return err
	}
	_, err := country.SeedGeography(ctx, tx, builtBy)
	return err
}

// grants let a country's administrator add places to every level. They are
// given in a country's own database only.
const grants = `
GRANT INSERT (id, created_at, updated_at, name, country) ON public.region TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, name, district_id, seeded) ON public.sub_county TO edify_activities_rw;
GRANT INSERT (id, created_at, updated_at, name, sub_county_id) ON public.parish TO edify_activities_rw;
`

// guards are the database's own rules that keep it one country's, whatever
// writes to it: every school is given the country as it is added, and a
// second country, another country's places or people, and any change to the
// seal are refused. They exist only in a country's own database; the
// existing one is not touched.
const guards = `
CREATE SCHEMA country_home;
REVOKE ALL ON SCHEMA country_home FROM PUBLIC;

CREATE FUNCTION country_home.name_school_country() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
  before text := current_setting('edify.write_countries', true);
  home uuid;
BEGIN
  SELECT id INTO STRICT home FROM country_registry.country;
  PERFORM set_config('edify.write_countries', home::text, true);
  INSERT INTO country_registry.school_country (school_id, country_id, effective_from, source, recorded_by)
  VALUES (NEW.id, home, current_date, 'assignment', 'country-home');
  PERFORM set_config('edify.write_countries', COALESCE(before, ''), true);
  RETURN NULL;
END $$;
CREATE TRIGGER school_has_a_country AFTER INSERT ON public.school
  FOR EACH ROW EXECUTE FUNCTION country_home.name_school_country();

CREATE FUNCTION country_home.only_home() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  IF COALESCE(btrim(NEW.country), '') <> '' AND NOT EXISTS (SELECT 1 FROM country_registry.country_alias a WHERE a.alias = btrim(NEW.country)) THEN
    RAISE EXCEPTION 'this database is one country''s: % is another', NEW.country USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER only_home BEFORE INSERT OR UPDATE OF country ON public.region
  FOR EACH ROW EXECUTE FUNCTION country_home.only_home();
CREATE TRIGGER only_home BEFORE INSERT OR UPDATE OF country ON public.staff_profile
  FOR EACH ROW EXECUTE FUNCTION country_home.only_home();

CREATE FUNCTION country_home.fixed() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
  RAISE EXCEPTION 'this database belongs to one country, and that cannot be changed' USING ERRCODE = 'check_violation';
END $$;
CREATE TRIGGER sealed BEFORE UPDATE OR DELETE OR TRUNCATE ON country_registry.installation
  FOR EACH STATEMENT EXECUTE FUNCTION country_home.fixed();
CREATE TRIGGER one_country BEFORE INSERT OR DELETE OR TRUNCATE ON country_registry.country
  FOR EACH STATEMENT EXECUTE FUNCTION country_home.fixed();
CREATE TRIGGER one_country_code BEFORE UPDATE OF code, name ON country_registry.country
  FOR EACH STATEMENT EXECUTE FUNCTION country_home.fixed();
CREATE TRIGGER school_country_kept BEFORE DELETE OR TRUNCATE ON country_registry.school_country
  FOR EACH STATEMENT EXECUTE FUNCTION country_home.fixed();
REVOKE ALL ON ALL FUNCTIONS IN SCHEMA country_home FROM PUBLIC;
`

// fill turns a clone of the blank database into the country's, in one
// transaction: either all of it is there, or none.
func fill(ctx context.Context, tx pgx.Tx, s Spec, now time.Time) (invitation string, err error) {
	if err := checkBlank(ctx, tx); err != nil {
		return "", err
	}
	// Every reference is checked as it is written: a table with a check still
	// waiting cannot be altered.
	if _, err := tx.Exec(ctx, `SET CONSTRAINTS ALL IMMEDIATE`); err != nil {
		return "", fmt.Errorf("countrybuild: %w", err)
	}
	if err := clearUganda(ctx, tx); err != nil {
		return "", err
	}
	if err := Localize(ctx, tx, s.Settings); err != nil {
		return "", err
	}
	cols, err := columns(ctx, tx)
	if err != nil {
		return "", err
	}
	if err := reword(ctx, tx, cols, s.Settings); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE bt_policy SET country_code = $1`, s.Settings.Code); err != nil {
		return "", fmt.Errorf("countrybuild: the business policy: %w", err)
	}
	if err := openYears(ctx, tx, s, now); err != nil {
		return "", err
	}
	if err := addPlaces(ctx, tx, s, now); err != nil {
		return "", err
	}
	if err := register(ctx, tx, s); err != nil {
		return "", err
	}
	found, err := leftovers(ctx, tx, cols)
	if err != nil {
		return "", err
	}
	if len(found) > 0 {
		return "", fmt.Errorf("countrybuild: Uganda's details are still in %s", strings.Join(found, ", "))
	}
	settings, err := json.Marshal(s.Settings)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO country_registry.installation (country_code, country_name, settings, sealed_by) VALUES ($1, $2, $3, $4)`,
		s.Settings.Code, s.Settings.Name, settings, builtBy); err != nil {
		return "", fmt.Errorf("countrybuild: sealing the database: %w", err)
	}
	if _, err := tx.Exec(ctx, guards+grants); err != nil {
		return "", fmt.Errorf("countrybuild: adding the database's guards: %w", err)
	}
	return accounts.FirstAdministrator(ctx, tx, s.FirstAdmin.Name, s.FirstAdmin.Email, s.Settings.Name, now)
}
