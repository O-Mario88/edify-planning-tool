package country

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PlaceSchools records the country of schools just added, in the transaction
// that adds them: the country their region names, else the country whose
// records the database holds (heldID). A school that already has a country
// keeps it. source is "import" for a list, "assignment" for one school; by
// is the account that added them.
//
// In a country's own database a trigger has already recorded it
// (internal/countrybuild), whatever added the school.
func PlaceSchools(ctx context.Context, tx pgx.Tx, schoolIDs []string, source, by string) error {
	if len(schoolIDs) == 0 {
		return nil
	}
	// Only the countries these schools are placed in are written for, on top
	// of what the transaction already declared.
	const place = `SELECT DISTINCT s.id AS school_id, COALESCE((SELECT a.country_id FROM region r
    JOIN country_registry.country_alias a ON a.alias = btrim(r.country) WHERE r.id = s.region_id), `
	placed := place + heldID + `) AS country_id
  FROM school s WHERE s.id = ANY($1) AND NOT EXISTS (SELECT 1 FROM country_registry.school_country x WHERE x.school_id = s.id)`
	if _, err := tx.Exec(ctx, `SELECT set_config('edify.write_countries',
  concat_ws(',', NULLIF(current_setting('edify.write_countries', true), ''), string_agg(DISTINCT p.country_id::text, ',')), true)
FROM (`+placed+`) p WHERE p.country_id IS NOT NULL HAVING count(*) > 0`, schoolIDs); err != nil {
		return fmt.Errorf("country: declaring the new schools' country: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO country_registry.school_country (school_id, country_id, effective_from, source, recorded_by)
SELECT p.school_id, p.country_id, current_date, $2, $3 FROM (`+placed+`) p WHERE p.country_id IS NOT NULL`,
		schoolIDs, source, by); err != nil {
		return fmt.Errorf("country: recording the new schools' country: %w", err)
	}
	return nil
}
