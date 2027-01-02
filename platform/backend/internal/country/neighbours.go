package country

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Neighbour is a country that keeps its own copy of Edify, as the front
// door lists it.
type Neighbour struct{ Code, Name, TimeZone, Currency string }

// MeetNeighbours registers the countries that keep their own copy of Edify,
// so that a region here can hold them and work can be planned for them. Each
// is registered as a draft, by its name, its clock and its money alone: its
// people, schools and records stay in its own copy. A database sealed to one country
// (internal/countrybuild) knows only its own, and is left as it is.
func MeetNeighbours(ctx context.Context, tx pgx.Tx, list []Neighbour, by string) (int64, error) {
	codes, names, zones, money := []string{}, []string{}, []string{}, []string{}
	for _, c := range list {
		if c.Code == homecountry.Code {
			continue
		}
		codes, names, zones, money = append(codes, c.Code), append(names, c.Name), append(zones, c.TimeZone), append(money, c.Currency)
	}
	const missing = `NOT EXISTS (SELECT 1 FROM country_registry.installation)
  AND NOT EXISTS (SELECT 1 FROM country_registry.country c WHERE c.code = n.code)
  AND NOT EXISTS (SELECT 1 FROM country_registry.country_alias a WHERE a.alias IN (n.code, n.name))`
	var new bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM unnest($1::text[], $2::text[]) n (code, name) WHERE `+missing+`)
 OR NOT EXISTS (SELECT 1 FROM country_registry.installation) AND EXISTS (SELECT 1 FROM country_registry.country c WHERE c.code = ANY($1) AND c.state = 'draft' AND `+unset+`)`, codes, names).Scan(&new); err != nil || !new {
		if err != nil {
			err = fmt.Errorf("country: looking for new countries: %w", err)
		}
		return 0, err
	}
	if err := WriteFor(ctx, tx, true); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `WITH made AS (
  INSERT INTO country_registry.country (id, code, name, state, roles_source, created_by, updated_by)
  SELECT gen_random_uuid(), n.code, n.name, $3, $4, $5, $5 FROM unnest($1::text[], $2::text[]) n (code, name) WHERE `+missing+`
  ON CONFLICT (code) DO NOTHING RETURNING id, code, name)
INSERT INTO country_registry.country_alias (alias, country_id, created_by)
SELECT DISTINCT unnest(ARRAY[m.code, m.name]), m.id, $5 FROM made m ON CONFLICT (alias) DO NOTHING`,
		codes, names, StateDraft, RolesFromRegistry, by)
	if err != nil {
		return 0, fmt.Errorf("country: registering another country: %w", err)
	}
	// Its settings are its own copy's to change; these say what time it is
	// there.
	ids := []string{}
	rows, err := tx.Query(ctx, `SELECT c.id::text FROM country_registry.country c WHERE c.code = ANY($1) AND c.state = $2 AND `+unset, codes, StateDraft)
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err == nil {
		err = WriteFor(ctx, tx, true, ids...)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO country_registry.country_config_version (id, country_id, version, default_language, languages, currency_code, currency_minor_units, time_zone, date_format, calendars, fy_start_month, effective_from, changed_by, change_reason)
SELECT gen_random_uuid(), c.id, 1, 'en', '{en}', n.money, 0, n.zone, 'j M Y', '{gregorian}', 10, $5::date, $6, 'As the front door lists this country'
  FROM unnest($1::text[], $2::text[], $3::text[]) n (code, zone, money) JOIN country_registry.country c ON c.code = n.code WHERE c.id::text = ANY($4) AND n.zone <> '' AND n.money ~ '^[A-Z]{3}$'`,
			codes, zones, money, ids, LegacySince, by)
	}
	if err != nil {
		return 0, fmt.Errorf("country: setting another country's clock: %w", err)
	}
	return tag.RowsAffected(), nil
}

const unset = `NOT EXISTS (SELECT 1 FROM country_registry.country_config_version v WHERE v.country_id = c.id)`
