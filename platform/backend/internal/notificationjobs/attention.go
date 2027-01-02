package notificationjobs

// What nobody saves and yet somebody must hear of (owner, 2026-12-26): work
// whose day passed without being completed, and a school whose confirmed SSA
// holds a score that needs help now. Both go out with the morning's
// reminders, one notice a person however many there are.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pyhash"
)

// criticalScore is ssadecision's: a score under it is critical.
const criticalScore = 4.0

// Attention sends both, about yesterday in Kampala; it says how many notices
// it made. Work already late on the day it starts is not announced.
func Attention(ctx context.Context, tx pgx.Tx, now time.Time, kampala *time.Location, n Notices) (int, error) {
	local := now.In(kampala)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	late, err := myplan.Late(ctx, tx, today.AddDate(0, 0, -1), today)
	if err != nil {
		return 0, err
	}
	overdue := newGathered()
	for _, w := range late {
		what := w.TypeLabel
		if w.Where != "" {
			what += ", " + w.Where
		}
		overdue.add(w.Owner, w.ID, what)
	}
	sent, err := overdue.tell(ctx, tx, now, today, n, "activity_overdue", func(items []found) (activities.Notice, activities.NoticeTo) {
		notice := activities.Notice{Event: "activity_overdue", Category: "activity", ContextType: "Activity", Priority: "high",
			Title: "Overdue: " + items[0].what, Body: "Its day has passed. Complete it, move it or cancel it."}
		to := activities.NoticeTo{Route: "/my-plan/" + items[0].id, Label: "Open Activity"}
		if len(items) > 1 {
			notice.Title = fmt.Sprintf("%d activities are overdue", len(items))
			notice.Body = "Their days have passed. Complete, move or cancel each one."
			to = activities.NoticeTo{Route: "/my-plan?status=overdue", Label: "Open My Plan"}
		}
		return notice, to
	})
	if err != nil {
		return sent, err
	}
	schools, err := criticalSchools(ctx, tx, time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, kampala))
	if err != nil {
		return sent, err
	}
	more, err := schools.tell(ctx, tx, now, today, n, "critical_school_ssa", func(items []found) (activities.Notice, activities.NoticeTo) {
		notice := activities.Notice{Event: "critical_school_ssa", Category: "ssa", ContextType: "School", Priority: "high",
			Title: "School needs support: " + items[0].what, Body: "Its confirmed SSA has a critical score. Plan its support."}
		to := activities.NoticeTo{Route: "/schools/" + items[0].id, Label: "Open School"}
		if len(items) > 1 {
			notice.Title = fmt.Sprintf("%d schools need support", len(items))
			notice.Body = "Their confirmed SSAs have critical scores. Plan their support."
			to = activities.NoticeTo{Route: "/planning", Label: "Open Planning"}
		}
		return notice, to
	})
	return sent + more, err
}

// criticalSchools are the schools whose SSA was confirmed the day before with
// a critical score, by the account that owns each.
func criticalSchools(ctx context.Context, tx pgx.Tx, midnight time.Time) (*gathered, error) {
	rows, err := tx.Query(ctx, `
SELECT s.id, s.name, COALESCE(NULLIF(sp.user_id, ''), s.account_owner_id)
FROM ssa_record r JOIN school s ON s.id = r.school_id AND s.deleted_at IS NULL
  LEFT JOIN staff_profile sp ON sp.id = s.account_owner_id AND sp.deleted_at IS NULL
WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.verified_at >= $1 AND r.verified_at < $2
  AND COALESCE(s.account_owner_id, '') <> ''
  AND EXISTS (SELECT 1 FROM ssa_score x WHERE x.ssa_record_id = r.id AND x.score < $3)
ORDER BY s.name, s.id`, midnight.AddDate(0, 0, -1), midnight, criticalScore)
	if err != nil {
		return nil, fmt.Errorf("notificationjobs: reading the schools that need support: %w", err)
	}
	defer rows.Close()
	out := newGathered()
	for rows.Next() {
		var id, name, owner string
		if err := rows.Scan(&id, &name, &owner); err != nil {
			return nil, err
		}
		out.add(owner, id, name)
	}
	return out, rows.Err()
}

type found struct{ id, what string }

// gathered is what each person is to be told of, people in the order met.
type gathered struct {
	people []string
	items  map[string][]found
}

func newGathered() *gathered { return &gathered{items: map[string][]found{}} }

func (g *gathered) add(person, id, what string) {
	if person == "" {
		return
	}
	if _, met := g.items[person]; !met {
		g.people = append(g.people, person)
	}
	g.items[person] = append(g.items[person], found{id, what})
}

// tell sends each person one notice a day about what was gathered for them.
func (g *gathered) tell(ctx context.Context, tx pgx.Tx, now, today time.Time, n Notices, event string,
	word func([]found) (activities.Notice, activities.NoticeTo)) (int, error) {
	sent := 0
	for _, person := range g.people {
		key := "att-" + today.Format(time.DateOnly) + "-" + pyhash.Blake2sHex([]byte(event+"|"+person), 6)
		var already bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM notification WHERE recipient_id = $1 AND source_event_type = $2 AND context_id = $3)`,
			person, event, key).Scan(&already); err != nil {
			return sent, fmt.Errorf("notificationjobs: reading who was told: %w", err)
		}
		if already {
			continue
		}
		notice, to := word(g.items[person])
		to.UserID = person
		if _, err := activities.NotifyInTx(ctx, tx, n.Push, n.Logger, now, key, notice, []activities.NoticeTo{to}); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}
