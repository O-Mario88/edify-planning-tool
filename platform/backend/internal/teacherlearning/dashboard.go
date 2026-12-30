package teacherlearning

import (
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/meetings"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Totals are teacher online learning over some places: each teacher and each
// school counted once, however many courses.
type Totals struct {
	Registered, Approved, Onboarded, Started, Active, Unknown, Completed, Certified int
	Schools, Prospects                                                              int
	Learners                                                                        int
}

// teachersIn counts teachers, not registrations, in a state.
func teachersIn(state string) string {
	return `(count(DISTINCT a.teacher_id) FILTER (WHERE ` + learnerstate.Of(state) + `))::int`
}

// totalsSQL counts the applications a condition picks (a, t, w, s and p). The
// learners are those of schools with a teacher onboarded, each school once.
func totalsSQL(where string) string {
	return `WITH x AS (SELECT a.*, w.school_id AS at_school, w.prospect_id AS at_prospect FROM ` + from + ` WHERE ` + where + `)
 SELECT ` + strings.Join([]string{teachersIn("registered"), teachersIn("approved"), teachersIn("onboarded"), teachersIn("started"), teachersIn("active"), teachersIn("unknown"), teachersIn("completed"), teachersIn("certified")}, ", ") + `,
 (count(DISTINCT a.at_school) FILTER (WHERE ` + learnerstate.Of("registered") + `))::int, (count(DISTINCT a.at_prospect) FILTER (WHERE a.at_school IS NULL AND ` + learnerstate.Of("registered") + `))::int,
 COALESCE((SELECT sum(z.enrollment) FROM school z WHERE z.id IN (SELECT a.at_school FROM x a WHERE ` + learnerstate.Of("onboarded") + `)), 0)::int FROM x a`
}

func (v *view) totals(w where) (Totals, error) {
	out, err := rowsOf[Totals](v.ctx, v.s.DB, "counting the learning", totalsSQL(w.sql()), w.args...)
	if err != nil || len(out) == 0 {
		return Totals{}, err
	}
	return out[0], nil
}

// yearly is what the dashboard and the analytics count: who registered in
// the chosen fiscal year.
func (v *view) yearly() where {
	from, until := v.span()
	w := where{}
	v.scope(&w)
	w.and("a.created_at >= %s", from)
	w.and("a.created_at < %s", until)
	return w
}

func (v *view) dashboard(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) > 0 {
		return nil, gone()
	}
	t, err := v.totals(v.yearly())
	if err != nil {
		return nil, err
	}
	years, err := v.distantYears()
	if err != nil {
		return nil, err
	}
	for _, y := range years {
		t.add(y)
	}
	regs := v.queue
	strip := regional.Strip("", regional.MetricOf("Teachers registered", regional.Count(t.Registered), "FY"+v.fy, v.at("/teachers")), regional.MetricOf("Teachers onboarded", regional.Of(t.Onboarded, t.Approved), "Of those approved", regs("tab", "onboarding", "step", "enrolled")),
		regional.MetricOf("Active teachers", regional.Count(t.Active), regional.Plural(t.Unknown, "has no recent data", "have no recent data"), regs("tab", "progress", "state", "active")), regional.MetricOf("Teachers completed", regional.Count(t.Completed), regional.Plural(t.Certified, "certificate", "certificates"), regs("tab", "progress", "state", "completed")),
		regional.MetricOf("Schools represented", regional.Count(t.Schools+t.Prospects), regional.Count(t.Schools)+" in Edify, "+regional.Count(t.Prospects)+" not", v.at("/schools")), regional.MetricOf("Students potentially reached", regional.Count(t.Learners), "Enrollment of schools with a teacher onboarded", v.at("/schools")))
	blocks := []*screensv1.PageBlock{v.filters(v.year()), strip}
	if words := v.unheard(years); words != "" {
		blocks = append(blocks, regional.Note(words))
	}
	add := func(b *screensv1.PageBlock, err error) error {
		if err == nil && b != nil {
			blocks = append(blocks, b)
		}
		return err
	}
	owed, err := v.owed()
	if err != nil {
		return nil, err
	}
	blocks = append(blocks, owed, regional.Bars("Registration to certificate", "Teachers who registered in FY"+v.fy, []string{"Registered", "Approved", "Onboarded", "Started", "Completed", "Certified"}, regional.Series("Teachers", []float64{float64(t.Registered), float64(t.Approved), float64(t.Onboarded), float64(t.Started), float64(t.Completed), float64(t.Certified)})))
	if err := add(v.coursePerformance()); err != nil {
		return nil, err
	}
	if err := add(v.meetingPerformance()); err != nil {
		return nil, err
	}
	if len(v.places) > 1 {
		if err := add(v.countryPerformance()); err != nil {
			return nil, err
		}
	}
	if err := add(v.completionTrend()); err != nil {
		return nil, err
	}
	soon, err := v.soon()
	if err != nil {
		return nil, err
	}
	h := v.header("Teacher Learning Dashboard", "Who learns online, how far they are, and what waits for somebody.")
	if len(v.managed()) > 0 {
		h.Actions = append(h.Actions, desk.Button("Add recommendation", regional.Root+"/recommendations/new", false))
	}
	return answer(h, append(blocks, soon, v.others())...), nil
}

