package teacherlearning

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
)

// statuses are an application's states, and onboardings the steps of its
// TalentLMS onboarding once it is approved.
var (
	statuses = desk.Choices{{"received", "Registration received"}, {"review", "Under review"}, {"correction", "Correction asked"}, {"waitlisted", "Waiting list"}, {"approved", "Approved"}, {"declined", "Declined"}, {"withdrawn", "Withdrawn"}}
	tones    = map[string]string{"received": "info", "review": "info", "correction": "warning", "waitlisted": "warning", "approved": "success", "declined": "danger", "withdrawn": "neutral"}

	onboardings = desk.Choices{{"awaiting", "Awaiting onboarding"}, {"exported", "Exported for onboarding"}, {"created", "Account created"}, {"existing", "Existing account confirmed"}, {"enrolled", "Course enrollment confirmed"}, {"invited", "Invitation sent"}, {"activated", "Activation confirmed"}, {"correction", "Correction required"}, {"failed", "Unsuccessful"}}
	stepTones   = map[string]string{"awaiting": "warning", "exported": "info", "created": "info", "existing": "info", "enrolled": "success", "invited": "success", "activated": "success", "correction": "danger", "failed": "danger"}
)

// from is the application with its teacher, school and cohort: a, t, w, s, p,
// d, h and k.
const from = `teacher_learning.application a JOIN teacher_learning.teacher t ON t.id = a.teacher_id JOIN teacher_learning.cohort h ON h.id = a.cohort_id JOIN teacher_learning.course k ON k.id = h.course_id ` + placed

// placed is where the teacher t teaches now.
const placed = ` LEFT JOIN teacher_learning.teacher_school w ON w.teacher_id = t.id AND w.ends_on IS NULL LEFT JOIN school s ON s.id = w.school_id LEFT JOIN teacher_learning.prospect p ON p.id = w.prospect_id
 LEFT JOIN district d ON d.id = COALESCE(s.district_id, NULLIF(p.district_id, ''), NULLIF(t.district_id, ''))`

// listed is an application as the queues show it.
type listed struct {
	ID, Reference, Teacher, Number, Name, Email, Phone   string
	School, SchoolID, Prospect, District, Cohort, Course string
	Status, Onboarding, Account, AccountRef, Note        string
	At, Updated                                          time.Time
	Percent                                              *int
	Score                                                *float64
	Active, Started, Completed, Certified, AsOf          *time.Time
	Same                                                 bool
	Said                                                 string
}

const listedColumns = `a.id::text, a.reference, t.id::text, t.number, t.name, t.email, t.phone, COALESCE(s.name, p.name, ''), COALESCE(s.id, ''), COALESCE(p.id::text, ''), COALESCE(d.name, ''), h.name, k.name, a.status, a.onboarding, t.account, t.account_ref, a.note, a.created_at, a.updated_at,
 a.percent, a.score::float8, a.last_active_on::timestamptz, a.started_on::timestamptz, a.completed_on::timestamptz, a.certified_on::timestamptz, a.progress_as_of::timestamptz, t.same_as IS NOT NULL, COALESCE((SELECT string_agg(e.note, ' ' ORDER BY e.id) FROM teacher_learning.application_event e WHERE e.application_id = a.id AND e.what = 'said'), '')`

// schoolCell is a teacher's school, with what it is to Edify.
func schoolCell(name, id string) *screensv1.PageCell {
	if id != "" {
		return &screensv1.PageCell{Text: name, Href: "/schools/" + id}
	}
	if name == "" {
		return regional.Cell(regional.None)
	}
	return regional.Cell(name + " (not in Edify)")
}

