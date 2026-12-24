package partnerprofile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

var errNoPartner = errors.New("partnerprofile: no such partner")

// partner is an organisation's record.
type partner struct {
	id, name, role, notes, contact, email, phone       string
	regionName, contract, certification, intervention  string
	loginID, loginName, loginEmail, setup, onboardedBy string
	lender                                             string
	regionNames, interventions, codes, activities      []string
	expertise, trainsOn, districts                     []string
	active, certified                                  bool
	onboarded                                          *time.Time
	created                                            time.Time
	schools                                            int
}

// regions is Partner.regions: every region, or the one it was saved with
// before it could have more.
func (p partner) regions() []string {
	if len(p.regionNames) == 0 && p.regionName != "" {
		return []string{p.regionName}
	}
	return p.regionNames
}

// covers is the interventions on record, by key.
func (p partner) covers() []string {
	if len(p.interventions) == 0 && p.intervention != "" {
		return []string{p.intervention}
	}
	return p.interventions
}

// interventionLabel is Partner.ssa_intervention_label.
func (p partner) interventionLabel() string {
	if p.intervention == "" {
		return "General Support"
	}
	return rules.Interventions.label(p.intervention, words(p.intervention))
}

func (p partner) interventionLabels() []string {
	out := []string{}
	for _, key := range p.covers() {
		out = append(out, capabilityLabel(key))
	}
	return out
}

// heldSchools is a condition on school s: the schools handed to partner $n
// and not taken back, and still operating.
func heldSchools(n int) string {
	return fmt.Sprintf(`s.deleted_at IS NULL AND s.operational_status IN ('%s')
  AND s.id IN (SELECT ph.school_id FROM partner_assignment ph WHERE ph.partner_id = $%d AND ph.status NOT IN ('%s'))`,
		strings.Join(rules.Operating, "', '"), n, strings.Join(rules.Released, "', '"))
}

func readPartner(ctx context.Context, q pgxQuerier, id string) (partner, error) {
	var p partner
	err := q.QueryRow(ctx, `
SELECT p.id, p.name, p.partner_role, COALESCE(p.notes, ''), COALESCE(p.contact_person, ''), COALESCE(p.email, ''), COALESCE(p.phone, ''),
  COALESCE(p.region_name, ''), COALESCE(p.contract_status, ''), COALESCE(p.certification_status, ''), COALESCE(p.ssa_intervention, ''),
  COALESCE(u.id, ''), COALESCE(u.name, ''), COALESCE(u.email, ''), p.user_setup_status, COALESCE(o.name, ''), COALESCE(p.loan_lender_id, ''),
  p.region_names, p.ssa_interventions, p.activity_codes,
  ARRAY(SELECT COALESCE(c.display_name, k.code) FROM unnest(p.activity_codes) WITH ORDINALITY AS k(code, n)
        LEFT JOIN activity_catalogue_item c ON c.stable_code = k.code ORDER BY k.n)::text[],
  p.expertise_areas, p.trains_on, p.coverage_districts, p.active_status, p.is_certified, p.onboarded_at, p.created_at,
  (SELECT count(*) FROM school s WHERE `+heldSchools(1)+`)
FROM partner p
LEFT JOIN "user" u ON u.id = p.user_id AND u.deleted_at IS NULL
LEFT JOIN "user" o ON o.id = p.onboarded_by_user_id
WHERE p.id = $1 AND p.deleted_at IS NULL`, id).Scan(&p.id, &p.name, &p.role, &p.notes, &p.contact, &p.email, &p.phone,
		&p.regionName, &p.contract, &p.certification, &p.intervention, &p.loginID, &p.loginName, &p.loginEmail, &p.setup, &p.onboardedBy, &p.lender,
		&p.regionNames, &p.interventions, &p.codes, &p.activities, &p.expertise, &p.trainsOn, &p.districts, &p.active, &p.certified,
		&p.onboarded, &p.created, &p.schools)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errNoPartner
	}
	if err != nil {
		return p, fmt.Errorf("partnerprofile: reading the partner: %w", err)
	}
	return p, nil
}

type pgxQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ── What it has done ───────────────────────────────────────────────────────

// work is one activity assigned to the organisation, not taken back.
type work struct {
	kind, status, school, by string
	planned                  *time.Time
	attended                 []string
}

func readWork(ctx context.Context, db schooldirectory.Querier, id string) ([]work, error) {
	rows, err := db.Query(ctx, `
SELECT a.activity_type, a.status, COALESCE(a.school_id, ''), COALESCE(a.delivery_contact_name, ''), a.planned_date, a.attended_school_ids
FROM activity a
WHERE a.assigned_partner_id = $1 AND a.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM partner_assignment t WHERE t.partner_id = $1 AND t.scheduled_activity_id = a.id AND t.status = ANY($2))
ORDER BY a.planned_date DESC, a.created_at DESC`, id, rules.Released)
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading the partner's work: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (work, error) {
		var w work
		err := row.Scan(&w.kind, &w.status, &w.school, &w.by, &w.planned, &w.attended)
		return w, err
	})
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading an activity: %w", err)
	}
	return list, nil
}

type tally struct {
	label string
	n     int
}

func add(list []tally, label string) []tally {
	for i := range list {
		if list[i].label == label {
			list[i].n++
			return list
		}
	}
	return append(list, tally{label, 1})
}

func byCount(list []tally) []tally {
	slices.SortStableFunc(list, func(a, b tally) int { return cmp.Compare(b.n, a.n) })
	return list
}

