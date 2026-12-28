package teacherlearning

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const uuidPart = `([0-9a-f-]{36})`

var cohortStates = map[string][2]string{"draft": {"Not open yet", "neutral"}, "open": {"Registration open", "success"}, "closed": {"Registration closed", "warning"}, "archived": {"Archived", "neutral"}}

// tally counts one state of the applications a.
func tally(state string) string {
	return "count(*) FILTER (WHERE " + learnerstate.Of(state) + ")::int"
}

// funnel is how far the applications of a course or a cohort are.
type funnel struct{ Registered, Approved, Onboarded, Started, Completed, Certified int }

func (f *funnel) into() []any {
	return []any{&f.Registered, &f.Approved, &f.Onboarded, &f.Started, &f.Completed, &f.Certified}
}

func (f *funnel) add(x funnel) {
	f.Registered, f.Approved, f.Onboarded, f.Started, f.Completed, f.Certified = f.Registered+x.Registered, f.Approved+x.Approved, f.Onboarded+x.Onboarded, f.Started+x.Started, f.Completed+x.Completed, f.Certified+x.Certified
}

func (f funnel) cells() []*screensv1.PageCell {
	out := []*screensv1.PageCell{}
	for _, n := range []int{f.Registered, f.Approved, f.Onboarded, f.Started, f.Completed, f.Certified} {
		out = append(out, regional.Cell(regional.Count(n)))
	}
	return out
}

var funnelSQL = strings.Join([]string{tally("registered"), tally("approved"), tally("onboarded"), tally("started"), tally("completed"), tally("certified")}, ", ")

type course struct {
	ID, Code, Name, Project, Item, Focus string
	Interventions                        []string
	ValidatedBy                          string
	ValidatedAt                          *time.Time
	Pass                                 int
	Active                               bool
	Origin                               string
}

const courseSQL = `SELECT k.id::text, k.code, k.name, COALESCE(k.project_id, ''), COALESCE(k.catalogue_item_id, ''), k.focus, k.interventions, COALESCE((SELECT u.name FROM "user" u WHERE u.id = k.validated_by), ''), k.validated_at, k.pass_mark, k.active, k.origin FROM teacher_learning.course k WHERE `

// funnels are the applications of each course or cohort, in some countries.
func (v *view) funnels(by, more string, args ...any) (map[string]funnel, error) {
	rows, err := v.s.DB.Query(v.ctx, `SELECT `+by+`::text, `+funnelSQL+` FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id WHERE a.country_id::text = ANY($1) AND `+more+` GROUP BY 1`, append([]any{ids(v.places)}, args...)...)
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

func (v *view) coursesPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) == 1 {
		return v.course(rest[0])
	}
	if v.tab == "cohorts" {
		return v.cohorts()
	}
	list, err := rowsOf[course](v.ctx, v.s.DB, "reading the courses", courseSQL+`true ORDER BY k.active DESC, k.name, k.id`)
	if err != nil {
		return nil, err
	}
	from, until := v.span()
	n, err := v.funnels("h.course_id", "a.created_at >= $2 AND a.created_at < $3", from, until)
	if err != nil {
		return nil, err
	}
	targets, err := v.targets()
	if err != nil {
		return nil, err
	}
	years, err := v.distantYears()
	if err != nil {
		return nil, err
	}
	for _, y := range years {
		for _, k := range list {
			f := n[k.ID]
			f.add(funnel(y.Courses[k.Code]))
			n[k.ID] = f
		}
	}
	rows := []*screensv1.PageRow{}
	for _, k := range list {
		area, tone := "Waits for Impact Assessment", "warning"
		if k.ValidatedAt != nil {
			area, tone = "Confirmed", "success"
		}
		if !k.Active {
			area, tone = "Not in use", "neutral"
		}
		r := regional.RowOf(append([]*screensv1.PageCell{regional.Link(k.Name, v.at("/courses/"+k.ID)), regional.Cell(regional.OrNone(strings.Join(k.Interventions, ", "))), regional.Badge(area, tone), regional.Cell(regional.Count(targets[k.ID]))}, n[k.ID].cells()...)...)
		rows = append(rows, r)
	}
	h := v.header("Courses and Cohorts", "The courses the Project Coordinator set up, opened for teachers to learn online, and their cohorts. Each figure follows the teachers who registered in the year.")
	blocks := []*screensv1.PageBlock{v.filters(v.year()), regional.Paged("Courses", "No course is open for online learning yet. Choose Open a course.", cols("Course", "SSA intervention", "Link to SSA", "#Target FY"+v.fy, "#Registered", "#Approved", "#Onboarded", "#Started", "#Completed", "#Certified"), rows, v.query, "courses_page")}
	if v.runs() {
		h.Actions = []*screensv1.PageAction{desk.Button("New cohort", Root+"/cohorts/new", true), desk.Button("Open a course", Root+"/courses/open", false)}
	}
	if waiting, err := v.unopened(); err != nil {
		return nil, err
	} else if len(waiting) > 0 && v.runs() {
		rows := []*screensv1.PageRow{}
		for _, x := range waiting {
			r := regional.RowOf(regional.Cell(x[1]))
			desk.Act(r, desk.Menu("Open for online learning", Root+"/courses/open?from="+x[0]))
			rows = append(rows, r)
		}
		blocks = append(blocks, regional.Paged("Set up by the Project Coordinator, not open for online learning", "", cols("Project"), rows, v.query, "projects_page"))
	}
	return answer(h, blocks...), nil
}

// unopened are the Project Coordinator's projects with no course here yet.
func (v *view) unopened() (desk.Choices, error) {
	rows, err := pairsOf(v.ctx, v.s.DB, "reading the projects", `SELECT ARRAY['project:' || j.id, j.name]::text[] FROM project j WHERE j.deleted_at IS NULL AND j.status IN ('proposed', 'active', 'under_review', 'scaling') AND NOT EXISTS (SELECT 1 FROM teacher_learning.course k WHERE k.project_id = j.id) ORDER BY j.name, j.id`)
	return rows, err
}

