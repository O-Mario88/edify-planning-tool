package regional

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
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

// tallies are every month and quarter of a year and the year, by country.
func (s *Service) tallies(ctx context.Context, countries []string, fy string, today time.Time) ([]tally, error) {
	return cached(ctx, s, "tallies/"+today.Format(time.DateOnly)+"/"+fy+"/"+strings.Join(countries, ","), func(ctx context.Context) ([]tally, error) {
		from, to := yearDays(fy)
		rows, err := s.db.Query(ctx, `WITH `+work+`,
 dated AS (SELECT w.*, COALESCE(EXTRACT(month FROM w.planned_date)::int, w.month) AS m, w.status = ANY($3::text[]) AS done, COALESCE(w.planned_date::date <= $10::date, false) AS due FROM work w
   WHERE w.country = ANY($1::text[]) AND w.status <> ALL($4::text[]) AND COALESCE(EXTRACT(month FROM w.planned_date)::int, w.month) BETWEEN 1 AND 12),
 acts AS (SELECT country, `+periodOf+`, count(*) AS planned, count(*) FILTER (WHERE done) AS done,
   count(*) FILTER (WHERE activity_type = ANY($6::text[])) AS visits_planned, count(*) FILTER (WHERE done AND activity_type = ANY($6::text[])) AS visits,
   count(*) FILTER (WHERE activity_type = ANY($5::text[])) AS trainings_planned, count(*) FILTER (WHERE done AND activity_type = ANY($5::text[])) AS trainings,
   count(*) FILTER (WHERE activity_type = 'cluster_meeting') AS meetings_planned, count(*) FILTER (WHERE done AND activity_type = 'cluster_meeting') AS meetings,
   count(*) FILTER (WHERE due AND activity_type = ANY($6::text[])) AS visits_due, count(*) FILTER (WHERE due AND activity_type = ANY($5::text[])) AS trainings_due,
   count(*) FILTER (WHERE due AND activity_type = 'cluster_meeting') AS meetings_due, count(*) FILTER (WHERE due) AS due, count(DISTINCT school_id) FILTER (WHERE done) AS schools, count(*) FILTER (WHERE status = ANY($7::text[])) AS verified,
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
  COALESCE(d.n, 0)::bigint, COALESCE(s.scores, 0)::float8
 FROM acts a FULL JOIN seen s USING (country, period) FULL JOIN lent d USING (country, period)`,
			countries, fy, rules.Delivered, rules.NotInPlan, rules.Training, rules.Visits, rules.Verified, from, to, today)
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
	// plan, due and done are nil where nothing is planned.
	plan, due func(tally) int
	done      func(tally) *float64
	// score is an average, not a count.
	score bool
}

func counts(of func(tally) int) func(tally) *float64 {
	return func(t tally) *float64 { return ptr(float64(of(t))) }
}

var numbers = []number{
	{label: "School visits", plan: func(t tally) int { return t.VisitsPlanned }, due: func(t tally) int { return t.VisitsDue }, done: counts(func(t tally) int { return t.Visits })},
	{label: "Trainings", plan: func(t tally) int { return t.TrainingsPlanned }, due: func(t tally) int { return t.TrainingsDue }, done: counts(func(t tally) int { return t.Trainings })},
	{label: "Cluster meetings", plan: func(t tally) int { return t.MeetingsPlanned }, due: func(t tally) int { return t.MeetingsDue }, done: counts(func(t tally) int { return t.Meetings })},
	{label: "All activities", plan: func(t tally) int { return t.Planned }, due: func(t tally) int { return t.Due }, done: counts(func(t tally) int { return t.Done })},
	{label: "Activities verified", done: counts(func(t tally) int { return t.Verified })},
	{label: "Schools reached", done: counts(func(t tally) int { return t.Schools })},
	{label: "Teachers trained", done: counts(func(t tally) int { return int(t.Teachers) })},
	{label: "School leaders trained", done: counts(func(t tally) int { return int(t.Leaders) })},
	{label: "Schools with a confirmed SSA", done: counts(func(t tally) int { return t.Confirmed })},
	{label: "Their average SSA score", done: tally.average, score: true},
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

// before is the region's tally of the period before, which for a year's first
// is in the year before.
func (v *view) before(p span, year map[int]tally) (tally, error) {
	if p.kind != "year" && p.at > 0 {
		return year[spanOf(p.kind, p.at-1, v.fy).key()], nil
	}
	fy := yearBefore(v.fy)
	list, err := v.s.tallies(v.ctx, v.ids(), fy, v.today)
	if err != nil {
		return tally{}, err
	}
	return byPeriod(list)[spanOf(p.kind, 12/p.months()-1, fy).key()], nil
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
	columns = append(columns, num("Done"), num("Of the plan"), num(desk.Upper1(word)+" before"), num("Change"))
	if _, ends := yearDays(v.fy); p.kind != "year" {
		columns = append(columns, num(map[bool]string{true: "Year", false: "Year so far"}[v.today.After(ends)]))
	}
	lines := []*screensv1.PageRow{}
	for _, n := range numbers {
		done, was := n.done(now), n.done(earlier)
		r := row(&screensv1.PageCell{Text: n.label, Strong: true})
		planned, due, part := none, none, cell(none)
		if n.plan != nil {
			planned, due = count(n.plan(now)), count(n.due(now))
			pct := share(int(*done), n.plan(now))
			part = cell(percent(pct))
			if !running {
				part.Tone = tone(pct)
			}
		}
		r.Cells = append(r.Cells, cell(planned))
		if running {
			r.Cells = append(r.Cells, cell(due))
		}
		moved := cell(none)
		if done != nil && was != nil {
			moved = cell(steps(int64(*done - *was)))
			if n.score {
				moved = changed(ptr(*done - *was))
			}
		}
		r.Cells = append(r.Cells, cell(n.say(done)), part, cell(n.say(was)), moved)
		if p.kind != "year" {
			r.Cells = append(r.Cells, cell(n.say(n.done(year[wholeYear]))))
		}
		lines = append(lines, r)
	}
	head := table(p.name, "", columns, lines)
	head.GetTable().Footnote = "Work counts in the " + word + " it was planned for, an SSA by its date. A school reached twice in the " + word + " counts once."
	if running {
		head.GetTable().Footnote = "This " + word + " is not over. " + head.GetTable().Footnote
	}
	countries, err := v.numbersByCountry(p, list)
	if err != nil {
		return nil, err
	}

	h := v.header("Regional Numbers", "Visits, trainings, SSA and people reached, by month, quarter or year.")
	return v.answer(h, v.filters(true, v.spanFilters(p)...), strip("",
		metric("School visits", of(now.Visits, now.VisitsPlanned), partOf(now.Visits, now.VisitsPlanned), ""), metric("Trainings", of(now.Trainings, now.TrainingsPlanned), partOf(now.Trainings, now.TrainingsPlanned), ""),
		metric("Teachers and leaders trained", big(now.Teachers+now.Leaders), "Attendances", ""), metric("Schools with a confirmed SSA", count(now.Confirmed), "Average "+decimal2(now.average()), ""),
		metric("Schools reached", count(now.Schools), count(year[wholeYear].Schools)+" in the year", "")),
		head, countries, v.course(p, year), v.elsewhereToRead()), nil
}

// partOf says how much of a plan is done.
func partOf(done, planned int) string {
	if planned == 0 {
		return "None planned"
	}
	return percent(share(done, planned)) + " of the plan"
}

// numbersByCountry puts the countries beside each other in one period.
func (v *view) numbersByCountry(p span, list []tally) (*screensv1.PageBlock, error) {
	mine := map[string]tally{}
	for _, t := range list {
		if t.Period == p.key() {
			mine[t.Country] = t
		}
	}
	columns := []*screensv1.PageColumn{col("Country"), num("Visits"), num("Trainings"), num("Cluster meetings"), num("Schools reached"), num("Teachers"), num("Leaders"), num("SSAs confirmed"), num("Average SSA")}
	purse, lends := map[string]Money{}, v.may(orgstructure.Business)
	if lends {
		var err error
		if purse, err = v.s.money(v.ctx, v.ids(), v.fy); err != nil {
			return nil, err
		}
		columns = append(columns, num("Loan amount disbursed"))
	}
	rows := []*screensv1.PageRow{}
	for _, c := range v.countries {
		first := link(c.Name, v.at(Root+"/countries/"+strings.ToLower(c.Code)))
		if v.s.elsewhere(c) {
			rows = append(rows, blank(first, len(columns)))
			continue
		}
		t := mine[c.ID]
		r := row(first, cell(of(t.Visits, t.VisitsPlanned)), cell(of(t.Trainings, t.TrainingsPlanned)), cell(of(t.Meetings, t.MeetingsPlanned)), cell(count(t.Schools)), cell(big(t.Teachers)), cell(big(t.Leaders)), cell(count(t.Confirmed)), cell(decimal2(t.average())))
		if lends {
			r.Cells = append(r.Cells, cell(money(purse[c.ID].Currency, t.Lent)))
		}
		rows = append(rows, r)
	}
	out := table("By country, "+p.name, "No country in this region yet.", columns, rows)
	out.GetTable().Footnote = "Visits, trainings and meetings: done of planned. Loan amount disbursed is what lenders paid out to schools, without reversed payments. Teachers and leaders are attendances at trainings on staff plans; online sessions are on Teacher Online Learning."
	return out, nil
}

// course is the year's done work side by side: its months, or its quarters
// and the year.
func (v *view) course(p span, year map[int]tally) *screensv1.PageBlock {
	kind, title := "month", "Month by month, FY"+v.fy
	if p.kind != "month" {
		kind, title = "quarter", "Quarter by quarter, FY"+v.fy
	}
	columns, list := []*screensv1.PageColumn{col("Done")}, []span{}
	for i := range 12 / (span{kind: kind}).months() {
		x := spanOf(kind, i, v.fy)
		list = append(list, x)
		if kind == "month" {
			columns = append(columns, num(monthNames[i]))
		} else {
			columns = append(columns, num("Q"+strconv.Itoa(i+1)+" "+x.starts.Format("Jan")+"–"+x.ends.Format("Jan")))
		}
	}
	list, columns = append(list, spanOf("year", 0, v.fy)), append(columns, num("Year"))
	rows := []*screensv1.PageRow{}
	for _, n := range numbers {
		r := row(&screensv1.PageCell{Text: n.label, Strong: true})
		for _, x := range list {
			if x.starts.After(v.today) {
				r.Cells = append(r.Cells, cell(none))
				continue
			}
			r.Cells = append(r.Cells, cell(n.say(n.done(year[x.key()]))))
		}
		rows = append(rows, r)
	}
	return table(title, "", columns, rows)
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
