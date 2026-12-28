package teacherlearning

import (
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// Ratings are how far a teacher uses in class what a course taught.
var Ratings = desk.Choices{{"1", "Not yet"}, {"2", "Beginning to"}, {"3", "Regularly"}, {"4", "Regularly, and helps others"}}

var ratingTones = map[string]string{"1": "danger", "2": "warning", "3": "success", "4": "success"}

func (v *view) monitoringPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) > 0 {
		return nil, gone()
	}
	build := map[string]func() (*screensv1.GetPageResponse, error){"classroom": v.classroom, "feedback": v.feedback, "recommendations": v.recommendations}[v.tab]
	if build == nil {
		build = v.implementation
	}
	out, err := build()
	if err == nil && !v.opens("dashboard") {
		out.Blocks = append(out.Blocks, v.others())
	}
	return out, err
}

// implementation is where each cohort stands beside its own calendar.
func (v *view) implementation() (*screensv1.GetPageResponse, error) {
	start, until := v.span()
	w := where{}
	v.scope(&w)
	w.and("h.starts_on >= %s::date", start)
	w.and("h.starts_on < %s::date", until)
	type cohortLine struct {
		ID, Course, Name, Country string
		Opens, Closes, Start, End time.Time
		Status                    string
		N, Approved, On, Go, Done int
		Quiet, Looks, Seen        int
		AsOf                      *time.Time
	}
	n := func(state string) string { return `(count(*) FILTER (WHERE ` + learnerstate.Of(state) + `))::int` }
	list, err := rowsOf[cohortLine](v.ctx, v.s.DB, "reading how the cohorts stand", `SELECT h.id::text, k.name, h.name, c.name, h.opens_on, h.closes_on, h.starts_on, h.ends_on, h.status, `+strings.Join([]string{n("registered"), n("approved"), n("onboarded"), n("started"), n("completed"), n("unknown")}, ", ")+`,
 (count(*) FILTER (WHERE EXISTS (SELECT 1 FROM teacher_learning.observation x WHERE x.application_id = a.id AND x.state <> 'dropped')))::int, (count(*) FILTER (WHERE EXISTS (SELECT 1 FROM teacher_learning.observation x WHERE x.application_id = a.id AND x.state = 'done')))::int, max(a.progress_as_of)::timestamptz
 FROM `+from+` JOIN country_registry.country c ON c.id = a.country_id WHERE `+w.sql()+` GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9 ORDER BY h.starts_on DESC, k.name, h.name, c.name`, w.args...)
	if err != nil {
		return nil, err
	}
	today, rows, late := v.s.today(), []*screensv1.PageRow{}, 0
	for _, x := range list {
		words, tone := "Registering", "info"
		switch {
		case !today.Before(x.End) && x.Done*2 >= x.On && x.On > 0:
			words, tone = "Finished", "success"
		case !today.Before(x.End):
			words, tone = "Ended, with learning left", "warning"
		case !today.Before(x.Start) && x.Approved > x.On:
			words, tone = "Started, "+strconv.Itoa(x.Approved-x.On)+" not onboarded", "danger"
			late++
		case !today.Before(x.Start) && x.Quiet > 0:
			words, tone = "Learning, "+strconv.Itoa(x.Quiet)+" without recent data", "warning"
		case !today.Before(x.Start):
			words, tone = "Learning", "success"
		case today.After(x.Closes):
			words = "Onboarding"
		}
		name := regional.Cell(x.Course + ", " + x.Name)
		if !v.owned {
			name = regional.Link(x.Course+", "+x.Name, Root+"/cohorts/"+x.ID)
		}
		rows = append(rows, regional.RowOf(name, regional.Cell(x.Country), regional.Cell(day(&x.Start)), regional.Cell(day(&x.End)), regional.Cell(regional.Count(x.N)), regional.Cell(regional.Of(x.On, x.Approved)), regional.Cell(regional.Of(x.Go, x.On)), regional.Cell(regional.Of(x.Done, x.On)), regional.Cell(regional.Of(x.Seen, x.Looks)), regional.Cell(day(x.AsOf)), regional.Badge(words, tone)))
	}
	return answer(v.header("Teacher Learning Monitoring", "Where each cohort stands beside its own dates, in each country."), v.filters(v.year()), regional.Strip("", regional.MetricOf("Cohorts by country", regional.Count(len(list)), "", ""), regional.MetricOf("Started with teachers not onboarded", regional.Count(late), "", "")),
		regional.Paged("Implementation", "No cohort began this year.", cols("Cohort", "Country", "Begins", "Ends", "#Registered", "#Onboarded of approved", "#Started", "#Completed", "#Seen in class", "Learning data from", "Where it stands"), rows, v.query, "cohorts_page")), nil
}