func (v *view) targets() (map[string]int, error) {
	type line struct {
		Course string
		N      int
	}
	list, err := rowsOf[line](v.ctx, v.s.DB, "reading the targets", `SELECT t.course_id::text, sum(t.teachers)::int FROM teacher_learning.course_target t WHERE t.fy = $1 AND t.country_id::text = ANY($2) GROUP BY 1`, v.fy, ids(v.places))
	out := map[string]int{}
	for _, x := range list {
		out[x.Course] = x.N
	}
	return out, err
}

func (v *view) course(id string) (*screensv1.GetPageResponse, error) {
	list, err := rowsOf[course](v.ctx, v.s.DB, "reading a course", courseSQL+`k.id::text = $1`, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, pagegate.ErrNotAvailable
	}
	k := list[0]
	base := Root + "/courses/" + k.ID
	h := v.header(k.Name, "Code "+k.Code)
	h.BackLabel, h.BackHref = "Courses and Cohorts", v.at("/courses")
	if v.runs() {
		h.Actions = []*screensv1.PageAction{desk.Button("New cohort", Root+"/cohorts/new?course="+k.ID, true), desk.Button("Edit", base+"/edit", false), desk.Button("Set targets", base+"/targets?fy="+v.fy, false)}
	}
	if v.role == "ImpactAssessment" && len(v.home) > 0 {
		h.Actions = append(h.Actions, desk.Button("Confirm the SSA interventions", base+"/interventions", true))
	}
	checked := "Not confirmed by Impact Assessment yet"
	if k.ValidatedAt != nil {
		checked = "Confirmed by " + first(k.ValidatedBy, "Impact Assessment") + " on " + regional.When(k.ValidatedAt)
	}
	from := "The training catalogue"
	if k.Origin != "" {
		from = "Another country's copy of Edify"
	} else if k.Project != "" {
		from = "The Project Coordinator's projects"
	}
	n, err := v.funnels("a.country_id", "h.course_id::text = $2", k.ID)
	if err != nil {
		return nil, err
	}
	elsewhere, err := v.distantCohorts()
	if err != nil {
		return nil, err
	}
	for _, x := range elsewhere {
		if x.Course == k.ID {
			f := n[x.Country]
			f.add(funnel(x.Learning))
			n[x.Country] = f
		}
	}
	type target struct {
		Country string
		N       int
	}
	goals, err := rowsOf[target](v.ctx, v.s.DB, "reading the targets", `SELECT country_id::text, teachers FROM teacher_learning.course_target WHERE course_id::text = $1 AND fy = $2`, k.ID, v.fy)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, p := range v.places {
		goal := 0
		for _, g := range goals {
			if g.Country == p.ID {
				goal = g.N
			}
		}
		rows = append(rows, regional.RowOf(append([]*screensv1.PageCell{regional.Cell(p.Name), regional.Cell(regional.Count(goal))}, n[p.ID].cells()...)...))
	}
	cohorts, err := v.cohortTable("h.course_id::text = $2", k.ID)
	if err != nil {
		return nil, err
	}
	out := answer(h, v.filters(v.year()), facts("About the course", "Set up in", from, "Focus", k.Focus, "SSA interventions", strings.Join(k.Interventions, ", "), "Checked", checked, "Lowest assessment without a refresher", strconv.Itoa(k.Pass)+"%"),
		regional.Table("By country", "", cols("Country", "#Target FY"+v.fy, "#Registered", "#Approved", "#Onboarded", "#Started", "#Completed", "#Certified"), rows), cohorts)
	return out, nil
}

type cohort struct {
	ID, Code, Name, CourseID, Course, CourseCode string
	Opens, Closes, Starts, Ends                  time.Time
	Capacity, PerSchool                          int
	Waitlist, Unlisted                           bool
	Status, Origin                               string
	Countries                                    []string
	CountryNames                                 []string
}

const cohortSQL = `SELECT h.id::text, h.code, h.name, k.id::text, k.name, k.code, h.opens_on, h.closes_on, h.starts_on, h.ends_on, h.capacity, h.per_school, h.waitlist, h.unlisted, h.status, h.origin,
 ARRAY(SELECT x.country_id::text FROM teacher_learning.cohort_country x JOIN country_registry.country c ON c.id = x.country_id WHERE x.cohort_id = h.id AND NOT x.dropped ORDER BY c.name), ARRAY(SELECT c.name FROM teacher_learning.cohort_country x JOIN country_registry.country c ON c.id = x.country_id WHERE x.cohort_id = h.id AND NOT x.dropped ORDER BY c.name)::text[]
 FROM teacher_learning.cohort h JOIN teacher_learning.course k ON k.id = h.course_id WHERE `

// state is a cohort's state today: open means its dates allow it too.
func (h cohort) state(today time.Time) (string, string) {
	switch {
	case h.Status == "open" && today.Before(h.Opens):
		return "Opens " + h.Opens.Format("2 Jan"), "info"
	case h.Status == "open" && today.After(h.Closes):
		return "Registration ended", "warning"
	}
	s := cohortStates[h.Status]
	return s[0], s[1]
}

func (v *view) cohorts() (*screensv1.GetPageResponse, error) {
	status := desk.Choices{{"draft", "Not open yet"}, {"open", "Registration open"}, {"closed", "Registration closed"}, {"archived", "Archived"}}
	at := v.filter("status", "Status", "Every one in use", status)
	where, args := "h.status <> 'archived'", []any{}
	if at.Value != "" {
		where, args = "h.status = $2", []any{at.Value}
	}
	t, err := v.cohortTable(where, args...)
	if err != nil {
		return nil, err
	}
	h := v.header("Courses and Cohorts", "Each cohort is one intake of a course, with its own dates, places and registration link.")
	if v.runs() {
		h.Actions = []*screensv1.PageAction{desk.Button("New cohort", Root+"/cohorts/new", true)}
	}
	return answer(h, v.filters(at), t), nil
}