// owed is what waits for somebody, with where to do it.
func (v *view) owed() (*screensv1.PageBlock, error) {
	rows := []*screensv1.PageRow{}
	count := func(what, who, href, from string, w where) error {
		n := 0
		if err := v.s.DB.QueryRow(v.ctx, `SELECT count(*)::int FROM `+from+` WHERE `+w.sql(), w.args...).Scan(&n); err != nil {
			return fail("counting what waits", err)
		}
		if n > 0 {
			rows = append(rows, regional.RowOf(regional.Link(what, href), regional.Cell(regional.Count(n)), regional.Cell(who)))
		}
		return nil
	}
	of := func(sql string) where {
		w := where{}
		v.scope(&w)
		w.list = append(w.list, "("+sql+")")
		return w
	}
	const manager = "Teacher Online Learning Manager"
	for _, x := range []struct{ what, who, href, from, sql string }{
		{"Registrations to decide", manager, v.queue(), from, `a.status IN ('received', 'review')`},
		{"Approved, waiting for TalentLMS onboarding", manager, v.queue("tab", "onboarding"), from, learnerstate.Of("waiting")},
		{"Teachers who need support", manager, v.queue("tab", "progress", "state", "support"), from, `a.status = 'approved' AND ` + learnerstate.Of("support")},
		{"Completed, classroom not seen yet", "The school's CCEO", v.at("/monitoring", "tab", "classroom"), lookFrom, `o.state = 'wanted'`},
	} {
		if err := count(x.what, x.who, x.href, x.from, of(x.sql)); err != nil {
			return nil, err
		}
	}
	w := where{}
	v.prospectScope(&w)
	w.and("p.status IN ('identified', 'review', 'verification')")
	if err := count("Prospective schools to verify", "Impact Assessment", v.at("/schools", "tab", "prospects"), prospectFrom, w); err != nil {
		return nil, err
	}
	rows = append(rows, regional.RowOf(regional.Link("Every recommendation", v.at("/monitoring", "tab", "recommendations")), regional.Cell(""), regional.Cell("")))
	return regional.Table("Waiting for somebody", "", cols("What", "#How many", "Whose it is"), rows), nil
}