func kindOf(t string) string {
	switch {
	case slices.Contains(rules.TrainingTypes, t):
		return "Training"
	case slices.Contains(rules.VisitTypes, t):
		return "School visit"
	case slices.Contains(rules.MeetingTypes, t):
		return "Cluster meeting"
	case slices.Contains(rules.SSATypes, t):
		return "SSA / assessment"
	case t == "":
		return "Activity"
	}
	return words(t)
}

type counts struct {
	total, completed, assigned, incomplete int
	kinds                                  []tally
}

func count(list []work) counts {
	c := counts{total: len(list)}
	for _, w := range list {
		switch {
		case slices.Contains(rules.Completed, w.status):
			c.completed++
		case slices.Contains(rules.Incomplete, w.status):
			c.incomplete++
		default:
			c.assigned++
		}
		c.kinds = add(c.kinds, kindOf(w.kind))
	}
	c.kinds = byCount(c.kinds)
	return c
}

// namedOnDeliveries is who the work names who is not on the roster.
func namedOnDeliveries(list []work, roster []string) []tally {
	out := []tally{}
	for _, w := range list {
		name := strings.TrimSpace(w.by)
		if name != "" && !slices.ContainsFunc(roster, func(r string) bool { return strings.EqualFold(r, name) }) {
			out = add(out, name)
		}
	}
	return byCount(out)
}

// ── The SSA progress of the schools it holds ───────────────────────────────

type progress struct {
	fy      string
	schools int
	average *float64
}

func readProgress(ctx context.Context, db schooldirectory.Querier, id string) ([]progress, error) {
	rows, err := db.Query(ctx, `
SELECT r.fy, count(DISTINCT r.school_id), avg(r.average_score)
FROM ssa_record r JOIN school s ON s.id = r.school_id
WHERE r.verification_status = 'confirmed' AND r.deleted_at IS NULL AND `+heldSchools(1)+`
GROUP BY r.fy ORDER BY r.fy`, id)
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading the SSA progress: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (progress, error) {
		var x progress
		err := row.Scan(&x.fy, &x.schools, &x.average)
		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading a year's SSA progress: %w", err)
	}
	return list, nil
}

// twoPlaces is Python's round(x, 2), printed.
func twoPlaces(x float64) string {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	s := strconv.FormatFloat(r, 'f', -1, 64)
	if r == math.Trunc(r) {
		s += ".0"
	}
	return s
}

// ── The schools it has visited or trained ──────────────────────────────────

type supported struct {
	id, code, name, district, status         string
	visits, visitsDone, trainings, trainDone int
	last                                     *time.Time
	score, before                            *float64
}

// delta is the change since the SSA before the latest, to one place.
func (r supported) delta() (float64, bool) {
	if r.score == nil || r.before == nil {
		return 0, false
	}
	d, _ := strconv.ParseFloat(strconv.FormatFloat(*r.score-*r.before, 'f', 1, 64), 64)
	return d, true
}

func readSupported(ctx context.Context, db schooldirectory.Querier, list []work) ([]supported, error) {
	order, found := []string{}, map[string]*supported{}
	touch := func(school string, w work, training bool) {
		if school == "" {
			return
		}
		r := found[school]
		if r == nil {
			r = &supported{id: school}
			order, found[school] = append(order, school), r
		}
		done := 0
		if slices.Contains(rules.Completed, w.status) {
			done = 1
		}
		if training {
			r.trainings, r.trainDone = r.trainings+1, r.trainDone+done
		} else {
			r.visits, r.visitsDone = r.visits+1, r.visitsDone+done
		}
		if w.planned != nil && (r.last == nil || w.planned.After(*r.last)) {
			r.last = w.planned
		}
	}
	for _, w := range list {
		training := slices.Contains(rules.TrainingTypes, w.kind)
		if !training && !slices.Contains(rules.VisitTypes, w.kind) {
			continue
		}
		touch(w.school, w, training)
		for _, id := range w.attended {
			if id != w.school {
				touch(id, w, training)
			}
		}
	}
	if len(order) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `
SELECT s.id, COALESCE(s.school_id, ''), s.name, COALESCE(d.name, ''), s.current_fy_ssa_status,
  ARRAY(SELECT r.average_score FROM ssa_record r WHERE r.school_id = s.id AND r.deleted_at IS NULL AND r.verification_status = 'confirmed'
        ORDER BY r.date_of_ssa DESC LIMIT 2)::float8[]
FROM school s LEFT JOIN district d ON d.id = s.district_id
WHERE s.id = ANY($1) AND s.deleted_at IS NULL`, order)
	if err != nil {
		return nil, fmt.Errorf("partnerprofile: reading the schools supported: %w", err)
	}
	defer rows.Close()
	named := map[string]bool{}
	for rows.Next() {
		var id, code, name, district, status string
		var scores []*float64
		if err := rows.Scan(&id, &code, &name, &district, &status, &scores); err != nil {
			return nil, fmt.Errorf("partnerprofile: reading a school supported: %w", err)
		}
		r := found[id]
		r.code, r.name, r.district, r.status = code, name, district, status
		if len(scores) > 0 {
			r.score = scores[0]
		}
		if len(scores) > 1 {
			r.before = scores[1]
		}
		named[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("partnerprofile: reading the schools supported: %w", err)
	}
	out := []supported{}
	for _, id := range order {
		if named[id] {
			out = append(out, *found[id])
		}
	}
	slices.SortStableFunc(out, func(a, b supported) int {
		switch {
		case a.last == nil && b.last == nil:
			return 0
		case a.last == nil:
			return 1
		case b.last == nil:
			return -1
		}
		return b.last.Compare(*a.last)
	})
	return out, nil
}