func (v *view) cohortTable(where string, args ...any) (*screensv1.PageBlock, error) {
	list, err := rowsOf[cohort](v.ctx, v.s.DB, "reading the cohorts", cohortSQL+`EXISTS (SELECT 1 FROM teacher_learning.cohort_country x WHERE x.cohort_id = h.id AND NOT x.dropped AND x.country_id::text = ANY($1)) AND `+where+` ORDER BY h.starts_on DESC, h.code`, append([]any{ids(v.places)}, args...)...)
	if err != nil {
		return nil, err
	}
	n, err := v.funnels("h.id", "true")
	if err != nil {
		return nil, err
	}
	elsewhere, err := v.distantCohorts()
	if err != nil {
		return nil, err
	}
	for _, x := range elsewhere {
		f := n[x.Cohort]
		f.add(funnel(x.Learning))
		n[x.Cohort] = f
	}
	rows := []*screensv1.PageRow{}
	runs := v.runs()
	for _, h := range list {
		text, tone := h.state(v.s.today())
		f := n[h.ID]
		places := "No limit"
		if h.Capacity > 0 {
			places = regional.Count(h.Capacity)
		}
		r := regional.RowOf(regional.Cell(h.Course), regional.Link(h.Name, v.at("/cohorts/"+h.ID)), regional.Cell(strings.Join(h.CountryNames, ", ")), regional.Cell(places), regional.Cell(regional.Count(f.Registered)), regional.Cell(regional.Count(f.Approved)), regional.Cell(regional.Count(f.Onboarded)), regional.Cell(regional.Count(f.Completed)), regional.Badge(text, tone))
		if runs {
			desk.Act(r, h.actions(false)...)
		}
		rows = append(rows, r)
	}
	return regional.Paged("Cohorts", "No cohort here yet. Choose New cohort.", cols("Course", "Cohort", "Countries", "#Places", "#Registered", "#Approved", "#Onboarded", "#Completed", "Status"), rows, v.query, "cohorts_page"), nil
}

// actions are what the manager can do with a cohort now: as buttons on its
// own page, or in its row's menu.
func (h cohort) actions(buttons bool) []*screensv1.PageAction {
	base := Root + "/cohorts/" + h.ID
	draw := func(label, path string) *screensv1.PageAction {
		if buttons {
			return desk.Button(label, path, false)
		}
		return desk.Menu(label, path)
	}
	out := []*screensv1.PageAction{}
	if h.Origin != "" {
		// Its dates and places are its maker's to change.
		if h.Status == "open" {
			out = append(out, draw("Registration link", base+"/link"))
		}
		if h.Status != "archived" {
			out = append(out, draw("Upload progress", Root+"/uploads/new?kind=progress&cohort="+h.ID))
		}
		return out
	}
	switch h.Status {
	case "draft":
		out = append(out, draw("Open registration", base+"/publish"))
	case "open":
		out = append(out, draw("Registration link", base+"/link"), draw("Close registration", base+"/close"))
	case "closed":
		out = append(out, draw("Reopen registration", base+"/publish"), draw("Archive", base+"/archive"))
	}
	if h.Status != "archived" {
		out = append(out, draw("Schedule an orientation", "/regional/meetings/plan?kind=orientation&course="+h.CourseCode+"&cohort="+h.Code+"&group=is_registered"), draw("Schedule a meeting", "/regional/meetings/plan?kind=meeting&course="+h.CourseCode+"&cohort="+h.Code+"&group=is_registered"),
			draw("Upload progress", Root+"/uploads/new?kind=progress&cohort="+h.ID), draw("Edit", base+"/edit"))
	}
	return out
}

func (v *view) cohortPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) == 0 {
		return &screensv1.GetPageResponse{Redirect: Root + "/courses?tab=cohorts"}, nil
	}
	list, err := rowsOf[cohort](v.ctx, v.s.DB, "reading a cohort", cohortSQL+`h.id::text = $1`, rest[0])
	if err != nil {
		return nil, err
	}
	if len(list) == 0 || !slices.ContainsFunc(v.places, func(p place) bool { return slices.Contains(list[0].Countries, p.ID) }) {
		return nil, pagegate.ErrNotAvailable
	}
	c := list[0]
	text, tone := c.state(v.s.today())
	h := v.header(c.Name, c.Course)
	h.BackLabel, h.BackHref = "Cohorts", v.at("/courses", "tab", "cohorts")
	h.Badges = []*screensv1.PageBadge{{Text: text, Tone: tone}}
	if v.runs() {
		h.Actions = c.actions(true)
	}
	places := "No limit"
	if c.Capacity > 0 {
		places = regional.Count(c.Capacity)
	}
	per := "No limit"
	if c.PerSchool > 0 {
		per = regional.Plural(c.PerSchool, "teacher", "teachers")
	}
	yes := map[bool]string{true: "Yes", false: "No"}
	from := ""
	if c.Origin != "" {
		from = "Another country's copy of Edify (" + c.Origin + "), where it is changed"
	}
	about := facts("About the cohort", "Code", c.Code, "Made in", from, "Registration", c.Opens.Format("2 Jan 2006")+" to "+c.Closes.Format("2 Jan 2006"), "Learning", c.Starts.Format("2 Jan 2006")+" to "+c.Ends.Format("2 Jan 2006"), "Places", places, "From one school", per, "Waiting list", yes[c.Waitlist], "Teachers of schools not in Edify", yes[c.Unlisted])
	n, err := v.funnels("a.country_id", "h.id::text = $2", c.ID)
	if err != nil {
		return nil, err
	}
	type seat struct {
		Country                            string
		Seats, Schools, Waiting, Prospects int
	}
	seats, err := rowsOf[seat](v.ctx, v.s.DB, "reading a cohort's countries", `SELECT x.country_id::text, x.seats, count(DISTINCT w.school_id)::int, count(DISTINCT a.id) FILTER (WHERE a.status = 'waitlisted')::int, count(DISTINCT w.prospect_id) FILTER (WHERE w.school_id IS NULL)::int FROM teacher_learning.cohort_country x
 LEFT JOIN teacher_learning.application a ON a.cohort_id = x.cohort_id AND a.country_id = x.country_id AND a.status NOT IN ('declined', 'withdrawn') LEFT JOIN teacher_learning.teacher_school w ON w.teacher_id = a.teacher_id AND w.ends_on IS NULL WHERE x.cohort_id::text = $1 AND NOT x.dropped GROUP BY 1, 2`, c.ID)
	if err != nil {
		return nil, err
	}
	elsewhere, err := v.distantCohorts()
	if err != nil {
		return nil, err
	}
	rows, sum, waiting, reached := []*screensv1.PageRow{}, funnel{}, 0, len(elsewhere) > 0
	for _, p := range v.places {
		i := slices.IndexFunc(seats, func(s seat) bool { return s.Country == p.ID })
		if i < 0 {
			continue
		}
		kept := "Shared"
		if seats[i].Seats > 0 {
			kept = regional.Count(seats[i].Seats)
		}
		at, state := seats[i], regional.Badge("Here", "neutral")
		var far *distant
		if j := slices.IndexFunc(elsewhere, func(x distant) bool { return x.Cohort == c.ID && x.Country == p.ID }); j >= 0 {
			far = &elsewhere[j]
			f := n[p.ID]
			f.add(funnel(far.Learning))
			n[p.ID] = f
			at.Schools, at.Prospects, at.Waiting = at.Schools+far.Schools, at.Prospects+far.Prospects, at.Waiting+far.Waiting
			state = regional.Badge("Received", "success")
			if far.Delivery == "waiting" {
				state = regional.Badge("Waiting to reach it", "warning")
			}
		}
		sum.add(n[p.ID])
		waiting += at.Waiting
		r := regional.RowOf(append([]*screensv1.PageCell{regional.Cell(p.Name), regional.Cell(kept), regional.Cell(regional.Count(at.Schools)), regional.Cell(regional.Count(at.Prospects))}, n[p.ID].cells()...)...)
		if reached {
			r.Cells = append(r.Cells, state)
		}
		if far != nil {
			if far.Problem != "" {
				r.Details = append(r.Details, &screensv1.PageFact{Label: "Why it waits", Value: far.Problem})
			}
			if far.Link != "" {
				r.Details = append(r.Details, &screensv1.PageFact{Label: "Its registration link", Value: far.Link, Href: far.Link})
			}
		}
		rows = append(rows, r)
	}
	head := cols("Country", "#Places kept", "#Schools", "#Schools not in Edify", "#Registered", "#Approved", "#Onboarded", "#Started", "#Completed", "#Certified")
	if reached {
		head = append(head, regional.Col("Reached"))
	}
	strip := regional.Strip("", regional.MetricOf("Registered", regional.Count(sum.Registered), regional.Plural(waiting, "on the waiting list", "on the waiting list"), v.queue("cohort", c.ID)), regional.MetricOf("Approved", regional.Count(sum.Approved), "Of "+strings.ToLower(places)+" places", v.queue("cohort", c.ID, "status", "approved")),
		regional.MetricOf("Onboarded", regional.Count(sum.Onboarded), "", v.queue("tab", "onboarding", "cohort", c.ID)), regional.MetricOf("Completed", regional.Count(sum.Completed), regional.Percent(regional.ShareOf(sum.Completed, sum.Onboarded))+" of those onboarded", v.queue("tab", "progress", "cohort", c.ID)))
	return answer(h, strip, about, regional.Table("By country", "", head, rows)), nil
}

