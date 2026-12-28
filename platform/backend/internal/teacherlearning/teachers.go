package teacherlearning

import (
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// answersFor is the SQL that an officer, or the officer's lead, answers for
// the school aliased s. Its one value is the user.
const answersFor = `EXISTS (SELECT 1 FROM staff_profile o WHERE o.id = s.account_owner_id AND (o.user_id = %[1]s OR EXISTS (SELECT 1 FROM staff_supervisor_assignment sv JOIN staff_profile l ON l.id = sv.supervisor_id WHERE sv.supervisee_id = o.id AND l.user_id = %[1]s)))`

// scope keeps a list to the teachers a reader may see: their countries', and
// for an officer or a lead only those of the schools they answer for.
func (v *view) scope(w *where) {
	w.and("t.country_id::text = ANY(%s)", ids(v.places))
	w.and("t.merged_into IS NULL")
	if v.owned {
		w.and(answersFor, v.p.UserID)
	}
}

type teacher struct {
	ID, Number, Country, CountryName, Name, Email, Phone, Whatsapp string
	DistrictID, District, Post                                     string
	Subjects, Grades                                               []string
	Qualification                                                  string
	Experience                                                     *int
	Language                                                       string
	Smartphone, Computer                                           bool
	Internet                                                       string
	Before                                                         bool
	Needs                                                          string
	Consent                                                        *time.Time
	MayWrite                                                       bool
	Account, AccountRef, SameAs, Source                            string
	Created                                                        time.Time
	School, SchoolID, Prospect                                     string
	Officer                                                        string
}

const teacherColumns = `t.id::text, t.number, t.country_id::text, (SELECT c.name FROM country_registry.country c WHERE c.id = t.country_id), t.name, t.email, t.phone, t.whatsapp, t.district_id, COALESCE(d.name, ''), t.post, t.subjects, t.grades, t.qualification, t.experience, t.language, t.smartphone, t.computer, t.internet, t.online_before, t.needs, t.consent_at, t.may_write,
 t.account, t.account_ref, COALESCE(t.same_as::text, ''), t.source, t.created_at, COALESCE(s.name, p.name, ''), COALESCE(s.id, ''), COALESCE(p.id::text, ''), COALESCE((SELECT u.name FROM staff_profile o JOIN "user" u ON u.id = o.user_id WHERE o.id = s.account_owner_id), '')`

// soughtTeacher finds teachers by what is known of them or by their school,
// each looked for in its own table: joined first, thirty thousand teachers
// are read with their schools to find one.
const soughtTeacher = `t.id IN (SELECT x.id FROM teacher_learning.teacher x WHERE x.name ILIKE %[1]s OR x.number ILIKE %[1]s OR x.email ILIKE %[1]s OR x.phone LIKE %[1]s
 UNION ALL SELECT x.teacher_id FROM teacher_learning.teacher_school x JOIN school y ON y.id = x.school_id WHERE x.ends_on IS NULL AND y.name ILIKE %[1]s
 UNION ALL SELECT x.teacher_id FROM teacher_learning.teacher_school x JOIN teacher_learning.prospect y ON y.id = x.prospect_id WHERE x.ends_on IS NULL AND y.name ILIKE %[1]s)`

const teacherFrom = `teacher_learning.teacher t ` + placed

func (v *view) teachersPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) == 1 {
		return v.teacher(rest[0])
	}
	courses, err := pairsOf(v.ctx, v.s.DB, "reading the courses", `SELECT ARRAY[id::text, name]::text[] FROM teacher_learning.course ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	course := v.filter("course", "Course", "Every course", courses)
	state := v.filter("state", "Learning", "Any", learnerstate.Choices())
	school := v.filter("school", "School", "Every school", desk.Choices{{"edify", "In Edify"}, {"prospect", "Not in Edify"}, {"none", "Not known"}})
	look := v.filter("look", "To look at", "Everyone", desk.Choices{{"same", "May be the same person twice"}})
	w := where{}
	v.scope(&w)
	q, sought := v.sought()
	if q != "" {
		w.and(soughtTeacher, like(q))
	}
	if course.Value != "" || state.Value != "" {
		w.and("EXISTS (SELECT 1 FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id WHERE a.teacher_id = t.id AND (%[1]s = '' OR h.course_id::text = %[1]s) AND "+strings.ReplaceAll(stateOr(state.Value), "%", "%%")+")", course.Value)
	}
	switch school.Value {
	case "edify":
		w.and("w.school_id IS NOT NULL")
	case "prospect":
		w.and("w.school_id IS NULL AND w.prospect_id IS NOT NULL")
	case "none":
		w.and("w.id IS NULL")
	}
	if look.Value == "same" {
		w.and("t.same_as IS NOT NULL")
	}
	type line struct {
		ID, Number, Name, Phone, Email, School, SchoolID, District string
		Courses, Completed, Certificates                           int
		Status                                                     string
		Same                                                       bool
	}
	list, pager, total, err := window[line](v, "reading the teachers", "teachers_page", `t.id::text, t.number, t.name, t.phone, t.email, COALESCE(s.name, p.name, ''), COALESCE(s.id, ''), COALESCE(d.name, ''),
 (SELECT count(*) FROM teacher_learning.application a WHERE a.teacher_id = t.id AND `+learnerstate.Of("registered")+`)::int, (SELECT count(*) FROM teacher_learning.application a WHERE a.teacher_id = t.id AND a.completed_on IS NOT NULL)::int, (SELECT count(*) FROM teacher_learning.application a WHERE a.teacher_id = t.id AND a.certified_on IS NOT NULL)::int,
 `+standing+`, t.same_as IS NOT NULL`, teacherFrom, w, "lower(t.name), t.id")
	if err != nil {
		return nil, err
	}
	rows, runs := []*screensv1.PageRow{}, v.runs()
	for _, x := range list {
		st := stands[x.Status]
		r := regional.RowOf(regional.Cell(x.Number), regional.Link(x.Name, Root+"/teachers/"+x.ID), schoolCell(x.School, x.SchoolID), regional.Cell(regional.OrNone(x.District)), regional.Cell(regional.Count(x.Courses)), regional.Cell(regional.Count(x.Completed)), regional.Cell(regional.Count(x.Certificates)), regional.Badge(st[0], st[1]))
		r.Details = append(r.Details, &screensv1.PageFact{Label: "Reach them at", Value: strings.Trim(x.Email+", "+x.Phone, ", ")})
		if x.Same {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Look at this", Value: "May be the same person as another teacher in the directory."})
		}
		if runs {
			r.PickId, r.PickLabel = x.ID, "Select "+x.Name
		}
		rows = append(rows, r)
	}
	about := "One record for each teacher, whatever number of courses they take."
	if v.owned {
		about = "Teachers of the schools you answer for who learn online."
	}
	h := v.header("Teachers", about, v.find("Find a teacher", "teachers"))
	out := answer(h, v.filters(course, state, school, look), sought, tableOf("Teachers", "No teacher here with these filters.", pager, total, cols("Teacher ID", "Teacher", "School", "District", "#Courses", "#Completed", "#Certificates", "Status"), rows))
	if runs {
		h.Actions = append(h.Actions, desk.Button("Register a teacher", Root+"/teachers/add", true))
		out.Selection = &screensv1.PageSelection{Noun: "teachers selected"}
		for _, k := range [][2]string{{"meeting", "Invite to a meeting"}, {"orientation", "Invite to an orientation"}, {"training", "Invite to online training"}, {"followup", "Schedule a follow-up"}} {
			out.Selection.Actions = append(out.Selection.Actions, &screensv1.PageSelectionAction{Label: k[1], Href: "/regional/meetings/plan?kind=" + k[0], Param: "teachers", Joined: true})
		}
	}
	return out, nil
}

func stateOr(key string) string {
	if key == "" {
		return "true"
	}
	return learnerstate.Of(key)
}

// standing is one word for where a teacher t stands over all their courses.
var standing = `COALESCE((SELECT CASE WHEN bool_or(` + learnerstate.Of("active") + `) THEN 'active' WHEN bool_or(` + learnerstate.Of("unknown") + `) THEN 'unknown' WHEN bool_or(` + learnerstate.Of("inactive") + `) THEN 'inactive' WHEN bool_or(` + learnerstate.Of("waiting") + `) THEN 'waiting' WHEN bool_or(a.completed_on IS NOT NULL) THEN 'completed' WHEN bool_or(` + learnerstate.Of("registered") + `) THEN 'registered' END FROM teacher_learning.application a WHERE a.teacher_id = t.id), 'none')`

var stands = map[string][2]string{"active": {"Active", "success"}, "unknown": {"No recent data", "neutral"}, "inactive": {"Inactive", "warning"}, "waiting": {"Awaiting onboarding", "warning"}, "completed": {"Completed", "success"}, "registered": {"Registered", "info"}, "none": {"On no course", "neutral"}}

var profileTabs = [][2]string{{"overview", "Overview"}, {"professional", "Professional Information"}, {"school", "School Affiliation"}, {"registrations", "Registrations"}, {"courses", "Online Courses"}, {"meetings", "Meetings and Orientations"}, {"attendance", "Attendance"}, {"progress", "Learning Progress"}, {"certificates", "Certificates"}, {"classroom", "Classroom Application"}, {"feedback", "Feedback"}, {"recommendations", "Recommendations"}}

func (v *view) teacher(id string) (*screensv1.GetPageResponse, error) {
	w := where{}
	v.scope(&w)
	w.and("t.id::text = %s", id)
	list, err := rowsOf[teacher](v.ctx, v.s.DB, "reading a teacher", `SELECT `+teacherColumns+` FROM `+teacherFrom+` WHERE `+w.sql(), w.args...)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		// A record joined with another leads to the one that stayed.
		var to string
		if err := v.s.DB.QueryRow(v.ctx, `SELECT merged_into::text FROM teacher_learning.teacher WHERE id::text = $1 AND merged_into IS NOT NULL AND country_id::text = ANY($2)`, id, ids(v.places)).Scan(&to); err == nil {
			return &screensv1.GetPageResponse{Redirect: Root + "/teachers/" + to}, nil
		} else if !none(err) {
			return nil, fail("reading a teacher", err)
		}
		return nil, gone()
	}
	t := list[0]
	tab := "overview"
	for _, x := range profileTabs {
		if x[0] == v.query.Get("tab") {
			tab = x[0]
		}
	}
	h := v.header(t.Name, t.Number+", "+Posts.Label(t.Post))
	h.BackLabel, h.BackHref = "Teachers", v.at("/teachers")
	base := Root + "/teachers/" + t.ID
	if v.runs() {
		h.Actions = []*screensv1.PageAction{desk.Button("Edit", base+"/edit", false), desk.Button("Change school", base+"/move", false), desk.Button("Add to a cohort", base+"/enrol", true), desk.Button("Invite to a meeting", "/regional/meetings/plan?kind=meeting&teachers="+t.ID, false)}
	}
	out := &screensv1.GetPageResponse{Header: h}
	for _, x := range profileTabs {
		out.Tabs = append(out.Tabs, &screensv1.PageTab{Key: x[0], Label: x[1], Active: x[0] == tab})
	}
	school := t.School
	if t.SchoolID == "" && school != "" {
		school += " (not in Edify)"
	}
	learning, err := rowsOf[listed](v.ctx, v.s.DB, "reading a teacher's courses", `SELECT `+listedColumns+` FROM `+from+` WHERE t.id::text = $1 ORDER BY a.created_at DESC, a.id`, t.ID)
	if err != nil {
		return nil, err
	}
	yes := func(b bool) string {
		if b {
			return "Yes"
		}
		return "No"
	}
	add := func(b ...*screensv1.PageBlock) { out.Blocks = append(out.Blocks, b...) }
	switch tab {
	case "overview":
		done, certs, asOf := 0, 0, (*time.Time)(nil)
		for _, a := range learning {
			if a.Completed != nil {
				done++
			}
			if a.Certified != nil {
				certs++
			}
			if a.AsOf != nil && (asOf == nil || a.AsOf.After(*asOf)) {
				asOf = a.AsOf
			}
		}
		var invited, came int
		if err := v.s.DB.QueryRow(v.ctx, `SELECT count(*)::int, (count(*) FILTER (WHERE p.attendance IN ('present', 'partial')))::int FROM org_structure.meeting_person p JOIN org_structure.online_session s ON s.id = p.session_id AND s.status = 'completed' WHERE p.teacher_id::text = $1 AND p.removed_at IS NULL`, t.ID).Scan(&invited, &came); err != nil {
			return nil, fail("counting a teacher's meetings", err)
		}
		add(regional.Strip("", regional.MetricOf("Courses", regional.Count(len(learning)), "", base+"?tab=courses"), regional.MetricOf("Completed", regional.Count(done), "", base+"?tab=progress"), regional.MetricOf("Certificates", regional.Count(certs), "", base+"?tab=certificates"), regional.MetricOf("Meetings attended", regional.Of(came, invited), "", base+"?tab=attendance")))
		if t.SameAs != "" && v.runs() {
			var name, number string
			if err := v.s.DB.QueryRow(v.ctx, `SELECT name, number FROM teacher_learning.teacher WHERE id::text = $1`, t.SameAs).Scan(&name, &number); err != nil && !none(err) {
				return nil, fail("reading a teacher", err)
			}
			add(&screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Title: "This may be the same person twice", Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Text{Text: name + " (" + number + ") has the same telephone number."}}, {Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "Open " + name, Href: Root + "/teachers/" + t.SameAs}, {Text: "Decide", Href: base + "/same"}}}}}}}}})
		}
		add(facts("Teacher", "Country", t.CountryName, "School", school, "Responsible officer", t.Officer, "District", t.District, "Email", t.Email, "Telephone", t.Phone, "WhatsApp", t.Whatsapp, "TalentLMS account", accounts.Label(t.Account), "TalentLMS reference", t.AccountRef, "Learning data is from", day(asOf)))
	case "professional":
		experience := ""
		if t.Experience != nil {
			experience = regional.Plural(*t.Experience, "year", "years")
		}
		grades := []string{}
		for _, g := range t.Grades {
			grades = append(grades, Grades.Label(g))
		}
		add(facts("Professional information", "Role", Posts.Label(t.Post), "Subjects", strings.Join(t.Subjects, ", "), "Classes", strings.Join(grades, ", "), "Qualification", labelOr(Qualifications, t.Qualification), "Teaching experience", experience, "Language to learn in", t.Language),
			facts("Technology", "Smartphone", yes(t.Smartphone), "Computer", yes(t.Computer), "Internet", labelOr(Internets, t.Internet), "Learned online before", yes(t.Before), "Help needed", t.Needs),
			facts("Consent", "Agreed to the privacy notice", regional.When(t.Consent), "May be written to", yes(t.MayWrite)))
	case "school":
		type stay struct {
			School, ID, Prospect string
			From                 time.Time
			To                   *time.Time
			Linked               *time.Time
		}
		stays, err := rowsOf[stay](v.ctx, v.s.DB, "reading a teacher's schools", `SELECT COALESCE(s.name, p.name, ''), COALESCE(s.id, ''), COALESCE(p.name, ''), w.starts_on::timestamptz, w.ends_on::timestamptz, w.linked_at FROM teacher_learning.teacher_school w LEFT JOIN school s ON s.id = w.school_id LEFT JOIN teacher_learning.prospect p ON p.id = w.prospect_id WHERE w.teacher_id::text = $1 ORDER BY w.starts_on DESC, w.ends_on DESC NULLS FIRST`, t.ID)
		if err != nil {
			return nil, err
		}
		rows := []*screensv1.PageRow{}
		for _, x := range stays {
			to := "Now"
			if x.To != nil {
				to = day(x.To)
			}
			r := regional.RowOf(schoolCell(x.School, x.ID), regional.Cell(day(&x.From)), regional.Cell(to))
			if x.Linked != nil {
				r.Details = append(r.Details, &screensv1.PageFact{Label: "Became an Edify school", Value: regional.When(x.Linked)})
			}
			rows = append(rows, r)
		}
		add(regional.Table("Where they teach", "No school is known yet.", cols("School", "From", "Until"), rows))
	case "registrations":
		rows := []*screensv1.PageRow{}
		for _, a := range learning {
			link := regional.Cell(a.Reference)
			if v.runs() || len(v.region) > 0 {
				link = regional.Link(a.Reference, Root+"/registrations/"+a.ID)
			}
			rows = append(rows, regional.RowOf(link, regional.Cell(a.Course), regional.Cell(a.Cohort), regional.Cell(regional.When(&a.At)), regional.Badge(statuses.Label(a.Status), tones[a.Status])))
		}
		add(regional.Table("Registrations", "They have not registered on a cohort.", cols("Reference", "Course", "Cohort", "Registered", "Status"), rows))
	case "courses", "progress":
		rows := []*screensv1.PageRow{}
		for _, a := range learning {
			if a.Status == "declined" || a.Status == "withdrawn" {
				continue
			}
			rows = append(rows, regional.RowOf(regional.Cell(a.Course), regional.Cell(a.Cohort), stepCell(a), regional.Cell(percent(a.Percent)), regional.Cell(score(a.Score)), regional.Cell(day(a.Active)), regional.Cell(day(a.Completed)), regional.Cell(day(a.AsOf))))
		}
		add(regional.Table("Online courses", "They are on no course.", cols("Course", "Cohort", "TalentLMS onboarding", "#Progress", "#Assessment", "Last active", "Completed", "Reported on"), rows))
		if tab == "progress" {
			b, err := v.history(t.ID)
			if err != nil {
				return nil, err
			}
			add(b)
		}
	case "certificates":
		rows := []*screensv1.PageRow{}
		type cert struct {
			Course, Cohort, Number string
			On                     time.Time
		}
		list, err := rowsOf[cert](v.ctx, v.s.DB, "reading a teacher's certificates", `SELECT k.name, h.name, a.certificate_no, a.certified_on::timestamptz FROM teacher_learning.application a JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id WHERE a.teacher_id::text = $1 AND a.certified_on IS NOT NULL ORDER BY a.certified_on DESC`, t.ID)
		if err != nil {
			return nil, err
		}
		for _, x := range list {
			rows = append(rows, regional.RowOf(regional.Cell(x.Course), regional.Cell(x.Cohort), regional.Cell(regional.OrNone(x.Number)), regional.Cell(day(&x.On))))
		}
		add(regional.Table("Certificates", "No certificate is recorded.", cols("Course", "Cohort", "Certificate number", "Given on"), rows))
	case "meetings", "attendance":
		b, err := v.gatherings(t.ID, tab == "attendance")
		if err != nil {
			return nil, err
		}
		add(b)
	case "classroom":
		b, err := v.looks("o.teacher_id::text = $1", "", t.ID)
		if err != nil {
			return nil, err
		}
		add(b)
	case "feedback":
		b, err := v.opinions("a.teacher_id::text = $1", t.ID)
		if err != nil {
			return nil, err
		}
		add(b)
	case "recommendations":
		b, err := v.adviceOn("t.id::text = %s", t.ID)
		if err != nil {
			return nil, err
		}
		add(b)
	}
	return out, nil
}

var accounts = desk.Choices{{"", "None known"}, {"stated", "They say they have one"}, {"created", "Created"}, {"existing", "Existing, confirmed"}, {"active", "Active"}}

func labelOr(list desk.Choices, v string) string {
	if v == "" {
		return ""
	}
	return list.Label(v)
}

func stepCell(a listed) *screensv1.PageCell {
	if a.Onboarding == "" {
		return regional.Badge(statuses.Label(a.Status), tones[a.Status])
	}
	return regional.Badge(onboardings.Label(a.Onboarding), stepTones[a.Onboarding])
}

func percent(n *int) string {
	if n == nil {
		return regional.None
	}
	return strconv.Itoa(*n) + "%"
}

func score(n *float64) string {
	if n == nil {
		return regional.None
	}
	return regional.Percent(n)
}

// history is every reading of a teacher's progress.
func (v *view) history(id string) (*screensv1.PageBlock, error) {
	type reading struct {
		AsOf    time.Time
		Course  string
		Percent *int
		Score   *float64
		Active  *time.Time
		Entered time.Time
		File    string
	}
	list, err := rowsOf[reading](v.ctx, v.s.DB, "reading a teacher's progress", `SELECT g.as_of::timestamptz, k.name, g.percent, g.score::float8, g.last_active_on::timestamptz, g.at, COALESCE(u.file_name, 'Entered by hand') FROM teacher_learning.progress g JOIN teacher_learning.application a ON a.id = g.application_id JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id LEFT JOIN teacher_learning.upload u ON u.id = g.upload_id WHERE a.teacher_id::text = $1 ORDER BY g.as_of DESC, g.id DESC`, id)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		rows = append(rows, regional.RowOf(regional.Cell(day(&x.AsOf)), regional.Cell(x.Course), regional.Cell(percent(x.Percent)), regional.Cell(score(x.Score)), regional.Cell(day(x.Active)), regional.Cell(regional.When(&x.Entered)), regional.Cell(x.File)))
	}
	return regional.Paged("Every progress report", "No progress has been reported.", cols("True on", "Course", "#Progress", "#Assessment", "Last active", "Entered", "From"), rows, v.query, "history_page"), nil
}

// gatherings are the meetings a teacher was invited to; held keeps those
// that took place, with their attendance.
func (v *view) gatherings(id string, held bool) (*screensv1.PageBlock, error) {
	type line struct {
		ID, Title, Kind, Status, Answer, Attendance, Trouble string
		At                                                   time.Time
	}
	list, err := rowsOf[line](v.ctx, v.s.DB, "reading a teacher's meetings", `SELECT s.id::text, s.title, s.kind, s.status, p.answer, p.attendance, p.trouble, s.starts_at FROM org_structure.meeting_person p JOIN org_structure.online_session s ON s.id = p.session_id WHERE p.teacher_id::text = $1 AND p.removed_at IS NULL AND (NOT $2 OR s.status = 'completed') ORDER BY s.starts_at DESC`, id, held)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, x := range list {
		title := regional.Cell(x.Title)
		if len(v.region) > 0 {
			title = regional.Link(x.Title, "/regional/meetings/"+x.ID)
		}
		cell := regional.Badge(desk.Choices{{"", "No answer"}, {"yes", "Will attend"}, {"no", "Cannot attend"}, {"help", "Needs help"}}.Label(x.Answer), map[string]string{"": "neutral", "yes": "success", "no": "warning", "help": "danger"}[x.Answer])
		if x.Status == "completed" {
			cell = regional.Badge(desk.Choices{{"", "Not marked"}, {"present", "Present"}, {"partial", "Part of it"}, {"absent", "Absent"}}.Label(x.Attendance), map[string]string{"": "neutral", "present": "success", "partial": "warning", "absent": "danger"}[x.Attendance])
		} else if x.Status == "cancelled" {
			cell = regional.Badge("Cancelled", "neutral")
		}
		r := regional.RowOf(regional.Cell(x.At.In(homecountry.Zone()).Format("2 Jan 2006 15:04")), title, cell)
		if x.Trouble != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Trouble", Value: x.Trouble})
		}
		rows = append(rows, r)
	}
	name := map[bool]string{true: "Attendance", false: "Meetings and orientations"}[held]
	return regional.Paged(name, "None yet.", cols("When", "Meeting", map[bool]string{true: "Attendance", false: "Answer or attendance"}[held]), rows, v.query, "meetings_page"), nil
}

func (s *Service) teacherRoutes() []desk.Route {
	t := Root + "/teachers/" + uuidPart
	return []desk.Route{
		{Path: Root + "/teachers/add", Drawer: s.addForm, Save: s.saveAdd},
		{Path: t + "/edit", Drawer: s.teacherForm, Save: s.saveTeacher},
		{Path: t + "/move", Drawer: s.moveForm, Save: s.saveMove},
		{Path: t + "/enrol", Drawer: s.enrolForm, Save: s.saveEnrol},
		{Path: t + "/same", Drawer: s.sameForm, Save: s.saveSame},
	}
}

// oneTeacher is a teacher of a country the person runs.
func (s *Service) oneTeacher(c *desk.Call, id string) (teacher, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return teacher{}, err
	}
	list, err := desk.Rows[teacher](c, `SELECT `+teacherColumns+` FROM `+teacherFrom+` WHERE t.id::text = $1 AND t.country_id::text = ANY($2) AND t.merged_into IS NULL`, id, ids(m))
	if err != nil {
		return teacher{}, err
	}
	if len(list) == 0 {
		return teacher{}, desk.Refuse("This teacher is not here any more.")
	}
	return list[0], nil
}

func openCohorts(c *desk.Call, m []place) (desk.Choices, error) {
	return c.Pairs(`SELECT h.id::text, k.name || ', ' || h.name FROM teacher_learning.cohort h JOIN teacher_learning.course k ON k.id = h.course_id WHERE h.status <> 'archived' AND EXISTS (SELECT 1 FROM teacher_learning.cohort_country x WHERE x.cohort_id = h.id AND NOT x.dropped AND x.country_id::text = ANY($1)) ORDER BY h.starts_on DESC, h.code`, ids(m))
}

func districtsOf(c *desk.Call, m []place) (desk.Choices, error) {
	return c.Pairs(`SELECT d.id, CASE WHEN $2 THEN d.name || ', ' || k.name ELSE d.name END FROM district d JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias al ON al.alias = r.country JOIN country_registry.country k ON k.id = al.country_id WHERE k.id::text = ANY($1) ORDER BY k.name, d.name, d.id`, ids(m), len(m) > 1)
}

// about are the fields of a teacher that a form asks for.
func about(t teacher) []*desk.Item {
	years := ""
	if t.Experience != nil {
		years = strconv.Itoa(*t.Experience)
	}
	return []*desk.Item{desk.Input("text", "name", "Full name", t.Name, true), desk.Input("email", "email", "Email", t.Email, false), desk.Input("tel", "phone", "Telephone", t.Phone, false), desk.Input("tel", "whatsapp", "WhatsApp, when it is another number", t.Whatsapp, false),
		desk.Select("post", "Role", first(t.Post, "teacher"), true, Posts.Options("")), desk.Input("text", "subjects", "Subjects, with a comma between", strings.Join(t.Subjects, ", "), false), desk.Checks("grades", "Classes", t.Grades, Grades.Options("")), desk.Select("qualification", "Qualification", t.Qualification, false, Qualifications.Options("Not known")),
		numberField("experience", "Years of teaching", years, 0, 70), desk.Input("text", "language", "Language to learn in", t.Language, false), desk.Heading("Technology"), desk.Tick("smartphone", "Has a smartphone", t.Smartphone, ""), desk.Tick("computer", "Has a computer", t.Computer, ""), desk.Select("internet", "Internet", t.Internet, false, Internets.Options("Not known")), desk.Area("needs", "Help needed", t.Needs, false, 1000, "")}
}

// entryOf reads those fields.
func entryOf(c *desk.Call) Entry {
	v := c.Values
	e := Entry{Name: v.Text("name"), Email: v.Text("email"), Phone: v.Text("phone"), Whatsapp: v.Text("whatsapp"), Post: v.Text("post"), Subjects: strings.Split(v.Text("subjects"), ","), Grades: v.List("grades"), Qualification: v.Text("qualification"), Language: v.Text("language"), Smartphone: v.On("smartphone"), Computer: v.On("computer"), Internet: v.Text("internet"), Needs: v.Text("needs"), District: v.Text("district")}
	if n, err := strconv.Atoi(v.Text("experience")); err == nil {
		e.Experience = &n
	}
	return e
}

func (s *Service) addForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	cohorts, err := openCohorts(c, m)
	if err != nil {
		return nil, err
	}
	places, err := districtsOf(c, m)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{hidden("meeting", c.Query.Get("meeting")), desk.Select("country", "Country", m[0].ID, true, named(m).Options(""))}
	out = append(out, about(teacher{})...)
	out = append(out, desk.Heading("School"), desk.Select("district", "District", "", true, places.Options("Choose a district")), helped(desk.Input("text", "school", "School code", "", false), "For a school in Edify."), helped(desk.Input("text", "unlisted", "Or the school's name", "", false), "For a school that is not in Edify. It is kept apart as a prospective school."),
		desk.Heading("Learning"), desk.Select("cohort", "Cohort", c.Query.Get("cohort"), false, cohorts.Options("None now")), desk.Tick("consent", "The teacher agreed that Edify keeps these details", false, "Required."), desk.Tick("write", "The teacher agreed to be written to about their learning", false, ""))
	if c.Query.Get("meeting") != "" {
		out = append(out, desk.Note("They are also marked present at the meeting. Coming to a meeting enrols nobody on a course.", "info"))
	}
	return desk.Form("Register a teacher", "", "Register", out...), nil
}

func (s *Service) saveAdd(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	_, m, err := s.runner(c)
	if err != nil {
		return none, err
	}
	v := c.Values
	e := entryOf(c)
	e.Source, e.Country, e.Consent, e.MayWrite, e.Cohort = "manual", v.Text("country"), v.On("consent"), v.On("write"), v.Text("cohort")
	if !in(m, e.Country) {
		return none, desk.Refuse("Choose a country from the list.")
	}
	if !e.Consent {
		return none, desk.Refuse("Ask the teacher first whether Edify may keep these details, then tick it.")
	}
	if code := v.Text("school"); code != "" {
		if found, err := c.One(`SELECT id FROM school WHERE school_id = $1 AND deleted_at IS NULL`, []any{code}, &e.School); err != nil {
			return none, err
		} else if !found {
			return none, desk.Refuse("No school has the code %s.", cut(code, 40))
		}
	} else if name := v.Text("unlisted"); name != "" {
		e.Unlisted = &Unlisted{Name: name}
	}
	var id string
	message := "Registered in the teacher directory."
	if e.Cohort != "" {
		r, err := s.Register(c, e)
		if err != nil {
			return none, err
		}
		id = r.Teacher
		message = "Registered on the cohort. Approve them under Teacher Registrations."
		if r.Repeat {
			message = "They were on this cohort already."
		} else if r.Status == "waitlisted" {
			message = "The cohort is full, so they are on its waiting list."
		}
	} else {
		at := ""
		for _, p := range m {
			if p.ID == e.Country {
				at = p.Code
			}
		}
		if err := e.clean(at); err != nil {
			return none, err
		}
		if id, _, err = s.keepTeacher(c, e, at); err != nil {
			return none, err
		}
	}
	if err := c.Audit("teacher_learning.teacher_added", "Teacher", id, map[string]any{"cohort": e.Cohort}); err != nil {
		return none, err
	}
	if meeting := v.Text("meeting"); meeting != "" {
		if s.Meetings == nil {
			return none, desk.Refuse("Meetings are not open here.")
		}
		if _, _, err := s.Meetings.Open(c, meeting, true); err != nil {
			return none, err
		}
		if err := s.Meetings.Came(c, meeting, []orgstructure.Country{countryRef(e.Country)}, []string{id}); err != nil {
			return none, err
		}
		return desk.Answer{Message: message + " They are marked present.", Redirect: "/regional/meetings/" + meeting}, nil
	}
	return desk.Answer{Message: message, Redirect: Root + "/teachers/" + id}, nil
}

func (s *Service) teacherForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	return desk.Form("Edit the teacher", t.Number, "Save changes", append(about(t), desk.Heading("TalentLMS"), desk.Select("account", "Account", t.Account, false, accounts[1:].Options("None known")), desk.Input("text", "ref", "Reference or user name", t.AccountRef, false), desk.Tick("write", "Agreed to be written to about their learning", t.MayWrite, ""))...), nil
}

func (s *Service) saveTeacher(c *desk.Call) (desk.Answer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	e := entryOf(c)
	var at string
	if _, err := c.One(`SELECT code FROM country_registry.country WHERE id::text = $1`, []any{t.Country}, &at); err != nil {
		return desk.Answer{}, err
	}
	if err := e.clean(at); err != nil {
		return desk.Answer{}, err
	}
	account, ref := c.Values.Text("account"), cut(c.Values.Text("ref"), 120)
	if !accounts.Has(account) {
		return desk.Answer{}, desk.Refuse("Choose the account from the list.")
	}
	if taken, err := c.One(`SELECT true FROM teacher_learning.teacher WHERE country_id::text = $1 AND id::text <> $2 AND merged_into IS NULL AND ($3 <> '' AND email = $3 OR $4 <> '' AND account_ref = $4 OR $3 = '' AND email = '' AND phone = $5) LIMIT 1`, []any{t.Country, t.ID, e.Email, ref, e.Phone}, new(bool)); err != nil {
		return desk.Answer{}, err
	} else if taken {
		return desk.Answer{}, desk.Refuse("Another teacher has this email address, telephone number or TalentLMS reference.")
	}
	if _, err := c.Exec(`UPDATE teacher_learning.teacher SET name = $2, email = $3, phone = $4, whatsapp = $5, post = $6, subjects = $7, grades = $8, qualification = $9, experience = $10, language = $11, smartphone = $12, computer = $13, internet = $14, needs = $15, account = $16, account_ref = $17, may_write = $18, updated_at = $19 WHERE id::text = $1`,
		t.ID, e.Name, e.Email, e.Phone, e.Whatsapp, e.Post, e.Subjects, e.Grades, e.Qualification, e.Experience, e.Language, e.Smartphone, e.Computer, e.Internet, e.Needs, account, ref, c.Values.On("write"), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Saved."}, c.Audit("teacher_learning.teacher_edited", "Teacher", t.ID, map[string]any{"email_changed": e.Email != t.Email, "phone_changed": e.Phone != t.Phone})
}

func (s *Service) moveForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	places, err := districtsOf(c, slices.DeleteFunc(m, func(p place) bool { return p.ID != t.Country }))
	if err != nil {
		return nil, err
	}
	d := desk.Day("from", "Since", c.Today().Format(time.DateOnly), true, "")
	d.GetField().MaxDate = c.Today().Format(time.DateOnly)
	return desk.Form("Change school", t.Name, "Change school", desk.Facts("Now", first(t.School, "Not known")), d, helped(desk.Input("text", "school", "School code", "", false), "For a school in Edify."), helped(desk.Input("text", "unlisted", "Or the school's name", "", false), "For a school that is not in Edify."), desk.Select("district", "District of that school", t.DistrictID, false, places.Options("Choose a district")),
		desk.Note("Their old school, courses, attendance and certificates stay in their history.", "info")), nil
}

func (s *Service) saveMove(c *desk.Call) (desk.Answer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	since, ok := desk.ISODay(c.Values.Text("from"))
	if !ok || since.After(c.Today()) {
		return desk.Answer{}, desk.Refuse("Choose a day that is not in the future.")
	}
	e := Entry{Country: t.Country, District: c.Values.Text("district")}
	if code := c.Values.Text("school"); code != "" {
		if found, err := c.One(`SELECT id FROM school WHERE school_id = $1 AND deleted_at IS NULL`, []any{code}, &e.School); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("No school has the code %s.", cut(code, 40))
		}
	} else if name := c.Values.Text("unlisted"); name != "" {
		e.Unlisted = &Unlisted{Name: name}
	} else {
		return desk.Answer{}, desk.Refuse("Give the new school.")
	}
	school, prospect, name, err := s.schoolOf(c, e)
	if err != nil {
		return desk.Answer{}, err
	}
	if school != nil && *school == t.SchoolID || school == nil && prospect != nil && *prospect == t.Prospect {
		return desk.Answer{}, desk.Refuse("They teach there already.")
	}
	if _, err := c.Exec(`UPDATE teacher_learning.teacher_school SET ends_on = GREATEST(starts_on, $2::date) WHERE teacher_id::text = $1 AND ends_on IS NULL`, t.ID, since); err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`INSERT INTO teacher_learning.teacher_school (teacher_id, school_id, prospect_id, starts_on, by_user_id) VALUES ($1::uuid, $2, $3::uuid, $4, $5)`, t.ID, school, prospect, since, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	// A look at their teaching is asked of the officer of where they now are.
	if _, err := c.Exec(`UPDATE teacher_learning.observation SET state = 'dropped', updated_at = $2 WHERE teacher_id::text = $1 AND state = 'wanted'`, t.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := s.wantLooksWhere(c, "a.teacher_id::text = $1", t.ID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: t.Name + " now teaches at " + name + "."}, c.Audit("teacher_learning.teacher_moved", "Teacher", t.ID, map[string]any{"from": t.School, "to": name})
}

func (s *Service) enrolForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	cohorts, err := openCohorts(c, []place{{Country: countryRef(t.Country)}})
	if err != nil {
		return nil, err
	}
	return desk.Form("Add to a cohort", t.Name, "Add", desk.Select("cohort", "Cohort", "", true, cohorts.Options("Choose a cohort")), desk.Tick("approve", "Approve at once", true, "")), nil
}

func (s *Service) saveEnrol(c *desk.Call) (desk.Answer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	r, err := s.Register(c, Entry{Cohort: c.Values.Text("cohort"), Country: t.Country, Source: "manual", Name: t.Name, Email: t.Email, Phone: t.Phone, Post: t.Post})
	if err != nil {
		return desk.Answer{}, err
	}
	if r.Repeat {
		return desk.Answer{}, desk.Refuse("They are on this cohort already.")
	}
	message := "Added, and waiting for a decision under Teacher Registrations."
	if c.Values.On("approve") {
		n, err := s.Approve(c, []string{r.Application})
		if err != nil {
			return desk.Answer{}, err
		}
		message = upper(n.words())
	}
	return desk.Answer{Message: message}, nil
}

func (s *Service) sameForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	o, err := s.oneTeacher(c, t.SameAs)
	if err != nil {
		return nil, desk.Refuse("There is nothing to decide about this teacher.")
	}
	say := func(x teacher) string {
		return strings.Trim(strings.Join([]string{x.Name, x.Email, x.Phone, x.School}, ", "), ", ")
	}
	return desk.Form("One person or two?", "", "Save", desk.Facts(t.Number, say(t), o.Number, say(o)), desk.Select("same", "They are", "", true, desk.Choices{{"two", "Two people"}, {"one", "One person: keep " + o.Number}}.Options("Choose")),
		desk.Note("Joining them moves every registration, meeting and certificate to the record that stays. It cannot be undone.", "warning")), nil
}

func (s *Service) saveSame(c *desk.Call) (desk.Answer, error) {
	t, err := s.oneTeacher(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if t.SameAs == "" {
		return desk.Answer{}, desk.Refuse("There is nothing to decide about this teacher.")
	}
	switch c.Values.Text("same") {
	case "two":
		if _, err := c.Exec(`UPDATE teacher_learning.teacher SET same_as = NULL, updated_at = $2 WHERE id::text = $1`, t.ID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Kept as two people."}, c.Audit("teacher_learning.teachers_apart", "Teacher", t.ID, map[string]any{"other": t.SameAs})
	case "one":
		o, err := s.oneTeacher(c, t.SameAs)
		if err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: "Joined.", Redirect: Root + "/teachers/" + o.ID}, s.join(c, t, o)
	}
	return desk.Answer{}, desk.Refuse("Choose one or the other.")
}

// join moves everything of one record to another of the same person. What
// both have (the same cohort, the same meeting) stays with the first record,
// which nothing counts any more.
func (s *Service) join(c *desk.Call, t, o teacher) error {
	moved, err := desk.Column[string](c, `UPDATE teacher_learning.application a SET teacher_id = $2::uuid, updated_at = $3 WHERE a.teacher_id::text = $1 AND NOT EXISTS (SELECT 1 FROM teacher_learning.application b WHERE b.teacher_id = $2::uuid AND b.cohort_id = a.cohort_id) RETURNING a.id::text`, t.ID, o.ID, c.Now)
	if err != nil {
		return err
	}
	for _, id := range moved {
		if err := event(c, id, "merged", t.Number+" and "+o.Number+" were one person."); err != nil {
			return err
		}
	}
	for _, sql := range []string{
		`UPDATE teacher_learning.application SET status = 'withdrawn', note = 'The same person is on this cohort by another record.', updated_at = $3 WHERE teacher_id::text = $1 AND $2 <> ''`,
		`UPDATE teacher_learning.observation x SET teacher_id = $2::uuid, updated_at = $3 WHERE x.teacher_id::text = $1 AND EXISTS (SELECT 1 FROM teacher_learning.application a WHERE a.id = x.application_id AND a.teacher_id = $2::uuid)`,
		`UPDATE org_structure.meeting_person p SET teacher_id = $2::uuid WHERE p.teacher_id::text = $1 AND $3::timestamptz IS NOT NULL AND NOT EXISTS (SELECT 1 FROM org_structure.meeting_person q WHERE q.session_id = p.session_id AND q.teacher_id = $2::uuid)`,
		`UPDATE teacher_learning.teacher_school w SET ends_on = GREATEST(w.starts_on, $3::timestamptz::date) WHERE w.teacher_id::text = $1 AND w.ends_on IS NULL AND EXISTS (SELECT 1 FROM teacher_learning.teacher_school x WHERE x.teacher_id = $2::uuid AND x.ends_on IS NULL)`,
		`UPDATE teacher_learning.teacher_school SET teacher_id = $2::uuid WHERE teacher_id::text = $1 AND $3::timestamptz IS NOT NULL`,
		`UPDATE teacher_learning.teacher SET same_as = NULL WHERE same_as::text = $1 AND $2 <> '' AND $3::timestamptz IS NOT NULL`,
		`UPDATE teacher_learning.teacher SET merged_into = $2::uuid, same_as = NULL, updated_at = $3 WHERE id::text = $1`,
	} {
		if _, err := c.Exec(sql, t.ID, o.ID, c.Now); err != nil {
			return err
		}
	}
	if _, err := c.Exec(`UPDATE teacher_learning.teacher o SET email = CASE WHEN o.email = '' THEN t.email ELSE o.email END, whatsapp = CASE WHEN o.whatsapp = '' THEN t.whatsapp ELSE o.whatsapp END, account = CASE WHEN o.account IN ('', 'stated') THEN t.account ELSE o.account END, account_ref = CASE WHEN o.account_ref = '' THEN t.account_ref ELSE o.account_ref END, may_write = o.may_write OR t.may_write, consent_at = COALESCE(o.consent_at, t.consent_at), updated_at = $3 FROM teacher_learning.teacher t WHERE t.id::text = $1 AND o.id::text = $2`, t.ID, o.ID, c.Now); err != nil {
		return err
	}
	return c.Audit("teacher_learning.teachers_joined", "Teacher", o.ID, map[string]any{"joined": t.Number, "registrations": len(moved)})
}
