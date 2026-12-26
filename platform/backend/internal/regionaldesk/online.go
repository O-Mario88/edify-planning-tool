package regionaldesk

import (
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const onlinePage = root + "/online-training"

func onlineRoutes() []desk.Route {
	at := onlinePage + "/sessions/" + id
	return []desk.Route{
		{Path: onlinePage + "/schedule", Drawer: scheduleForm, Save: saveSession},
		{Path: at + "/invite", Drawer: inviteForm, Save: saveInvite},
		{Path: at + "/cancel", Drawer: closeForm("Cancel session", "Cancel session", "Reason"), Save: closeSession("cancelled")},
		{Path: at + "/complete", Drawer: closeForm("Mark as held", "Mark as held", "How it went"), Save: closeSession("completed")},
		{Path: onlinePage + "/attendance/" + id + "/" + id, Drawer: attendanceForm, Save: saveAttendance},
		{Path: onlinePage + "/followed-up/" + id + "/" + id, Drawer: followedForm, Save: saveFollowed},
	}
}

func courses(c *desk.Call) (desk.Choices, error) {
	type line struct{ ID, Name string }
	list, err := desk.Rows[line](c, `SELECT i.id, i.display_name FROM activity_catalogue_item i WHERE i.status = 'active' AND (i.is_training_course OR i.delivery_method = 'online') ORDER BY i.display_name, i.id`)
	out := desk.Choices{}
	for _, x := range list {
		out = append(out, [2]string{x.ID, x.Name})
	}
	return out, err
}

func scheduleForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, r, err := region(c, orgstructure.OnlineManage)
	if err != nil {
		return nil, err
	}
	list, err := courses(c)
	if err != nil {
		return nil, err
	}
	least, most := 10.0, 720.0
	return desk.Form("Schedule online session", r.Name, "Schedule session", desk.Select("course", "Course", "", true, list.Options("Choose from the training catalogue")), desk.Input("text", "title", "Session title", "", true),
		desk.Checks("countries", "Countries", nil, countryChoices(a.Countries(r.ID, orgstructure.OnlineManage)).Options("")), desk.Day("day", "Day", "", true, ""),
		desk.Field(&desk.F{Kind: "text", Name: "time", Label: "Start time", Required: true, Placeholder: "14:30", Help: homecountry.ClockName() + " time, 24 hours."}),
		desk.Field(&desk.F{Kind: "number", Name: "minutes", Label: "Length in minutes", Value: "60", Required: true, Min: &least, Max: &most}), desk.Input("text", "facilitator", "Facilitator", "", false),
		desk.Field(&desk.F{Kind: "text", Name: "join_link", Label: "Meeting link", Placeholder: "https://"})), nil
}