func (s *Service) courseRoutes() []desk.Route {
	k, h := Root+"/courses/"+uuidPart, Root+"/cohorts/"+uuidPart
	return []desk.Route{
		{Path: Root + "/courses/open", Drawer: s.openForm, Save: s.saveOpen},
		{Path: k + "/edit", Drawer: s.courseForm, Save: s.saveCourse},
		{Path: k + "/targets", Drawer: s.targetsForm, Save: s.saveTargets},
		{Path: k + "/interventions", Drawer: s.areasForm, Save: s.saveAreas},
		{Path: Root + "/cohorts/new", Drawer: s.cohortForm, Save: s.saveCohort},
		{Path: h + "/edit", Drawer: s.cohortForm, Save: s.saveCohort},
		{Path: h + "/publish", Drawer: s.publishForm, Save: s.savePublish},
		{Path: h + "/close", Drawer: desk.Confirm("Close registration", "", "Nobody can register any more. Those who did stay, and you can reopen it.", "Close registration"), Save: s.saveClose},
		{Path: h + "/archive", Drawer: desk.Confirm("Archive the cohort", "", "It leaves the lists of cohorts in use. Its teachers, progress and certificates stay.", "Archive"), Save: s.saveArchive},
		{Path: h + "/link", Drawer: s.linkForm},
		{Path: h + "/link/new", Drawer: desk.Confirm("Replace the registration link", "", "The old link and its QR code stop working at once, and a new one is made.", "Replace the link"), Save: s.saveNewLink},
		{Path: h + "/link/revoke", Drawer: desk.Confirm("Revoke the registration link", "", "The link and its QR code stop working at once. Registration stays open for a new link.", "Revoke the link"), Save: s.saveRevoke},
	}
}

var notCode = regexp.MustCompile(`[^A-Z0-9]+`)

func codeOf(text string) string {
	return strings.Trim(notCode.ReplaceAllString(strings.ToUpper(text), "_"), "_")
}

func (s *Service) openForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	if _, _, err := s.runner(c); err != nil {
		return nil, err
	}
	list, err := c.Pairs(sources)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return desk.Informs("Open a course", "", desk.Note("Every course the Project Coordinator set up is open already.", "info")), nil
	}
	return desk.Form("Open a course for online learning", "The course stays the Project Coordinator's record. This adds what online learning needs to it.", "Open the course", desk.Select("from", "Course", c.Query.Get("from"), true, list.Options("Choose a course")),
		desk.Area("focus", "What it develops", "", false, 300, "Such as teaching quality and professional competency"), numberField("pass", "Lowest assessment that needs no refresher, out of 100", "50", 0, 100)), nil
}

// sources are what can become a course here: the Project Coordinator's
// projects, and the training catalogue's education courses.
const sources = `SELECT x.id, x.name FROM (SELECT 'project:' || j.id AS id, j.name || ' (project)' AS name, 1 AS n FROM project j WHERE j.deleted_at IS NULL AND j.status IN ('proposed', 'active', 'under_review', 'scaling') AND NOT EXISTS (SELECT 1 FROM teacher_learning.course k WHERE k.project_id = j.id)
 UNION ALL SELECT 'item:' || i.id, i.display_name || ' (training catalogue)', 2 FROM activity_catalogue_item i WHERE i.status = 'active' AND i.is_training_course AND NOT EXISTS (SELECT 1 FROM teacher_learning.course k WHERE k.catalogue_item_id = i.id)) x ORDER BY x.n, x.name, x.id`