func (v *view) registrationsPage(rest []string) (*screensv1.GetPageResponse, error) {
	if len(rest) == 1 {
		return v.registration(rest[0])
	}
	cohorts, err := pairsOf(v.ctx, v.s.DB, "reading the cohorts", `SELECT ARRAY[h.id::text, k.name || ', ' || h.name]::text[] FROM teacher_learning.cohort h JOIN teacher_learning.course k ON k.id = h.course_id WHERE h.status <> 'archived' OR h.id::text = $1 ORDER BY h.starts_on DESC, h.code`, v.query.Get("cohort"))
	if err != nil {
		return nil, err
	}
	in := v.filter("cohort", "Cohort", "Every cohort", cohorts)
	w := where{}
	w.and("a.country_id::text = ANY(%s)", ids(v.places))
	if in.Value != "" {
		w.and("a.cohort_id::text = %s", in.Value)
	}
	q, sought := v.sought()
	if q != "" {
		w.and("t.name ILIKE %[1]s OR t.email ILIKE %[1]s OR t.phone LIKE %[1]s OR a.reference ILIKE %[1]s OR s.name ILIKE %[1]s OR p.name ILIKE %[1]s", like(q))
	}
	switch v.tab {
	case "onboarding":
		return v.onboarding(w, in, sought)
	case "progress":
		return v.progress(w, in, sought)
	}
	status := v.filter("status", "Status", "Waiting for a decision", append(desk.Choices{{"all", "Every status"}}, statuses...))
	kind := v.filter("school", "School", "Every school", desk.Choices{{"edify", "In Edify"}, {"prospect", "Not in Edify"}, {"none", "Not known"}})
	n, err := v.counts(w)
	if err != nil {
		return nil, err
	}
	switch status.Value {
	case "":
		w.and("a.status IN ('received', 'review', 'correction', 'waitlisted')")
	case "all":
	default:
		w.and("a.status = %s", status.Value)
	}
	switch kind.Value {
	case "edify":
		w.and("w.school_id IS NOT NULL")
	case "prospect":
		w.and("w.school_id IS NULL AND w.prospect_id IS NOT NULL")
	case "none":
		w.and("w.id IS NULL")
	}
	list, pager, total, err := window[listed](v, "reading the registrations", "registrations_page", listedColumns, from, w, "a.created_at, a.id")
	if err != nil {
		return nil, err
	}
	rows, runs := []*screensv1.PageRow{}, v.runs()
	for _, x := range list {
		r := regional.RowOf(regional.Link(x.Name, Root+"/registrations/"+x.ID), schoolCell(x.School, x.SchoolID), regional.Cell(regional.OrNone(x.District)), regional.Cell(x.Course), regional.Cell(x.Cohort), regional.Cell(regional.When(&x.At)), regional.Badge(statuses.Label(x.Status), tones[x.Status]))
		if x.Same {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "Look at this", Value: "May be the same person as another teacher in the directory."})
		}
		if x.Said != "" {
			r.Details = append(r.Details, &screensv1.PageFact{Label: "The form says", Value: x.Said})
		}
		if runs {
			r.PickId, r.PickLabel = x.ID, "Select "+x.Name
		}
		rows = append(rows, r)
	}
	h := v.header("Teacher Registrations", "Who registered through the public links. Approving gives a place on the cohort; it enrols nobody in TalentLMS.", v.find("Find a registration", "registrations"))
	out := answer(h, v.filters(in, status, kind), sought, regional.Strip("", regional.MetricOf("Waiting for a decision", regional.Count(n["received"]+n["review"]), "", v.at("/registrations")), regional.MetricOf("Waiting list", regional.Count(n["waitlisted"]), "", v.at("/registrations", "status", "waitlisted")),
		regional.MetricOf("Correction asked", regional.Count(n["correction"]), "", v.at("/registrations", "status", "correction")), regional.MetricOf("Approved", regional.Count(n["approved"]), "", v.at("/registrations", "status", "approved"))),
		tableOf("Registrations", "Nobody here with these filters.", pager, total, cols("Teacher", "School", "District", "Course", "Cohort", "Registered", "Status"), rows))
	if runs {
		h.Actions = append(h.Actions, desk.Button("Register a teacher", Root+"/teachers/add", false), desk.Button("Upload registrations", Root+"/uploads/new?kind=registrations", false))
		out.Selection = picks("registrations selected", "Approve", Root+"/registrations/decide?to=approved", "Take under review", Root+"/registrations/decide?to=review", "Waiting list", Root+"/registrations/decide?to=waitlisted", "Ask for a correction", Root+"/registrations/decide?to=correction", "Decline", Root+"/registrations/decide?to=declined")
	}
	return out, nil
}

