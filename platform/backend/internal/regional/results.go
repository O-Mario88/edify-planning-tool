package regional

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// What the EdTech work came to (docs/migration/198-edtech-equipment-and-results.md).

// Support is a school with confirmed EdTech support in a year. Learners is
// its enrollment as it was kept when the first of it was confirmed: the
// school is counted once in the year, however much support it had.
type Support struct {
	ID, Code, Name, Country, Type string
	On                            time.Time
	// Trained is whether the support includes a verified Foundations or
	// Integration training.
	Trained  bool
	Learners int
	// Kept is whether the enrollment has been kept for the year already.
	Kept bool
}

// Supported are those schools in some countries. A readiness assessment is
// not support: it says what a school needs.
func Supported(ctx context.Context, q orgstructure.Querier, countries []string, fy string) ([]Support, error) {
	first, last := yearDays(fy)
	rows, err := q.Query(ctx, `WITH `+placed+`, `+taught+`, helped AS (
 SELECT school AS id, COALESCE(day, $5::date) AS day, course IN ('EDTECH_FOUNDATIONS', 'EDTECH_INTEGRATION') AS trained FROM taught WHERE fy = $2 AND verified AND course <> 'LEARNER_CENTERED_APPROACHES'
 UNION ALL SELECT school_id, deployed_on, false FROM impact_edtech_deployment WHERE deleted_at IS NULL AND verification_status = 'confirmed' AND deployed_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT school_id, checked_on, false FROM impact_edtech_check WHERE deleted_at IS NULL AND verification_status = 'confirmed' AND checked_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT school_id, observed_on, false FROM edtech.observation WHERE status = 'confirmed' AND observed_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT school_id, seen_on, false FROM edtech.project_look WHERE status = 'confirmed' AND seen_on BETWEEN $5::date AND $6::date
 UNION ALL SELECT school_id, (month + interval '1 month' - interval '1 day')::date, false FROM edtech.online_use WHERE status = 'confirmed' AND used AND fy = $2
 UNION ALL SELECT w.school_id, COALESCE(a.actual_delivery_date, a.planned_date), w.work = 'training' AND w.program IN ('eft', 'eit') FROM edtech.answer w JOIN activity a ON a.id = w.activity_id AND a.deleted_at IS NULL WHERE w.status = 'confirmed' AND COALESCE(a.actual_delivery_date, a.planned_date) BETWEEN $5::date AND $6::date)
SELECT s.id, s.school_id, s.name, p.country, COALESCE(p.school_type, ''), h.day, h.trained, COALESCE(k.enrollment, y.enrollment, p.enrollment)::int, k.school_id IS NOT NULL
 FROM (SELECT id, min(day) AS day, bool_or(trained) AS trained FROM helped GROUP BY 1) h JOIN placed p ON p.id = h.id JOIN school s ON s.id = h.id LEFT JOIN edtech.reach k ON k.school_id = h.id AND k.fy = $2
 LEFT JOIN LATERAL (SELECT x.enrollment FROM school_enrollment_history x WHERE x.school_id = h.id AND x.fy = $2 AND $6::date < current_date ORDER BY x.recorded_at DESC LIMIT 1) y ON true ORDER BY s.name, s.id`,
		countries, fy, rules.Delivered, rules.Verified, first, last)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the schools with EdTech support: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Support])
	if err != nil {
		return nil, fmt.Errorf("regional: reading the schools with EdTech support: %w", err)
	}
	return list, nil
}

// Supported is the same, kept a minute.
func (s *Service) Supported(ctx context.Context, countries []string, fy string) ([]Support, error) {
	return cached(ctx, s, "supported/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Support, error) { return Supported(ctx, s.db, countries, fy) })
}

// Movement is how one open school changed: its Learning Environment score, and
// its enrollment between the first and the last year on file. Nil where there
// is nothing to compare.
//
// Where the school has EdTech support, Began is the first confirmed device or
// verified training, and the score is the last one from before that day held
// against the last one from SupportMonths after it: two assessments on the same
// side of it say nothing about the support. Any other school's is from the
// first to the last, as far apart as that.
type Movement struct {
	ID          string
	Began       *time.Time
	Environment *float64
	Before, Now *int
}

// Movements are every open school's.
func (s *Service) Movements(ctx context.Context, countries []string) (map[string]Movement, error) {
	return cached(ctx, s, "movements/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Movement, error) {
		rows, err := s.db.Query(ctx, `WITH `+placed+`, `+taught+`, began AS (SELECT school_id, min(day) AS day FROM (
   SELECT school_id, deployed_on AS day FROM impact_edtech_deployment WHERE deleted_at IS NULL AND verification_status = 'confirmed' AND asset_type IN `+DevicesSQL+` AND `+inPlaced+`
   UNION ALL SELECT school, day FROM taught WHERE verified AND course <> 'LEARNER_CENTERED_APPROACHES') x GROUP BY 1),
 score AS (SELECT r.school_id, x.score, r.date_of_ssa::date AS day, r.id FROM ssa_record r JOIN ssa_score x ON x.ssa_record_id = r.id AND x.intervention = 'learning_environment' WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.date_of_ssa::date <= $2::date AND r.`+inPlaced+`),
 moved AS (SELECT p.id AS school_id, (SELECT (l.score - f.score)::float8 FROM
    (SELECT c.score, c.day FROM score c WHERE c.school_id = p.id AND (b.day IS NULL OR c.day <= b.day) ORDER BY CASE WHEN b.day IS NULL THEN c.day END, c.day DESC, c.id LIMIT 1) f,
    (SELECT c.score, c.day FROM score c WHERE c.school_id = p.id ORDER BY c.day DESC, c.id DESC LIMIT 1) l WHERE l.day >= COALESCE(b.day, f.day) + interval '`+strconv.Itoa(SupportMonths)+` months') AS change
   FROM placed p LEFT JOIN began b ON b.school_id = p.id),
 years AS (SELECT DISTINCT ON (school_id, fy) school_id, fy, enrollment FROM school_enrollment_history WHERE `+inPlaced+` ORDER BY school_id, fy, recorded_at DESC),
 grew AS (SELECT school_id, (array_agg(enrollment ORDER BY fy))[1] AS before, (array_agg(enrollment ORDER BY fy DESC))[1] AS now FROM years GROUP BY 1 HAVING count(*) > 1)
SELECT p.id, b.day, m.change, g.before, g.now FROM placed p LEFT JOIN began b ON b.school_id = p.id LEFT JOIN moved m ON m.school_id = p.id LEFT JOIN grew g ON g.school_id = p.id WHERE NOT p.closed`, countries, s.today(), rules.Delivered, rules.Verified)
		if err != nil {
			return nil, fmt.Errorf("regional: reading how schools changed: %w", err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Movement])
		if err != nil {
			return nil, fmt.Errorf("regional: reading how schools changed: %w", err)
		}
		out := make(map[string]Movement, len(list))
		for _, m := range list {
			out[m.ID] = m
		}
		return out, nil
	})
}