func numberField(name, label, value string, least, most float64) *desk.Item {
	step := 1.0
	return desk.Field(&desk.F{Kind: "number", Name: name, Label: label, Value: value, Min: &least, Max: &most, Step: &step})
}

func helped(i *desk.Item, words string) *desk.Item {
	i.GetField().Help = words
	return i
}

func hidden(name, value string) *desk.Item {
	return desk.Field(&desk.F{Kind: "hidden", Name: name, Value: value})
}

func whole(c *desk.Call, name string, least, most int) (int, error) {
	n, err := strconv.Atoi(first(c.Values.Text(name), "0"))
	if err != nil || n < least || n > most {
		return 0, desk.Refuse("Give a whole number from %d to %d.", least, most)
	}
	return n, nil
}

func (s *Service) saveOpen(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	if _, _, err := s.runner(c); err != nil {
		return none, err
	}
	pass, err := whole(c, "pass", 0, 100)
	if err != nil {
		return none, err
	}
	kind, from, _ := strings.Cut(c.Values.Text("from"), ":")
	var name, code string
	var areas []string
	sql := `SELECT j.name, COALESCE(NULLIF(j.code, ''), j.name), ARRAY(SELECT DISTINCT x FROM (SELECT jsonb_array_elements_text(CASE WHEN jsonb_typeof(j.target_interventions) = 'array' THEN j.target_interventions ELSE '[]' END) AS x UNION SELECT NULLIF(j.intervention, '')) y WHERE x IS NOT NULL ORDER BY x) FROM project j WHERE j.id = $1 AND j.deleted_at IS NULL AND j.status IN ('proposed', 'active', 'under_review', 'scaling')`
	if kind == "item" {
		sql = `SELECT i.display_name, i.stable_code, ARRAY(SELECT x FROM (SELECT NULLIF(i.ssa_indicator_label, '') AS x) y WHERE x IS NOT NULL) FROM activity_catalogue_item i WHERE i.id = $1 AND i.status = 'active' AND i.is_training_course`
	} else if kind != "project" {
		return none, desk.Refuse("Choose a course from the list.")
	}
	if found, err := c.One(sql, []any{from}, &name, &code, &areas); err != nil {
		return none, err
	} else if !found {
		return none, desk.Refuse("Choose a course from the list.")
	}
	project, item := &from, (*string)(nil)
	if kind == "item" {
		project, item = nil, &from
	}
	var id string
	found, err := c.One(`INSERT INTO teacher_learning.course (code, name, project_id, catalogue_item_id, focus, interventions, pass_mark, created_by, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9) ON CONFLICT DO NOTHING RETURNING id::text`,
		[]any{cut(codeOf(code), 48), name, project, item, cut(c.Values.Text("focus"), 300), areas, pass, c.Person.UserID, c.Now}, &id)
	if err != nil {
		return none, err
	}
	if !found {
		return none, desk.Refuse("This course is open for online learning already.")
	}
	if err := c.Audit("teacher_learning.course_opened", "TeacherCourse", id, map[string]any{"name": name}); err != nil {
		return none, err
	}
	return desk.Answer{Message: name + " is open for online learning. Impact Assessment confirms its SSA interventions.", Redirect: Root + "/courses/" + id}, nil
}

func (s *Service) oneCourse(c *desk.Call, id string) (course, error) {
	list, err := desk.Rows[course](c, courseSQL+`k.id::text = $1`, id)
	if err != nil {
		return course{}, err
	}
	if len(list) == 0 {
		return course{}, desk.Refuse("This course is not here any more.")
	}
	return list[0], nil
}

func (s *Service) courseForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	if _, _, err := s.runner(c); err != nil {
		return nil, err
	}
	k, err := s.oneCourse(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	return desk.Form("Edit the course", k.Name, "Save changes", desk.Note("Its name and set-up are the Project Coordinator's.", "info"), desk.Area("focus", "What it develops", k.Focus, false, 300, ""), numberField("pass", "Lowest assessment that needs no refresher, out of 100", strconv.Itoa(k.Pass), 0, 100), desk.Tick("active", "New cohorts can be opened", k.Active, "")), nil
}

