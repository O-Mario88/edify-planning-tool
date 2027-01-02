package regional

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// The areas the Regional Program Lead is judged on. Their weights are what
// the HR Director and the Regional Vice President both approved for the year
// (program_lead.weighting); until then each priority counts as the Regional
// Vice President weighed it.

// Area is one of them.
type Area struct{ Key, Label string }

// Areas are in the order they are shown.
var Areas = []Area{{"strategy", "Regional strategic implementation"}, {"countries", "Country program support"}, {"planning", "Planning and execution improvement"}, {"quality", "Program quality assurance"}, {"ssa", "Core school and SSA improvement"},
	{"capacity", "Staff capacity building"}, {"follow_up", "Corrective action resolution"}, {"learning", "Cross-country learning"}, {"reporting", "Reporting and data quality"}}

// areaOf is the area a measure counts in; any other counts in the first.
var areaOf = map[string]string{"reviews_held": "countries", "visit_coverage": "planning", "training_coverage": "planning", "schools_visited": "planning", "schools_trained": "planning", "activities_verified": "planning",
	"observations_made": "quality", "ssa_coverage": "ssa", "schools_assessed": "ssa", "champion_schools": "ssa", "ssa_improved": "ssa", "coaching_sessions": "capacity", "learning_completed": "capacity", "conversations_held": "capacity",
	"teachers_trained": "capacity", "leaders_trained": "capacity", "follow_ups_closed": "follow_up", "practices_used": "learning", "reports_on_time": "reporting"}

// AreaOf is the area a priority counts in.
func AreaOf(goalMeasure string) string {
	if a := areaOf[goalMeasure]; a != "" {
		return a
	}
	return Areas[0].Key
}

// programMeasures are what the Regional Program Lead's own records count.
var programMeasures = []measure{
	{"reviews_held", "Country reviews completed", "reviews", false, programRecords(`SELECT count(*)::float8 FROM program_lead.review WHERE status IN ('completed', 'closed') AND country_id::text = ANY($1) AND held_on BETWEEN $2 AND $3`)},
	{"observations_made", "Quality observations made", "observations", false, programRecords(`SELECT count(*)::float8 FROM program_lead.observation WHERE country_id::text = ANY($1) AND observed_on BETWEEN $2 AND $3`)},
	{"ssa_improved", "Schools whose SSA improved, of those compared", "%", true, improved},
	{"coaching_sessions", "Coaching sessions held", "sessions", false, programRecords(`SELECT count(*)::float8 FROM program_lead.coaching_session x WHERE x.held_on BETWEEN $2 AND $3 AND EXISTS (SELECT 1 FROM program_lead.coaching_person p WHERE p.coaching_id = x.coaching_id AND p.country_id::text = ANY($1))`)},
	{"follow_ups_closed", "Follow-ups closed, of those due", "%", true, programRecords(`SELECT 100.0::float8 * count(*) FILTER (WHERE x.status = 'verified') / NULLIF(count(*), 0) FROM program_lead.follow_up f JOIN hr_extra_assignment x ON x.id = f.task_id
 WHERE f.root_id IS NULL AND x.status <> 'cancelled' AND f.country_id::text = ANY($1) AND x.due_date BETWEEN $2 AND $3 AND (x.due_date < current_date OR x.status = 'verified')`)},
	{"practices_used", "Good practices taken up by a country", "times", false, programRecords(`SELECT count(*)::float8 FROM program_lead.practice_use WHERE status IN ('accepted', 'adopted') AND country_id::text = ANY($1) AND answered_at::date BETWEEN $2 AND $3`)},
	{"reports_on_time", "Reports sent within 7 days of their period", "%", true, programRecords(`SELECT 100.0::float8 * count(*) FILTER (WHERE sent <= period_end + 7) / NULLIF(count(*), 0) FROM (SELECT w.period_end, min(w.submitted_at)::date AS sent FROM program_lead.report w
  WHERE w.region_id IN (SELECT region_id FROM org_structure.region_country WHERE country_id::text = ANY($1) AND ends_on IS NULL) AND w.kind <> 'visit' AND w.period_end BETWEEN $2 AND $3 GROUP BY w.region_id, w.kind, w.country_id, w.period_start, w.period_end) r WHERE sent IS NOT NULL OR period_end + 7 < current_date`)},
}

func init() {
	// Reported progress stays the last choice.
	last := len(measures) - 1
	measures = append(append(measures[:last:last], programMeasures...), measures[last])
}