const lookColumns = `o.id::text, t.id::text, t.name, k.name, s.id, s.name, COALESCE(u.name, ''), o.due_on::timestamptz, COALESCE(o.activity_id, ''), o.state, COALESCE(o.rating, 0), o.strengths, o.support, o.observed_on::timestamptz, COALESCE((SELECT x.name FROM "user" x WHERE x.id = o.observed_by), ''), a.completed_on::timestamptz`

const lookFrom = `teacher_learning.observation o JOIN teacher_learning.application a ON a.id = o.application_id JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id JOIN teacher_learning.teacher t ON t.id = o.teacher_id JOIN school s ON s.id = o.school_id LEFT JOIN staff_profile f ON f.id = s.account_owner_id LEFT JOIN "user" u ON u.id = f.user_id`

type look struct {
	ID, Teacher, Name, Course, School, SchoolName, Officer string
	Due                                                    time.Time
	Activity, State                                        string
	Rating                                                 int
	Strengths, Support                                     string
	On                                                     *time.Time
	By                                                     string
	Completed                                              *time.Time
}

func (x look) state(today time.Time) *screensv1.PageCell {
	switch {
	case x.State == "done":
		return regional.Badge(Ratings.Label(strconv.Itoa(x.Rating)), ratingTones[strconv.Itoa(x.Rating)])
	case x.Officer == "":
		return regional.Badge("The school has no officer", "danger")
	case x.Due.Before(today):
		return regional.Badge("Overdue", "danger")
	case x.Activity != "":
		return regional.Badge("On a planned visit", "info")
	}
	return regional.Badge("Wanted", "warning")
}

// mayLook is whether the reader can record how a teacher teaches: the officer
// the school answers to and their lead, or Impact Assessment.
func (v *view) mayLook() bool { return v.owned || v.role == "ImpactAssessment" }

func (v *view) lookRow(x look, open bool) *screensv1.PageRow {
	r := regional.RowOf(regional.Link(x.Name, Root+"/teachers/"+x.Teacher+"?tab=classroom"), regional.Cell(x.Course), regional.Link(x.SchoolName, "/schools/"+x.School), regional.Cell(regional.OrNone(x.Officer)), regional.Cell(day(x.Completed)), regional.Cell(day(&x.Due)), regional.Cell(day(x.On)), x.state(v.s.today()))
	for _, f := range [][2]string{{"Seen by", x.By}, {"Strengths", x.Strengths}, {"Support needed", x.Support}} {
		if f[1] != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: f[0], Value: f[1]})
		}
	}
	if open && v.mayLook() {
		label := "Record what you saw"
		if x.State == "done" {
			label = "Correct"
		}
		desk.Act(r, desk.Menu(label, Root+"/looks/"+x.ID))
	}
	return r
}

var lookHeads = []string{"Teacher", "Course", "School", "Officer", "Completed", "Look by", "Seen on", "Uses it in class"}

func (v *view) classroom() (*screensv1.GetPageResponse, error) {
	w := where{}
	v.scope(&w)
	w.and("o.state <> 'dropped'")
	state := v.filter("state", "Look", "Still to do", desk.Choices{{"all", "Every one"}, {"overdue", "Overdue"}, {"done", "Seen"}, {"low", "Needs coaching"}, {"strong", "Could mentor others"}})
	var n [5]int
	var average *float64
	if err := v.s.DB.QueryRow(v.ctx, `SELECT count(*)::int, (count(*) FILTER (WHERE o.state = 'done'))::int, (count(*) FILTER (WHERE o.state = 'wanted' AND o.due_on < current_date))::int, (count(*) FILTER (WHERE o.rating >= 3))::int, (count(*) FILTER (WHERE o.rating <= 2))::int, avg(o.rating)::float8 FROM `+lookFrom+` WHERE `+w.sql(), w.args...).Scan(&n[0], &n[1], &n[2], &n[3], &n[4], &average); err != nil {
		return nil, fail("counting the looks", err)
	}
	switch state.Value {
	case "":
		w.and("o.state = 'wanted'")
	case "overdue":
		w.and("o.state = 'wanted' AND o.due_on < current_date")
	case "done":
		w.and("o.state = 'done'")
	case "low":
		w.and("o.rating <= 2")
	case "strong":
		w.and("o.rating = 4")
	}
	list, pager, total, err := window[look](v, "reading the looks", "looks_page", lookColumns, lookFrom, w, "o.state DESC, o.due_on, o.id")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, v.lookRow(x, true))
	}
	at := func(k string) string { return v.at("/monitoring", "tab", "classroom", "state", k) }
	return answer(v.header("Classroom Application", "Whether teachers teach differently after a course. The officer looks on a visit they make anyway, so this adds no visit and no cost."), v.filters(state),
		regional.Strip("", regional.MetricOf("Asked for", regional.Count(n[0]), "", at("all")), regional.MetricOf("Seen", regional.Of(n[1], n[0]), "", at("done")), regional.MetricOf("Overdue", regional.Count(n[2]), "", at("overdue")), regional.MetricOf("Use it regularly", regional.Of(n[3], n[1]), "Of those seen", at("strong")), regional.MetricOf("Need coaching", regional.Count(n[4]), "", at("low"))),
		tableOf("Looks", "Nothing here with these filters.", pager, total, cols(lookHeads...), rows)), nil
}

