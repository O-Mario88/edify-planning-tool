package regional

import (
	"slices"
	"strings"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolevidence"
)

// One count of a school's equipment from the two ways it is tracked
// (docs/migration/198-edtech-equipment-and-results.md): the records of what
// was delivered, a loan's items among them, and what partners found on their
// visits. Impact Assessment confirms both.

// Device is whether a kind of equipment is a device. A router, a licence or a
// laboratory is listed apart, and never counted as one.
func Device(kind string) bool { return slices.Contains(schoolevidence.DeviceKinds(), kind) }

// DevicesSQL is those kinds as a list for an SQL IN. They are the
// application's own codes, never a person's words.
var DevicesSQL = `('` + strings.Join(schoolevidence.DeviceKinds(), `', '`) + `')`

// Gear is the SQL of a school's equipment by kind, as common table
// expressions that end in one called name. schools is a condition on
// school_id. since is the day after which a check or a count still speaks for
// what works; what was delivered counts whatever its age. With waiting, what
// Impact Assessment has not confirmed yet is counted too.
//
// The same device is never counted twice. A partner counts everything at the
// school, a loan's items among them, so its count takes the place of what was
// delivered until that day, whoever the record says paid; what is delivered
// later is added. A device it did not find stays in units and is damaged or
// missing. When a check is later than the count, the check says how many of
// its own delivery work.
//
//	units     how many the school has, missing ones among them
//	recorded  of them in the delivery records; loaned, those a loan paid for
//	found     what the last partner found, null when none counted
//	spoken    how many a check or a count since that day speaks for
//	working   how many of those work
//	in_use, damaged, from the last count
//	equipped  the last delivery's day, else the first count's
//	last      the day of the last check or count
func Gear(name, schools, since string, waiting bool) string {
	records, counts := `('confirmed')`, `('confirmed')`
	if waiting {
		records, counts = `('confirmed', 'pending')`, `('confirmed', 'sent')`
	}
	return strings.NewReplacer("@", name, "#schools", schools, "#since", since, "#records", records, "#counts", counts).Replace(`@_rec AS MATERIALIZED (
  SELECT d.id, d.school_id, d.asset_type AS kind, d.loan_id IS NOT NULL OR d.funding = 'loan' AS on_loan, d.quantity, d.deployed_on, k.checked_on, LEAST(k.units_functional, d.quantity) AS working
   FROM (SELECT * FROM impact_edtech_deployment WHERE deleted_at IS NULL AND verification_status IN #records AND quantity > 0 AND #schools) d
   LEFT JOIN LATERAL (SELECT x.checked_on, x.units_functional FROM impact_edtech_check x WHERE x.deployment_id = d.id AND x.deleted_at IS NULL AND x.verification_status = 'confirmed' ORDER BY x.checked_on DESC, x.created_at DESC, x.id LIMIT 1) k ON true),
 @_said AS MATERIALIZED (
  SELECT r.school_id, r.activity_id, r.kind, COALESCE(a.actual_delivery_date, (r.sent_at AT TIME ZONE '` + homecountry.ZoneName + `')::date) AS day, sum(r.found) AS found, sum(r.working) AS working, sum(r.in_use) AS in_use, sum(r.damaged) AS damaged
   FROM (SELECT * FROM edtech.device_report WHERE status IN #counts AND #schools) r JOIN activity a ON a.id = r.activity_id AND a.deleted_at IS NULL GROUP BY 1, 2, 3, 4),
 @_all AS (SELECT school_id, activity_id, kind, day, found, working, in_use, damaged FROM @_said WHERE kind <> 'none'
  UNION ALL SELECT n.school_id, n.activity_id, k.kind, n.day, 0, 0, 0, 0 FROM @_said n JOIN (SELECT school_id, kind FROM @_rec UNION SELECT school_id, kind FROM @_said WHERE kind <> 'none') k ON k.school_id = n.school_id WHERE n.kind = 'none'),
 @_told AS (SELECT DISTINCT ON (school_id, kind) school_id, kind, day, found, working, in_use, damaged, min(day) OVER (PARTITION BY school_id, kind) AS first FROM @_all ORDER BY school_id, kind, day DESC, activity_id DESC),
 @_sum AS (SELECT COALESCE(r.school_id, t.school_id) AS school_id, COALESCE(r.kind, t.kind) AS kind, t.day, t.first, t.found, t.working, t.in_use, t.damaged,
   COALESCE(sum(r.quantity), 0) AS recorded, COALESCE(sum(r.quantity) FILTER (WHERE r.on_loan), 0) AS loaned, max(r.deployed_on) AS delivered, max(r.checked_on) AS checked,
   COALESCE(sum(r.quantity) FILTER (WHERE r.deployed_on <= t.day), 0) AS before, COALESCE(sum(r.quantity) FILTER (WHERE t.day IS NULL OR r.deployed_on > t.day), 0) AS after,
   COALESCE(sum(r.quantity) FILTER (WHERE r.checked_on > #since AND r.deployed_on <= t.day AND r.checked_on > t.day), 0) AS before_checked, COALESCE(sum(r.working) FILTER (WHERE r.checked_on > #since AND r.deployed_on <= t.day AND r.checked_on > t.day), 0) AS before_working,
   COALESCE(sum(r.quantity) FILTER (WHERE r.checked_on > #since AND (t.day IS NULL OR r.deployed_on > t.day)), 0) AS after_checked, COALESCE(sum(r.working) FILTER (WHERE r.checked_on > #since AND (t.day IS NULL OR r.deployed_on > t.day)), 0) AS after_working
  FROM @_rec r FULL JOIN @_told t ON t.school_id = r.school_id AND t.kind = r.kind GROUP BY 1, 2, 3, 4, 5, 6, 7, 8),
 @ AS (SELECT school_id, kind, (GREATEST(before, COALESCE(found, 0)) + after)::int AS units, recorded::int, loaned::int, before::int, found::int,
   (CASE WHEN day > #since THEN GREATEST(before, found) ELSE before_checked END + after_checked)::int AS spoken,
   (CASE WHEN day > #since THEN LEAST(GREATEST(before, found), before_working + GREATEST(0, working - before_checked)) ELSE before_working END + after_working)::int AS working,
   in_use::int, GREATEST(damaged, before - found)::int AS damaged, COALESCE(delivered, first) AS equipped, GREATEST(day, checked) AS last, day AS counted
  FROM @_sum WHERE GREATEST(before, COALESCE(found, 0)) + after > 0)`)
}

