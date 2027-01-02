package orgstructure

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// WithVicePresident is the status of a fund request that waits for the
// Regional Vice President.
const WithVicePresident = "submitted_to_rvp"

// SpendsForRegion is whether a role's fund requests and accounts go to the
// Regional Vice President instead of a Country Director: the regional
// positions that plan their own work (the owner's decision, 2026-12-28).
func SpendsForRegion(role string) bool {
	return role == "RegionalProgramLead" || role == "OnlineTrainingCoordinator"
}

// SpendingApprover is who decides on a regional position's spending at a
// moment: the Regional Vice President of the region the person works in, or
// whoever stands in for them. "" when the region has none.
func SpendingApprover(ctx context.Context, q Querier, owner string, now time.Time) (string, error) {
	y, m, d := now.In(homecountry.Zone()).Date()
	s, err := Load(ctx, q, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(s.Appointments, func(a Appointment) bool {
		return a.UserID == owner && a.Working && SpendsForRegion(a.Position.Role)
	})
	if at < 0 {
		return "", nil
	}
	leader, ok := s.VicePresident(s.Appointments[at].RegionID)
	if !ok || leader.UserID == owner {
		return "", nil
	}
	return leader.UserID, nil
}

// Spending is one decision on a regional position's money that waits for the
// Regional Vice President: a week's request, or the accounts of an advance.
type Spending struct {
	Accounts       bool
	ID, Name, What string
	Amount         int64
	// Day is the first of the week, or when the accounts were sent.
	Day time.Time
}

// Path is where the decision is taken.
func (x Spending) Path() string {
	if x.Accounts {
		return "/regional/budget/accounts/" + x.ID
	}
	return "/regional/budget/requests/" + x.ID
}

// SpendingWaiting is what waits for a person who leads a region, the oldest
// first.
func SpendingWaiting(ctx context.Context, q Querier, a *Access) ([]Spending, error) {
	owners := []string{}
	for _, x := range a.Structure.Appointments {
		if x.Working && x.UserID != a.Person.UserID && SpendsForRegion(x.Position.Role) && a.Leads(x.RegionID) {
			owners = append(owners, x.UserID)
		}
	}
	if len(owners) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `SELECT false, w.id, COALESCE(u.name, ''), COALESCE((SELECT string_agg(DISTINCT COALESCE(NULLIF(a.activity_name_snapshot, ''), a.activity_type), ', ') FROM weekly_fund_request_line l
  JOIN activity_schedule_cost_line k ON k.id = l.activity_budget_line_id JOIN activity a ON a.id = k.activity_id WHERE l.weekly_fund_request_id = w.id), ''), w.total_amount::bigint, w.week_start_date::timestamptz
 FROM weekly_fund_request w JOIN "user" u ON u.id = w.responsible_user WHERE w.status = $2 AND w.responsible_user = ANY($1)
UNION ALL SELECT true, r.id, COALESCE(u.name, ''), COALESCE(NULLIF(a.activity_name_snapshot, ''), a.activity_type) || COALESCE(', ' || NULLIF(k.label, ''), ''), COALESCE(r.accounted_amount, 0)::bigint, COALESCE(r.accountability_submitted_at, r.updated_at)
 FROM advance_request r JOIN "user" u ON u.id = r.responsible_user_id JOIN activity a ON a.id = r.activity_id LEFT JOIN activity_schedule_cost_line k ON k.id = r.budget_line_id
 WHERE r.status IN ('accountability_pl_pending', 'reimbursement_pl_pending') AND r.responsible_user_id = ANY($1) ORDER BY 6, 2 LIMIT 50`, owners, WithVicePresident)
	if err != nil {
		return nil, fmt.Errorf("orgstructure: reading the regional spending: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Spending])
	if err != nil {
		return nil, fmt.Errorf("orgstructure: reading the regional spending: %w", err)
	}
	return out, nil
}
