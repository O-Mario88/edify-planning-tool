package regional

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// facts are a set of countries' figures for a year, each read when a
// measure first asks for it.
type facts struct {
	s         *Service
	ctx       context.Context
	countries []orgstructure.Country
	fy        string
	today     time.Time
}

func (f facts) programme() (Programme, error) {
	list, err := f.s.programme(f.ctx, orgstructure.IDs(f.countries), f.fy, f.today)
	return total(list, f.countries), err
}

func (f facts) lending() (out Lending, err error) {
	list, err := f.s.lending(f.ctx, orgstructure.IDs(f.countries), f.fy, f.s.now())
	for _, c := range f.countries {
		out.add(list[c.ID])
	}
	return out, err
}

func (f facts) technology() (out Technology, err error) {
	here, there, err := f.s.apart(f.ctx, f.countries, f.fy)
	if err != nil {
		return out, err
	}
	list, err := f.s.technology(f.ctx, orgstructure.IDs(here), f.fy)
	if len(there) > 0 {
		list = maps.Clone(list) // The kept one is not this reader's to change.
	}
	for _, x := range there {
		if x.EdTech != nil {
			list[x.Country.ID] = sentTechnology(x.EdTech)
		}
	}
	for _, c := range f.countries {
		t := list[c.ID]
		out.Schools += t.Schools
		out.Units += t.Units
		out.Working += t.Working
		out.Teachers += t.Teachers
		out.Learners += t.Learners
		out.Waiting += t.Waiting
		out.Checked += t.Checked
		out.UnitsChecked += t.UnitsChecked
		out.Due += t.Due
		out.Using += t.Using
		out.Attendances += t.Attendances
		out.Trainings += t.Trainings - len(t.Sessions)
		for _, x := range t.Sessions {
			if !slices.Contains(out.Sessions, x) {
				out.Sessions = append(out.Sessions, x)
			}
		}
		out.Projects += t.Projects
		out.Financed += t.Financed
	}
	out.Trainings += len(out.Sessions)
	return out, err
}

func (f facts) online() (out Online, err error) {
	list, err := f.s.online(f.ctx, orgstructure.IDs(f.countries), f.fy)
	for _, c := range f.countries {
		o := list[c.ID]
		out.Invited += o.Invited
		out.Schools += o.Schools
		out.Teachers += o.Teachers
		out.Leaders += o.Leaders
		out.Completed += o.Completed
	}
	return out, err
}

func (f facts) people() (out People, err error) {
	list, err := f.s.people(f.ctx, orgstructure.IDs(f.countries), f.fy, f.today)
	for _, c := range f.countries {
		p := list[c.ID]
		out.Staff += p.Staff
		out.Reviews += p.Reviews
		out.ReviewsClosed += p.ReviewsClosed
		out.LearningDone += p.LearningDone
		out.Learning += p.Learning
	}
	return out, err
}

// Manual is the measure of a goal no record counts: its holder reports
// progress and the RVP accepts it.
const Manual = "manual"

// measure is something a goal can count from the platform's own records.
type measure struct {
	Key, Label, Unit string
	// Rate is a level every holder carries whole; a count is divided.
	Rate bool
	read func(facts) (*float64, error)
}

func whole(n int, err error) (*float64, error) {
	v := float64(n)
	return &v, err
}

func programmeCount(of func(Programme) int) func(facts) (*float64, error) {
	return func(f facts) (*float64, error) {
		p, err := f.programme()
		return whole(of(p), err)
	}
}

func programmeShare(of func(Programme) int) func(facts) (*float64, error) {
	return func(f facts) (*float64, error) {
		p, err := f.programme()
		return share(of(p), p.Schools), err
	}
}

var measures = append(append(platformMeasures, learnerMeasures...), measure{Manual, "Reported progress, accepted by the RVP", "", false, nil})