// looks is a table of looks on another page.
func (v *view) looks(where, title string, args ...any) (*screensv1.PageBlock, error) {
	list, err := rowsOf[look](v.ctx, v.s.DB, "reading the looks", `SELECT `+lookColumns+` FROM `+lookFrom+` WHERE o.state <> 'dropped' AND `+where+` ORDER BY o.due_on DESC, o.id`, args...)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, v.lookRow(x, true))
	}
	return regional.Paged(first(title, "Classroom application"), "Nobody has been asked to look at this teacher's classroom. That happens once a course is completed.", cols(lookHeads...), rows, v.query, "looks_page"), nil
}

func (s *Service) lookRoutes() []desk.Route {
	return []desk.Route{{Path: Root + "/looks/" + uuidPart, Drawer: s.lookForm, Save: s.saveLook}}
}

func (s *Service) oneLook(c *desk.Call, lock bool) (look, error) {
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return look{}, err
	}
	w := where{}
	w.and("o.id::text = %s", c.Args[0])
	w.and("o.state <> 'dropped'")
	w.and("o.country_id::text = ANY(%s)", ids(r.home))
	if r.role != "ImpactAssessment" {
		if c.Person.InActingAppointment {
			return look{}, desk.Refuse(desk.NoPage)
		}
		w.and(answersFor, c.Person.UserID)
	}
	sql := `SELECT ` + lookColumns + ` FROM ` + lookFrom + ` WHERE ` + w.sql()
	if lock {
		sql += ` FOR UPDATE OF o`
	}
	list, err := desk.Rows[look](c, sql, w.args...)
	if err != nil {
		return look{}, err
	}
	if len(list) == 0 {
		return look{}, desk.Refuse("This teacher's school is not yours to look at.")
	}
	return list[0], nil
}

// visitsTo are the visits made to a school a look can have been part of.
func visitsTo(c *desk.Call, school string) (desk.Choices, error) {
	return c.Pairs(`SELECT act.id, COALESCE(NULLIF(act.activity_name_snapshot, ''), initcap(replace(act.activity_type, '_', ' '))) || ', ' || to_char(`+visitDay+`, 'DD Mon YYYY') FROM activity act WHERE act.school_id = $1 AND act.deleted_at IS NULL AND act.activity_type = ANY($2) AND NOT act.status = ANY($3) AND `+visitDay+` BETWEEN $4::date - 180 AND $4::date ORDER BY `+visitDay+` DESC, act.id LIMIT 20`, school, regional.VisitTypes(), regional.NotInPlanStatuses(), c.Today())
}

func (s *Service) lookForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := s.oneLook(c, false)
	if err != nil {
		return nil, err
	}
	visits, err := visitsTo(c, x.School)
	if err != nil {
		return nil, err
	}
	on, rating := c.Today().Format(time.DateOnly), ""
	if x.On != nil {
		on, rating = x.On.Format(time.DateOnly), strconv.Itoa(x.Rating)
	}
	d := desk.Day("on", "Seen on", on, true, "")
	d.GetField().MaxDate = c.Today().Format(time.DateOnly)
	visit := x.Activity
	if !visits.Has(visit) {
		visit = ""
	}
	return desk.Form("What you saw in class", x.Name+", "+x.SchoolName, "Save", desk.Facts("Course", x.Course, "Completed", day(x.Completed)), d, desk.Select("visit", "On the visit", visit, false, visits.Options("Not one of these")), desk.Select("rating", "Uses what the course taught", rating, true, Ratings.Options("Choose")),
		desk.Area("strengths", "What went well", x.Strengths, false, 2000, ""), desk.Area("support", "Support they need", x.Support, false, 2000, ""), desk.Note("This does not count as a visit of its own.", "info")), nil
}

