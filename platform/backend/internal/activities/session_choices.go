package activities

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// What the cluster session drawers offer: the trainings, the kinds of meeting
// and the interventions the schools need most.

// ClusterTrainings are the trainings a cluster session may deliver today, by
// name (training_activity_options).
func (s *Service) ClusterTrainings(ctx context.Context) ([][2]string, error) {
	rows, err := s.db.Query(ctx, `SELECT i.id, i.display_name FROM activity_catalogue_item i
WHERE `+effective+` AND i.is_training_course AND i.cluster_delivery_allowed AND i.staff_delivery_allowed
  AND i.workflow_kind = $2 ORDER BY i.display_name, i.stable_code`, dateOnly(s.now().In(s.kampala)).Format(time.DateOnly), rules.GroupTraining.ActivityType)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the cluster's trainings: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (x [2]string, err error) { return x, r.Scan(&x[0], &x[1]) })
}

// OpenTrainings are the trainings whose intervention the planner names
// (plannerChooses): those the catalogue maps to any SSA intervention.
func (s *Service) OpenTrainings(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, `SELECT catalogue_item_id FROM (SELECT DISTINCT ON (catalogue_item_id) catalogue_item_id, mapping_mode, COALESCE(intervention, '') AS named
  FROM activity_intervention_mapping WHERE active ORDER BY catalogue_item_id, is_primary DESC, priority, id) m
WHERE m.mapping_mode = 'any_ssa_intervention' AND m.named = '' ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the trainings open to any intervention: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// MeetingKinds are the kinds of cluster meeting that deliver no training.
func MeetingKinds() []string {
	out := []string{}
	for _, k := range rules.ClusterMeeting.MeetingKinds {
		if k != rules.ClusterMeeting.TrainingKind {
			out = append(out, k)
		}
	}
	return out
}

// Interventions are the SSA interventions, in their order.
func Interventions() [][2]string {
	out := [][2]string{}
	for _, i := range rules.Engine.Interventions {
		out = append(out, i)
	}
	return out
}

// ClusterFocus ranks the interventions the schools need most, weakest first.
func (s *Service) ClusterFocus(ctx context.Context, clusterID string, schools []string) ([]string, error) {
	need, err := clusterNeedOf(ctx, s.db, clusterID, schools, s.now())
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range need.Rows {
		out = append(out, r.Intervention)
	}
	return out, nil
}

// InterventionFree says whether a visit's purpose works on no SSA
// intervention (apps/partners/purposes.INTERVENTION_FREE_PURPOSES).
func InterventionFree(purpose string) bool { return in(rules.Purposes.InterventionFree, purpose) }
