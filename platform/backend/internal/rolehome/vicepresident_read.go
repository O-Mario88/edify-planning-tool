package rolehome

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// The states and kinds of work the figures count: work handed in, work
// approved, and the plan (package workcount).
var (
	completedWork    = workcount.Rules.HandedIn
	verifiedWork     = workcount.Rules.Approved
	visitKinds       = workcount.Rules.Visits
	trainingKinds    = workcount.Rules.Trainings
	clusterTrainings = []string{"cluster_training", "cluster_training_ssa_collection"}
	meetingKinds     = workcount.Rules.Meetings
	operatingState   = []string{"active", "reopened"}
)

// unaccounted are the states of money paid out whose accounts are not closed.
var unaccounted = []string{"disbursed", "accountability_pl_pending", "accountability_pending"}

// acts is the year's planned work in the country: of its schools, of its
// clusters, or, with neither, of its staff (_country_activities). $1 is the
// year, $2 the states of the plan and $3 the country, empty for every one.
var acts = `WITH acts AS (SELECT a.id, a.status, a.school_id, a.activity_type, a.planned_date, a.salesforce_activity_id, a.evidence_status,
   a.teachers_attended, a.project_id FROM activity a
 LEFT JOIN school s ON s.id = a.school_id LEFT JOIN region rg ON rg.id = s.region_id
 LEFT JOIN cluster c ON c.id = a.cluster_id LEFT JOIN district d ON d.id = c.district_id LEFT JOIN region crg ON crg.id = d.region_id
 WHERE a.fy = $1 AND a.deleted_at IS NULL AND a.status = ANY($2) AND ` + workcount.Dated("a") + `
   AND ($3 = '' OR rg.country = $3 OR crg.country = $3 OR (a.school_id IS NULL AND a.cluster_id IS NULL
     AND a.responsible_staff_id IN (SELECT id FROM staff_profile WHERE country = $3))))`

func (d *vpFigures) args(more ...any) []any {
	return append([]any{d.fy, workcount.Rules.Planned, d.country}, more...)
}

// operating are the country's working schools with their district's region.
// $1 is the working states and $2 the country.
const operating = `WITH op AS (SELECT s.id, s.current_fy_ssa_status, s.enrollment, dr.name AS region FROM school s
 LEFT JOIN region rg ON rg.id = s.region_id LEFT JOIN district di ON di.id = s.district_id LEFT JOIN region dr ON dr.id = di.region_id
 WHERE s.deleted_at IS NULL AND s.operational_status = ANY($1) AND ($2 = '' OR rg.country = $2))`

type vpWork struct {
	done, verified, recorded, awaitingIA, reached, thisMonth int
	evidence, unrecorded, unspent                            int
	teachers                                                 int64
}

type vpRegion struct {
	name                              string
	schools, planned, done, ver, sfID int
	ssa                               *float64
	score                             int
	status, tone                      string
}

func (r vpRegion) executed() int { return share(r.done, r.planned) }
func (r vpRegion) checked() int  { return share(r.ver, r.done) }
func (r vpRegion) recorded() int { return recordedShare(r.sfID, r.done) }

// rate scores a region on four things at once, never on its target alone.
func (r *vpRegion) rate() {
	ssa := 0.0
	if r.ssa != nil {
		ssa = *r.ssa
	}
	r.score = int(math.RoundToEven(float64(r.executed())*0.35 + float64(r.checked())*0.2 + ssa*10*0.25 + float64(r.recorded())*0.2))
	switch {
	case r.score >= 80:
		r.status, r.tone = "Strong", "success"
	case r.score >= 65:
		r.status, r.tone = "On Track", "success"
	case r.score >= 50:
		r.status, r.tone = "Watch", "warning"
	case r.score >= 35:
		r.status, r.tone = "High Risk", "danger"
	default:
		r.status, r.tone = "Critical", "danger"
	}
}

const (
	greatImpact    = "Great Impact"
	positiveImpact = "Positive Impact"
	noImpact       = "No Measurable Impact"
	negativeImpact = "Negative Impact"
	unmeasured     = "Impact Not Measurable Yet"
)

type vpProject struct {
	id, name, code, category, intervention string
	planned, completed, verified, schools  int
	budget                                 int64
	movement                               *float64
}