// EdTechAttendances are teachers' places at a year's verified EdTech
// trainings, by country: one teacher at two trainings is two.
func (s *Service) EdTechAttendances(ctx context.Context, countries []string, fy string) (map[string]int, error) {
	list, err := s.technology(ctx, countries, fy)
	out := map[string]int{}
	for id, t := range list {
		out[id] = t.Attendances
	}
	return out, err
}

// Equipment is one kind of equipment at a school, both ways of tracking it
// in one count (Gear).
type Equipment struct {
	School, Name, Code, Country, Kind string
	// Loaned is what a loan paid for, and Counted whether a partner found
	// any of it.
	Loaned  int
	Counted bool
	// Reported is what was said, confirmed or not. The rest is confirmed.
	// Working is of the Spoken ones, which a check or a count speaks for.
	Reported, Confirmed, Spoken, Working int
	InUse, Damaged                       *int
	Last                                 *time.Time
	// Hours is the weekly use the last confirmed check found, where it is
	// newer than any partner's count: then it speaks for the use.
	Hours *float64
}

// Use is what the last word on the use of some equipment said: a check's
// hours a week, else a partner's count of what was in use.
func Use(hours *float64, counted *int) string {
	switch {
	case hours != nil && *hours == 0, hours == nil && counted != nil && *counted == 0:
		return "Not used"
	case hours != nil && *hours == 1:
		return "1 hour a week"
	case hours != nil:
		return strconv.FormatFloat(*hours, 'f', -1, 64) + " hours a week"
	case counted != nil:
		return count(*counted)
	}
	return "Not reported"
}

// LastUse is the SQL of the most weekly hours the last confirmed checks of
// some deliveries (aliased d) found, none where nothing worked or nobody used
// it, for those checked after a day.
func LastUse(deliveries, after string) string {
	return `(SELECT max(CASE WHEN k.units_functional >= 1 AND COALESCE(k.teachers_using, 0) >= 1 THEN COALESCE(k.weekly_use_hours, 0) ELSE 0 END)::float8 FROM impact_edtech_deployment d
  JOIN LATERAL (SELECT * FROM impact_edtech_check x WHERE x.deployment_id = d.id AND x.deleted_at IS NULL AND x.verification_status = 'confirmed' ORDER BY x.checked_on DESC, x.created_at DESC, x.id LIMIT 1) k ON k.checked_on > ` + after + `
  WHERE d.deleted_at IS NULL AND d.verification_status = 'confirmed' AND ` + deliveries + `)`
}

// Equipment is what the schools of some countries have, or one school's.
func (s *Service) Equipment(ctx context.Context, countries []string, school string) ([]Equipment, error) {
	return cached(ctx, s, "equipment/"+school+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]Equipment, error) {
		const where = `($2::text = '' OR school_id = $2) AND ` + inPlaced
		rows, err := s.db.Query(ctx, `WITH `+placed+`, `+Gear("told", where, "'-infinity'::date", true)+`, `+Gear("gear", where, "'-infinity'::date", false)+`
SELECT s.id, s.name, s.school_id, p.country, t.kind, t.loaned, t.counted IS NOT NULL, t.units, COALESCE(g.units, 0), COALESCE(g.spoken, 0), COALESCE(g.working, 0), g.in_use, g.damaged, GREATEST(g.last, t.last), `+LastUse("d.school_id = t.school_id AND d.asset_type = t.kind", "COALESCE(g.counted, '-infinity'::date)")+`
 FROM told t JOIN placed p ON p.id = t.school_id JOIN school s ON s.id = t.school_id LEFT JOIN gear g ON g.school_id = t.school_id AND g.kind = t.kind ORDER BY s.name, s.id, t.kind IN `+DevicesSQL+` DESC, t.kind`, countries, school)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the equipment: %w", err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Equipment])
		if err != nil {
			return nil, fmt.Errorf("regional: reading the equipment: %w", err)
		}
		return list, nil
	})
}
