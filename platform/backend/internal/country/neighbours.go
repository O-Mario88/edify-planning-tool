package country

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// MeetNeighbours registers the countries that keep their own copy of Edify,
// so that a region here can hold them and work can be planned for them. Each
// is registered by name alone, as a draft: its people, schools and records
// stay in its own copy. A database sealed to one country
// (internal/countrybuild) knows only its own, and is left as it is.
func MeetNeighbours(ctx context.Context, tx pgx.Tx, list []Country, by string) (int64, error) {
	codes, names := []string{}, []string{}
	for _, c := range list {
		if c.Code == homecountry.Code {
			continue
		}
		codes, names = append(codes, c.Code), append(names, c.Name)
	}
	const missing = `NOT EXISTS (SELECT 1 FROM country_registry.installation)
  AND NOT EXISTS (SELECT 1 FROM country_registry.country c WHERE c.code = n.code)
  AND NOT EXISTS (SELECT 1 FROM country_registry.country_alias a WHERE a.alias IN (n.code, n.name))`
	var new bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM unnest($1::text[], $2::text[]) n (code, name) WHERE `+missing+`)`, codes, names).Scan(&new); err != nil || !new {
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
	return tag.RowsAffected(), nil
}