func (p vpProject) done() int { return share(p.completed, p.planned) }

func (p vpProject) goal() string {
	return map[string]string{"intervention_specific": "Intervention Specific", "pilot": "Pilot", "selective_limited": "Selective Limited"}[p.category]
}

func (p vpProject) impact() (label, tone string) {
	switch {
	case p.movement == nil:
		return unmeasured, "neutral"
	case *p.movement >= 0.8:
		return greatImpact, "success"
	case *p.movement > 0:
		return positiveImpact, "success"
	case *p.movement == 0:
		return noImpact, "warning"
	}
	return negativeImpact, "danger"
}

func (p vpProject) helped() bool { return p.movement != nil && *p.movement > 0 }

// advice is what delivery and impact together suggest.
func (p vpProject) advice() string {
	impact, _ := p.impact()
	delivered := p.done() >= 60
	switch {
	case p.planned == 0 && p.schools == 0:
		return "Request More Evidence"
	case impact == unmeasured:
		return "Request Additional Measurement"
	case delivered && p.helped():
		return "Scale Project"
	case delivered && impact == negativeImpact:
		return "Put Under Review"
	case delivered:
		return "Request Redesign"
	case p.helped():
		return "Continue Project"
	case impact == negativeImpact:
		return "Close Project"
	}
	return "Put Under Review"
}

type vpBudgets struct {
	waiting, approved, returned, oldest, late int
	waitingTotal, approvedTotal               int64
	annual                                    map[string]int
	annualTotal                               map[string]int64
}

func (b vpBudgets) annuals() int {
	n := 0
	for _, c := range b.annual {
		n += c
	}
	return n
}

type vpCost struct {
	region  string
	amount  int64
	schools int
}

func (v VicePresident) read(ctx context.Context, p auth.Principal, d *vpFigures, now time.Time) error {
	for _, step := range []func(context.Context, *vpFigures, time.Time) error{v.readCycles, v.readWork, v.readRegions, v.readProjects, v.readBudgets, v.readDirectors} {
		if err := step(ctx, d, now); err != nil {
			return err
		}
	}
	var err error
	if d.overall, d.overallSet, err = v.Measures.CountryAchievement(ctx, p, d.country, d.fy, now); err != nil {
		return err
	}
	d.budgetUse, err = v.Measures.BudgetUse(ctx, d.country, d.fy)
	return err
}

// readCycles are the two newest years, up to this one, with a confirmed SSA.
func (v VicePresident) readCycles(ctx context.Context, d *vpFigures, _ time.Time) error {
	rows, err := v.DB.Query(ctx, operating+` SELECT DISTINCT r.fy FROM ssa_record r JOIN op ON op.id = r.school_id
 WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.fy <= $3 ORDER BY r.fy DESC LIMIT 2`, operatingState, d.country, d.fy)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var fy string
		if err := rows.Scan(&fy); err != nil {
			return err
		}
		if d.latest == "" {
			d.latest = fy
		} else {
			d.prev = fy
		}
	}
	return rows.Err()
}

