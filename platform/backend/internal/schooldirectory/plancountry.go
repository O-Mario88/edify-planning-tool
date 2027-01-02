package schooldirectory

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	registry "github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
)

// PlanCountry is the country whose plan a reader may see: the scope's own,
// and for a role held to a portfolio or a team (which carries no country in
// its scope) that of the person's profile. Empty for the Admin and the roles
// that reach every country; NoCountry when the profile names none, so that
// only what every country shares is left.
func PlanCountry(ctx context.Context, q Querier, p auth.Principal, now time.Time) (string, error) {
	scope, err := ResolveScope(ctx, q, p, now)
	if err != nil {
		return "", err
	}
	if scope.Country != "" || scope.CountryScope || scope.RegionScope || scope.SummaryOnly || scope.Role == roleAdmin || registry.IsRegional(scope.Role) {
		return scope.Country, nil
	}
	if _, held := p.HeldInCountry(); held {
		return p.Country.Name, nil
	}
	var country string
	err = q.QueryRow(ctx, `SELECT btrim(COALESCE(country, '')) FROM staff_profile WHERE id = $1`, scope.StaffID).Scan(&country)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("schooldirectory: reading the reader's country: %w", err)
	}
	if strings.TrimSpace(country) == "" {
		return NoCountry, nil
	}
	return country, nil
}
