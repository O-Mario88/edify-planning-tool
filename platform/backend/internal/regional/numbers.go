package regional

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/workcount"
)

// The region's numbers of one month, quarter or year beside its plan and the
// period before: visits, trainings, SSA and people reached (Edwin,
// 2026-12-30: "regional numbers, Training, SSA, Visits", "By month, quarter,
// year").

// A tally's period: a calendar month 1 to 12, a quarter of the fiscal year
// from 101 to 104, or the whole year.
const (
	quarterly = 100
	wholeYear = 200
)

// tally is one country's work in one period, by the day it was planned for,
// the SSAs dated and the school loans disbursed in it.
type tally struct {
	Country                      string
	Period                       int
	VisitsDue, TrainingsDue      int
	MeetingsDue, Due             int
	Planned, Done                int
	VisitsPlanned, Visits        int
	TrainingsPlanned, Trainings  int
	MeetingsPlanned, Meetings    int
	Schools, Verified, Confirmed int
	Teachers, Leaders, Lent      int64
	// What the work was planned to reach: schools with work or an SSA planned,
	// and the people a training's plan names.
	SchoolsPlanned, SchoolsDue   int
	AssessPlanned, AssessDue     int
	TeachersPlanned, TeachersDue int
	LeadersPlanned, LeadersDue   int
	// Scores is the sum of the confirmed SSAs' averages, so that countries and
	// months add up.
	Scores float64
}

func (t *tally) add(x tally) {
	t.VisitsDue += x.VisitsDue
	t.TrainingsDue += x.TrainingsDue
	t.MeetingsDue += x.MeetingsDue
	t.Due += x.Due
	t.Planned += x.Planned
	t.Done += x.Done
	t.VisitsPlanned += x.VisitsPlanned
	t.Visits += x.Visits
	t.TrainingsPlanned += x.TrainingsPlanned
	t.Trainings += x.Trainings
	t.MeetingsPlanned += x.MeetingsPlanned
	t.Meetings += x.Meetings
	t.Schools += x.Schools
	t.Verified += x.Verified
	t.Confirmed += x.Confirmed
	t.Teachers += x.Teachers
	t.Leaders += x.Leaders
	t.Lent += x.Lent
	t.SchoolsPlanned += x.SchoolsPlanned
	t.SchoolsDue += x.SchoolsDue
	t.AssessPlanned += x.AssessPlanned
	t.AssessDue += x.AssessDue
	t.TeachersPlanned += x.TeachersPlanned
	t.TeachersDue += x.TeachersDue
	t.LeadersPlanned += x.LeadersPlanned
	t.LeadersDue += x.LeadersDue
	t.Scores += x.Scores
}

// average is the mean score of the SSAs confirmed.
func (t tally) average() *float64 {
	if t.Confirmed == 0 {
		return nil
	}
	v := t.Scores / float64(t.Confirmed)
	return &v
}

// periods groups what has a country and a month by month, quarter and year.
// Each has its own row because a school reached in two months counts once in
// their quarter.
const (
	periodOf = `CASE WHEN GROUPING(m) = 0 THEN m WHEN GROUPING(((m + 2) % 12) / 3) = 0 THEN 101 + ((m + 2) % 12) / 3 ELSE 200 END AS period`
	periods  = `GROUPING SETS ((country, m), (country, ((m + 2) % 12) / 3), (country))`
)

// assessing are the kinds of activity that collect SSAs.
var assessing = []string{"baseline_ssa_visit", "school_visit_ssa_collection", "cluster_training_ssa_collection", "cluster_meeting_ssa_review", "partner_ssa_collection", "core_assessment_visit", "ssa_activity"}

