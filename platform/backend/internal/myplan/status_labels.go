package myplan

import (
	"context"
	"fmt"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// StatusLabels are these activities' statuses as My Plan shows them, archived
// ones included; an id no activity holds is left out.
func StatusLabels(ctx context.Context, q schooldirectory.Querier, ids []string, today time.Time) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT id, status, planned_date::timestamp, reschedule_count, salesforce_activity_id FROM activity WHERE id = ANY ($1)`, ids)
	if err != nil {
		return nil, fmt.Errorf("myplan: reading statuses: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	for rows.Next() {
		var id string
		var a activity
		if err := rows.Scan(&id, &a.status, &a.plannedDate, &a.rescheduleCount, &a.salesforce); err != nil {
			return nil, fmt.Errorf("myplan: reading statuses: %w", err)
		}
		out[id] = statusLabel(&a, day)
	}
	return out, rows.Err()
}
