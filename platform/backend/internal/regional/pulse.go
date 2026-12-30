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

// Pulse is how one country's year goes against its own calendar: what should
// be done by today, not only what the whole year holds.
type Pulse struct {
	// Planned is the year's work; Due what was planned up to today, and
	// DueDone the part of it delivered. Done is all that is delivered.
	Planned, Done, Due, DueDone int
	// Supported are open schools a visit or a training reached; Covered those
	// with work on the plan.
	Schools, Supported, Covered int
	// Compared are open schools whose confirmed SSA of this year and the year
	// before scored the same interventions; the averages are theirs alone.
	Compared, Improved, Declined int
	Before, Now                  *float64
	CoreCompared, CoreImproved   int
	// PartnerDue and PartnerDone are the part of the due work given to
	// partners; Partners how many hold any.
	PartnerDue, PartnerDone, Partners int
	Verified                          int
}

// change is how the average SSA moved in the schools compared.
func (p Pulse) change() *float64 {
	if p.Before == nil || p.Now == nil {
		return nil
	}
	return ptr(*p.Now - *p.Before)
}

func (p Pulse) progress() *float64  { return share(p.Done, p.Planned) }
func (p Pulse) expected() *float64  { return share(p.Due, p.Planned) }
func (p Pulse) execution() *float64 { return share(p.DueDone, p.Due) }
func (p Pulse) coverage() *float64  { return share(p.Covered, p.Schools) }
func (p Pulse) partners() *float64  { return share(p.PartnerDone, p.PartnerDue) }

