package dashboard

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/todos"
)

func init() { todos.ReadSignalsWith(teamSignals) }

// weakBelow is the SSA average below which a cluster needs support.
const weakBelow = 5

// teamSignals is PLAnalyticsService.pl_todos' reading: the officers' schools
// with no verified SSA this year, the weak clusters and the officers behind,
// from the figures the lead's dashboard shows.
func teamSignals(ctx context.Context, db schooldirectory.Querier, p auth.Principal, now time.Time) (todos.Signals, error) {
	var out todos.Signals
	s := &Service{db: db, now: func() time.Time { return now }}
	c, err := s.leadContext(ctx, p, operationalFY(now), now)
	if err != nil {
		return out, err
	}
	people, err := s.officerFigures(ctx, c)
	if err != nil {
		return out, err
	}
	schools := []string{}
	for _, o := range people {
		schools = append(schools, o.schools...)
		if o.risk == "High" || o.risk == "Critical" {
			out.Behind = append(out.Behind, todos.OfficerBehind{StaffID: o.staffID, Name: o.name, Risk: o.risk})
		}
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM school WHERE id = ANY($1) AND deleted_at IS NULL AND current_fy_ssa_status IS DISTINCT FROM 'done'`,
		schools).Scan(&out.WithoutSSA); err != nil {
		return out, fmt.Errorf("dashboard: the officers' schools without SSA: %w", err)
	}
	latest, err := s.latestSSAYear(ctx, c)
	if err != nil || latest == "" {
		return out, err
	}
	rows, err := db.Query(ctx, `SELECT s.cluster_id, COALESCE(cl.name, 'Cluster'), avg(r.average_score)::float8 FROM ssa_record r
JOIN school s ON s.id = r.school_id AND s.deleted_at IS NULL LEFT JOIN cluster cl ON cl.id = s.cluster_id
WHERE r.deleted_at IS NULL AND r.school_id = ANY($1) AND r.verification_status = 'confirmed' AND r.fy = $2
  AND r.average_score IS NOT NULL AND COALESCE(s.cluster_id, '') <> '' GROUP BY 1, 2 ORDER BY 1`, c.schoolRef, latest)
	if err != nil {
		return out, fmt.Errorf("dashboard: the clusters' SSA: %w", err)
	}
	clusters, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (todos.WeakCluster, error) {
		var w todos.WeakCluster
		err := row.Scan(&w.ID, &w.Name, &w.Average)
		w.Average = roundTo(roundTo(w.Average, 6), 1)
		return w, err
	})
	if err != nil {
		return out, fmt.Errorf("dashboard: the clusters' SSA: %w", err)
	}
	for _, w := range clusters {
		if w.Average < weakBelow {
			out.Weak = append(out.Weak, w)
		}
	}
	return out, nil
}
