package hrregister

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// Standing is how the staff stand against one employment-law requirement.
// Missing counts those with nothing on file as well as records marked missing.
type Standing struct {
	Requirement, Country                         string
	Compliant, DueSoon, Expired, Missing, Listed int
}

// ComplianceStanding is the requirements p may see, in the order of their
// country and name, with the evidence of the given staff against each.
func ComplianceStanding(ctx context.Context, db schooldirectory.Querier, p auth.Principal, staff []string) ([]Standing, error) {
	r, err := peopleReach(ctx, db, p)
	if err != nil {
		return nil, err
	}
	gaps, err := complianceGaps(ctx, input{db: db, reach: r})
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]bool, len(staff))
	for _, id := range staff {
		wanted[id] = true
	}
	none := map[string]int{}
	for _, g := range gaps {
		if wanted[g.staff] {
			none[g.requirementID]++
		}
	}
	where, args := r.requirementsIn([]any{staff})
	rows, err := db.Query(ctx, `SELECT r.id, r.name, r.country, count(c.id) FILTER (WHERE c.status = 'Compliant'), count(c.id) FILTER (WHERE c.status = 'Due Soon'),
  count(c.id) FILTER (WHERE c.status = 'Expired'), count(c.id) FILTER (WHERE c.status = 'Missing'), count(c.id)
 FROM hr_compliance_requirement r LEFT JOIN hr_employee_compliance_record c ON c.requirement_id = r.id AND c.staff_id = ANY($1)
 WHERE `+where+` GROUP BY r.id, r.name, r.country ORDER BY r.country, r.name, r.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("hrregister: reading the compliance standing: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Standing, error) {
		var id string
		var s Standing
		if err := row.Scan(&id, &s.Requirement, &s.Country, &s.Compliant, &s.DueSoon, &s.Expired, &s.Missing, &s.Listed); err != nil {
			return s, err
		}
		s.Missing, s.Listed = s.Missing+none[id], s.Listed+none[id]
		return s, nil
	})
	if err != nil {
		return nil, fmt.Errorf("hrregister: reading the compliance standing: %w", err)
	}
	return out, nil
}
