package ccelead

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// PartnerObservation is a Regional Lead's observation of a training a
// Partner delivered, as the partner engagement log names it.
type PartnerObservation struct{ ID, Label string }

// PartnerObservations is linkable_observations: the observations p may read
// of trainings partner delivered (every Partner's when it is empty), newest
// first, at most limit of them; id keeps one observation only.
func PartnerObservations(ctx context.Context, db schooldirectory.Querier, p auth.Principal, partner, id string, limit int) ([]PartnerObservation, error) {
	where, args, err := observations(ctx, db, p)
	if err != nil {
		return nil, err
	}
	n := len(args)
	rows, err := db.Query(ctx, fmt.Sprintf(`
SELECT e.id, e.recommendation, a.activity_name_snapshot, a.activity_type, a.planned_date, sc.name, cl.name
FROM cce_regional_engagement e JOIN activity a ON a.id = e.activity_id
LEFT JOIN school sc ON sc.id = a.school_id LEFT JOIN cluster cl ON cl.id = a.cluster_id
WHERE e.kind = 'training_observation' AND %s AND a.delivery_type = 'partner' AND a.assigned_partner_id IS NOT NULL
  AND ($%d = '' OR a.assigned_partner_id = $%d) AND ($%d = '' OR e.id = $%d)
ORDER BY e.held_on DESC, e.created_at DESC LIMIT $%d`, where, n+1, n+1, n+2, n+2, n+3), append(args, partner, id, limit)...)
	if err != nil {
		return nil, fmt.Errorf("ccelead: reading the observations of partner trainings: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PartnerObservation, error) {
		var o observation
		if err := row.Scan(&o.id, &o.recommendation, &o.name, &o.kind, &o.planned, &o.school, &o.cluster); err != nil {
			return PartnerObservation{}, fmt.Errorf("ccelead: reading an observation: %w", err)
		}
		label := trainingLabel(o)
		if r := rules.Recommendations[o.recommendation]; r != "" {
			label += " · " + r
		}
		return PartnerObservation{ID: o.id, Label: label}, nil
	})
}
