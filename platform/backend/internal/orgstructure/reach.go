package orgstructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Reach keeps a regional role out of a country outside their region (owner,
// 30 December 2026: "Own region, exceptions by grant"). Every country's copy
// asks it on each request, so it covers every page, export and search there,
// not only the regional ones.
type Reach struct {
	db   Querier
	now  func() time.Time
	code string
}

// NewReach asks db about the country this copy serves.
func NewReach(db Querier, now func() time.Time) *Reach {
	return &Reach{db: db, now: now, code: homecountry.Code}
}

// reachSQL is the person's own regions, by name, when they are appointed
// somewhere, this country is in a region, and none of theirs or of those
// granted to them is that region. No row otherwise.
const reachSQL = `WITH here AS (SELECT rc.region_id FROM org_structure.region_country rc JOIN country_registry.country c ON c.id = rc.country_id
   JOIN org_structure.region r ON r.id = rc.region_id AND r.active WHERE c.code = $2 AND rc.starts_on <= $3 AND (rc.ends_on IS NULL OR rc.ends_on > $3)),
 held AS (SELECT a.id, a.region_id, r.name FROM org_structure.appointment a JOIN org_structure.region r ON r.id = a.region_id AND r.active
   WHERE a.user_id = $1 AND a.ended_at IS NULL AND a.starts_on <= $3 AND (a.ends_on IS NULL OR a.ends_on >= $3))
SELECT COALESCE((SELECT string_agg(DISTINCT name, ', ' ORDER BY name) FROM held WHERE EXISTS (SELECT 1 FROM here)
  AND NOT EXISTS (SELECT 1 FROM held h JOIN here ON here.region_id = h.region_id
    OR EXISTS (SELECT 1 FROM org_structure.other_region o WHERE o.appointment_id = h.id AND o.region_id = here.region_id AND o.granted))), '')`

// Refusal is why a regional role may not work in this country, "" when they
// may. Somebody with no appointment works where their account says, as
// before; a country no region holds yet is kept from nobody.
func (r *Reach) Refusal(ctx context.Context, p auth.Principal) (string, error) {
	if !country.IsRegional(p.ActiveRole) || p.InActingAppointment {
		return "", nil
	}
	var region string
	err := r.db.QueryRow(ctx, reachSQL, p.UserID, r.code, r.now().In(homecountry.Zone())).Scan(&region)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && (pg.Code == "42P01" || pg.Code == "3F000") {
		return "", nil // before the regional structure exists there is nothing to keep to
	}
	if err != nil {
		return "", fmt.Errorf("orgstructure: reading the region of %s: %w", p.UserID, err)
	}
	if region == "" {
		return "", nil
	}
	return "Your position covers " + region + ", and " + homecountry.Name + " is in another region. An administrator can let you read it.", nil
}