func (v VicePresident) readWork(ctx context.Context, d *vpFigures, now time.Time) error {
	today := dayOf(now)
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	w := &d.work
	if err := v.DB.QueryRow(ctx, acts+`, done AS (SELECT * FROM acts WHERE status = ANY($4)), checked AS (SELECT * FROM acts WHERE status = ANY($5)),
reached AS (SELECT school_id, planned_date FROM checked WHERE school_id IS NOT NULL
  UNION ALL SELECT t.school_id, c.planned_date FROM checked c JOIN cluster_activity_attendance t ON t.activity_id = c.id AND t.attended)
SELECT (SELECT count(*) FROM done), (SELECT count(*) FROM acts WHERE status = ANY($5)),
 (SELECT count(*) FROM done WHERE COALESCE(salesforce_activity_id, '') <> ''), (SELECT count(*) FROM acts WHERE status = 'awaiting_ia_verification'),
 (SELECT count(DISTINCT school_id) FROM reached), (SELECT count(DISTINCT school_id) FROM reached WHERE planned_date >= $6),
 (SELECT COALESCE(SUM(teachers_attended), 0) FROM checked WHERE activity_type = ANY($8)),
 (SELECT count(*) FROM done WHERE activity_type = ANY($7 || $8::text[]) AND evidence_status IS DISTINCT FROM 'accepted'),
 (SELECT count(*) FROM done WHERE activity_type = ANY($7 || $8::text[] || $9::text[]) AND COALESCE(salesforce_activity_id, '') = ''),
 (SELECT count(*) FROM acts WHERE NOT (status = ANY($4)) AND EXISTS (SELECT 1 FROM advance_request r
    WHERE r.activity_id = acts.id AND r.status = ANY($10)))`,
		d.args(completedWork, verifiedWork, month, visitKinds, trainingKinds, meetingKinds, unaccounted)...).
		Scan(&w.done, &w.verified, &w.recorded, &w.awaitingIA, &w.reached, &w.thisMonth, &w.teachers, &w.evidence, &w.unrecorded, &w.unspent); err != nil {
		return err
	}
	return v.DB.QueryRow(ctx, acts+` SELECT COALESCE(SUM(enrollment), 0) FROM school WHERE deleted_at IS NULL
 AND id IN (SELECT school_id FROM acts WHERE status = ANY($4)
   UNION SELECT t.school_id FROM acts JOIN cluster_activity_attendance t ON t.activity_id = acts.id AND t.attended WHERE acts.status = ANY($4))`, d.args(verifiedWork)...).Scan(&d.learners)
}

func (v VicePresident) readRegions(ctx context.Context, d *vpFigures, _ time.Time) error {
	rows, err := v.DB.Query(ctx, strings.Replace(acts, "WITH acts", operatingAs4+", acts", 1)+`,
work AS (SELECT op.region, count(*) AS planned, count(*) FILTER (WHERE a.status = ANY($5)) AS done, count(*) FILTER (WHERE a.status = ANY($6)) AS ver,
   count(*) FILTER (WHERE a.status = ANY($5) AND COALESCE(btrim(a.salesforce_activity_id), '') <> '') AS sf FROM acts a JOIN op ON op.id = a.school_id GROUP BY 1),
ssa AS (SELECT op.region, avg(r.average_score) AS mean FROM ssa_record r JOIN op ON op.id = r.school_id
  WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.fy = $7 GROUP BY 1),
cost AS (SELECT op.region, SUM(l.amount)::bigint AS amount FROM activity_schedule_cost_line l JOIN activity a ON a.id = l.activity_id JOIN op ON op.id = a.school_id
  WHERE a.fy = $1 AND a.deleted_at IS NULL GROUP BY 1)
SELECT o.region, o.n, COALESCE(w.planned, 0), COALESCE(w.done, 0), COALESCE(w.ver, 0), COALESCE(w.sf, 0), ssa.mean, cost.amount
 FROM (SELECT region, count(*) AS n FROM op WHERE region IS NOT NULL GROUP BY 1) o
 LEFT JOIN work w ON w.region = o.region LEFT JOIN ssa ON ssa.region = o.region LEFT JOIN cost ON cost.region = o.region ORDER BY o.region`,
		d.args(operatingState, completedWork, verifiedWork, d.latest)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r vpRegion
		var mean *float64
		var amount *int64
		if err := rows.Scan(&r.name, &r.schools, &r.planned, &r.done, &r.ver, &r.sfID, &mean, &amount); err != nil {
			return err
		}
		if mean != nil {
			s := roundAt(roundAt(*mean, 6), 1)
			r.ssa = &s
		}
		r.rate()
		d.regions = append(d.regions, r)
		if amount != nil {
			d.cost = append(d.cost, vpCost{r.name, *amount, r.schools})
		}
	}
	slices.SortStableFunc(d.regions, func(a, b vpRegion) int { return cmp.Compare(b.score, a.score) })
	slices.SortStableFunc(d.cost, func(a, b vpCost) int { return cmp.Compare(b.amount, a.amount) })
	return rows.Err()
}

// operatingAs4 is operating for a statement that begins with acts.
var operatingAs4 = strings.NewReplacer("$1", "$4", "$2", "$3").Replace(operating)