var platformMeasures = []measure{
	{"schools_visited", "Schools visited", "schools", false, programmeCount(func(p Programme) int { return p.Visited })},
	{"schools_trained", "Schools trained", "schools", false, programmeCount(func(p Programme) int { return p.Trained })},
	{"schools_assessed", "Schools with a confirmed SSA", "schools", false, programmeCount(func(p Programme) int { return p.Assessed })},
	{"activities_verified", "Activities verified", "activities", false, programmeCount(func(p Programme) int { return p.Verified })},
	{"teachers_trained", "Teachers trained", "teachers", false, programmeCount(func(p Programme) int { return int(p.Teachers + p.OnlineTeachers) })},
	{"leaders_trained", "School leaders trained", "leaders", false, programmeCount(func(p Programme) int { return int(p.Leaders + p.OnlineLeaders) })},
	{"champion_schools", "Champion schools", "schools", false, programmeCount(func(p Programme) int { return p.Champion })},
	{"visit_coverage", "School visit coverage", "%", true, programmeShare(func(p Programme) int { return p.Visited })},
	{"training_coverage", "Training coverage", "%", true, programmeShare(func(p Programme) int { return p.Trained })},
	{"ssa_coverage", "SSA coverage", "%", true, programmeShare(func(p Programme) int { return p.Assessed })},
	{"loans_disbursed", "Loans disbursed", "loans", false, func(f facts) (*float64, error) { l, err := f.lending(); return whole(l.LoansDisbursed, err) }},
	{"schools_financed", "Schools financed", "schools", false, func(f facts) (*float64, error) { l, err := f.lending(); return whole(l.SchoolsImpacted, err) }},
	{"repayment_on_time", "Installments paid on time", "%", true, func(f facts) (*float64, error) {
		l, err := f.lending()
		return share(l.InstallmentsOnTime, l.InstallmentsDue), err
	}},
	{"edtech_schools", "Schools with confirmed technology", "schools", false, func(f facts) (*float64, error) { t, err := f.technology(); return whole(t.Schools, err) }},
	{"edtech_teachers", "Teacher attendances at EdTech training", "attendances", false, func(f facts) (*float64, error) { t, err := f.technology(); return whole(t.Attendances, err) }},
	{"edtech_learners", "Learners in schools using technology", "learners", false, func(f facts) (*float64, error) { t, err := f.technology(); return whole(t.Learners, err) }},
	{"online_schools", "Schools reached online", "schools", false, func(f facts) (*float64, error) { o, err := f.online(); return whole(o.Schools, err) }},
	{"online_participants", "Online training participants", "people", false, func(f facts) (*float64, error) { o, err := f.online(); return whole(o.Teachers+o.Leaders, err) }},
	{"online_completed", "Online training completions", "people", false, func(f facts) (*float64, error) { o, err := f.online(); return whole(o.Completed, err) }},
	{"conversations_held", "Staff with a performance conversation held", "%", true, func(f facts) (*float64, error) { p, err := f.people(); return share(p.ReviewsClosed, p.Staff), err }},
	{"learning_completed", "Professional development completed", "courses", false, func(f facts) (*float64, error) { p, err := f.people(); return whole(p.LearningDone, err) }},
}

func measureOf(key string) (measure, bool) {
	i := slices.IndexFunc(measures, func(m measure) bool { return m.Key == key })
	if i < 0 {
		return measure{}, false
	}
	return measures[i], true
}

// Goal is a regional goal.
type Goal struct {
	ID, RegionID, FY, PriorityID, Priority, Title, Description, Measure, Unit string
	Target                                                                    float64
	Due                                                                       time.Time
	Status                                                                    string
}

// Share is one holder's part of a goal.
type Share struct {
	ID, GoalID, UserID, Position string
	Target, Q1, Q2, Q3, Q4       float64
	Weight                       float64
	// Reported is the progress the RVP accepted; Waiting what they have not
	// answered.
	Reported, Waiting float64
}

const goalSQL = `SELECT g.id::text, g.region_id::text, g.fy, COALESCE(g.strategic_priority_id, ''), COALESCE(p.title, ''), g.title, g.description, g.measure, g.unit,
  g.target::float8, g.due_on, g.status FROM org_structure.goal g LEFT JOIN hr_strategic_priority p ON p.id = g.strategic_priority_id WHERE `