func saveSession(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, r, err := region(c, orgstructure.OnlineManage)
	if err != nil {
		return none, err
	}
	list, err := courses(c)
	if err != nil {
		return none, err
	}
	course := c.Values.Text("course")
	if !list.Has(course) {
		return none, desk.Refuse("Choose a course from the training catalogue.")
	}
	title, err := must(c, "title", "Name the session.", 200)
	if err != nil {
		return none, err
	}
	countries, err := chosen(c, "countries", a.Countries(r.ID, orgstructure.OnlineManage))
	if err != nil {
		return none, err
	}
	if len(countries) == 0 {
		return none, desk.Refuse("Tick at least one country.")
	}
	starts, err := time.ParseInLocation("2006-01-02 15:04", c.Values.Text("day")+" "+c.Values.Text("time"), c.Zone)
	if err != nil {
		return none, desk.Refuse("Give the day and the start time, such as 14:30.")
	}
	if starts.Before(c.Now.AddDate(0, 0, -31)) {
		return none, desk.Refuse("A session older than a month cannot be entered.")
	}
	day, _ := desk.ISODay(c.Values.Text("day"))
	if err := c.OpenDay(day); err != nil {
		return none, err
	}
	minutes, err := strconv.Atoi(c.Values.Text("minutes"))
	if err != nil || minutes < 10 || minutes > 720 {
		return none, desk.Refuse("Give a length from 10 to 720 minutes.")
	}
	link := c.Values.Text("join_link")
	if link != "" && (!strings.HasPrefix(link, "https://") || len(link) > 500) {
		return none, desk.Refuse("Give the meeting link as an address that starts with https://.")
	}
	facilitator := cut(c.Values.Text("facilitator"), 160)
	var made string
	// The SSA area is the course's own in the catalogue.
	if _, err := c.One(`INSERT INTO org_structure.online_session (region_id, catalogue_item_id, fy, title, starts_at, minutes, facilitator, join_link, ssa_intervention, created_by, created_at)
 SELECT $1::uuid, i.id, $3, $4, $5, $6, $7, $8, left(i.ssa_indicator_label, 60), $9, $10 FROM activity_catalogue_item i WHERE i.id = $2 RETURNING id::text`,
		[]any{r.ID, course, schooldirectory.FYOfDay(starts), title, starts, minutes, facilitator, link, c.Person.UserID, c.Now}, &made); err != nil {
		return none, err
	}
	for _, x := range countries {
		if _, err := c.Exec(`INSERT INTO org_structure.online_session_country (session_id, country_id) VALUES ($1::uuid, $2::uuid)`, made, x.ID); err != nil {
			return none, err
		}
	}
	// The countries' directors hear of it: their schools are invited next.
	to := []string{}
	for _, x := range a.Structure.Reports(r.ID) {
		if x.Position.Key == orgstructure.CD && x.Working && slices.ContainsFunc(x.Countries, func(k orgstructure.Country) bool { return slices.Contains(countries, k) }) {
			to = append(to, x.UserID)
		}
	}
	c.Tells(desk.Notice{Event: "online_training.scheduled", Category: "schedule", Priority: "normal", Title: "Online training scheduled for your schools", Body: title + ", " + starts.Format("2 Jan 2006 15:04") + " (" + homecountry.ClockName() + ").", Kind: "online_session", ID: orgstructure.ShortID(made), Sender: c.Person.UserID}, to...)
	return desk.Answer{Message: "Session scheduled. Now invite schools.", Redirect: onlinePage + "/sessions/" + made}, c.Audit("online_training.scheduled", "OnlineSession", made, map[string]any{"title": title, "course": course, "countries": orgstructure.IDs(countries), "starts_at": starts.Format(time.RFC3339)})
}

type session struct {
	ID, Region, Title, Status string
	Starts                    time.Time
	Countries                 []string
	allowed                   []orgstructure.Country
}

func readSession(c *desk.Call, lock bool) (session, error) {
	var x session
	sql := `SELECT s.id::text, s.region_id::text, s.title, s.status, s.starts_at, ARRAY(SELECT k.country_id::text FROM org_structure.online_session_country k WHERE k.session_id = s.id) FROM org_structure.online_session s WHERE s.id::text = $1`
	if lock {
		sql += ` FOR UPDATE OF s`
	}
	found, err := c.One(sql, []any{c.Args[0]}, &x.ID, &x.Region, &x.Title, &x.Status, &x.Starts, &x.Countries)
	if err != nil {
		return x, err
	}
	a, err := access(c)
	if err != nil {
		return x, err
	}
	for _, k := range a.Countries(x.Region, orgstructure.OnlineManage) {
		if slices.Contains(x.Countries, k.ID) {
			x.allowed = append(x.allowed, k)
		}
	}
	if !found || len(x.allowed) == 0 {
		return x, desk.Refuse("This session is not open to you.")
	}
	return x, nil
}

// most is how many schools one invitation adds.
const most = 1000

func inviteForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := readSession(c, false)
	if err != nil {
		return nil, err
	}
	type line struct{ ID, Name, Country string }
	list, err := desk.Rows[line](c, `SELECT d.id, d.name, k.name FROM district d JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias al ON al.alias = r.country JOIN country_registry.country k ON k.id = al.country_id
 WHERE k.id::text = ANY($1) ORDER BY k.name, d.name, d.id`, orgstructure.IDs(x.allowed))
	if err != nil {
		return nil, err
	}
	districts := desk.Choices{}
	for _, d := range list {
		districts = append(districts, [2]string{d.ID, d.Name + ", " + d.Country})
	}
	return desk.Form("Invite schools", x.Title, "Invite schools", desk.Select("country", "Country", "", false, countryChoices(x.allowed).Options("Every country of the session")), desk.Select("district", "District", "", false, districts.Options("Every district")),
		desk.Select("kind", "School type", "", false, schoolKinds.Options("Every type")), desk.Area("codes", "Or school codes", "", false, 8000, "One on each line. When given, only these are invited."),
		desk.Note("Closed schools and schools already invited are left out. Up to 1,000 schools at a time.", "info")), nil
}

var schoolKinds = desk.Choices{{"core", "Core"}, {"client", "Client"}, {"champion", "Champion"}}