// picks are the actions on ticked rows: a label, then its form.
func picks(noun string, list ...string) *screensv1.PageSelection {
	out := &screensv1.PageSelection{Noun: noun}
	for i := 0; i+1 < len(list); i += 2 {
		out.Actions = append(out.Actions, &screensv1.PageSelectionAction{Label: list[i], Href: list[i+1], Param: "ids", Joined: true})
	}
	return out
}

func (v *view) counts(w where) (map[string]int, error) {
	type line struct {
		Status string
		N      int
	}
	list, err := rowsOf[line](v.ctx, v.s.DB, "counting the registrations", `SELECT a.status, count(*)::int FROM `+from+` WHERE `+w.sql()+` GROUP BY 1`, w.args...)
	out := map[string]int{}
	for _, x := range list {
		out[x.Status] = x.N
	}
	return out, err
}

func (v *view) registration(id string) (*screensv1.GetPageResponse, error) {
	w := where{}
	w.and("a.country_id::text = ANY(%s)", ids(v.places))
	w.and("a.id::text = %s", id)
	list, _, _, err := window[listed](v, "reading a registration", "x", listedColumns, from, w, "a.id")
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, gone()
	}
	x := list[0]
	h := v.header(x.Name, x.Course+", "+x.Cohort)
	h.BackLabel, h.BackHref = "Teacher Registrations", v.at("/registrations")
	h.Badges = []*screensv1.PageBadge{{Text: statuses.Label(x.Status), Tone: tones[x.Status]}}
	if v.runs() {
		at := Root + "/registrations/decide?ids=" + x.ID + "&to="
		if x.Status != "approved" && x.Status != "declined" && x.Status != "withdrawn" {
			h.Actions = append(h.Actions, desk.Button("Approve", at+"approved", true))
		}
		for _, to := range []string{"review", "correction", "waitlisted", "declined", "withdrawn", "received"} {
			if slices.Contains(decisions[to].From, x.Status) && (to != "withdrawn" || x.Status == "approved") {
				h.Actions = append(h.Actions, desk.Button(decisions[to].Label, at+to, false))
			}
		}
	}
	type step struct {
		What, Note, By string
		At             time.Time
	}
	steps, err := rowsOf[step](v.ctx, v.s.DB, "reading a registration's history", `SELECT e.what, e.note, COALESCE(u.name, ''), e.at FROM teacher_learning.application_event e LEFT JOIN "user" u ON u.id = e.by_user_id WHERE e.application_id::text = $1 ORDER BY e.id`, x.ID)
	if err != nil {
		return nil, err
	}
	rows := []*screensv1.PageRow{}
	for _, e := range steps {
		rows = append(rows, regional.RowOf(regional.Cell(regional.When(&e.At)), regional.Cell(stepWords(e.What)), regional.Cell(regional.OrNone(e.Note)), regional.Cell(first(e.By, "The teacher"))))
	}
	school := x.School
	if x.SchoolID == "" && school != "" {
		school += " (not in Edify)"
	}
	step2 := ""
	if x.Onboarding != "" {
		step2 = onboardings.Label(x.Onboarding)
	}
	about := facts("Registration", "Reference", x.Reference, "Teacher number", x.Number, "Email", x.Email, "Telephone", x.Phone, "School", school, "District", x.District, "Registered", regional.When(&x.At), "TalentLMS onboarding", step2, "Reason given", x.Note, "The form says", x.Said)
	return answer(h, about, &screensv1.PageBlock{Kind: &screensv1.PageBlock_Panel{Panel: &screensv1.PagePanel{Items: []*screensv1.PagePanelItem{{Kind: &screensv1.PagePanelItem_Links{Links: &screensv1.PageLinks{Links: []*screensv1.PageLink{{Text: "Open the teacher's profile", Href: Root + "/teachers/" + x.Teacher}}}}}}}}},
		regional.Paged("What happened", "", cols("When", "Step", "Note", "By"), rows, v.query, "steps_page")), nil
}

// stepWords are an application event's words.
func stepWords(what string) string {
	if k, is := strings.CutPrefix(what, "on_"); is {
		return onboardings.Label(k)
	}
	if statuses.Has(what) {
		return statuses.Label(what)
	}
	return desk.Choices{{"said", "The form says something new"}, {"progress", "Progress updated"}, {"completed", "Completion confirmed"}, {"certified", "Certificate recorded"}, {"observed", "Seen in class"}, {"merged", "Joined with another record"}}.Label(what)
}