func (s *Service) saveLook(c *desk.Call) (desk.Answer, error) {
	x, err := s.oneLook(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	v := c.Values
	on, ok := desk.ISODay(v.Text("on"))
	if !ok || on.After(c.Today()) || x.Completed != nil && on.Before(*x.Completed) {
		return desk.Answer{}, desk.Refuse("Choose a day after the course was completed, and not in the future.")
	}
	rating := v.Text("rating")
	if !Ratings.Has(rating) || rating == "" {
		return desk.Answer{}, desk.Refuse("Choose how far they use it.")
	}
	support := cut(v.Text("support"), 2000)
	if (rating == "1" || rating == "2") && support == "" {
		return desk.Answer{}, desk.Refuse("Say what support would help them.")
	}
	var visit *string
	if id := v.Text("visit"); id != "" {
		visits, err := visitsTo(c, x.School)
		if err != nil {
			return desk.Answer{}, err
		}
		if !visits.Has(id) {
			return desk.Answer{}, desk.Refuse("Choose the visit from the list.")
		}
		visit = &id
	}
	n, err := strconv.Atoi(rating)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.observation SET state = 'done', rating = $2, strengths = $3, support = $4, observed_on = $5, observed_by = $6, activity_id = $7, updated_at = $8 WHERE id = $1::uuid`, x.ID, n, cut(v.Text("strengths"), 2000), support, on, c.Person.UserID, visit, c.Now); err != nil {
		return desk.Answer{}, err
	}
	var application string
	if _, err := c.One(`SELECT application_id::text FROM teacher_learning.observation WHERE id = $1::uuid`, []any{x.ID}, &application); err != nil {
		return desk.Answer{}, err
	}
	if err := event(c, application, "observed", Ratings.Label(rating)); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Saved on the teacher's and the school's record."}, c.Audit("teacher_learning.classroom_seen", "TeacherLook", x.ID, map[string]any{"rating": n, "visit": visit, "on": on.Format(time.DateOnly)})
}

const saidFrom = `teacher_learning.feedback g JOIN teacher_learning.application a ON a.id = g.application_id JOIN teacher_learning.teacher t ON t.id = a.teacher_id JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id ` + placed

type opinion struct {
	Teacher, Name, Course, Cohort string
	Useful, Confident             int
	Comment                       string
	At                            time.Time
}

func (x opinion) row() *screensv1.PageRow {
	return regional.RowOf(regional.Link(x.Name, Root+"/teachers/"+x.Teacher+"?tab=feedback"), regional.Cell(x.Course), regional.Cell(x.Cohort), regional.Cell(strconv.Itoa(x.Useful)+" of 5"), regional.Cell(strconv.Itoa(x.Confident)+" of 5"), regional.Cell(regional.OrNone(x.Comment)), regional.Cell(regional.When(&x.At)))
}

const opinionColumns = `t.id::text, t.name, k.name, h.name, g.useful, g.confident, g.comment, g.at`

var opinionHeads = []string{"Teacher", "Course", "Cohort", "#Useful", "#Confident to use it", "In their words", "Said on"}

func (v *view) feedback() (*screensv1.GetPageResponse, error) {
	w := where{}
	v.scope(&w)
	type line struct {
		Course            string
		N                 int
		Useful, Confident *float64
	}
	sums, err := rowsOf[line](v.ctx, v.s.DB, "reading the feedback", `SELECT k.name, count(*)::int, avg(g.useful)::float8, avg(g.confident)::float8 FROM `+saidFrom+` WHERE `+w.sql()+` GROUP BY 1 ORDER BY 1`, w.args...)
	if err != nil {
		return nil, err
	}
	byCourse := []*screensv1.PageRow{}
	for _, x := range sums {
		byCourse = append(byCourse, regional.RowOf(regional.Cell(x.Course), regional.Cell(regional.Count(x.N)), regional.Cell(regional.Decimal(x.Useful)), regional.Cell(regional.Decimal(x.Confident))))
	}
	list, pager, total, err := window[opinion](v, "reading the feedback", "feedback_page", opinionColumns, saidFrom, w, "g.at DESC, a.id")
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, x.row())
	}
	return answer(v.header("Teacher Feedback", "What teachers say of a course once they finish it. What they say of a meeting is on the meeting's own page."), v.filters(), regional.Table("By course", "No teacher has answered yet.", cols("Course", "#Answers", "#Useful, of 5", "#Confident, of 5"), byCourse), tableOf("Answers", "No teacher has answered yet.", pager, total, cols(opinionHeads...), rows)), nil
}

func (v *view) opinions(where string, args ...any) (*screensv1.PageBlock, error) {
	list, err := rowsOf[opinion](v.ctx, v.s.DB, "reading the feedback", `SELECT `+opinionColumns+` FROM `+saidFrom+` WHERE `+where+` ORDER BY g.at DESC`, args...)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, x.row())
	}
	return regional.Table("What they said", "They have not answered yet.", cols(opinionHeads...), rows), nil
}