func (v *view) coursePerformance() (*screensv1.PageBlock, error) {
	w := v.yearly()
	n, err := v.funnelBy("k.id::text", w)
	if err != nil {
		return nil, err
	}
	learning, stopped := map[string]int{}, map[string]int{}
	now, err := v.s.DB.Query(v.ctx, `SELECT k.id::text, `+tally("active")+`, `+tally("inactive")+` FROM `+from+` WHERE `+w.sql()+` GROUP BY 1`, w.args...)
	if err != nil {
		return nil, fail("counting who is learning now", err)
	}
	var course string
	var active, idle int
	if _, err := pgx.ForEachRow(now, []any{&course, &active, &idle}, func() error { learning[course], stopped[course] = active, idle; return nil }); err != nil {
		return nil, fail("counting who is learning now", err)
	}
	targets, err := v.targets()
	if err != nil {
		return nil, err
	}
	years, err := v.distantYears()
	if err != nil {
		return nil, err
	}
	courses, err := rowsOf[struct{ ID, Name, Code string }](v.ctx, v.s.DB, "reading the courses", `SELECT id::text, name, code FROM teacher_learning.course WHERE active ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, k := range courses {
		f := n[k.ID]
		for _, y := range years {
			f.add(funnel(y.Courses[k.Code]))
		}
		rate := regional.Percent(regional.ShareOf(f.Completed, f.Onboarded))
		cells := append([]*screensv1.PageCell{regional.Link(k.Name, v.at("/courses/"+k.ID)), regional.Cell(regional.Count(targets[k.ID]))}, f.cells()...)
		rows = append(rows, regional.RowOf(append(cells, regional.Cell(rate), regional.Cell(regional.Count(learning[k.ID])), regional.Cell(regional.Count(stopped[k.ID])))...))
	}
	b := regional.Table("Course performance, FY"+v.fy, "No course is open for online learning yet.", cols("Course", "#Target", "#Registered", "#Approved", "#Onboarded", "#Started", "#Completed", "#Certified", "#Completion rate", "#Active now", "#Stopped"), rows)
	b.GetTable().Footnote = "Completion rate: of the teachers onboarded. Active and stopped are read from a progress report of the last 30 days; without one, a teacher is in neither."
	return b, nil
}

// funnelBy counts registrations by one of their parts.
func (v *view) funnelBy(by string, w where) (map[string]funnel, error) {
	rows, err := v.s.DB.Query(v.ctx, `SELECT `+by+`, `+funnelSQL+` FROM `+from+` WHERE `+w.sql()+` GROUP BY 1`, w.args...)
	if err != nil {
		return nil, fail("counting the registrations", err)
	}
	defer rows.Close()
	out := map[string]funnel{}
	for rows.Next() {
		var key string
		var f funnel
		if err := rows.Scan(append([]any{&key}, f.into()...)...); err != nil {
			return nil, fail("counting the registrations", err)
		}
		out[key] = f
	}
	return out, rows.Err()
}

// held are the region's meetings of the chosen year, each once however many
// countries it was for.
func (v *view) held() ([]meetings.Brief, error) {
	return meetings.Briefs(v.ctx, v.s.DB, ids(v.places), orgstructure.LearningMeetings+` AND s.fy = $2 AND s.status <> 'cancelled' AND EXISTS (SELECT 1 FROM org_structure.online_session_country kc WHERE kc.session_id = s.id AND kc.country_id::text = ANY($1)) ORDER BY s.starts_at, s.id`, v.fy)
}

func (v *view) meetingPerformance() (*screensv1.PageBlock, error) {
	list, err := v.held()
	if err != nil {
		return nil, err
	}
	type sum struct{ planned, done, invited, came, open int }
	by := map[string]*sum{}
	for _, m := range list {
		x := by[m.Kind]
		if x == nil {
			x = &sum{}
			by[m.Kind] = x
		}
		x.planned++
		x.open += m.Open
		if m.Status == "completed" {
			x.done++
			x.invited += m.Invited
			x.came += m.Came
		}
	}
	rows := []*screensv1.PageRow{}
	for _, k := range meetings.Kinds {
		if x := by[k[0]]; x != nil {
			rows = append(rows, regional.RowOf(v.gathering(k[1], "?kind="+k[0]), regional.Cell(regional.Count(x.planned)), regional.Cell(regional.Count(x.done)), regional.Cell(regional.Count(x.invited)), regional.Cell(regional.Count(x.came)), regional.Cell(regional.Percent(regional.ShareOf(x.came, x.invited))), regional.Cell(regional.Count(x.open))))
		}
	}
	return regional.Table("Meeting performance, FY"+v.fy, "No meeting is planned this year.", cols("Meeting", "#Planned", "#Completed", "#Invited to those", "#Attended", "#Attendance rate", "#Follow-ups open"), rows), nil
}

func (v *view) countryPerformance() (*screensv1.PageBlock, error) {
	n, err := v.funnelBy("a.country_id::text", v.yearly())
	if err != nil {
		return nil, err
	}
	years, err := v.distantYears()
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, p := range v.places {
		if y, ok := years[p.ID]; ok {
			f := n[p.ID]
			f.add(funnel(y.Learning))
			n[p.ID] = f
		}
		rows = append(rows, regional.RowOf(append([]*screensv1.PageCell{regional.Link(p.Name, v.dashboardAt()+"?country="+p.Code+"&fy="+v.fy)}, n[p.ID].cells()...)...))
	}
	return regional.Table("Country performance, FY"+v.fy, "", cols("Country", "#Registered", "#Approved", "#Onboarded", "#Started", "#Completed", "#Certified"), rows), nil
}

// completionTrend is registrations and completions, month by month of the
// fiscal year, each by the day it happened.
func (v *view) completionTrend() (*screensv1.PageBlock, error) {
	start, until := v.span()
	month := func(column string) (map[string]int, error) {
		w := where{}
		v.scope(&w)
		w.and("a.status NOT IN ('declined', 'withdrawn')")
		w.and(column+" >= %s", start)
		w.and(column+" < %s", until)
		type line struct {
			Month string
			N     int
		}
		list, err := rowsOf[line](v.ctx, v.s.DB, "reading the months", `SELECT to_char(`+column+`, 'YYYY-MM'), count(*)::int FROM `+from+` WHERE `+w.sql()+` GROUP BY 1`, w.args...)
		out := map[string]int{}
		for _, x := range list {
			out[x.Month] = x.N
		}
		return out, err
	}
	joined, err := month("a.created_at")
	if err != nil {
		return nil, err
	}
	done, err := month("a.completed_on::timestamp")
	if err != nil {
		return nil, err
	}
	names, a, b := []string{}, []float64{}, []float64{}
	for m := start; m.Before(until) && !m.After(v.now); m = m.AddDate(0, 1, 0) {
		names, a, b = append(names, m.Format("Jan")), append(a, float64(joined[m.Format("2006-01")])), append(b, float64(done[m.Format("2006-01")]))
	}
	return regional.Bars("Registrations and completions by month", "FY"+v.fy, names, regional.Series("Registrations", a), regional.Series("Completions", b)), nil
}

// soon are the next meetings.
func (v *view) soon() (*screensv1.PageBlock, error) {
	if len(v.region) == 0 {
		return nil, nil
	}
	list, err := meetings.Briefs(v.ctx, v.s.DB, ids(v.places), orgstructure.LearningMeetings+` AND s.status = 'planned' AND s.starts_at > $2 AND s.starts_at < $3 AND EXISTS (SELECT 1 FROM org_structure.online_session_country kc WHERE kc.session_id = s.id AND kc.country_id::text = ANY($1)) ORDER BY s.starts_at, s.id LIMIT 8`, v.now, v.now.AddDate(0, 0, 30))
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, m := range list {
		rows = append(rows, regional.RowOf(v.gathering(m.Title, "/"+m.ID), regional.Cell(meetings.Kinds.Label(m.Kind)), regional.Cell(regional.When(&m.Starts)), regional.Cell(strings.Join(m.Countries, ", ")), regional.Cell(regional.Count(m.Invited)), regional.Cell(regional.Count(m.Yes))))
	}
	return regional.Table("Orientations and meetings in the next 30 days", "Nothing is planned in the next 30 days.", cols("Meeting", "Kind", "When", "Countries", "#Invited", "#Will attend"), rows), nil
}

func (v *view) analyticsPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) > 0 {
		return nil, gone()
	}
	h := v.header("Teacher Learning Analytics", "What teacher online learning adds up to, from the same records as every other page.")
	switch v.tab {
	case "courses":
		return v.courseAnalytics(h)
	case "countries":
		return v.countryAnalytics(h)
	}
	return v.impact(h)
}

// moved is how the schools of a course's teachers stood before and after.
type moved struct {
	Area          string
	Schools       int
	Before, After *float64
	Others        int
	OthersChange  *float64
}

// impact sets each course beside the SSA areas Impact Assessment confirmed
// for it: the last assessment before a school's first completion, and the
// latest since. Schools with nobody on the course stand beside them, so that
// a change everywhere is not read as the course's.
func (v *view) impact(h *screensv1.PageHeader) (*screensv1.GetPageResponse, error) {
	courses, err := rowsOf[course](v.ctx, v.s.DB, "reading the courses", courseSQL+`k.active ORDER BY k.name, k.id`)
	if err != nil {
		return nil, err
	}
	rows, waiting := []*screensv1.PageRow{}, []string{}
	for _, k := range courses {
		if k.ValidatedAt == nil || len(k.Interventions) == 0 {
			waiting = append(waiting, k.Name)
			continue
		}
		list, err := rowsOf[moved](v.ctx, v.s.DB, "reading the assessments", `WITH done AS (SELECT w.school_id, min(a.completed_on) AS since FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.teacher_school w ON w.teacher_id = a.teacher_id AND w.ends_on IS NULL AND w.school_id IS NOT NULL WHERE h.course_id::text = $1 AND a.completed_on IS NOT NULL AND a.country_id::text = ANY($2) GROUP BY 1),
 marks AS (SELECT r.school_id, r.date_of_ssa AS at, x.intervention, x.score FROM ssa_record r JOIN ssa_score x ON x.ssa_record_id = r.id AND x.intervention = ANY($3) WHERE r.deleted_at IS NULL AND r.verification_status = 'confirmed'),
 ours AS (SELECT i.area, d.school_id, (SELECT m.score FROM marks m WHERE m.school_id = d.school_id AND m.intervention = i.area AND m.at::date <= d.since ORDER BY m.at DESC LIMIT 1) AS before, (SELECT m.score FROM marks m WHERE m.school_id = d.school_id AND m.intervention = i.area AND m.at::date > d.since ORDER BY m.at DESC LIMIT 1) AS after FROM done d CROSS JOIN unnest($3::text[]) AS i(area)),
 start AS (SELECT min(since) AS since FROM done),
 others AS (SELECT i.area, z.school_id, (SELECT m.score FROM marks m, start WHERE m.school_id = z.school_id AND m.intervention = i.area AND m.at::date <= start.since ORDER BY m.at DESC LIMIT 1) AS before, (SELECT m.score FROM marks m, start WHERE m.school_id = z.school_id AND m.intervention = i.area AND m.at::date > start.since ORDER BY m.at DESC LIMIT 1) AS after
   FROM (SELECT DISTINCT m.school_id FROM marks m JOIN school s ON s.id = m.school_id AND s.closed_at IS NULL WHERE NOT EXISTS (SELECT 1 FROM done d WHERE d.school_id = m.school_id) AND `+country.SchoolIn("s", "$2::text[]")+`) z CROSS JOIN unnest($3::text[]) AS i(area))
 SELECT i.area, (SELECT count(*) FROM ours o WHERE o.area = i.area AND o.before IS NOT NULL AND o.after IS NOT NULL)::int, (SELECT avg(o.before) FROM ours o WHERE o.area = i.area AND o.after IS NOT NULL)::float8, (SELECT avg(o.after) FROM ours o WHERE o.area = i.area AND o.before IS NOT NULL)::float8,
  (SELECT count(*) FROM others o WHERE o.area = i.area AND o.before IS NOT NULL AND o.after IS NOT NULL)::int, (SELECT avg(o.after - o.before) FROM others o WHERE o.area = i.area)::float8 FROM unnest($3::text[]) AS i(area) ORDER BY 1`, k.ID, ids(v.places), k.Interventions)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			change := regional.Cell(regional.None)
			if x.Before != nil && x.After != nil {
				change = signed(*x.After - *x.Before)
			}
			others := regional.Cell(regional.None)
			if x.OthersChange != nil {
				others = signed(*x.OthersChange)
			}
			rows = append(rows, regional.RowOf(regional.Cell(k.Name), regional.Cell(areaWords(x.Area)), regional.Cell(regional.Count(x.Schools)), regional.Cell(regional.Decimal(x.Before)), regional.Cell(regional.Decimal(x.After)), change, others, regional.Cell(regional.Count(x.Others))))
		}
	}
	w := where{}
	v.scope(&w)
	w.and("o.state = 'done'")
	type seen struct {
		Course  string
		N, Good int
		Average *float64
	}
	practice, err := rowsOf[seen](v.ctx, v.s.DB, "reading the looks", `SELECT k.name, count(*)::int, (count(*) FILTER (WHERE o.rating >= 3))::int, avg(o.rating)::float8 FROM `+lookFrom+` WHERE `+w.sql()+` GROUP BY 1 ORDER BY 1`, w.args...)
	if err != nil {
		return nil, err
	}
	inClass := []*screensv1.PageRow{}
	for _, x := range practice {
		inClass = append(inClass, regional.RowOf(regional.Cell(x.Course), regional.Cell(regional.Count(x.N)), regional.Cell(regional.Of(x.Good, x.N)), regional.Cell(regional.Decimal(x.Average))))
	}
	var note *screensv1.PageBlock
	if len(waiting) > 0 {
		note = regional.Note("Impact Assessment has not confirmed the SSA areas of " + strings.Join(waiting, ", ") + ", so they are not compared yet.")
	}
	return answer(h, v.filters(), note, regional.Table("SSA before and after", "No course can be compared yet: it needs its SSA areas confirmed, and schools assessed since a teacher completed it.", cols("Course", "SSA area", "#Schools assessed twice", "#Before", "#After", "#Change", "#Change at other schools", "#Other schools"), rows),
		regional.Note("A difference beside other schools is a sign, not proof: schools with keen teachers may have grown anyway."), regional.Table("Seen in class", "No classroom has been seen yet.", cols("Course", "#Classrooms seen", "#Use it regularly", "#Average, of 4"), inClass)), nil
}

func signed(n float64) *screensv1.PageCell {
	text, tone := strconv.FormatFloat(n, 'f', 2, 64), "neutral"
	if n >= 0.005 {
		text, tone = "+"+text, "success"
	} else if n <= -0.005 {
		tone = "danger"
	}
	return regional.Badge(text, tone)
}

func areaWords(key string) string { return upper(strings.ReplaceAll(key, "_", " ")) }

func (v *view) courseAnalytics(h *screensv1.PageHeader) (*screensv1.GetPageResponse, error) {
	performance, err := v.coursePerformance()
	if err != nil {
		return nil, err
	}
	w := v.yearly()
	type line struct {
		Course           string
		Onboarded, Done  int
		Score            *float64
		Days             *float64
		Quiet, Withdrawn int
	}
	list, err := rowsOf[line](v.ctx, v.s.DB, "reading how the courses go", `SELECT k.name, (count(*) FILTER (WHERE `+learnerstate.Of("onboarded")+`))::int, (count(*) FILTER (WHERE a.completed_on IS NOT NULL))::int, avg(a.score)::float8, avg(a.completed_on - COALESCE(a.started_on, a.onboarded_on))::float8, (count(*) FILTER (WHERE `+learnerstate.Of("inactive")+`))::int, (count(*) FILTER (WHERE a.status = 'withdrawn'))::int FROM `+from+` WHERE `+w.sql()+` GROUP BY 1 ORDER BY 1`, w.args...)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		days := regional.None
		if x.Days != nil {
			days = regional.Count(int(*x.Days + 0.5))
		}
		rows = append(rows, regional.RowOf(regional.Cell(x.Course), regional.Cell(regional.Percent(regional.ShareOf(x.Done, x.Onboarded))), regional.Cell(regional.Decimal(x.Score)), regional.Cell(days), regional.Cell(regional.Count(x.Quiet)), regional.Cell(regional.Count(x.Withdrawn))))
	}
	trend, err := v.completionTrend()
	if err != nil {
		return nil, err
	}
	outlook, err := v.outlook()
	if err != nil {
		return nil, err
	}
	return answer(h, v.filters(v.year()), performance, regional.Table("How learning goes", "Nobody registered this year.", cols("Course", "#Completed of onboarded", "#Average assessment", "#Days to complete", "#Stopped learning", "#Withdrew"), rows), trend, outlook), nil
}

func (v *view) countryAnalytics(h *screensv1.PageHeader) (*screensv1.GetPageResponse, error) {
	performance, err := v.countryPerformance()
	if err != nil {
		return nil, err
	}
	w := v.yearly()
	type line struct {
		District, Country                              string
		Registered, Onboarded, Completed, Schools, All int
	}
	list, err := rowsOf[line](v.ctx, v.s.DB, "reading the districts", `SELECT COALESCE(d.name, 'Not known'), (SELECT c.name FROM country_registry.country c WHERE c.id = a.country_id), `+teachersIn("registered")+`, `+teachersIn("onboarded")+`, `+teachersIn("completed")+`, count(DISTINCT w.school_id)::int, COALESCE((SELECT count(*) FROM school z WHERE z.district_id = d.id AND z.deleted_at IS NULL AND z.closed_at IS NULL), 0)::int FROM `+from+` WHERE `+w.sql()+` GROUP BY d.id, 1, 2`, w.args...)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Registered != b.Registered {
			return a.Registered > b.Registered
		}
		return a.Country+a.District < b.Country+b.District
	})
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Cell(x.District), regional.Cell(x.Country), regional.Cell(regional.Count(x.Registered)), regional.Cell(regional.Count(x.Onboarded)), regional.Cell(regional.Count(x.Completed)), regional.Cell(regional.Of(x.Schools, x.All))))
	}
	return answer(h, v.filters(v.year()), performance, regional.Paged("District performance, FY"+v.fy, "Nobody registered this year.", cols("District", "Country", "#Teachers registered", "#Onboarded", "#Completed", "#Edify schools taking part"), rows, v.query, "districts_page")), nil
}