func readGoals(ctx context.Context, q orgstructure.Querier, regionID, fy string) ([]Goal, error) {
	rows, err := q.Query(ctx, goalSQL+`g.region_id = $1::uuid AND g.fy = $2 AND g.status = 'active' ORDER BY g.due_on, g.title, g.id`, regionID, fy)
	if err != nil {
		return nil, fmt.Errorf("regional: reading the goals: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Goal])
}

const shareSQL = `SELECT s.id::text, s.goal_id::text, s.user_id, s.position_key, s.target::float8, s.q1::float8, s.q2::float8, s.q3::float8, s.q4::float8, s.weight::float8,
  COALESCE((SELECT sum(p.amount) FROM org_structure.goal_progress p WHERE p.share_id = s.id AND p.status = 'accepted'), 0)::float8,
  COALESCE((SELECT sum(p.amount) FROM org_structure.goal_progress p WHERE p.share_id = s.id AND p.status = 'submitted'), 0)::float8
 FROM org_structure.goal_share s JOIN org_structure.goal g ON g.id = s.goal_id WHERE s.status = 'active' AND g.status = 'active' AND `

func readShares(ctx context.Context, q orgstructure.Querier, regionID, fy string) ([]Share, error) {
	rows, err := q.Query(ctx, shareSQL+`g.region_id = $1::uuid AND g.fy = $2 ORDER BY s.assigned_at, s.id`, regionID, fy)
	if err != nil {
		return nil, fmt.Errorf("regional: reading who holds the goals: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Share])
}

// expected is how much of a share should be done by today: the quarters
// that ended and the part of this one that passed. A rate is expected whole.
func (x Share) expected(rate bool, fy string, today time.Time) float64 {
	if rate {
		return x.Target
	}
	start, _ := yearDays(fy)
	sum := 0.0
	for i, q := range []float64{x.Q1, x.Q2, x.Q3, x.Q4} {
		from, to := start.AddDate(0, i*3, 0), start.AddDate(0, i*3+3, 0)
		switch {
		case !today.Before(to):
			sum += q
		case today.After(from):
			sum += q * today.Sub(from).Hours() / to.Sub(from).Hours()
		}
	}
	return sum
}

// monthly is a share's months, October to September: each quarter in three,
// the months adding up to the quarter exactly.
func (x Share) monthly(countable bool) [12]float64 {
	var out [12]float64
	for i, q := range []float64{x.Q1, x.Q2, x.Q3, x.Q4} {
		each := math.Floor(q/3*100) / 100
		if countable {
			each = math.Floor(q / 3)
		}
		out[i*3], out[i*3+1] = each, each
		out[i*3+2] = math.Round((q-2*each)*100) / 100
	}
	return out
}

// Standing is a goal or a share against what was done.
type Standing struct {
	Actual, Pct *float64
}

// stand is what these countries, or this holder's accepted reports, amount
// to against a target. Pct is capped nowhere: over-achievement shows.
func (s *Service) stand(ctx context.Context, m measure, countries []orgstructure.Country, reported float64, target float64, fy string, today time.Time) (Standing, error) {
	var actual *float64
	if m.read == nil {
		actual = &reported
	} else {
		var err error
		if actual, err = m.read(facts{s: s, ctx: ctx, countries: countries, fy: fy, today: today}); err != nil {
			return Standing{}, err
		}
	}
	if actual == nil || target <= 0 {
		return Standing{Actual: actual}, nil
	}
	pct := *actual / target * 100
	return Standing{Actual: actual, Pct: &pct}, nil
}

// Result is one direct report's performance in a year, read as the existing
// performance page reads it: the approved contract the person already has
// (allocations.Read) and the goals the RVP gave them.
type Result struct {
	Holder orgstructure.Appointment
	Goals  []Held
	// Contract is the existing contract's percentage; Pct both together.
	Contract, Pct *float64
	// Expected is what Pct should be by today: the parts of the year's
	// targets that are due.
	Expected *float64
	// credit is the most one priority counted towards Pct.
	credit float64
	// Why says why there is no percentage.
	Why string
}

// Against is a person's performance against what should be done by today.
func (r Result) Against() *float64 { return against(r.Pct, r.Expected) }

// Held is one goal a person holds.
type Held struct {
	Goal
	Share
	Measured measure
	Standing
	// Expected is the percentage of the target that is due by today.
	Expected *float64
}

// Credited are the countries whose records count toward one holder's share of
// a goal, so that no record counts for two holders of the same goal: a
// holder of some countries answers for those, and one over the whole region
// for the rest. A level everyone keeps (a rate) is measured over all of a
// holder's countries, and reported progress over none.
func Credited(st *orgstructure.Structure, regionID, goalMeasure string, shares []Share, x Share) []orgstructure.Country {
	holder := func(y Share) (orgstructure.Appointment, bool) {
		for _, a := range st.Reports(regionID) {
			if a.UserID == y.UserID && a.Position.Key == y.Position {
				return a, true
			}
		}
		return orgstructure.Appointment{}, false
	}
	a, ok := holder(x)
	m, _ := measureOf(goalMeasure)
	if !ok || m.Rate || m.read == nil || a.Position.Scope != orgstructure.ScopeRegion {
		return a.Countries
	}
	taken := map[string]bool{}
	for _, y := range shares {
		if b, ok := holder(y); y.GoalID == x.GoalID && y.ID != x.ID && ok && b.Position.Scope != orgstructure.ScopeRegion {
			for _, c := range b.Countries {
				taken[c.ID] = true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(a.Countries), func(c orgstructure.Country) bool { return taken[c.ID] })
}

// result is a holder's performance: Σ(achievement × weight) ÷ Σ weights over
// what can be measured. An achievement counts up to the region's own limit,
// 100 unless it set another. What cannot be measured is left out, never zero.
func (s *Service) result(ctx context.Context, st *orgstructure.Structure, a orgstructure.Appointment, goals []Goal, shares []Share, fy string, today time.Time) (Result, error) {
	r := Result{Holder: a}
	sum, weights := 0.0, 0.0
	for _, x := range shares {
		if x.UserID != a.UserID || x.Position != a.Position.Key {
			continue
		}
		i := slices.IndexFunc(goals, func(g Goal) bool { return g.ID == x.GoalID })
		if i < 0 {
			continue
		}
		h := Held{Goal: goals[i], Share: x}
		h.Measured, _ = measureOf(goals[i].Measure)
		var err error
		if h.Standing, err = s.stand(ctx, h.Measured, Credited(st, a.RegionID, h.Goal.Measure, shares, x), x.Reported, x.Target, fy, today); err != nil {
			return r, err
		}
		if x.Target > 0 {
			h.Expected = ptr(x.expected(h.Measured.Rate, fy, today) / x.Target * 100)
		}
		r.Goals = append(r.Goals, h)
	}
	bands, err := ReadBands(ctx, s.db, a.RegionID)
	if err != nil {
		return r, err
	}
	r.credit = bands.Credit
	due := 0.0
	if a.Position.Key == orgstructure.RPL && len(r.Goals) > 0 {
		approved, err := Weights(ctx, s.db, a.RegionID, fy)
		if err != nil {
			return r, err
		}
		if approved != nil {
			byArea(r.Goals, approved)
		}
	}
	for _, h := range r.Goals {
		if h.Pct != nil {
			sum += math.Min(*h.Pct, bands.Credit) * h.Weight
			weights += h.Weight
			if h.Expected != nil {
				due += *h.Expected * h.Weight
			}
		}
	}
	if a.StaffID != "" {
		contract, err := s.contract(ctx, a, fy, today)
		if err != nil {
			return r, err
		}
		if contract.Pct != nil {
			r.Contract = contract.Pct
			// The contract weighs as much as all the RVP's goals together.
			w := math.Max(weights, 1)
			sum += math.Min(*contract.Pct, bands.Credit) * w
			due += gone(fy, 0, today) * 100 * w
			weights += w
		}
	}
	switch {
	case weights > 0:
		r.Pct, r.Expected = ptr(sum/weights), ptr(due/weights)
	case !a.Working:
		r.Why = "The account no longer holds this role"
	case len(r.Goals) > 0:
		r.Why = "Nothing to measure yet"
	case a.Position.Scope != orgstructure.ScopeRegion:
		r.Why = countryTargets
	default:
		r.Why = "No priorities"
	}
	return r, nil
}

// countryTargets is what a Country Director reads where a regional leader has
// targets of the Vice President's: a country's are set in the country.
const countryTargets = "Targets set in the country"

// Region is a region's performance: the weighted mean of the direct reports
// whose performance is known.
type RegionResult struct {
	Results []Result
	Pct     *float64
	Counted int
}

// regionResult is P = Σ(w·P) ÷ Σw over the direct reports with a result. A
// vacant position has no row, and one without a result has no weight. The
// countries' staff are inside their Country Director's result and nowhere
// else, so nobody is counted twice.
func (s *Service) regionResult(ctx context.Context, st *orgstructure.Structure, regionID, fy string, today time.Time) (RegionResult, error) {
	goals, err := readGoals(ctx, s.db, regionID, fy)
	if err != nil {
		return RegionResult{}, err
	}
	shares, err := readShares(ctx, s.db, regionID, fy)
	if err != nil {
		return RegionResult{}, err
	}
	var out RegionResult
	for _, a := range st.Reports(regionID) {
		r, err := s.result(ctx, st, a, goals, shares, fy, today)
		if err != nil {
			return out, err
		}
		out.Results = append(out.Results, r)
	}
	out.Pct, out.Counted = weighted(out.Results, func(r Result) float64 { return st.Weight(regionID, r.Holder.Position.Key) })
	return out, nil
}

func weighted(list []Result, weight func(Result) float64) (*float64, int) {
	sum, weights, n := 0.0, 0.0, 0
	for _, r := range list {
		if w := weight(r); r.Pct != nil && w > 0 {
			sum += *r.Pct * w
			weights += w
			n++
		}
	}
	if weights == 0 {
		return nil, 0
	}
	pct := sum / weights
	return &pct, n
}

// amount is a figure as people write it: whole when it is.
func amount(v float64) string {
	if v == math.Trunc(v) {
		return big(int64(v))
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

func figure(v *float64, unit string) string {
	if v == nil {
		return none
	}
	if unit == "%" {
		return percent(v)
	}
	return strings.TrimSpace(amount(*v) + " " + unit)
}

// tone is a percentage's color against what is expected of it by now.
func tone(pct *float64) string {
	switch {
	case pct == nil:
		return "neutral"
	case *pct >= 80:
		return "success"
	case *pct >= 50:
		return "warning"
	}
	return "danger"
}

// Measures are what a goal can count, for the form.
func Measures() (keys [][2]string) {
	for _, m := range measures {
		keys = append(keys, [2]string{m.Key, m.Label})
	}
	return keys
}

// MeasureUnit is a measure's own unit, "" for reported progress; rate is
// whether every holder keeps the same level.
func MeasureUnit(key string) (unit string, rate, known bool) {
	m, ok := measureOf(key)
	return m.Unit, m.Rate, ok
}

// Changeable is whether the Regional Vice President may change a share: one
// held by a position over the whole region. A share given to a Country
// Director before 30 December 2026 can only be withdrawn.
func Changeable(x Share) bool {
	p, ok := orgstructure.PositionOf(x.Position)
	return ok && p.Scope == orgstructure.ScopeRegion
}

// ReadShares are a goal's active shares.
func ReadShares(ctx context.Context, q orgstructure.Querier, goalID string) ([]Share, error) {
	rows, err := q.Query(ctx, shareSQL+`s.goal_id = $1::uuid ORDER BY s.assigned_at, s.id`, goalID)
	if err != nil {
		return nil, fmt.Errorf("regional: reading who holds a goal: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Share])
}

// ReadGoal is one active goal.
func ReadGoal(ctx context.Context, q orgstructure.Querier, id string) (Goal, bool, error) {
	rows, err := q.Query(ctx, goalSQL+`g.id::text = $1 AND g.status = 'active' FOR UPDATE OF g`, id)
	if err != nil {
		return Goal{}, false, fmt.Errorf("regional: reading a goal: %w", err)
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Goal])
	if err != nil || len(list) == 0 {
		return Goal{}, false, err
	}
	return list[0], true, nil
}