func (s *Service) saveCourse(c *desk.Call) (desk.Answer, error) {
	if _, _, err := s.runner(c); err != nil {
		return desk.Answer{}, err
	}
	pass, err := whole(c, "pass", 0, 100)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.course SET focus = $2, pass_mark = $3, active = $4, revision = revision + 1, updated_at = $5 WHERE id::text = $1`, c.Args[0], cut(c.Values.Text("focus"), 300), pass, c.Values.On("active"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Saved."}, c.Audit("teacher_learning.course_edited", "TeacherCourse", c.Args[0], map[string]any{"pass_mark": pass, "active": c.Values.On("active")})
}

func (s *Service) targetsForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, in, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	k, err := s.oneCourse(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	fy := c.Query.Get("fy")
	if !slices.Contains(schooldirectory.FYOptions(c.Now), fy) {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	out := []*desk.Item{hidden("fy", fy)}
	for _, p := range in {
		n := 0
		if _, err := c.One(`SELECT teachers FROM teacher_learning.course_target WHERE course_id::text = $1 AND country_id::text = $2 AND fy = $3`, []any{k.ID, p.ID, fy}, &n); err != nil {
			return nil, err
		}
		out = append(out, numberField("n_"+p.Code, p.Name, strconv.Itoa(n), 0, 1_000_000))
	}
	return desk.Form("Teachers to register in FY"+fy, k.Name, "Save targets", out...), nil
}

func (s *Service) saveTargets(c *desk.Call) (desk.Answer, error) {
	_, in, err := s.runner(c)
	if err != nil {
		return desk.Answer{}, err
	}
	fy := c.Values.Text("fy")
	if !slices.Contains(schooldirectory.FYOptions(c.Now), fy) {
		return desk.Answer{}, desk.Refuse("Choose the fiscal year again.")
	}
	set := map[string]any{"fy": fy}
	for _, p := range in {
		n, err := whole(c, "n_"+p.Code, 0, 1_000_000)
		if err != nil {
			return desk.Answer{}, err
		}
		if _, err := c.Exec(`INSERT INTO teacher_learning.course_target (course_id, country_id, fy, teachers, set_by, set_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6) ON CONFLICT (course_id, country_id, fy) DO UPDATE SET teachers = EXCLUDED.teachers, set_by = EXCLUDED.set_by, set_at = EXCLUDED.set_at`, c.Args[0], p.ID, fy, n, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		set[p.Code] = n
	}
	return desk.Answer{Message: "Targets saved."}, c.Audit("teacher_learning.course_targets", "TeacherCourse", c.Args[0], set)
}

// assesses refuses whoever is not a country's Impact Assessment.
func (s *Service) assesses(c *desk.Call) (*reader, error) {
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, err
	}
	if r.role != "ImpactAssessment" || len(r.home) == 0 {
		return nil, desk.Refuse(desk.NoPage)
	}
	return r, nil
}

// Areas are the SSA's interventions.
func areas(c *desk.Call) (desk.Choices, error) {
	return c.Pairs(`SELECT x, x FROM (SELECT DISTINCT intervention AS x FROM ssa_score WHERE intervention <> '' UNION SELECT unnest(interventions) FROM teacher_learning.course) y ORDER BY x`)
}

func (s *Service) areasForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	if _, err := s.assesses(c); err != nil {
		return nil, err
	}
	k, err := s.oneCourse(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	list, err := areas(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("SSA interventions", k.Name, "Confirm", desk.Checks("areas", "Which SSA scores should this course move?", k.Interventions, list.Options("")), desk.Note("Learning Impact compares these scores before and after teachers complete the course.", "info")), nil
}

func (s *Service) saveAreas(c *desk.Call) (desk.Answer, error) {
	if _, err := s.assesses(c); err != nil {
		return desk.Answer{}, err
	}
	list, err := areas(c)
	if err != nil {
		return desk.Answer{}, err
	}
	picked := c.Values.List("areas")
	if len(picked) == 0 || slices.ContainsFunc(picked, func(x string) bool { return !list.Has(x) }) {
		return desk.Answer{}, desk.Refuse("Choose at least one intervention from the list.")
	}
	if _, err := c.Exec(`UPDATE teacher_learning.course SET interventions = $2, validated_by = $3, validated_at = $4, revision = revision + 1, updated_at = $4 WHERE id::text = $1`, c.Args[0], picked, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Confirmed."}, c.Audit("teacher_learning.course_interventions", "TeacherCourse", c.Args[0], map[string]any{"interventions": picked})
}

// oneCohort is a cohort of a country the person runs.
func (s *Service) oneCohort(c *desk.Call, id string) (cohort, []place, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return cohort{}, nil, err
	}
	list, err := desk.Rows[cohort](c, cohortSQL+`h.id::text = $1`, id)
	if err != nil {
		return cohort{}, nil, err
	}
	if len(list) == 0 || !slices.ContainsFunc(m, func(p place) bool { return slices.Contains(list[0].Countries, p.ID) }) {
		return cohort{}, nil, desk.Refuse("This cohort is not here any more.")
	}
	return list[0], m, nil
}

func (s *Service) cohortForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	h := cohort{Opens: c.Today(), Closes: c.Today().AddDate(0, 0, 28), Starts: c.Today().AddDate(0, 0, 35), Ends: c.Today().AddDate(0, 3, 35), Waitlist: true, Unlisted: true, CourseID: c.Query.Get("course")}
	title, submit := "New cohort", "Create the cohort"
	if len(m) == 1 {
		h.Countries = ids(m)
	}
	if len(c.Args) > 0 {
		if h, _, err = s.ownCohort(c, c.Args[0]); err != nil {
			return nil, err
		}
		title, submit = "Edit the cohort", "Save changes"
	}
	out := []*desk.Item{}
	if len(c.Args) == 0 {
		list, err := c.Pairs(`SELECT id::text, name FROM teacher_learning.course WHERE active ORDER BY name, id`)
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return desk.Informs(title, "", desk.Note("Open a course for online learning first.", "warning"), desk.Link("Open a course", Root+"/courses/open")), nil
		}
		out = append(out, desk.Select("course", "Course", h.CourseID, true, list.Options("Choose a course")))
	}
	iso := func(t time.Time) string { return t.Format(time.DateOnly) }
	number := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	out = append(out, desk.Input("text", "name", "Name", h.Name, true), desk.Checks("countries", "Countries", h.Countries, named(m).Options("")), desk.Heading("Registration"), desk.Day("opens", "Opens", iso(h.Opens), true, ""), desk.Day("closes", "Closes", iso(h.Closes), true, "The last day a teacher can register."),
		desk.Heading("Learning"), desk.Day("starts", "Begins", iso(h.Starts), true, ""), desk.Day("ends", "Ends", iso(h.Ends), true, ""), desk.Heading("Places"), helped(numberField("capacity", "Places in all", number(h.Capacity), 0, 1_000_000), "Leave empty for no limit."), helped(numberField("per_school", "Most teachers from one school", number(h.PerSchool), 0, 10_000), "Leave empty for no limit."),
		desk.Tick("waitlist", "Keep a waiting list when it is full", h.Waitlist, ""), desk.Tick("unlisted", "Teachers of schools not in Edify may join", h.Unlisted, "Their school is kept apart as a prospective school."))
	if len(m) > 1 {
		out = append(out, desk.Heading("Places kept for each country"), desk.Line("Leave a country empty to let it share the places in all."))
		for _, p := range m {
			n := 0
			if h.ID != "" {
				if _, err := c.One(`SELECT seats FROM teacher_learning.cohort_country WHERE cohort_id::text = $1 AND country_id::text = $2`, []any{h.ID, p.ID}, &n); err != nil {
					return nil, err
				}
			}
			out = append(out, numberField("seats_"+p.Code, p.Name, number(n), 0, 1_000_000))
		}
	}
	return desk.Form(title, h.Course, submit, out...), nil
}

func (s *Service) saveCohort(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	_, m, err := s.runner(c)
	if err != nil {
		return none, err
	}
	v := c.Values
	days := [4]time.Time{}
	for i, name := range []string{"opens", "closes", "starts", "ends"} {
		d, ok := desk.ISODay(v.Text(name))
		if !ok {
			return none, desk.Refuse("Choose the four dates.")
		}
		days[i] = d
	}
	if days[1].Before(days[0]) || days[3].Before(days[2]) {
		return none, desk.Refuse("The last day cannot be before the first.")
	}
	if v.Text("name") == "" {
		return none, desk.Refuse("Give the cohort a name.")
	}
	picked := v.List("countries")
	if len(picked) == 0 || slices.ContainsFunc(picked, func(x string) bool { return !in(m, x) }) {
		return none, desk.Refuse("Tick at least one country.")
	}
	capacity, err := whole(c, "capacity", 0, 1_000_000)
	if err != nil {
		return none, err
	}
	per, err := whole(c, "per_school", 0, 10_000)
	if err != nil {
		return none, err
	}
	id, kept := "", 0
	if len(c.Args) > 0 {
		h, _, err := s.ownCohort(c, c.Args[0])
		if err != nil {
			return none, err
		}
		if h.Status == "archived" {
			return none, desk.Refuse("An archived cohort does not change.")
		}
		// The lock an approval takes: a smaller limit never slips under one
		// being given.
		if _, err := c.Exec(`SELECT 1 FROM teacher_learning.cohort WHERE id::text = $1 FOR UPDATE`, h.ID); err != nil {
			return none, err
		}
		given := 0
		if _, err := c.One(`SELECT count(*)::int FROM teacher_learning.application WHERE cohort_id::text = $1 AND status = 'approved'`, []any{h.ID}, &given); err != nil {
			return none, err
		}
		if capacity > 0 && capacity < given {
			return none, desk.Refuse("%d teachers are approved already, so it needs at least that many places.", given)
		}
		out, err := desk.Column[string](c, `SELECT DISTINCT country_id::text FROM teacher_learning.application WHERE cohort_id::text = $1 AND country_id::text <> ALL($2)
 UNION SELECT country_id::text FROM teacher_learning.cohort_country WHERE cohort_id::text = $1 AND country_id::text <> ALL($2) AND COALESCE((counts->>'registered')::int, 0) > 0`, h.ID, picked)
		if err != nil {
			return none, err
		}
		if len(out) > 0 {
			return none, desk.Refuse("%s has registrations, so it stays.", first(named(m).Label(out[0])))
		}
		if _, err := c.Exec(`UPDATE teacher_learning.cohort SET name = $2, opens_on = $3, closes_on = $4, starts_on = $5, ends_on = $6, capacity = $7, per_school = $8, waitlist = $9, unlisted = $10, revision = revision + 1, updated_at = $11 WHERE id::text = $1`, h.ID, cut(v.Text("name"), 160), days[0], days[1], days[2], days[3], capacity, per, v.On("waitlist"), v.On("unlisted"), c.Now); err != nil {
			return none, err
		}
		id = h.ID
	} else {
		k, err := s.oneCourse(c, v.Text("course"))
		if err != nil {
			return none, desk.Refuse("Choose a course from the list.")
		}
		if !k.Active {
			return none, desk.Refuse("This course takes no new cohorts.")
		}
		if days[1].Before(c.Today()) {
			return none, desk.Refuse("Registration would close before today.")
		}
		var region *string
		if i := slices.IndexFunc(m, func(p place) bool { return p.ID == picked[0] }); i >= 0 {
			region = &m[i].Region
		}
		if _, err := c.One(`INSERT INTO teacher_learning.cohort (code, course_id, name, region_id, opens_on, closes_on, starts_on, ends_on, capacity, per_school, waitlist, unlisted, created_by, created_at, updated_at)
 SELECT $1 || '-' || (SELECT count(*) + 1 FROM teacher_learning.cohort h WHERE h.course_id = $2::uuid)::text || '-' || upper(substr(md5(random()::text), 1, 4)), $2::uuid, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $14 RETURNING id::text`,
			[]any{cut(k.Code, 36), k.ID, cut(v.Text("name"), 160), region, days[0], days[1], days[2], days[3], capacity, per, v.On("waitlist"), v.On("unlisted"), c.Person.UserID, c.Now}, &id); err != nil {
			return none, err
		}
	}
	if _, err := c.Exec(`UPDATE teacher_learning.cohort_country SET dropped = true WHERE cohort_id::text = $1 AND country_id::text <> ALL($2)`, id, picked); err != nil {
		return none, err
	}
	for _, p := range m {
		if !slices.Contains(picked, p.ID) {
			continue
		}
		seats, err := whole(c, "seats_"+p.Code, 0, 1_000_000)
		if err != nil {
			return none, err
		}
		kept += seats
		if seats == 0 && capacity > 0 && s.away(p) {
			return none, desk.Refuse("%s registers its teachers in its own copy of Edify, so say how many of the places it has.", p.Name)
		}
		if _, err := c.Exec(`INSERT INTO teacher_learning.cohort_country (cohort_id, country_id, seats, delivery) VALUES ($1::uuid, $2::uuid, $3, CASE WHEN $4 THEN 'waiting' ELSE 'here' END) ON CONFLICT (cohort_id, country_id) DO UPDATE SET seats = EXCLUDED.seats, dropped = false`, id, p.ID, seats, s.away(p)); err != nil {
			return none, err
		}
	}
	if capacity > 0 && kept > capacity {
		return none, desk.Refuse("The countries' places add up to %d, more than the %d in all.", kept, capacity)
	}
	if err := c.Audit("teacher_learning.cohort_saved", "TeacherCohort", id, map[string]any{"name": v.Text("name"), "capacity": capacity, "countries": picked}); err != nil {
		return none, err
	}
	if len(c.Args) > 0 {
		return desk.Answer{Message: "Saved."}, nil
	}
	if err := s.tellCoordinators(c, id, v.Text("name"), picked); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Cohort created. Open its registration when it is ready.", Redirect: Root + "/cohorts/" + id}, nil
}

// tellCoordinators tells the countries' Project Coordinators of a cohort.
func (s *Service) tellCoordinators(c *desk.Call, id, name string, countries []string) error {
	who, err := staffIn(c, countries, "ProjectCoordinator")
	if err != nil {
		return err
	}
	c.Tells(desk.Notice{Event: "teacher_learning.cohort_created", Category: "schedule", Priority: "normal", Title: "New cohort for teachers to learn online", Body: name, Kind: "teacher_cohort", ID: orgstructure.ShortID(id)}, who...)
	return nil
}

// staffIn are the active holders of some roles in some countries.
func staffIn(c *desk.Call, countries []string, roles ...string) ([]string, error) {
	return desk.Column[string](c, `SELECT u.id FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL AND u.active_role = ANY($2) AND EXISTS (SELECT 1 FROM country_registry.country k WHERE k.id::text = ANY($1) AND `+country.AccountIn("u.id", "k.id::text")+`) ORDER BY u.id`, countries, roles)
}

func (s *Service) publishForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	h, _, err := s.ownCohort(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	d := desk.Day("closes", "Closes", h.Closes.Format(time.DateOnly), true, "The last day a teacher can register.")
	d.GetField().MinDate = c.Today().Format(time.DateOnly)
	if h.Status == "closed" {
		return desk.Form("Reopen registration", h.Name, "Reopen registration", d, desk.Area("reason", "Reason", "", true, 500, "")), nil
	}
	return desk.Form("Open registration", h.Name, "Open registration", d, desk.Note("A public link is made. Anyone who has it can register from "+h.Opens.Format("2 January 2006")+", without an Edify account.", "info")), nil
}

func (s *Service) savePublish(c *desk.Call) (desk.Answer, error) {
	h, _, err := s.ownCohort(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	closes, ok := desk.ISODay(c.Values.Text("closes"))
	if !ok || closes.Before(c.Today()) || closes.Before(h.Opens) {
		return desk.Answer{}, desk.Refuse("Choose a coming day, after registration opens.")
	}
	reason := c.Values.Text("reason")
	if h.Status == "closed" && reason == "" {
		return desk.Answer{}, desk.Refuse("Say why it reopens.")
	}
	n, err := c.Exec(`UPDATE teacher_learning.cohort SET status = 'open', closes_on = $2, revision = revision + 1, updated_at = $3 WHERE id::text = $1 AND status IN ('draft', 'closed')`, h.ID, closes, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("Registration is open already, or the cohort is archived.")
	}
	if err := s.ensureLink(c, h.ID); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("teacher_learning.registration_opened", "TeacherCohort", h.ID, map[string]any{"closes": closes.Format(time.DateOnly), "reason": reason, "reopened": h.Status == "closed"}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Registration is open. Share its link from Registration link.", Redirect: Root + "/cohorts/" + h.ID}, nil
}

func (s *Service) saveClose(c *desk.Call) (desk.Answer, error) {
	return s.turn(c, "closed", "'open'", "teacher_learning.registration_closed", "Registration is closed.")
}

func (s *Service) saveArchive(c *desk.Call) (desk.Answer, error) {
	return s.turn(c, "archived", "'closed'", "teacher_learning.cohort_archived", "Archived.")
}

func (s *Service) turn(c *desk.Call, to, from, event, words string) (desk.Answer, error) {
	h, _, err := s.ownCohort(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	n, err := c.Exec(`UPDATE teacher_learning.cohort SET status = $2, revision = revision + 1, updated_at = $3 WHERE id::text = $1 AND status IN (`+from+`)`, h.ID, to, c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("The cohort changed meanwhile. Open it again.")
	}
	return desk.Answer{Message: words}, c.Audit(event, "TeacherCohort", h.ID, nil)
}

// RegisterPath is where a public registration link leads.
const RegisterPath = "/learn/register/"

func (s *Service) ensureLink(c *desk.Call, cohort string) error {
	_, err := c.Exec(`INSERT INTO teacher_learning.link (code, cohort_id, created_by, created_at) SELECT $2, $1::uuid, $3, $4 WHERE NOT EXISTS (SELECT 1 FROM teacher_learning.link l WHERE l.cohort_id = $1::uuid AND l.revoked_at IS NULL)`, cohort, code(12), c.Person.UserID, c.Now)
	return err
}

func (s *Service) linkForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	h, _, err := s.oneCohort(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	var link string
	found, err := c.One(`SELECT code FROM teacher_learning.link WHERE cohort_id::text = $1 AND revoked_at IS NULL ORDER BY created_at DESC LIMIT 1`, []any{h.ID}, &link)
	if err != nil {
		return nil, err
	}
	base := Root + "/cohorts/" + h.ID + "/link/"
	if !found {
		return desk.Informs("Registration link", h.Name, desk.Note("There is no link now, so nobody new can register.", "warning"), desk.Link("Make a link", base+"new")), nil
	}
	at := s.BaseURL + RegisterPath + link
	text := "Teachers: register for " + h.Course + " (" + h.Name + ") by " + h.Closes.Format("2 January 2006") + ". It is free and takes about three minutes: " + at
	out := []*desk.Item{desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Link to share", Value: at, ReadOnly: true, Help: "Anyone who has it can register. No Edify account is needed."}), desk.Field(&desk.F{Kind: "textarea", Name: "text", Label: "Message to copy", Value: text, ReadOnly: true}),
		desk.Link("Preview the form", at), desk.Link("QR code to print or show", at+"/qr.png"), desk.Link("Share on WhatsApp", "https://wa.me/?text="+escape(text)), desk.Link("Registrations received", Root+"/registrations?cohort="+h.ID), desk.Link("Replace the link", base+"new"), desk.Link("Revoke the link", base+"revoke")}
	if h.Status != "open" {
		out = append([]*desk.Item{desk.Note("Registration is closed, so the link says so to whoever opens it.", "warning")}, out...)
	}
	return desk.Informs("Registration link", h.Name, out...), nil
}

func (s *Service) saveNewLink(c *desk.Call) (desk.Answer, error) {
	if _, err := s.saveRevoke(c); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "A new link is ready under Registration link. The old one no longer works."}, s.ensureLink(c, c.Args[0])
}

func (s *Service) saveRevoke(c *desk.Call) (desk.Answer, error) {
	h, _, err := s.oneCohort(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE teacher_learning.link SET revoked_by = $2, revoked_at = $3 WHERE cohort_id::text = $1 AND revoked_at IS NULL`, h.ID, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Revoked. The link no longer works."}, c.Audit("teacher_learning.link_revoked", "TeacherCohort", h.ID, nil)
}