// used is the SQL of what says whether a school's devices are in use, after
// the expressions of a Gear called of: a check of a delivery, and a partner's
// visit that asked the hours or found none in use. current marks the last
// word of each delivery and of the partners. hours is the
// least weekly use, and since as in Gear.
func used(of, schools, since, hours string) string {
	return strings.NewReplacer("@", of, "#schools", schools, "#since", since, "#hours", hours, "#devices", DevicesSQL).Replace(`uses AS MATERIALIZED (
  SELECT k.school_id, k.checked_on AS day, k.units_functional >= 1 AND COALESCE(k.teachers_using, 0) >= 1 AND COALESCE(k.weekly_use_hours, 0) >= #hours AS used, row_number() OVER (PARTITION BY k.deployment_id ORDER BY k.checked_on DESC, k.created_at DESC, k.id) = 1 AS current, false AS visit
   FROM impact_edtech_check k JOIN impact_edtech_deployment d ON d.id = k.deployment_id AND d.deleted_at IS NULL AND d.verification_status = 'confirmed' AND d.asset_type IN #devices WHERE k.deleted_at IS NULL AND k.verification_status = 'confirmed' AND k.#schools
  UNION ALL SELECT v.school_id, v.day, v.in_use >= 1 AND COALESCE(v.hours, 0) >= #hours, row_number() OVER (PARTITION BY v.school_id ORDER BY v.day DESC, v.activity_id DESC) = 1, true
   FROM (SELECT s.school_id, s.activity_id, s.day, sum(s.in_use) AS in_use, max(NULLIF(w.answers->>'p_hours', '')::numeric) AS hours FROM @_said s LEFT JOIN edtech.answer w ON w.activity_id = s.activity_id AND w.status = 'confirmed'
     WHERE s.kind = 'none' OR s.kind IN #devices GROUP BY 1, 2, 3) v WHERE v.hours IS NOT NULL OR v.in_use = 0),
 now_used AS (SELECT u.school_id, bool_or(u.used AND u.current AND u.day >= COALESCE(l.day, u.day) AND u.day > #since) AS used FROM uses u LEFT JOIN (SELECT school_id, max(day) AS day FROM uses WHERE visit GROUP BY 1) l ON l.school_id = u.school_id GROUP BY 1)`)
}