func (s *Service) pulses(ctx context.Context, countries []string, fy string, today time.Time) (map[string]Pulse, error) {
	return cached(ctx, s, "pulse/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) (map[string]Pulse, error) {
		n, err := strconv.Atoi(fy)
		if err != nil {
			return nil, fmt.Errorf("regional: the fiscal year %q: %w", fy, err)
		}
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 given AS (SELECT w.*, a.delivery_type = 'partner' AS partner, a.assigned_partner_id AS partner_id, w.status = ANY($3::text[]) AS done, w.status = ANY($7::text[]) AS checked
   FROM work w JOIN activity a ON a.id = w.id WHERE w.status <> ALL($4::text[])),
 acts AS (SELECT country, count(*) AS planned, count(*) FILTER (WHERE done) AS done, count(*) FILTER (WHERE planned_date <= $5::date) AS due, count(*) FILTER (WHERE planned_date <= $5::date AND done) AS due_done,
   count(*) FILTER (WHERE partner AND planned_date <= $5::date) AS partner_due, count(*) FILTER (WHERE partner AND planned_date <= $5::date AND done) AS partner_done, count(DISTINCT partner_id) FILTER (WHERE partner) AS partners,
   count(*) FILTER (WHERE checked) AS checked FROM given WHERE country = ANY($1::text[]) GROUP BY 1),
 on_plan AS (SELECT DISTINCT school_id FROM given WHERE school_id IS NOT NULL),
 helped AS (SELECT DISTINCT school_id FROM given WHERE school_id IS NOT NULL AND done AND activity_type = ANY($8::text[] || $9::text[])
   UNION SELECT DISTINCT t.school_id FROM given g JOIN cluster_activity_attendance t ON t.activity_id = g.id AND t.attended WHERE g.done AND g.activity_type = ANY($8::text[])),
 there AS (SELECT p.country, count(*) AS schools, count(h.school_id) AS supported, count(o.school_id) AS covered FROM placed p LEFT JOIN helped h ON h.school_id = p.id LEFT JOIN on_plan o ON o.school_id = p.id WHERE NOT p.closed GROUP BY 1),
 scored AS (SELECT DISTINCT ON (r.school_id, r.fy) r.id, r.school_id, r.fy, r.average_score, p.country, p.school_type FROM ssa_record r JOIN placed p ON p.id = r.school_id AND NOT p.closed
   WHERE r.fy = ANY(ARRAY[$2::text, $6::text]) AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' ORDER BY r.school_id, r.fy, r.date_of_ssa DESC, r.id),
 parts AS (SELECT r.*, (SELECT array_agg(x.intervention::text ORDER BY x.intervention) FROM ssa_score x WHERE x.ssa_record_id = r.id AND x.score IS NOT NULL) AS asked FROM scored r),
 moved AS (SELECT n.country, count(*) AS compared, count(*) FILTER (WHERE n.average_score > b.average_score) AS improved, count(*) FILTER (WHERE n.average_score < b.average_score) AS declined, avg(b.average_score)::float8 AS before, avg(n.average_score)::float8 AS now,
   count(*) FILTER (WHERE n.school_type = 'core') AS core, count(*) FILTER (WHERE n.school_type = 'core' AND n.average_score > b.average_score) AS core_up
   FROM parts n JOIN parts b ON b.school_id = n.school_id AND b.fy = $6 AND b.asked = n.asked WHERE n.fy = $2 GROUP BY 1)
 SELECT c.id::text, COALESCE(a.planned, 0), COALESCE(a.done, 0), COALESCE(a.due, 0), COALESCE(a.due_done, 0), COALESCE(t.schools, 0), COALESCE(t.supported, 0), COALESCE(t.covered, 0),
  COALESCE(m.compared, 0), COALESCE(m.improved, 0), COALESCE(m.declined, 0), m.before, m.now, COALESCE(m.core, 0), COALESCE(m.core_up, 0), COALESCE(a.partner_due, 0), COALESCE(a.partner_done, 0), COALESCE(a.partners, 0), COALESCE(a.checked, 0)
 FROM country_registry.country c LEFT JOIN acts a ON a.country = c.id::text LEFT JOIN there t ON t.country = c.id::text LEFT JOIN moved m ON m.country = c.id::text WHERE c.id::text = ANY($1::text[])`,
			countries, fy, rules.Delivered, rules.NotInPlan, today, strconv.Itoa(n-1), rules.Verified, rules.Training, rules.Visits)
		if err != nil {
			return nil, fmt.Errorf("regional: reading how the year goes: %w", err)
		}
		out := map[string]Pulse{}
		var id string
		var p Pulse
		if _, err = pgx.ForEachRow(rows, []any{&id, &p.Planned, &p.Done, &p.Due, &p.DueDone, &p.Schools, &p.Supported, &p.Covered, &p.Compared, &p.Improved, &p.Declined, &p.Before, &p.Now,
			&p.CoreCompared, &p.CoreImproved, &p.PartnerDue, &p.PartnerDone, &p.Partners, &p.Verified}, func() error { out[id] = p; return nil }); err != nil {
			return nil, fmt.Errorf("regional: reading how the year goes: %w", err)
		}
		return out, nil
	})
}

// together is several countries' pulses as one. The SSA averages weigh by
// the schools compared, so that a small country does not count as a large one.
func together(list map[string]Pulse, countries []orgstructure.Country) Pulse {
	var t Pulse
	before, now := 0.0, 0.0
	for _, c := range countries {
		p := list[c.ID]
		t.Planned, t.Done, t.Due, t.DueDone = t.Planned+p.Planned, t.Done+p.Done, t.Due+p.Due, t.DueDone+p.DueDone
		t.Schools, t.Supported, t.Covered = t.Schools+p.Schools, t.Supported+p.Supported, t.Covered+p.Covered
		t.Compared, t.Improved, t.Declined = t.Compared+p.Compared, t.Improved+p.Improved, t.Declined+p.Declined
		t.CoreCompared, t.CoreImproved = t.CoreCompared+p.CoreCompared, t.CoreImproved+p.CoreImproved
		t.PartnerDue, t.PartnerDone, t.Partners, t.Verified = t.PartnerDue+p.PartnerDue, t.PartnerDone+p.PartnerDone, t.Partners+p.Partners, t.Verified+p.Verified
		if p.Before != nil && p.Now != nil {
			before += *p.Before * float64(p.Compared)
			now += *p.Now * float64(p.Compared)
		}
	}
	if t.Compared > 0 {
		t.Before, t.Now = ptr(before/float64(t.Compared)), ptr(now/float64(t.Compared))
	}
	return t
}
