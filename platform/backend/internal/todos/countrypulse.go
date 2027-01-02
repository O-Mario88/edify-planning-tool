package todos

import (
	"context"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/allocations"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/targets"
)

// CountryAchievement is CDAnalyticsService._weighted_overall for the whole
// year: the country's approved allocations, else its field officers' own, else the
// targets they agreed. ok is false when neither sets a target.
func (s *Service) CountryAchievement(ctx context.Context, p auth.Principal, country, fy string, now time.Time) (pct float64, ok bool, err error) {
	contract, err := allocations.ReadWindow(ctx, s.db, p, fy, allocations.Year(fy), now)
	if err != nil {
		return 0, false, err
	}
	if pct, _, _, agreed := contract.Achievement(); agreed {
		return pct, true, nil
	}
	cd, err := s.cdScope(ctx, country, fy)
	if err != nil {
		return 0, false, err
	}
	staff := []string{}
	for _, c := range cd.cceos {
		if c.StaffID != "" {
			staff = append(staff, c.StaffID)
		}
	}
	// A plan approved without its country is still held by its people.
	if contract, err = allocations.ReadPeople(ctx, s.db, staff, fy, allocations.Year(fy)); err != nil {
		return 0, false, err
	}
	if pct, _, _, agreed := contract.Achievement(); agreed {
		return pct, true, nil
	}
	roster, err := targets.Prepare(ctx, s.db, cd.cceos, fy, nil)
	if err != nil {
		return 0, false, err
	}
	byUser, users := map[string]targets.Person{}, map[string]bool{}
	for _, c := range cd.cceos {
		byUser[c.UserID], users[c.UserID] = c, true
	}
	pct, target := teamWeightedPct(roster, byUser, users, roster.AgreedAreas(cd.cceos))
	return pct, target != 0, nil
}

// BudgetUse is the share of the year's approved budget that was paid out
// (CDAnalyticsService._budget_utilization).
func (s *Service) BudgetUse(ctx context.Context, country, fy string) (*int, error) {
	return s.cdBudgetUse(ctx, country, fy)
}