// readProjects are every special project with its work: what names it, and
// what has a cost charged to it.
func (v VicePresident) readProjects(ctx context.Context, d *vpFigures, _ time.Time) error {
	rows, err := v.DB.Query(ctx, acts+`,
linked AS (SELECT project_id, id FROM acts WHERE project_id IS NOT NULL
  UNION SELECT l.project_id, l.activity_id FROM activity_schedule_cost_line l JOIN acts ON acts.id = l.activity_id WHERE l.project_id IS NOT NULL),
work AS (SELECT k.project_id, count(*) AS planned, count(*) FILTER (WHERE a.status = ANY($4)) AS done, count(*) FILTER (WHERE a.status = ANY($5)) AS ver,
  SUM((SELECT COALESCE(SUM(amount), 0) FROM activity_schedule_cost_line l WHERE l.activity_id = a.id))::bigint AS budget
  FROM linked k JOIN acts a ON a.id = k.id GROUP BY 1),
held AS (SELECT project_id, school_id FROM project_school_assignment
  UNION SELECT k.project_id, a.school_id FROM linked k JOIN acts a ON a.id = k.id WHERE a.school_id IS NOT NULL
    AND k.project_id NOT IN (SELECT project_id FROM project_school_assignment)),
ssa AS (SELECT h.project_id, avg(r.average_score) AS cur, avg(o.average_score) AS old
  FROM held h JOIN ssa_record r ON r.school_id = h.school_id AND r.fy = $6 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed'
  JOIN ssa_record o ON o.school_id = h.school_id AND o.fy = $7 AND o.deleted_at IS NULL AND o.verification_status = 'confirmed' GROUP BY 1)
SELECT p.id, p.name, COALESCE(p.code, ''), p.category, COALESCE(p.intervention, ''), COALESCE(w.planned, 0), COALESCE(w.done, 0), COALESCE(w.ver, 0),
  COALESCE(w.budget, 0), (SELECT count(*) FROM held h WHERE h.project_id = p.id), ssa.cur, ssa.old
 FROM project p LEFT JOIN work w ON w.project_id = p.id LEFT JOIN ssa ON ssa.project_id = p.id WHERE p.deleted_at IS NULL
 ORDER BY COALESCE(w.budget, 0) DESC, p.name, p.id`, d.args(completedWork, verifiedWork, d.latest, d.prev)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var p vpProject
		var cur, old *float64
		if err := rows.Scan(&p.id, &p.name, &p.code, &p.category, &p.intervention, &p.planned, &p.completed, &p.verified, &p.budget, &p.schools, &cur, &old); err != nil {
			return err
		}
		if cur != nil && old != nil {
			moved := roundAt(*cur-*old, 1)
			p.movement = &moved
		}
		d.projects = append(d.projects, p)
	}
	return rows.Err()
}

func (v VicePresident) readBudgets(ctx context.Context, d *vpFigures, now time.Time) error {
	b := &d.budgets
	b.annual, b.annualTotal = map[string]int{}, map[string]int64{}
	var first *time.Time
	if err := v.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE w), COALESCE(SUM(b.total_amount) FILTER (WHERE w), 0), min(b.submitted_at) FILTER (WHERE w),
 count(*) FILTER (WHERE w AND $2 - b.submitted_at >= interval '8 days'), count(*) FILTER (WHERE ok), COALESCE(SUM(b.total_amount) FILTER (WHERE ok), 0),
 count(*) FILTER (WHERE b.status = 'returned_by_rvp')
 FROM monthly_work_plan_budget b, LATERAL (SELECT b.status = 'submitted_to_rvp' AS w, b.status IN ('approved_by_rvp', 'sent_to_accountant', 'disbursed', 'closed') AS ok) x
 WHERE b.fy = $1 AND `+inRegion, d.fy, now).Scan(&b.waiting, &b.waitingTotal, &first, &b.late, &b.approved, &b.approvedTotal, &b.returned); err != nil {
		return err
	}
	if first != nil {
		b.oldest = int(now.Sub(*first).Hours() / 24)
	}
	rows, err := v.DB.Query(ctx, `SELECT b.status, count(*), COALESCE(SUM(b.total_amount), 0)::bigint FROM country_annual_budget b WHERE b.fy = $1 AND `+ownCountry+` GROUP BY 1`, d.fy)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		var total int64
		if err := rows.Scan(&status, &n, &total); err != nil {
			return err
		}
		b.annual[status], b.annualTotal[status] = n, total
	}
	return rows.Err()
}

func (v VicePresident) readDirectors(ctx context.Context, d *vpFigures, _ time.Time) error {
	rows, err := v.DB.Query(ctx, `SELECT COALESCE(u.name, '') FROM "user" u WHERE 'CountryDirector' = ANY(u.roles) AND u.status = 'active' AND u.deleted_at IS NULL
 AND ($1 = '' OR EXISTS (SELECT 1 FROM staff_profile sp WHERE sp.user_id = u.id AND sp.country = $1)) ORDER BY u.created_at DESC, u.id`, d.country)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		d.directors = append(d.directors, name)
	}
	return rows.Err()
}

// risks are the country's gaps with something in them, eight at most
// (operational_risks).
func (v VicePresident) risks(ctx context.Context, d *vpFigures) (*screensv1.PageBlock, error) {
	var noSSA, noVisit, noTraining, lowSSA, open int
	if err := v.DB.QueryRow(ctx, strings.Replace(acts, "WITH acts", operatingAs4+", acts", 1)+`
