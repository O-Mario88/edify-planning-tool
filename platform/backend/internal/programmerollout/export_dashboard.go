package programmerollout

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// SpiritualScore is one of the two spiritual interventions on the Programme
// Lead's dashboard (pl_dashboard_service.spiritual_transformation).
type SpiritualScore struct {
	Label, Code  string
	Score, Delta *float64
}

// ClusterScores is one cluster of the dashboard's SSA Intelligence
// (ssa_cluster_matrix): its average per intervention, then overall.
type ClusterScores struct {
	District, Name string
	Scores         []*float64
	Overall        *float64
}

// LeadDashboard is what the Programmes view reads of a lead's own rollout:
// the schools trained, the spiritual pair on the latest confirmed cycle
// against the one before, and the clusters' scores.
type LeadDashboard struct {
	SchoolsTrained int
	Spiritual      []SpiritualScore
	Latest, Prev   string
	Codes          []string
	Clusters       []ClusterScores
}

// ForDashboard reads them for one lead's team and portfolio.
func (s *Service) ForDashboard(ctx context.Context, staffID, userID, fy string, now time.Time) (LeadDashboard, error) {
	out := LeadDashboard{}
	for _, col := range rules.SSA.MatrixInterventions {
		out.Codes = append(out.Codes, col[2])
	}
	sc, err := readScope(ctx, s.db, staffID, userID, now)
	if err != nil {
		return out, err
	}
	trained, err := sc.trainedSchools(ctx, s.db, fy)
	if err != nil {
		return out, err
	}
	out.SchoolsTrained = len(trained)

	portfolio := sc.schoolIDs()
	if out.Latest, out.Prev, err = s.cycleFYs(ctx, portfolio, fy); err != nil {
		return out, err
	}
	scores, err := s.teamScores(ctx, portfolio, out.Latest, out.Prev)
	if err != nil {
		return out, err
	}
	for _, x := range scores {
		out.Spiritual = append(out.Spiritual, SpiritualScore{Label: rules.InterventionLabels[x.code], Code: abbr(x.code), Score: x.score, Delta: x.delta})
	}

	rows, err := s.matrix(ctx, sc, fy)
	if err != nil {
		return out, err
	}
	districts, err := s.clusterDistricts(ctx, sc.clusterIDs())
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		district := districts[r.id]
		if district == "" {
			district = "Unassigned district"
		}
		out.Clusters = append(out.Clusters, ClusterScores{District: district, Name: r.name, Scores: r.cells, Overall: r.overall})
	}
	sort.SliceStable(out.Clusters, func(i, j int) bool { return out.Clusters[i].District < out.Clusters[j].District })
	return out, nil
}

// clusterDistricts is each live cluster's district name.
func (s *Service) clusterDistricts(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := s.db.Query(ctx, `SELECT c.id, COALESCE(d.name, '') FROM cluster c LEFT JOIN district d ON d.id = c.district_id
WHERE c.id = ANY($1) AND c.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, fmt.Errorf("programmerollout: reading the clusters' districts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("programmerollout: reading a cluster's district: %w", err)
		}
		out[id] = name
	}
	return out, rows.Err()
}

// TrainedSchools is which of these schools were trained in the year, at the
// school or at a cluster session (trained_school_ids).
func (s *Service) TrainedSchools(ctx context.Context, ids []string, fy string) (map[string]bool, error) {
	sc := &scope{schools: map[string]school{}}
	for _, id := range ids {
		sc.schools[id] = school{}
	}
	return sc.trainedSchools(ctx, s.db, fy)
}
