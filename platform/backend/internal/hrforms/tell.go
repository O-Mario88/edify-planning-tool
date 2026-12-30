package hrforms

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/realtime"
)

// tell sends a notice in the save's own transaction, and answers the word to
// give each one's open pages once it commits.
func (f Forms) tell(ctx context.Context, tx pgx.Tx, now time.Time, by, id string, o activities.Origin, n activities.Notice, route, label string, people []string) (func(), error) {
	to := make([]activities.NoticeTo, 0, len(people))
	for _, u := range people {
		to = append(to, activities.NoticeTo{UserID: u, Route: route, Label: label})
	}
	if len(to) == 0 {
		return func() {}, nil
	}
	told, err := activities.NotifyInTxFrom(ctx, tx, f.Push, f.Logger, now, id, o, n, to)
	if err != nil {
		return nil, err
	}
	return func() {
		if f.Live == nil {
			return
		}
		for _, u := range told {
			f.Live.Publish(realtime.Event{Type: "notification." + n.Event, EntityType: n.ContextType, EntityID: id, TargetUserID: u, ActorUserID: by})
		}
	}, nil
}

// holders are the people whose account holds role, but for one; a country
// narrows them to its own staff.
func holders(ctx context.Context, tx pgx.Tx, role, except, country string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT u.id FROM "user" u WHERE u.roles @> ARRAY[$1::varchar] AND u.is_active AND u.deleted_at IS NULL AND u.id <> $2
  AND ($3 = '' OR EXISTS (SELECT 1 FROM staff_profile sp WHERE sp.user_id = u.id AND sp.deleted_at IS NULL AND sp.country = $3)) ORDER BY u.created_at, u.id`, role, except, country)
	if err != nil {
		return nil, fmt.Errorf("hrforms: reading who is told: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// VacancyForRegion holds for a vacancy `v` that the Regional Vice President
// decides: a Country Director's own post, or one in a country that has no
// Country Director now. Every other one is its Country Director's.
const VacancyForRegion = `(lower(replace(v.role, ' ', '')) IN ('countrydirector', 'cd') OR NOT EXISTS (SELECT 1 FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id
  WHERE u.roles @> ARRAY['CountryDirector'::varchar] AND u.is_active AND u.deleted_at IS NULL AND sp.deleted_at IS NULL AND sp.country = v.country))`

// deciders are who is asked to decide a vacancy.
func deciders(ctx context.Context, tx pgx.Tx, vacancy, country, requester string) ([]string, error) {
	var region bool
	if err := tx.QueryRow(ctx, `SELECT `+VacancyForRegion+` FROM hr_vacancy v WHERE v.id = $1`, vacancy).Scan(&region); err != nil {
		return nil, fmt.Errorf("hrforms: reading who decides the vacancy: %w", err)
	}
	if region {
		return holders(ctx, tx, "RegionalVicePresident", requester, "")
	}
	return holders(ctx, tx, "CountryDirector", requester, country)
}

// PlanWaits is what Human Resources is told of a recommended plan.
func PlanWaits(by, name string) (title, body string) {
	if by = strings.TrimSpace(by); by == "" {
		by = "A manager"
	}
	return "An improvement plan waits for your decision", by + " recommended a formal improvement plan for " + name + ". Nothing starts, and the employee is not told, until you authorise it."
}