func saveInvite(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	x, err := readSession(c, true)
	if err != nil {
		return none, err
	}
	if x.Status != "planned" {
		return none, desk.Refuse("This session is no longer planned.")
	}
	in := orgstructure.IDs(x.allowed)
	if k := c.Values.Text("country"); k != "" {
		if !slices.Contains(in, k) {
			return none, desk.Refuse("Choose a country of this session.")
		}
		in = []string{k}
	}
	kind := c.Values.Text("kind")
	if kind != "" && !schoolKinds.Has(kind) {
		return none, desk.Refuse("Choose a school type from the list.")
	}
	codes := strings.FieldsFunc(c.Values.Text("codes"), func(r rune) bool { return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t' })
	district := c.Values.Text("district")
	if len(codes) == 0 && district == "" && kind == "" && c.Values.Text("country") == "" {
		return none, desk.Refuse("Choose a country, a district or a type, or give school codes.")
	}
	type found struct{ ID, Code, Country string }
	list, err := desk.Rows[found](c, `WITH `+regional.PlacedSchools+` SELECT p.id, s.school_id, p.country FROM placed p JOIN school s ON s.id = p.id WHERE NOT p.closed
  AND (cardinality($2::text[]) = 0 AND ($3 = '' OR s.district_id = $3) AND ($4 = '' OR s.school_type = $4) OR s.school_id = ANY($2::text[]))
  AND NOT EXISTS (SELECT 1 FROM org_structure.online_session_school o WHERE o.session_id = $5::uuid AND o.school_id = p.id) ORDER BY p.id LIMIT $6`, in, codes, district, kind, x.ID, most+1)
	if err != nil {
		return none, err
	}
	if len(list) == 0 {
		return none, desk.Refuse("No school to invite: none matches in this session's countries, or all are invited already.")
	}
	if len(list) > most {
		return none, desk.Refuse("That is more than %d schools. Narrow it to a district or a type.", most)
	}
	ids, countries := []string{}, []string{}
	for _, s := range list {
		ids, countries = append(ids, s.ID), append(countries, s.Country)
	}
	if _, err := c.Exec(`INSERT INTO org_structure.online_session_school (session_id, school_id, country_id, added_by, added_at) SELECT $1::uuid, u.s, u.k::uuid, $4, $5 FROM unnest($2::text[], $3::text[]) AS u (s, k)`, x.ID, ids, countries, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	message := strconv.Itoa(len(list)) + " schools invited."
	if len(list) == 1 {
		message = "1 school invited."
	}
	if len(codes) > len(list) {
		message += " The other codes were not found in these countries, are closed or are invited already."
	}
	return desk.Answer{Message: message}, c.Audit("online_training.schools_invited", "OnlineSession", x.ID, map[string]any{"count": len(list)})
}

func closeForm(title, submit, label string) func(*desk.Call) (*screensv1.PageDrawer, error) {
	return func(c *desk.Call) (*screensv1.PageDrawer, error) {
		x, err := readSession(c, false)
		if err != nil {
			return nil, err
		}
		return desk.Form(title, x.Title, submit, desk.Area("outcome", label, "", true, 2000, "")), nil
	}
}

func closeSession(to string) func(*desk.Call) (desk.Answer, error) {
	return func(c *desk.Call) (desk.Answer, error) {
		x, err := readSession(c, true)
		if err != nil {
			return desk.Answer{}, err
		}
		if x.Status != "planned" {
			return desk.Answer{}, desk.Refuse("This session is no longer planned.")
		}
		outcome, err := must(c, "outcome", "Write a line about it.", 2000)
		if err != nil {
			return desk.Answer{}, err
		}
		if to == "completed" {
			if x.Starts.After(c.Now) {
				return desk.Answer{}, desk.Refuse("This session has not started yet.")
			}
			if came, err := c.One(`SELECT true FROM org_structure.online_session_school WHERE session_id = $1::uuid AND recorded_at IS NOT NULL LIMIT 1`, []any{x.ID}, new(bool)); err != nil {
				return desk.Answer{}, err
			} else if !came {
				return desk.Answer{}, desk.Refuse("Record at least one school's attendance first.")
			}
		}
		if _, err := c.Exec(`UPDATE org_structure.online_session SET status = $2, outcome = $3, closed_by = $4, closed_at = $5 WHERE id = $1::uuid`, x.ID, to, outcome, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		done := map[string]string{"completed": "Session marked as held.", "cancelled": "Session cancelled."}[to]
		return desk.Answer{Message: done}, c.Audit("online_training."+to, "OnlineSession", x.ID, map[string]any{"outcome": cut(outcome, 200)})
	}
}

type attendance struct {
	School, Country              string
	Teachers, Leaders, Completed *int
	Evaluation                   *float64
	FollowUp                     string
	Due                          *time.Time
}

func readAttendance(c *desk.Call, x session, lock bool) (attendance, error) {
	var t attendance
	sql := `SELECT s.name, o.country_id::text, o.teachers_attended, o.leaders_attended, o.completed, o.evaluation::float8, o.follow_up, o.follow_up_due FROM org_structure.online_session_school o JOIN school s ON s.id = o.school_id
 WHERE o.session_id = $1::uuid AND o.school_id = $2`
	if lock {
		sql += ` FOR UPDATE OF o`
	}
	found, err := c.One(sql, []any{x.ID, c.Args[1]}, &t.School, &t.Country, &t.Teachers, &t.Leaders, &t.Completed, &t.Evaluation, &t.FollowUp, &t.Due)
	if err != nil {
		return t, err
	}
	if !found || !slices.ContainsFunc(x.allowed, func(k orgstructure.Country) bool { return k.ID == t.Country }) {
		return t, desk.Refuse("This school is not invited to the session.")
	}
	return t, nil
}

func attendanceForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := readSession(c, false)
	if err != nil {
		return nil, err
	}
	t, err := readAttendance(c, x, false)
	if err != nil {
		return nil, err
	}
	whole := func(name, label string, v *int, help string) *desk.Item {
		least, step := 0.0, 1.0
		f := &desk.F{Kind: "number", Name: name, Label: label, Required: true, Min: &least, Step: &step, Help: help}
		if v != nil {
			f.Value = strconv.Itoa(*v)
		}
		return desk.Field(f)
	}
	least, highest, step := 1.0, 5.0, 0.1
	score := &desk.F{Kind: "number", Name: "evaluation", Label: "Average evaluation (1 to 5)", Min: &least, Max: &highest, Step: &step}
	if t.Evaluation != nil {
		score.Value = strconv.FormatFloat(*t.Evaluation, 'f', 1, 64)
	}
	return desk.Form("Record attendance", t.School+", "+x.Title, "Save attendance", whole("teachers", "Teachers who attended", t.Teachers, ""), whole("leaders", "School leaders who attended", t.Leaders, ""), whole("completed", "Completed the training", t.Completed, "Of those who attended."),
		desk.Field(score), desk.Area("follow_up", "Follow-up owed to the school", t.FollowUp, false, 1000, ""), desk.Day("follow_up_due", "Follow-up due", isoText(t.Due), false, "")), nil
}

func saveAttendance(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	x, err := readSession(c, true)
	if err != nil {
		return none, err
	}
	if x.Status == "cancelled" {
		return none, desk.Refuse("This session was cancelled.")
	}
	if x.Starts.After(c.Now) {
		return none, desk.Refuse("This session has not started yet.")
	}
	t, err := readAttendance(c, x, true)
	if err != nil {
		return none, err
	}
	n := map[string]int{}
	for _, name := range []string{"teachers", "leaders", "completed"} {
		v, err := strconv.Atoi(c.Values.Text(name))
		if err != nil || v < 0 || v > 5000 {
			return none, desk.Refuse("Give each figure as a whole number, 0 when nobody.")
		}
		n[name] = v
	}
	if n["completed"] > n["teachers"]+n["leaders"] {
		return none, desk.Refuse("More people completed than attended. Check the figures.")
	}
	var score *float64
	if c.Values.Text("evaluation") != "" {
		v, err := number(c, "evaluation", "Give the evaluation from 1 to 5.")
		if err != nil {
			return none, err
		}
		if v < 1 || v > 5 {
			return none, desk.Refuse("Give the evaluation from 1 to 5.")
		}
		score = &v
	}
	follow := cut(c.Values.Text("follow_up"), 1000)
	var due *time.Time
	if follow != "" {
		d, err := day(c, "follow_up_due", "Set when the follow-up is due.")
		if err != nil {
			return none, err
		}
		due = &d
	}
	if _, err := c.Exec(`UPDATE org_structure.online_session_school SET teachers_attended = $3, leaders_attended = $4, completed = $5, evaluation = $6, follow_up_done_at = CASE WHEN follow_up = $7 THEN follow_up_done_at END,
  follow_up = $7, follow_up_due = $8, recorded_by = $9, recorded_at = $10 WHERE session_id = $1::uuid AND school_id = $2`, x.ID, c.Args[1], n["teachers"], n["leaders"], n["completed"], score, follow, due, c.Person.UserID, c.Now); err != nil {
		return none, err
	}
	return desk.Answer{Message: "Attendance saved."}, c.Audit("online_training.attendance", "OnlineSession", x.ID, map[string]any{"school_id": c.Args[1], "school": t.School, "teachers": n["teachers"], "leaders": n["leaders"], "completed": n["completed"]})
}

func followedForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	x, err := readSession(c, false)
	if err != nil {
		return nil, err
	}
	t, err := readAttendance(c, x, false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Follow-up done", t.School, "Mark done", desk.Line(t.FollowUp)), nil
}

func saveFollowed(c *desk.Call) (desk.Answer, error) {
	x, err := readSession(c, true)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := readAttendance(c, x, true); err != nil {
		return desk.Answer{}, err
	}
	n, err := c.Exec(`UPDATE org_structure.online_session_school SET follow_up_done_at = $3 WHERE session_id = $1::uuid AND school_id = $2 AND follow_up <> '' AND follow_up_done_at IS NULL`, x.ID, c.Args[1], c.Now)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("No follow-up is owed here.")
	}
	return desk.Answer{Message: "Follow-up done."}, c.Audit("online_training.followed_up", "OnlineSession", x.ID, map[string]any{"school_id": c.Args[1]})
}