// programRecords reads one figure over some countries' year.
func programRecords(sql string) func(facts) (*float64, error) {
	return func(f facts) (*float64, error) {
		from, to := yearDays(f.fy)
		var v *float64
		if err := f.s.db.QueryRow(f.ctx, sql, orgstructure.IDs(f.countries), from, to).Scan(&v); err != nil {
			return nil, fmt.Errorf("regional: reading the program lead's records: %w", err)
		}
		return v, nil
	}
}

// improved is the share of schools whose confirmed SSA rose, of those whose
// two years scored the same interventions: the regional program pages' own
// comparison.
func improved(f facts) (*float64, error) {
	n, err := strconv.Atoi(f.fy)
	if err != nil {
		return nil, fmt.Errorf("regional: the fiscal year %q: %w", f.fy, err)
	}
	var v *float64
	if err := f.s.db.QueryRow(f.ctx, `WITH `+placed+`, scored AS (SELECT DISTINCT ON (r.school_id, r.fy) r.id, r.school_id, r.fy, r.average_score FROM ssa_record r JOIN placed p ON p.id = r.school_id AND NOT p.closed
   WHERE r.fy = ANY(ARRAY[$2::text, $3::text]) AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.fy, r.date_of_ssa DESC, r.id),
 parts AS (SELECT r.*, (SELECT array_agg(x.intervention::text ORDER BY x.intervention) FROM ssa_score x WHERE x.ssa_record_id = r.id AND x.score IS NOT NULL) AS asked FROM scored r)
SELECT 100.0::float8 * count(*) FILTER (WHERE n.average_score > b.average_score) / NULLIF(count(*), 0) FROM parts n JOIN parts b ON b.school_id = n.school_id AND b.fy = $3 AND b.asked = n.asked WHERE n.fy = $2`, orgstructure.IDs(f.countries), f.fy, strconv.Itoa(n-1)).Scan(&v); err != nil {
		return nil, fmt.Errorf("regional: reading how the SSA moved: %w", err)
	}
	return v, nil
}

// Weights are a region's approved area weights for a year; none when they
// are not approved.
func Weights(ctx context.Context, q orgstructure.Querier, regionID, fy string) (map[string]float64, error) {
	var out map[string]float64
	err := q.QueryRow(ctx, `SELECT weights FROM program_lead.weighting WHERE region_id = $1::uuid AND fy = $2 AND status = 'approved'`, regionID, fy).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("regional: reading the area weights: %w", err)
	}
	return out, nil
}

// byArea gives each measured priority its part of its area's weight: an
// area weighs what was approved, however many priorities it holds, and one
// with nothing to measure weighs nothing.
func byArea(goals []Held, weights map[string]float64) {
	in := map[string]float64{}
	for _, h := range goals {
		if h.Pct != nil {
			in[AreaOf(h.Goal.Measure)] += h.Weight
		}
	}
	for i, h := range goals {
		if sum := in[AreaOf(h.Goal.Measure)]; h.Pct != nil && sum > 0 {
			goals[i].Weight = weights[AreaOf(h.Goal.Measure)] * h.Weight / sum
		}
	}
}

// areasLink opens the page of the areas and what the records show in each.
func areasLink(fy string) *screensv1.PageLink {
	return &screensv1.PageLink{Text: "Performance areas", Href: Root + "/program/performance?fy=" + fy}
}

// AreaResult is how one area stands: the priorities in it, and their
// weighted achievement; nil when nothing in it can be measured.
type AreaResult struct {
	Area
	Goals []Held
	Pct   *float64
}

// AreaResults are a Regional Program Lead's areas, and the whole result as
// every other page shows it.
func (s *Service) AreaResults(ctx context.Context, st *orgstructure.Structure, a orgstructure.Appointment, fy string) ([]AreaResult, Result, error) {
	goals, err := readGoals(ctx, s.db, a.RegionID, fy)
	if err != nil {
		return nil, Result{}, err
	}
	shares, err := readShares(ctx, s.db, a.RegionID, fy)
	if err != nil {
		return nil, Result{}, err
	}
	r, err := s.result(ctx, st, a, goals, shares, fy, s.today())
	if err != nil {
		return nil, r, err
	}
	out := []AreaResult{}
	for _, area := range Areas {
		x, sum, weights := AreaResult{Area: area}, 0.0, 0.0
		for _, h := range r.Goals {
			if AreaOf(h.Goal.Measure) != area.Key {
				continue
			}
			x.Goals = append(x.Goals, h)
			if h.Pct != nil {
				sum += math.Min(*h.Pct, 100) * h.Weight
				weights += h.Weight
			}
		}
		if weights > 0 {
			x.Pct = ptr(sum / weights)
		}
		out = append(out, x)
	}
	return out, r, nil
}
