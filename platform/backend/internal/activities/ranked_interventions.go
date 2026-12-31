package activities

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// RankedIntervention is one row of prioritized_interventions: the
// intervention and its latest score (rounded to one place).
type RankedIntervention struct {
	Intervention string
	Score        float64
}

// RankedInterventions is recommendation_engine.prioritized_interventions(
// school, n=limit): the school's interventions most urgent first, from its
// confirmed SSAs and its cluster's peers; none without a confirmed SSA or
// for a school that is gone.
func RankedInterventions(ctx context.Context, q Querier, schoolID string, limit int) ([]RankedIntervention, error) {
	var cluster string
	err := q.QueryRow(ctx, `SELECT COALESCE(cluster_id, '') FROM school WHERE id = $1`, schoolID).Scan(&cluster)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("activities: the school's cluster: %w", err)
	}
	reader := pgNeed{q: q}
	history, err := reader.confirmedHistory(ctx, schoolID)
	if err != nil || len(history) == 0 {
		return nil, err
	}
	var peers []map[string]float64
	if cluster != "" {
		if peers, err = reader.peerScores(ctx, cluster, schoolID); err != nil {
			return nil, err
		}
	}
	ranked := rankInterventions(history, peerStats(peers))
	if limit >= 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]RankedIntervention, len(ranked))
	for i, r := range ranked {
		out[i] = RankedIntervention{Intervention: r.Intervention, Score: r.Score}
	}
	return out, nil
}

// rankedAtOnce is how many schools are ranked from one reading.
const rankedAtOnce = 500

// RankedInterventionsFor is RankedInterventions for many schools, in the
// order given: each one's most urgent interventions, handed to use. A school
// with none is given none. The records are read for hundreds of schools at a
// time, and a cluster's once for all its schools.
func RankedInterventionsFor(ctx context.Context, q Querier, schoolIDs []string, limit int, use func(schoolID string, ranked []RankedIntervention)) error {
	peers := map[string][]peerSchool{}
	for chunk := range slices.Chunk(schoolIDs, rankedAtOnce) {
		if err := rankChunk(ctx, q, chunk, limit, peers, use); err != nil {
			return err
		}
	}
	return nil
}

// peerSchool is one operating school's latest confirmed scores.
type peerSchool struct {
	id     string
	scores map[string]float64
}

func rankChunk(ctx context.Context, q Querier, schools []string, limit int, peers map[string][]peerSchool, use func(string, []RankedIntervention)) error {
	rows, err := q.Query(ctx, `SELECT id, COALESCE(cluster_id, '') FROM school WHERE id = ANY($1)`, schools)
	if err != nil {
		return fmt.Errorf("activities: the schools' clusters: %w", err)
	}
	clusters := map[string]string{}
	var id, cluster string
	if _, err := pgx.ForEachRow(rows, []any{&id, &cluster}, func() error { clusters[id] = cluster; return nil }); err != nil {
		return fmt.Errorf("activities: the schools' clusters: %w", err)
	}
	unread := []string{}
	for _, cluster := range clusters {
		if _, read := peers[cluster]; !read && cluster != "" {
			peers[cluster] = nil
			unread = append(unread, cluster)
		}
	}
	if err := readPeers(ctx, q, unread, peers); err != nil {
		return err
	}
	histories, err := confirmedHistories(ctx, q, schools)
	if err != nil {
		return err
	}
	for _, school := range schools {
		cluster, known := clusters[school]
		if !known || len(histories[school]) == 0 {
			use(school, nil)
			continue
		}
		others := []map[string]float64{}
		for _, p := range peers[cluster] {
			if p.id != school {
				others = append(others, p.scores)
			}
		}
		ranked := rankInterventions(histories[school], peerStats(others))
		if limit >= 0 && len(ranked) > limit {
			ranked = ranked[:limit]
		}
		out := make([]RankedIntervention, len(ranked))
		for i, r := range ranked {
			out[i] = RankedIntervention{Intervention: r.Intervention, Score: r.Score}
		}
		use(school, out)
	}
	return nil
}

// confirmedHistories is confirmedHistory for many schools.
func confirmedHistories(ctx context.Context, q Querier, schools []string) (map[string][]ssaRecord, error) {
	rows, err := q.Query(ctx, `
SELECT r.school_id, r.id, COALESCE(r.fy, ''), r.date_of_ssa, r.created_at, r.average_score, c.intervention, c.score
FROM ssa_record r LEFT JOIN ssa_score c ON c.ssa_record_id = r.id
WHERE r.school_id = ANY($1) AND r.verification_status = 'confirmed' AND r.deleted_at IS NULL
ORDER BY r.school_id, r.date_of_ssa, r.created_at, r.id, c.intervention, c.id`, schools)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the schools' SSAs: %w", err)
	}
	defer rows.Close()
	out := map[string][]ssaRecord{}
	for rows.Next() {
		var school string
		var s ssaRecord
		var intervention *string
		var score *float64
		if err := rows.Scan(&school, &s.ID, &s.FY, &s.Date, &s.CreatedAt, &s.AverageScore, &intervention, &score); err != nil {
			return nil, fmt.Errorf("activities: reading the schools' SSAs: %w", err)
		}
		of := out[school]
		if len(of) == 0 || of[len(of)-1].ID != s.ID {
			of = append(of, s)
		}
		if intervention != nil {
			last := &of[len(of)-1]
			last.Scores = append(last.Scores, ssaScore{Intervention: *intervention, Score: score})
		}
		out[school] = of
	}
	return out, rows.Err()
}

// readPeers is peerScores for many clusters, no school left out.
func readPeers(ctx context.Context, q Querier, clusters []string, into map[string][]peerSchool) error {
	if len(clusters) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `
SELECT l.cluster_id, l.school_id, c.intervention, c.score FROM (
  SELECT DISTINCT ON (r.school_id) s.cluster_id, r.school_id, r.id FROM ssa_record r JOIN school s ON s.id = r.school_id
  WHERE s.cluster_id = ANY($1) AND s.deleted_at IS NULL AND s.operational_status = ANY($2)
    AND r.verification_status = 'confirmed' AND r.deleted_at IS NULL
  ORDER BY r.school_id, r.date_of_ssa DESC, r.created_at DESC
) l JOIN ssa_score c ON c.ssa_record_id = l.id WHERE c.score IS NOT NULL
ORDER BY l.school_id`, clusters, rules.OperatingStatuses)
	if err != nil {
		return fmt.Errorf("activities: reading the clusters' SSAs: %w", err)
	}
	var cluster, school, code string
	var score float64
	if _, err := pgx.ForEachRow(rows, []any{&cluster, &school, &code, &score}, func() error {
		of := into[cluster]
		if len(of) == 0 || of[len(of)-1].id != school {
			of = append(of, peerSchool{id: school, scores: map[string]float64{}})
		}
		if rules.labels[code] != "" {
			of[len(of)-1].scores[code] = score
		}
		into[cluster] = of
		return nil
	}); err != nil {
		return fmt.Errorf("activities: reading the clusters' SSAs: %w", err)
	}
	return nil
}