// tallies are every month and quarter of a year and the year, by country.
func (s *Service) tallies(ctx context.Context, countries []string, fy string, today time.Time) ([]tally, error) {
	return cached(ctx, s, "tallies/"+today.Format(time.DateOnly)+"/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]tally, error) {
		from, to := yearDays(fy)
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 dated AS (SELECT w.*, COALESCE(EXTRACT(month FROM w.planned_date)::int, w.month) AS m, w.status = ANY($3::text[]) AS done, COALESCE(w.planned_date::date <= $10::date, false) AS due,
   x.trains AND x.per_school AS split, x.people, x.asked * COALESCE(x.teachers_per_school, 0) AS teachers_asked, x.asked * COALESCE(x.leaders_per_school, 0) AS leaders_asked,
   CASE WHEN x.assesses THEN w.school_id END AS assessed, CASE WHEN x.assesses AND w.school_id IS NULL THEN x.asked ELSE 0 END AS assessed_together
   FROM work w JOIN LATERAL (SELECT a.teachers_per_school, a.leaders_per_school, w.activity_type = ANY($5::text[]) AS trains, COALESCE(a.expected_participants, 0) AS people,
     COALESCE(a.teachers_per_school, 0) + COALESCE(a.leaders_per_school, 0) > 0 AS per_school, COALESCE(a.schools_invited, a.cluster_school_count_snapshot, CASE WHEN w.school_id IS NULL THEN 0 ELSE 1 END) AS asked,
     COALESCE(a.ssa_collection_expected, false) OR w.activity_type = ANY($11::text[]) AS assesses FROM activity a WHERE a.id = w.id) x ON true
   WHERE w.country = ANY($1::text[]) AND w.status <> ALL($4::text[]) AND COALESCE(EXTRACT(month FROM w.planned_date)::int, w.month) BETWEEN 1 AND 12),
 acts AS (SELECT country, `+periodOf+`, count(*) AS planned, count(*) FILTER (WHERE done) AS done,
   count(*) FILTER (WHERE activity_type = ANY($6::text[])) AS visits_planned, count(*) FILTER (WHERE done AND activity_type = ANY($6::text[])) AS visits,
   count(*) FILTER (WHERE activity_type = ANY($5::text[])) AS trainings_planned, count(*) FILTER (WHERE done AND activity_type = ANY($5::text[])) AS trainings,
   count(*) FILTER (WHERE `+workcount.Meeting("")+`) AS meetings_planned, count(*) FILTER (WHERE done AND `+workcount.Meeting("")+`) AS meetings,
   count(*) FILTER (WHERE due AND activity_type = ANY($6::text[])) AS visits_due, count(*) FILTER (WHERE due AND activity_type = ANY($5::text[])) AS trainings_due,
   count(*) FILTER (WHERE due AND `+workcount.Meeting("")+`) AS meetings_due, count(*) FILTER (WHERE due) AS due, count(DISTINCT school_id) FILTER (WHERE done) AS schools, count(*) FILTER (WHERE status = ANY($7::text[])) AS verified,
   count(DISTINCT school_id) AS schools_planned, count(DISTINCT school_id) FILTER (WHERE due) AS schools_due,
   count(DISTINCT assessed) + sum(assessed_together) AS assess_planned, count(DISTINCT assessed) FILTER (WHERE due) + COALESCE(sum(assessed_together) FILTER (WHERE due), 0) AS assess_due,
   sum(CASE WHEN split THEN teachers_asked ELSE people END) FILTER (WHERE activity_type = ANY($5::text[])) AS teachers_planned, sum(CASE WHEN split THEN teachers_asked ELSE people END) FILTER (WHERE due AND activity_type = ANY($5::text[])) AS teachers_due,
   sum(leaders_asked) FILTER (WHERE split) AS leaders_planned, sum(leaders_asked) FILTER (WHERE split AND due) AS leaders_due,
   sum(teachers_attended) FILTER (WHERE done AND activity_type = ANY($5::text[])) AS teachers, sum(leaders_attended) FILTER (WHERE done AND activity_type = ANY($5::text[])) AS leaders
  FROM dated GROUP BY `+periods+`),
 scored AS (SELECT DISTINCT ON (r.school_id) p.country, EXTRACT(month FROM r.date_of_ssa)::int AS m, r.average_score AS score FROM ssa_record r JOIN placed p ON p.id = r.school_id
   WHERE r.fy = $2 AND r.deleted_at IS NULL AND r.verification_status = 'confirmed' AND r.average_score IS NOT NULL ORDER BY r.school_id, r.date_of_ssa DESC, r.id),
 seen AS (SELECT country, `+periodOf+`, count(*) AS n, sum(score) AS scores FROM scored GROUP BY `+periods+`),
 out AS (SELECT p.country, EXTRACT(month FROM d.value_date)::int AS m, d.amount AS n FROM bt_loan_disbursement d JOIN bt_mfi_loan l ON l.id = d.loan_id AND l.deleted_at IS NULL JOIN placed p ON p.id = l.school_id
   WHERE d.value_date BETWEEN $8::date AND $9::date AND NOT EXISTS (SELECT 1 FROM bt_loan_disbursement_reversal r WHERE r.disbursement_id = d.id)),
 lent AS (SELECT country, `+periodOf+`, sum(n) AS n FROM out GROUP BY `+periods+`)
 SELECT country, period::int, COALESCE(a.visits_due, 0)::int, COALESCE(a.trainings_due, 0)::int, COALESCE(a.meetings_due, 0)::int, COALESCE(a.due, 0)::int, COALESCE(a.planned, 0)::int, COALESCE(a.done, 0)::int, COALESCE(a.visits_planned, 0)::int, COALESCE(a.visits, 0)::int, COALESCE(a.trainings_planned, 0)::int, COALESCE(a.trainings, 0)::int,
  COALESCE(a.meetings_planned, 0)::int, COALESCE(a.meetings, 0)::int, COALESCE(a.schools, 0)::int, COALESCE(a.verified, 0)::int, COALESCE(s.n, 0)::int, COALESCE(a.teachers, 0)::bigint, COALESCE(a.leaders, 0)::bigint,
  COALESCE(d.n, 0)::bigint, COALESCE(a.schools_planned, 0)::int, COALESCE(a.schools_due, 0)::int, COALESCE(a.assess_planned, 0)::int, COALESCE(a.assess_due, 0)::int,
  COALESCE(a.teachers_planned, 0)::int, COALESCE(a.teachers_due, 0)::int, COALESCE(a.leaders_planned, 0)::int, COALESCE(a.leaders_due, 0)::int, COALESCE(s.scores, 0)::float8
 FROM acts a FULL JOIN seen s USING (country, period) FULL JOIN lent d USING (country, period)`,
			countries, fy, rules.Delivered, rules.NotInPlan, rules.Training, rules.Visits, rules.Verified, from, to, today, assessing)
		if err != nil {
			return nil, fmt.Errorf("regional: reading the months' numbers: %w", err)
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tally])
		if err != nil {
			return nil, fmt.Errorf("regional: reading the months' numbers: %w", err)
		}
		return list, nil
	})
}

// number is one line of the page: what is counted, against what plan.
type number struct {
	label string
	// short heads the columns of a table with several of these beside each other.
	short string
	// plan, due and done are nil where nothing is planned.
	plan, due func(tally) int
	done      func(tally) *float64
	// score is an average, not a count.
	score bool
}

func counts(of func(tally) int) func(tally) *float64 {
	return func(t tally) *float64 { return ptr(float64(of(t))) }
}

// deeds are the activities, and reach what they reached.
var deeds = []number{
	{label: "School visits", short: "School visits", plan: func(t tally) int { return t.VisitsPlanned }, due: func(t tally) int { return t.VisitsDue }, done: counts(func(t tally) int { return t.Visits })},
	{label: "Trainings", short: "Trainings", plan: func(t tally) int { return t.TrainingsPlanned }, due: func(t tally) int { return t.TrainingsDue }, done: counts(func(t tally) int { return t.Trainings })},
	{label: "Cluster meetings", short: "Cluster meetings", plan: func(t tally) int { return t.MeetingsPlanned }, due: func(t tally) int { return t.MeetingsDue }, done: counts(func(t tally) int { return t.Meetings })},
	{label: "All activities", short: "All activities", plan: func(t tally) int { return t.Planned }, due: func(t tally) int { return t.Due }, done: counts(func(t tally) int { return t.Done })},
}

var reach = []number{
	{label: "Schools reached", short: "Schools reached", plan: func(t tally) int { return t.SchoolsPlanned }, due: func(t tally) int { return t.SchoolsDue }, done: counts(func(t tally) int { return t.Schools })},
	{label: "Teachers trained", short: "Teachers", plan: func(t tally) int { return t.TeachersPlanned }, due: func(t tally) int { return t.TeachersDue }, done: counts(func(t tally) int { return int(t.Teachers) })},
	{label: "School leaders trained", short: "School leaders", plan: func(t tally) int { return t.LeadersPlanned }, due: func(t tally) int { return t.LeadersDue }, done: counts(func(t tally) int { return int(t.Leaders) })},
	{label: "Schools with a confirmed SSA", short: "SSAs confirmed", plan: func(t tally) int { return t.AssessPlanned }, due: func(t tally) int { return t.AssessDue }, done: counts(func(t tally) int { return t.Confirmed })},
}

var numbers = slices.Concat(deeds, []number{{label: "Activities verified", done: counts(func(t tally) int { return t.Verified })}}, reach, []number{{label: "Average SSA score", done: tally.average, score: true}})

// pair is what was planned and what was achieved, with its part of the plan.
// Nothing can be achieved in a period that has not begun.
func (n number) pair(t tally, begun bool) (string, string) {
	planned, done := none, none
	if n.plan != nil {
		planned = big(int64(n.plan(t)))
	}
	if v := n.done(t); begun && v != nil {
		done = n.say(v)
		if n.plan != nil {
			done = withPart(int(*v), n.plan(t))
		}
	}
	return planned, done
}

// pairs heads two columns for each number.
func pairs(list []number) ([]*screensv1.PageColumn, []*screensv1.PageColumnGroup) {
	columns, groups := []*screensv1.PageColumn{}, []*screensv1.PageColumnGroup{{Span: 1}}
	for _, n := range list {
		columns, groups = append(columns, num("Planned"), num("Achieved")), append(groups, &screensv1.PageColumnGroup{Label: n.short, Span: 2})
	}
	return columns, groups
}

func (n number) say(v *float64) string {
	if v == nil {
		return none
	}
	if n.score {
		return decimal2(v)
	}
	return big(int64(*v))
}

// span is the period being read.
type span struct {
	// kind is month, quarter or year; at its place in the year, from 0.
	kind string
	at   int
	// starts and ends are its days; name says it.
	starts, ends time.Time
	name         string
}

var spans = desk.Choices{{"month", "Month"}, {"quarter", "Quarter"}, {"year", "Year"}}

// months are how many a period lasts.
func (p span) months() int { return map[string]int{"month": 1, "quarter": 3, "year": 12}[p.kind] }

// key is the period's own tallies.
func (p span) key() int {
	switch p.kind {
	case "month":
		return (p.at+9)%12 + 1
	case "quarter":
		return quarterly + 1 + p.at
	}
	return wholeYear
}

func spanOf(kind string, at int, fy string) span {
	from, _ := yearDays(fy)
	p := span{kind: kind, at: at}
	p.starts = from.AddDate(0, at*p.months(), 0)
	p.ends = p.starts.AddDate(0, p.months(), -1)
	switch kind {
	case "month":
		p.name = p.starts.Format("January 2006")
	case "quarter":
		p.name = "Quarter " + strconv.Itoa(at+1) + ", FY" + fy
	default:
		p.name = "FY" + fy
	}
	return p
}

// readSpan is the period asked for, else the last one of its kind that is
// over in the year, else the first.
func (v *view) readSpan() span {
	kind := v.query.Get("period")
	if !spans.Has(kind) {
		kind = "month"
	}
	if kind == "year" {
		return spanOf(kind, 0, v.fy)
	}
	n, err := strconv.Atoi(v.query.Get(kind))
	last := map[string]int{"month": 12, "quarter": 4}[kind]
	if err == nil && n >= 1 && n <= last {
		if kind == "month" {
			return spanOf(kind, place(n), v.fy)
		}
		return spanOf(kind, n-1, v.fy)
	}
	out := spanOf(kind, 0, v.fy)
	for i := 1; i < last; i++ {
		if p := spanOf(kind, i, v.fy); p.ends.Before(v.today) {
			out = p
		}
	}
	return out
}

// spanFilters choose the kind of period and the period.
func (v *view) spanFilters(p span) []*screensv1.PageFilter {
	kind := &screensv1.PageFilter{Name: "period", Label: "Show", Value: p.kind}
	for _, x := range spans {
		kind.Options = append(kind.Options, &screensv1.PageFilterOption{Value: x[0], Label: "By " + strings.ToLower(x[1])})
	}
	if p.kind == "year" {
		return []*screensv1.PageFilter{kind}
	}
	which := &screensv1.PageFilter{Name: p.kind, Label: spans.Label(p.kind)}
	for i := range 12 / p.months() {
		x := spanOf(p.kind, i, v.fy)
		value := strconv.Itoa(i + 1)
		if p.kind == "month" {
			value = strconv.Itoa(x.key())
		}
		if i == p.at {
			which.Value = value
		}
		which.Options = append(which.Options, &screensv1.PageFilterOption{Value: value, Label: x.name})
	}
	return []*screensv1.PageFilter{kind, which}
}

// byPeriod adds the countries' tallies up, by period.
func byPeriod(list []tally) map[int]tally {
	out := map[int]tally{}
	for _, t := range list {
		sum := out[t.Period]
		sum.add(t)
		out[t.Period] = sum
	}
	return out
}

// earlier is the period before, which for a year's first is in the year
// before.
func (v *view) earlier(p span) span {
	if p.kind != "year" && p.at > 0 {
		return spanOf(p.kind, p.at-1, v.fy)
	}
	return spanOf(p.kind, 12/p.months()-1, yearBefore(v.fy))
}

// before is the region's tally of the period before.
func (v *view) before(p span, year map[int]tally) (tally, error) {
	if p.kind != "year" && p.at > 0 {
		return year[v.earlier(p).key()], nil
	}
	list, err := v.s.tallies(v.ctx, v.ids(), yearBefore(v.fy), v.today)
	if err != nil {
		return tally{}, err
	}
	return byPeriod(list)[v.earlier(p).key()], nil
}

// numbersPage is /regional/numbers.
func (v *view) numbersPage([]string) (*screensv1.GetPageResponse, error) {
	list, err := v.s.tallies(v.ctx, v.ids(), v.fy, v.today)
	if err != nil {
		return nil, err
	}
	p, year := v.readSpan(), byPeriod(list)
	earlier, err := v.before(p, year)
	if err != nil {
		return nil, err
	}
	now := year[p.key()]
	running := !p.starts.After(v.today) && !p.ends.Before(v.today)
	word := strings.ToLower(spans.Label(p.kind))

	columns := []*screensv1.PageColumn{col("What"), num("Planned")}
	if running {
		columns = append(columns, num("Due by today"))
	}
	columns = append(columns, num("Achieved"), num("Planned"), num("Achieved"), num("Change"))
	groups := []*screensv1.PageColumnGroup{{Span: 1}, {Label: p.name, Span: int32(len(columns) - 4)}, {Label: v.earlier(p).name, Span: 2}, {Span: 1}}
	if p.kind != "year" {
		columns, groups = append(columns, num("Planned"), num("Achieved")), append(groups, &screensv1.PageColumnGroup{Label: "Year, FY" + v.fy, Span: 2})
	}
	begun := !p.starts.After(v.today)
	lines := []*screensv1.PageRow{}
	for _, n := range numbers {
		planned, done := n.pair(now, begun)
		r := row(&screensv1.PageCell{Text: n.label, Strong: true}, cell(planned))
		if running {
			due := none
			if n.due != nil {
				due = big(int64(n.due(now)))
			}
			r.Cells = append(r.Cells, cell(due))
		}
		part := cell(done)
		if n.plan != nil && begun && !running {
			part.Tone = tone(share(int(*n.done(now)), n.plan(now)))
		}
		planned, done = n.pair(earlier, true)
		moved := cell(none)
		if is, was := n.done(now), n.done(earlier); begun && is != nil && was != nil {
			moved = cell(steps(int64(*is - *was)))
			if n.score {
				moved = changed(ptr(*is - *was))
			}
		}
		r.Cells = append(r.Cells, part, cell(planned), cell(done), moved)
		if p.kind != "year" {
			planned, done = n.pair(year[wholeYear], true)
			r.Cells = append(r.Cells, cell(planned), cell(done))
		}
		lines = append(lines, r)
	}
	head := table(p.name, "", columns, lines)
	head.GetTable().Groups = groups
	head.GetTable().Footnote = "Work counts in the " + word + " it was planned for, an SSA by its date. A school reached twice in the " + word + " counts once. The percentage is of what was planned, and passes 100% when more was done. " + plansOf
	if running {
		head.GetTable().Footnote = "This " + word + " is not over. " + head.GetTable().Footnote
	}
	countries, err := v.numbersByCountry(p, list)
	if err != nil {
		return nil, err
	}

	h := v.header("Regional Numbers", "Visits, trainings, SSA and people reached, by month, quarter or year.")
	return v.answer(h, append([]*screensv1.PageBlock{v.filters(true, v.spanFilters(p)...), strip("",
		metric("School visits", withPart(now.Visits, now.VisitsPlanned), count(now.VisitsPlanned)+" planned", ""), metric("Trainings", withPart(now.Trainings, now.TrainingsPlanned), count(now.TrainingsPlanned)+" planned", ""),
		metric("Teachers and leaders trained", big(now.Teachers+now.Leaders), "Attendances", ""), metric("Schools with a confirmed SSA", count(now.Confirmed), "Average "+decimal2(now.average()), ""),
		metric("Schools reached", count(now.Schools), count(year[wholeYear].Schools)+" in the year", ""))},
		slices.Concat([]*screensv1.PageBlock{head}, countries, v.course(p, year), []*screensv1.PageBlock{v.elsewhereToRead()})...)...), nil
}

// plansOf says what the plan of people and of SSAs is.
const plansOf = "The plan of teachers and leaders is the number per school times the schools invited; a training planned with one total counts it under teachers. The plan of SSAs is the schools with a visit or training that collects one."

// numbersByCountry puts the countries beside each other in one period: what
// was done, then what it reached.
func (v *view) numbersByCountry(p span, list []tally) ([]*screensv1.PageBlock, error) {
	mine := map[string]tally{}
	for _, t := range list {
		if t.Period == p.key() {
			mine[t.Country] = t
		}
	}
	purse, lends := map[string]Money{}, v.may(orgstructure.Business)
	if lends {
		var err error
		if purse, err = v.s.money(v.ctx, v.ids(), v.fy); err != nil {
			return nil, err
		}
	}
	draw := func(title string, of []number, more []*screensv1.PageColumn, rest func(string, tally) []*screensv1.PageCell) *screensv1.PageBlock {
		columns, groups := pairs(of)
		columns = append(append([]*screensv1.PageColumn{col("Country")}, columns...), more...)
		if len(more) > 0 {
			groups = append(groups, &screensv1.PageColumnGroup{Span: int32(len(more))})
		}
		rows := []*screensv1.PageRow{}
		for _, c := range v.countries {
			first := link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code)))
			if v.s.elsewhere(c) {
				rows = append(rows, blank(first, len(columns)))
				continue
			}
			t, r := mine[c.ID], row(first)
			for _, n := range of {
				planned, done := n.pair(t, !p.starts.After(v.today))
				r.Cells = append(r.Cells, cell(planned), cell(done))
			}
			if rest != nil {
				r.Cells = append(r.Cells, rest(c.ID, t)...)
			}
			rows = append(rows, r)
		}
		out := table(title+", "+p.name, "No country in this region yet.", columns, rows)
		out.GetTable().Groups = groups
		return out
	}
	more := []*screensv1.PageColumn{num("Average SSA")}
	if lends {
		more = append(more, num("Loan amount disbursed"))
	}
	reached := draw("Schools, people and SSA by country", reach, more, func(id string, t tally) []*screensv1.PageCell {
		out := []*screensv1.PageCell{cell(decimal2(t.average()))}
		if lends {
			out = append(out, cell(money(purse[id].Currency, t.Lent)))
		}
		return out
	})
	reached.GetTable().Footnote = "Teachers and leaders are attendances at trainings on staff plans; online sessions are on Teacher Online Learning."
	if lends {
		reached.GetTable().Footnote += " Loan amount disbursed is what lenders paid out to schools, without reversed payments. No plan is recorded for it."
	}
	return []*screensv1.PageBlock{draw("Activities by country", deeds, nil, nil), reached}, nil
}

// course is the year month by month, or quarter by quarter, with the year.
func (v *view) course(p span, year map[int]tally) []*screensv1.PageBlock {
	kind, title := "month", "month by month"
	if p.kind != "month" {
		kind, title = "quarter", "quarter by quarter"
	}
	list := []span{}
	for i := range 12 / (span{kind: kind}).months() {
		list = append(list, spanOf(kind, i, v.fy))
	}
	list = append(list, spanOf("year", 0, v.fy))
	draw := func(name string, of []number, scored bool) *screensv1.PageBlock {
		columns, groups := pairs(of)
		columns = append([]*screensv1.PageColumn{col(spans.Label(kind))}, columns...)
		if scored {
			columns, groups = append(columns, num("Average SSA")), append(groups, &screensv1.PageColumnGroup{Span: 1})
		}
		rows := []*screensv1.PageRow{}
		for _, x := range list {
			first := cell(x.starts.Format("January"))
			switch x.kind {
			case "quarter":
				first = cell("Q" + strconv.Itoa(x.at+1) + " " + x.starts.Format("Jan") + "–" + x.ends.Format("Jan"))
			case "year":
				first = &screensv1.PageCell{Text: "Year", Strong: true}
			}
			t, r := year[x.key()], row(first)
			for _, n := range of {
				planned, done := n.pair(t, !x.starts.After(v.today))
				r.Cells = append(r.Cells, cell(planned), cell(done))
			}
			if scored {
				r.Cells = append(r.Cells, cell(decimal2(t.average())))
			}
			rows = append(rows, r)
		}
		out := table(name+" "+title+", FY"+v.fy, "", columns, rows)
		out.GetTable().Groups = groups
		return out
	}
	return []*screensv1.PageBlock{draw("Activities", deeds, false), draw("Schools, people and SSA", reach, true)}
}

// steps is a change of a count with its sign.
func steps(n int64) string {
	switch {
	case n > 0:
		return "+" + big(n)
	case n < 0:
		return "−" + big(-n)
	}
	return "0"
}

// elsewhereToRead links the figures by month, quarter and year that other
// pages keep.
func (v *view) elsewhereToRead() *screensv1.PageBlock {
	if !v.leads() {
		return nil
	}
	links := &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "Every target area by period", Href: "/team-performance"}, {Text: "SSA by area", Href: v.at(Root+"/programs", "part", "schools")}, {Text: "What changed in schools", Href: v.at(Root + "/impact")},
		{Text: "Online teacher training", Href: "/teacher-learning/dashboard"}, {Text: "Loans", Href: v.at(Root + "/business-transformation")}, {Text: "EdTech", Href: v.at(Root + "/edtech")}, {Text: "Budgets", Href: v.at(Root + "/budget")}}}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "More numbers", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: links}}}}}}
}