SELECT (SELECT count(*) FROM op WHERE NOT EXISTS (SELECT 1 FROM ssa_record r WHERE r.school_id = op.id AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.fy = $1)),
 (SELECT count(*) FROM op WHERE NOT EXISTS (SELECT 1 FROM acts WHERE acts.school_id = op.id AND acts.status = ANY($5) AND acts.activity_type = ANY($6))),
 (SELECT count(*) FROM op WHERE NOT EXISTS (SELECT 1 FROM acts WHERE acts.school_id = op.id AND acts.status = ANY($5) AND acts.activity_type = ANY($7))
   AND NOT EXISTS (SELECT 1 FROM acts JOIN cluster_activity_attendance t ON t.activity_id = acts.id AND t.attended WHERE t.school_id = op.id AND acts.status = ANY($5) AND acts.activity_type = ANY($7))),
 (SELECT count(DISTINCT r.school_id) FROM ssa_record r JOIN op ON op.id = r.school_id WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.fy = $8 AND r.average_score < 5),
 (SELECT count(*) FROM advance_request r JOIN acts ON acts.id = r.activity_id WHERE r.status = ANY($9) AND COALESCE(r.accounted_amount, 0) = 0)`,
		d.args(operatingState, completedWork, visitKinds, trainingKinds, d.latest, unaccounted)...).Scan(&noSSA, &noVisit, &noTraining, &lowSSA, &open); err != nil {
		return nil, err
	}
	weak := 0
	for _, p := range d.projects {
		if p.movement != nil && *p.movement <= 0 {
			weak++
		}
	}
	list := &screensv1.PageList{Title: "Operational Risk / Attention Needed", Empty: "No open operational risks in scope."}
	for _, r := range []struct {
		label, age string
		n          int
		tone       string
	}{{"No SSA Schools", "", noSSA, "alert"}, {"No Visit", "60+ days", noVisit, "caution"}, {"No Training", "90+ days", noTraining, "caution"},
		{"Low SSA (<5.0/10)", "", lowSSA, "caution"}, {"Evidence Pending", "", d.work.evidence, ""}, {"Activity SF ID Pending", "7+ days", d.work.unrecorded, "caution"},
		{"Verification Pending", "30+ days", d.work.awaitingIA, ""}, {"Finance Pending", "", d.work.unspent, ""}, {"Accountability Pending", "14+ days", open, ""},
		{"General Budget Approval Delayed", "7+ days", d.budgets.late, "alert"}, {"Projects Underperforming", "", weak, "caution"}} {
		if r.n == 0 || len(list.Items) == 8 {
			continue
		}
		item := &screensv1.PageListItem{Title: r.label, Count: count(r.n), Tone: r.tone}
		if r.age != "" {
			item.Lines = []string{r.age}
		}
		list.Items = append(list.Items, item)
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_List{List: list}}, nil
}

// roundAt is Python's round(v, places), which rounds the number as stored.
func roundAt(v float64, places int) float64 {
	r, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', places, 64), 64)
	return r
}