func (s *Service) registrationRoutes() []desk.Route {
	return []desk.Route{
		{Path: Root + "/(registrations|teachers|schools)/find", Drawer: s.findForm, Save: s.saveFind},
		{Path: Root + "/registrations/decide", Drawer: s.decideForm, Save: s.saveDecide},
	}
}

// findForm looks for a name in one of the lists: what was typed becomes the
// list's own filter, so it works the same on a phone.
func (s *Service) findForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	words := map[string][2]string{"registrations": {"Find a registration", "Name, email, telephone, reference or school"}, "teachers": {"Find a teacher", "Name, number, email, telephone or school"}, "schools": {"Find a school", "Name or school code"}}[c.Args[0]]
	return desk.Form(words[0], "", "Find", hidden("tab", c.Query.Get("tab")), hidden("country", c.Query.Get("country")), helped(desk.Input("text", "q", words[1], "", false), "Leave it empty to see everything.")), nil
}

func (s *Service) saveFind(c *desk.Call) (desk.Answer, error) {
	at := Root + "/" + c.Args[0] + "?tab=" + escape(c.Values.Text("tab")) + "&country=" + escape(c.Values.Text("country"))
	if q := cut(c.Values.Text("q"), 100); q != "" {
		at += "&q=" + escape(q)
	}
	return desk.Answer{Redirect: at}, nil
}

// ticked are the rows ticked: asked for in the address, then sent back by
// the form.
func ticked(c *desk.Call) []string {
	out := []string{}
	for _, id := range strings.Split(first(c.Values.Text("ids"), c.Query.Get("ids")), ",") {
		if len(id) == 36 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

func (s *Service) decideForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, m, err := s.runner(c)
	if err != nil {
		return nil, err
	}
	picked, to := ticked(c), c.Query.Get("to")
	names, err := desk.Column[string](c, `SELECT t.name FROM teacher_learning.application a JOIN teacher_learning.teacher t ON t.id = a.teacher_id WHERE a.id::text = ANY($1) AND a.country_id::text = ANY($2) ORDER BY t.name`, picked, ids(m))
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, desk.Refuse("Tick at least one.")
	}
	who := strings.Join(names, ", ")
	if len(names) > 8 {
		who = strings.Join(names[:8], ", ") + " and " + regional.Plural(len(names)-8, "other", "others")
	}
	out := []*desk.Item{hidden("ids", strings.Join(picked, ",")), hidden("to", to), desk.Line(who)}
	if to == "approved" {
		return desk.Form("Approve", regional.Plural(len(names), "registration", "registrations"), "Approve", append(out, desk.Note("Places are given in the order people registered. When none is left, the rest go on the waiting list. Each one approved is told, and waits for TalentLMS onboarding.", "info"))...), nil
	}
	d, known := decisions[to]
	if !known {
		return nil, desk.Refuse("Choose what to do.")
	}
	if d.Reason {
		out = append(out, desk.Area("note", "Reason", "", true, 500, ""))
	}
	if to == "correction" || to == "declined" {
		out = append(out, desk.Note("The teacher is told, with this reason.", "info"))
	}
	return desk.Form(d.Label, regional.Plural(len(names), "registration", "registrations"), d.Label, out...), nil
}

func (s *Service) saveDecide(c *desk.Call) (desk.Answer, error) {
	to := first(c.Values.Text("to"), c.Query.Get("to"))
	if to == "approved" {
		n, err := s.Approve(c, ticked(c))
		return desk.Answer{Message: upper(n.words())}, err
	}
	n, left, err := s.Decide(c, ticked(c), to, cut(c.Values.Text("note"), 500))
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("None of these can be %s now.", decisions[to].Verb)
	}
	words := regional.Plural(n, "registration", "registrations") + " " + decisions[to].Verb + "."
	if left > 0 {
		words += " " + regional.Plural(left, "was", "were") + " left as it was."
	}
	return desk.Answer{Message: words}, nil
}

func upper(s string) string { return desk.Upper1(s) }
