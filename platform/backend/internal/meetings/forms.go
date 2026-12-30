package meetings

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/evidence"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// FileNamespace is where the meetings' files are kept.
const FileNamespace = "meeting-files"

const part = `([0-9a-f-]{36})`

// Routes are the meetings' forms.
func (s *Service) Routes() []desk.Route {
	at := Root + "/" + part
	list := []desk.Route{
		{Path: Root + "/plan", Drawer: s.planForm, Save: s.savePlan},
		{Path: at + "/edit", Drawer: s.editForm, Save: s.saveEdit},
		{Path: at + "/move", Drawer: s.moveForm, Save: s.saveMove, Own: true},
		{Path: at + "/cancel", Drawer: s.cancelForm, Save: s.saveCancel, Own: true},
		{Path: at + "/send", Drawer: s.sendForm, Save: s.saveSend},
		{Path: at + "/remind", Drawer: s.remindForm, Save: s.saveRemind},
		{Path: at + "/people", Drawer: s.peopleForm, Save: s.savePeople},
		{Path: at + "/came", Drawer: s.cameForm, Save: s.saveCame},
		{Path: at + "/remove", Drawer: s.removeForm, Save: s.saveRemove},
		{Path: at + "/start", Drawer: s.startForm, Save: s.saveStart, Own: true},
		{Path: at + "/attendance", Drawer: s.attendForm, Save: s.saveAttend},
		{Path: at + "/person/" + part, Drawer: s.personForm, Save: s.savePerson},
		{Path: at + "/share/" + part, Drawer: s.shareForm},
		{Path: at + "/complete", Drawer: s.completeForm, Save: s.saveComplete, Own: true},
		{Path: at + "/follow-up", Drawer: s.followForm, Save: s.saveFollow},
		{Path: at + "/support/" + part, Drawer: s.helpForm, Save: s.saveHelp},
		{Path: Root + "/actions/" + part + "/done", Drawer: s.doneForm, Save: s.saveDone},
	}
	for i := range list {
		list[i].Open = true
	}
	return list
}

// Offer answers the places a form narrows to, country by country.
func (s *Service) Offer(d *desk.Desk) {
	d.Offer(Root+"/sub-regions", "/my-plan", func(c *desk.Call, value string) (desk.Choices, error) {
		in, err := s.reach(c)
		if err != nil {
			return nil, err
		}
		in = slices.DeleteFunc(in, func(id string) bool { return value != "" && !slices.Contains(strings.Split(value, ","), id) })
		return subRegions(c, in)
	})
	d.Offer(Root+"/districts", "/my-plan", func(c *desk.Call, value string) (desk.Choices, error) {
		in, err := s.reach(c)
		if err != nil {
			return nil, err
		}
		return districts(c, in, desk.Values{"v": value}.List("v"))
	})
	d.Offer(Root+"/clusters", "/my-plan", func(c *desk.Call, value string) (desk.Choices, error) {
		in, err := s.reach(c)
		if err != nil {
			return nil, err
		}
		return c.Pairs(`SELECT cl.id, cl.name || ', ' || d.name FROM cluster cl JOIN district d ON d.id = cl.district_id JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias al ON al.alias = r.country WHERE al.country_id::text = ANY($1) AND cl.district_id = ANY($2) AND cl.deleted_at IS NULL ORDER BY d.name, cl.name, cl.id`, in, desk.Values{"v": value}.List("v"))
	})
}

func (s *Service) reach(c *desk.Call) ([]string, error) {
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range a.Regions(orgstructure.Meetings) {
		out = append(out, orgstructure.IDs(a.Countries(r.ID, orgstructure.Meetings))...)
	}
	return out, nil
}

func subRegions(c *desk.Call, in []string) (desk.Choices, error) {
	return c.Pairs(`SELECT sr.id, sr.name || ', ' || k.name FROM sub_region sr JOIN region r ON r.id = sr.region_id JOIN country_registry.country_alias al ON al.alias = r.country JOIN country_registry.country k ON k.id = al.country_id WHERE k.id::text = ANY($1) ORDER BY k.name, sr.name, sr.id`, in)
}

func districts(c *desk.Call, in, within []string) (desk.Choices, error) {
	return c.Pairs(`SELECT d.id, d.name || ', ' || k.name FROM district d JOIN region r ON r.id = d.region_id JOIN country_registry.country_alias al ON al.alias = r.country JOIN country_registry.country k ON k.id = al.country_id
 WHERE k.id::text = ANY($1) AND (cardinality($2::text[]) = 0 OR d.sub_region_id = ANY($2)) ORDER BY k.name, d.name, d.id`, in, within)
}

// regionOf is the region whose meetings the person plans.
func regionOf(c *desk.Call) (*orgstructure.Access, orgstructure.Region, error) {
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, orgstructure.Region{}, err
	}
	for _, r := range a.Regions(orgstructure.Meetings) {
		if _, held := a.Position(r.ID); held {
			return a, r, nil
		}
	}
	return a, orgstructure.Region{}, desk.Refuse(desk.NoPage)
}

func countryChoices(list []orgstructure.Country) desk.Choices {
	out := desk.Choices{}
	for _, c := range list {
		out = append(out, [2]string{c.ID, c.Name})
	}
	return out
}

func chosen(ids []string, offered []orgstructure.Country) ([]orgstructure.Country, error) {
	out := []orgstructure.Country{}
	for _, x := range ids {
		i := slices.IndexFunc(offered, func(o orgstructure.Country) bool { return o.ID == x })
		if i < 0 {
			return nil, desk.Refuse("Choose countries from the list.")
		}
		out = append(out, offered[i])
	}
	return out, nil
}

func when(i *desk.Item, field string, values ...string) *desk.Item {
	i.GetField().ShowWhen = append(i.GetField().ShowWhen, &screensv1.DrawerCondition{Field: field, Values: values})
	return i
}

func help(i *desk.Item, words string) *desk.Item {
	i.GetField().Help = words
	return i
}

func reloads(i *desk.Item, path, target string) *desk.Item {
	i.GetField().ReloadsPath, i.GetField().ReloadsTarget = path, target
	return i
}

func number(name, label, value string, least, most float64, required bool, words string) *desk.Item {
	step := 1.0
	return desk.Field(&desk.F{Kind: "number", Name: name, Label: label, Value: value, Required: required, Min: &least, Max: &most, Step: &step, Help: words})
}

func clock(name, label, value string, required bool, words string) *desk.Item {
	return desk.Field(&desk.F{Kind: "text", Name: name, Label: label, Value: value, Required: required, Placeholder: "14:30", Help: words})
}

func hidden(name, value string) *desk.Item {
	return desk.Field(&desk.F{Kind: "hidden", Name: name, Value: value})
}

func whole(c *desk.Call, name string, none int) (int, error) {
	v := c.Values.Text(name)
	if v == "" {
		return none, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, desk.Refuse("Give a whole number.")
	}
	return n, nil
}

// items are the catalogue's activities of a kind that a position plans, or
// the one a button names by its code.
func items(c *desk.Call, position, kind, code string) (desk.Choices, error) {
	type line struct{ ID, Name, Code, Category string }
	list, err := desk.Rows[line](c, `SELECT i.id, i.display_name, i.stable_code, i.programme_category FROM activity_catalogue_item i WHERE i.status = 'active' AND i.workflow_kind = 'field_event' AND i.non_school_allowed AND i.stable_code LIKE 'REGIONAL%' AND i.stable_code <> ALL($1) ORDER BY i.display_name, i.id`, orgstructure.ClosedActivities(position))
	out := desk.Choices{}
	for _, x := range list {
		if (kind == "" || KindOf(x.Code, x.Category) == kind) && (code == "" || x.Code == code) {
			out = append(out, [2]string{x.ID, x.Name})
		}
	}
	return out, err
}

// zones are the choices of an organizer's time zone: their countries' own.
func (s *Service) zones(c *desk.Call, in []orgstructure.Country) (desk.Choices, error) {
	of, err := Zones(c, c.Q, orgstructure.IDs(in))
	if err != nil {
		return nil, err
	}
	out := desk.Choices{{homecountry.ZoneName, homecountry.ClockName() + " (" + homecountry.ZoneName + ")"}}
	for _, k := range in {
		if z := of[k.ID]; z != nil && !out.Has(z.String()) {
			out = append(out, [2]string{z.String(), k.Name + " (" + z.String() + ")"})
		}
	}
	return out, nil
}

func (s *Service) planForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	if lender := c.Query.Get("lender"); lender != "" && s.Prepared != nil {
		filled, err := s.Prepared(c, lender)
		if err != nil {
			return nil, err
		}
		for name, value := range filled {
			c.Query[name] = value
		}
		return s.lenderForm(c)
	}
	a, r, err := regionOf(c)
	if err != nil {
		return nil, err
	}
	in := a.Countries(r.ID, orgstructure.Meetings)
	kind := c.Query.Get("kind")
	if !Kinds.Has(kind) {
		kind = ""
	}
	at, _ := a.Position(r.ID)
	if at.Position.Key == orgstructure.RPL || at.Position.Key == orgstructure.RVP {
		return s.scheduleForm(c, at.Position.Key, in)
	}
	list, err := items(c, at.Position.Key, kind, c.Query.Get("activity"))
	if err != nil {
		return nil, err
	}
	item := c.Query.Get("item")
	if len(list) == 1 {
		item = list[0][0]
	}
	zones, err := s.zones(c, in)
	if err != nil {
		return nil, err
	}
	aims, err := c.Pairs(`SELECT g.id::text, g.title FROM org_structure.goal g JOIN org_structure.goal_share x ON x.goal_id = g.id WHERE x.user_id = $1 AND g.fy = $2 AND x.status = 'active' AND g.status = 'active' ORDER BY g.title, g.id`, c.Person.UserID, schooldirectory.OperationalFY(c.Now))
	if err != nil {
		return nil, err
	}
	facilitators, err := s.Assignees(c, in)
	if err != nil {
		return nil, err
	}
	facilitators = slices.DeleteFunc(facilitators, func(x [2]string) bool { return x[0] == c.Person.UserID })
	online := kind == "" || kind == "orientation" || kind == "training" || kind == "meeting"
	mode := Physical
	if online {
		mode = Online
	}
	least := c.Today()
	day := desk.Day("day", "Day", c.Query.Get("date"), true, "")
	day.GetField().MinDate = least.Format(time.DateOnly)
	last := desk.Day("ends_on", "Last day", "", false, "Only for work over several days.")
	last.GetField().MinDate = least.Format(time.DateOnly)
	out := []*desk.Item{desk.Heading("Activity"), hidden("kind", kind), desk.Select("item", "Activity", item, true, list.Options("Choose from the activity catalogue")), desk.Input("text", "title", "Title", c.Query.Get("title"), true),
		desk.Area("purpose", "Purpose", c.Query.Get("purpose"), true, 1000, ""), desk.Area("description", "Description", "", false, 2000, ""), desk.Area("expected", "Expected outcome", "", false, 1000, "")}
	if len(aims) > 0 {
		out = append(out, desk.Select("goal", "Priority it serves", c.Query.Get("goal"), false, aims.Options("None")))
	}
	if learns(a) {
		learning, err := s.learning(c, c.Query.Get("course"), c.Query.Get("cohort"), "What it is about")
		if err != nil {
			return nil, err
		}
		out = append(out, learning...)
	}
	out = append(out, desk.Heading("When"), day, last, clock("time", "Start time", "", true, "24 hours."), number("minutes", "Length in minutes", "60", 10, 720, true, "Each day, when it takes several."), desk.Select("zone", "Time zone", homecountry.ZoneName, true, zones.Options("")),
		desk.Select("repeats", "Repeats", "", false, Repeats.Options("Does not repeat")), when(number("every", "Days between two", "", 1, 366, false, ""), "repeats", "custom"), when(number("times", "How many in all", "4", 2, mostTimes, false, "Each one can be moved or cancelled on its own."), "repeats", codes(Repeats)...),
		desk.Heading("How"), desk.Select("mode", "Taking part", mode, true, Modes.Options("")), when(help(desk.Input("text", "platform", "Platform", "", false), "Google Meet, Zoom or another."), "mode", Online, Hybrid),
		when(desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Meeting link", Placeholder: "https://", Help: "It can be added later, before the invitations go."}), "mode", Online, Hybrid), when(desk.Area("access", "How to join", "", false, 1000, ""), "mode", Online, Hybrid),
		when(desk.Input("text", "venue", "Venue", "", false), "mode", Physical, Hybrid), when(desk.Area("travel", "Travel arrangements", "", false, 1000, ""), "mode", Physical, Hybrid),
		number("expect", "People expected", "", 0, 100000, false, "Used to work out the cost of meeting in person."), desk.Checks("required", "Staff who must be there", nil, facilitators.Options("")), help(desk.Input("text", "facilitator", "Facilitator, as invitations name them", c.Person.Name, false), ""),
		desk.Area("agenda", "Agenda", c.Query.Get("agenda"), false, 4000, ""), desk.Area("materials", "Materials and digital resources", "", false, 2000, ""), desk.Input("text", "contact", "Contact for questions", c.Person.Email, false))
	who, err := s.audience(c, a, in, c.Query.Get("group"), false)
	if err != nil {
		return nil, err
	}
	out = append(out, who...)
	if missed := c.Query.Get("missed"); missed != "" {
		m, _, err := s.Open(c, missed, false)
		if err != nil {
			return nil, err
		}
		out = append(out, hidden("missed", missed), desk.Note("Everybody marked absent from “"+m.Title+"” is invited.", "info"))
	}
	picked := []string{}
	if learns(a) {
		picked = teachersIn(c.Query.Get("teachers"))
	}
	// The teachers can also be named by their registrations.
	if list := teachersIn(c.Query.Get("registrations")); learns(a) && len(list) > 0 {
		if picked, err = desk.Column[string](c, `SELECT DISTINCT teacher_id::text FROM teacher_learning.application WHERE id::text = ANY($1) AND country_id::text = ANY($2) ORDER BY 1`, list, orgstructure.IDs(in)); err != nil {
			return nil, err
		}
	}
	if len(picked) > 0 {
		out = append(out, hidden("teachers", strings.Join(picked, ",")), desk.Note(regional.Plural(len(picked), "teacher you ticked is invited.", "teachers you ticked are invited."), "info"))
	}
	out = append(out, desk.Heading("Reminders"), desk.Checks("reminders", "Remind people", []string{"10080", "4320", "1440", "60", "15"}, Reminders.Options("")), desk.Note("Nobody is written to when you save. Check the list of people first, then send the invitations.", "info"))
	title := "Schedule an activity"
	if kind != "" {
		title = "Schedule " + map[string]string{"meeting": "a meeting", "orientation": "an orientation", "training": trainings(a), "workshop": "a workshop", "visit": "a school visit", "followup": "a follow-up", "other": "another activity"}[kind]
	}
	if c.Query.Get("activity") != "" && len(list) == 1 {
		title = "Schedule " + list[0][1]
	}
	return desk.Form(title, r.Name, "Schedule", out...), nil
}

func codes(list desk.Choices) []string {
	out := []string{}
	for _, x := range list {
		out = append(out, x[0])
	}
	return out
}

func teachersIn(text string) []string {
	out := []string{}
	for _, id := range strings.Split(text, ",") {
		if regexp.MustCompile("^"+part+"$").MatchString(id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// learning are the course and cohort a meeting is about.
func (s *Service) learning(c *desk.Call, course, cohort, title string) ([]*desk.Item, error) {
	courses, err := c.Pairs(`SELECT code, name FROM teacher_learning.course WHERE active ORDER BY name, code`)
	if err != nil || len(courses) == 0 {
		return nil, err
	}
	type line struct{ Code, Name, Course string }
	list, err := desk.Rows[line](c, `SELECT h.code, h.name, k.code FROM teacher_learning.cohort h JOIN teacher_learning.course k ON k.id = h.course_id WHERE h.status <> 'archived' ORDER BY h.starts_on DESC, h.code`)
	if err != nil {
		return nil, err
	}
	f := &desk.F{Kind: "select", Name: "cohort", Label: "Cohort", Value: cohort, GroupBy: "course", Options: []*screensv1.DrawerOption{{Label: "Any"}}}
	for _, x := range list {
		f.Options = append(f.Options, &screensv1.DrawerOption{Value: x.Code, Label: x.Name, Group: x.Course})
	}
	return []*desk.Item{desk.Heading(title), desk.Select("course", "Course", course, false, courses.Options("Any or none")), desk.Field(f)}, nil
}

// audience are the fields that say whom a meeting is for. Coaching is for
// Program Leads, so it asks for no place or school.
func (s *Service) audience(c *desk.Call, a *orgstructure.Access, in []orgstructure.Country, group string, coaching bool) ([]*desk.Item, error) {
	ids, ticked := orgstructure.IDs(in), []string{}
	if len(in) == 1 {
		ticked = ids
	}
	if coaching {
		return []*desk.Item{desk.Heading("Who it is for"), desk.Checks("countries", "Countries", ticked, countryChoices(in).Options("")),
			help(desk.Checks("groups", "People", []string{"leads"}, desk.Choices{{"leads", "Program Leads"}}.Options("")), "Every Program Lead of the countries ticked. Untick it to name them yourself."),
			desk.Area("guests", "Guests and outside facilitators", c.Query.Get("guests"), false, 4000, "One on each line: name, email or phone")}, nil
	}
	areas, err := subRegions(c, ids)
	if err != nil {
		return nil, err
	}
	places, err := districts(c, ids, nil)
	if err != nil {
		return nil, err
	}
	staff, err := c.Pairs(`SELECT u.id, u.name || CASE WHEN u.active_role = 'CCEO' THEN ' (CCEO)' ELSE ' (Program Lead)' END FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL AND u.active_role IN ('CCEO', 'Program Lead') AND EXISTS (SELECT 1 FROM country_registry.country c WHERE c.id::text = ANY($1) AND `+country.AccountIn("u.id", "c.id::text")+`) ORDER BY u.name, u.id`, ids)
	if err != nil {
		return nil, err
	}
	groups, offered := []string{}, groupsFor(a)
	if offered.Has(group) {
		groups = append(groups, group)
	}
	out := []*desk.Item{desk.Heading("Who it is for"), reloads(desk.Checks("countries", "Countries", ticked, countryChoices(in).Options("")), Root+"/sub-regions", "sub_regions"),
		help(desk.Checks("groups", "People", groups, offered.Options("")), "Somebody in several groups is invited once."),
		help(reloads(desk.Checks("sub_regions", "Only these sub-regions", nil, areas.Options("")), Root+"/districts", "districts"), "Leave every place empty for the whole of each country. A country with no place chosen is taken whole."),
		reloads(desk.Checks("districts", "Only these districts", nil, places.Options("")), Root+"/clusters", "clusters"), help(desk.Checks("clusters", "Only these clusters", nil, nil), "Tick a district to see its clusters."), desk.Area("schools", "Only these schools", "", false, 8000, "School codes, one on each line"),
		desk.Select("school_type", "School type", "", false, desk.Choices{{"core", "Core"}, {"client", "Client"}, {"champion", "Champion"}}.Options("Every type")), desk.Checks("staff", "Only schools of these CCEOs and Program Leads", nil, staff.Options(""))}
	if learns(a) {
		out = append(out, desk.Input("text", "subject", "Teaches the subject", "", false), desk.Input("text", "grade", "Teaches the class", "", false), desk.Select("ready", "Device and internet", "", false, desk.Choices(learnerstate.Ready).Options("Any")))
	}
	return append(out, desk.Area("guests", "Guests and outside facilitators", c.Query.Get("guests"), false, 4000, "One on each line: name, email or phone")), nil
}

// readAudience is what audience's fields say.
func (s *Service) readAudience(c *desk.Call, a *orgstructure.Access, in []string) (Rule, []Guest, error) {
	v := c.Values
	r := Rule{Groups: v.List("groups"), SubRegions: v.List("sub_regions"), Districts: v.List("districts"), Clusters: v.List("clusters"), SchoolType: v.Text("school_type"), Subject: v.Text("subject"), Grade: v.Text("grade"), Ready: v.Text("ready"), Missed: v.Text("missed")}
	if offered := groupsFor(a); slices.ContainsFunc(r.Groups, func(g string) bool { return !offered.Has(g) }) {
		return r, nil, desk.Refuse("Choose groups from the list.")
	}
	// The district already says more than its sub-region.
	if len(r.Districts) > 0 {
		r.SubRegions = nil
	}
	if len(r.Clusters) > 0 {
		within, err := desk.Column[string](c, `SELECT DISTINCT district_id FROM cluster WHERE id = ANY($1)`, r.Clusters)
		if err != nil {
			return r, nil, err
		}
		r.Districts = slices.DeleteFunc(r.Districts, func(d string) bool { return slices.Contains(within, d) })
	}
	if x := v.Text("course"); x != "" {
		r.Courses = []string{x}
	}
	if x := v.Text("cohort"); x != "" {
		r.Cohorts = []string{x}
	}
	if staff := v.List("staff"); len(staff) > 0 {
		type who struct{ ID, Post string }
		list, err := desk.Rows[who](c, `SELECT id, active_role FROM "user" WHERE id = ANY($1) AND is_active`, staff)
		if err != nil {
			return r, nil, err
		}
		for _, x := range list {
			if x.Post == "CCEO" {
				r.Officers = append(r.Officers, x.ID)
			} else {
				r.Leads = append(r.Leads, x.ID)
			}
		}
	}
	codes := strings.FieldsFunc(v.Text("schools"), func(r rune) bool { return strings.ContainsRune("\n\r,; \t", r) })
	if len(codes) > 0 {
		type found struct{ ID, Code string }
		list, err := desk.Rows[found](c, `SELECT s.id, s.school_id FROM school s WHERE s.school_id = ANY($1) AND s.deleted_at IS NULL AND `+country.SchoolIn("s", "$2::text[]"), codes, in)
		if err != nil {
			return r, nil, err
		}
		for _, code := range codes {
			i := slices.IndexFunc(list, func(f found) bool { return f.Code == code })
			if i < 0 {
				return r, nil, desk.Refuse("No school in these countries has the code %s.", code)
			}
			r.Schools = append(r.Schools, list[i].ID)
		}
	}
	guests, err := ReadGuests(v.Text("guests"))
	return r, guests, err
}

func starts(c *desk.Call, zone string) (time.Time, error) {
	at, err := time.LoadLocation(firstOf(zone, homecountry.ZoneName))
	if err != nil {
		return time.Time{}, desk.Refuse("Choose a time zone from the list.")
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", c.Values.Text("day")+" "+c.Values.Text("time"), at)
	if err != nil {
		return t, desk.Refuse("Give the day and the start time, such as 14:30.")
	}
	return t, nil
}

func (s *Service) savePlan(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, r, err := regionOf(c)
	if err != nil {
		return none, err
	}
	if err := staffOnly(a, c.Values); err != nil {
		return none, err
	}
	v := c.Values
	in, err := chosen(v.List("countries"), a.Countries(r.ID, orgstructure.Meetings))
	if err != nil {
		return none, err
	}
	if len(in) == 0 {
		return none, desk.Refuse("Tick at least one country.")
	}
	if err := fillShort(c, in); err != nil {
		return none, err
	}
	at, err := starts(c, v.Text("zone"))
	if err != nil {
		return none, err
	}
	if v.Text("purpose") == "" {
		return none, desk.Refuse("Say what it is for.")
	}
	p := Plan{ItemID: v.Text("item"), Kind: v.Text("kind"), Title: v.Text("title"), Mode: v.Text("mode"), Starts: at, Zone: v.Text("zone"), Purpose: cut(v.Text("purpose"), 1000), Description: cut(v.Text("description"), 2000), Expected: cut(v.Text("expected"), 1000),
		PriorityID: v.Text("goal"), CourseCode: v.Text("course"), CohortCode: v.Text("cohort"), Platform: v.Text("platform"), Link: v.Text("link"), AccessNotes: cut(v.Text("access"), 1000), Venue: v.Text("venue"), TravelNotes: cut(v.Text("travel"), 1000),
		Facilitator: v.Text("facilitator"), Agenda: cut(v.Text("agenda"), 4000), Materials: cut(v.Text("materials"), 2000), Contact: v.Text("contact"), Countries: in, Repeats: v.Text("repeats")}
	if p.Minutes, err = whole(c, "minutes", 60); err != nil {
		return none, err
	}
	if p.Expect, err = whole(c, "expect", 0); err != nil {
		return none, err
	}
	if p.Every, err = whole(c, "every", 0); err != nil {
		return none, err
	}
	if p.Times, err = whole(c, "times", 0); err != nil {
		return none, err
	}
	if v.Text("ends_on") != "" {
		d, ok := desk.ISODay(v.Text("ends_on"))
		if !ok {
			return none, desk.Refuse("Choose the last day again.")
		}
		p.EndsOn = &d
	}
	if p.PriorityID != "" {
		if mine, err := c.One(`SELECT true FROM org_structure.goal_share WHERE goal_id::text = $1 AND user_id = $2 LIMIT 1`, []any{p.PriorityID, c.Person.UserID}, new(bool)); err != nil {
			return none, err
		} else if !mine {
			return none, desk.Refuse("Choose one of your own priorities.")
		}
	}
	if err := p.about(c); err != nil {
		return none, err
	}
	if p.Required = v.List("required"); len(p.Required) > 0 {
		offered, err := s.Assignees(c, a.Countries(r.ID, orgstructure.Meetings))
		if err != nil {
			return none, err
		}
		for _, id := range p.Required {
			if !offered.Has(id) {
				return none, desk.Refuse("Choose staff from the list.")
			}
		}
	}
	for _, x := range v.List("reminders") {
		if n, err := strconv.Atoi(x); err == nil {
			p.Reminders = append(p.Reminders, n)
		}
	}
	rule, guests, err := s.readAudience(c, a, orgstructure.IDs(in))
	if err != nil {
		return none, err
	}
	if rule.Missed != "" {
		if _, _, err := s.Open(c, rule.Missed, false); err != nil {
			return none, err
		}
	}
	p.Audience = rule
	made, err := s.Create(c, a, r, p)
	if err != nil {
		return none, err
	}
	teachers := teachersIn(v.Text("teachers"))
	for _, id := range made.IDs {
		if len(guests) > 0 {
			if err := s.AddGuests(c, id, s.near(in)[0].ID, "guest", guests, false); err != nil {
				return none, err
			}
		}
		if len(teachers) > 0 {
			if _, err := s.AddTeachers(c, id, orgstructure.IDs(in), teachers, false); err != nil {
				return none, err
			}
		}
	}
	message := "Scheduled, and in your plan. Check the people, then send the invitations."
	if len(made.IDs) > 1 {
		message = strconv.Itoa(len(made.IDs)) + " scheduled, and in your plan. Check the people, then send the invitations of each."
	}
	if len(made.Warnings) > 0 {
		message += " Note: " + strings.Join(made.Warnings, " ")
	}
	return desk.Answer{Message: message, Redirect: Root + "/" + made.IDs[0]}, nil
}

// about checks the course and cohort, and takes the course's own SSA area
// and project.
func (p *Plan) about(c *desk.Call) error {
	if p.CourseCode == "" {
		p.CohortCode = ""
		return nil
	}
	var areas []string
	found, err := c.One(`SELECT k.interventions, COALESCE(k.project_id, '') FROM teacher_learning.course k WHERE k.code = $1 AND ($2 = '' OR EXISTS (SELECT 1 FROM teacher_learning.cohort h WHERE h.course_id = k.id AND h.code = $2))`, []any{p.CourseCode, p.CohortCode}, &areas, &p.ProjectID)
	if err != nil {
		return err
	}
	if !found {
		return desk.Refuse("Choose a course, and a cohort of that course.")
	}
	p.Intervention = strings.Join(areas, ", ")
	return nil
}

func (s *Service) editForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	on := []string{}
	for _, n := range m.Reminders {
		on = append(on, strconv.Itoa(n))
	}
	out := []*desk.Item{desk.Input("text", "title", "Title", m.Title, true), desk.Area("purpose", "Purpose", m.Purpose, true, 1000, ""), desk.Area("description", "Description", m.Description, false, 2000, ""), desk.Area("expected", "Expected outcome", m.Expected, false, 1000, "")}
	if m.Mode != Physical {
		out = append(out, desk.Input("text", "platform", "Platform", m.Platform, false), desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Meeting link", Placeholder: "https://", Value: m.Link}), desk.Area("access", "How to join", m.AccessNotes, false, 1000, ""))
	}
	if m.Mode != Online {
		out = append(out, desk.Input("text", "venue", "Venue", m.Venue, true), desk.Area("travel", "Travel arrangements", m.TravelNotes, false, 1000, ""))
	}
	out = append(out, desk.Input("text", "facilitator", "Facilitator", m.Facilitator, false), desk.Area("agenda", "Agenda", m.Agenda, false, 4000, ""), desk.Area("materials", "Materials and digital resources", m.Materials, false, 2000, ""), desk.Input("text", "contact", "Contact for questions", m.OwnerContact, false),
		desk.Checks("reminders", "Remind people", on, Reminders.Options("")))
	if m.Sent != nil {
		out = append(out, desk.Note("People are told again when the link, the platform or the venue changes.", "info"))
	}
	return desk.Form("Edit", m.Title, "Save changes", out...), nil
}

func (s *Service) saveEdit(c *desk.Call) (desk.Answer, error) {
	v := c.Values
	x := Change{Title: v.Text("title"), Purpose: cut(v.Text("purpose"), 1000), Description: cut(v.Text("description"), 2000), Expected: cut(v.Text("expected"), 1000), Platform: v.Text("platform"), Link: v.Text("link"), AccessNotes: cut(v.Text("access"), 1000), Venue: v.Text("venue"),
		TravelNotes: cut(v.Text("travel"), 1000), Facilitator: v.Text("facilitator"), Agenda: cut(v.Text("agenda"), 4000), Materials: cut(v.Text("materials"), 2000), Contact: v.Text("contact")}
	for _, r := range v.List("reminders") {
		if n, err := strconv.Atoi(r); err == nil {
			x.Reminders = append(x.Reminders, n)
		}
	}
	return desk.Answer{Message: "Saved."}, s.Edit(c, c.Args[0], x)
}

func (s *Service) moveForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	at, err := time.LoadLocation(m.Zone)
	if err != nil {
		return nil, fmt.Errorf("meetings: reading a time zone: %w", err)
	}
	d := desk.Day("day", "New day", m.Starts.In(at).Format(time.DateOnly), true, "")
	d.GetField().MinDate = c.Today().Format(time.DateOnly)
	out := []*desk.Item{desk.Facts("Now", whenWords(m, at)), d, clock("time", "Start time", m.Starts.In(at).Format("15:04"), true, m.Zone+" time, 24 hours."), number("minutes", "Length in minutes", strconv.Itoa(m.Minutes), 10, 720, true, ""), desk.Area("reason", "Reason", "", true, 500, "")}
	if m.Series != "" {
		out = append(out, desk.Note("Only this one moves. The others in the series stay.", "info"))
	}
	if m.Sent != nil {
		out = append(out, desk.Note("Everybody invited is told of the new time.", "info"))
	}
	return desk.Form("Reschedule", m.Title, "Reschedule", out...), nil
}

func (s *Service) saveMove(c *desk.Call) (desk.Answer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return desk.Answer{}, err
	}
	at, err := starts(c, m.Zone)
	if err != nil {
		return desk.Answer{}, err
	}
	minutes, err := whole(c, "minutes", m.Minutes)
	if err != nil {
		return desk.Answer{}, err
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Say why it moves.")
	}
	warned, err := s.Move(c, m.ID, at, minutes, reason)
	if err != nil {
		return desk.Answer{}, err
	}
	message := "Rescheduled, also in your plan and calendar."
	if len(warned) > 0 {
		message += " Note: " + strings.Join(warned, " ")
	}
	return desk.Answer{Message: message}, nil
}

func (s *Service) cancelForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{desk.Area("reason", "Reason", "", true, 500, "")}
	if m.Series != "" {
		out = append(out, desk.Tick("rest", "Also cancel the later ones of the series", false, ""))
	}
	if m.Sent != nil {
		out = append(out, desk.Note("Everybody invited is told that it is cancelled.", "warning"))
	}
	return desk.Form("Cancel", m.Title, "Cancel meeting", out...), nil
}

func (s *Service) saveCancel(c *desk.Call) (desk.Answer, error) {
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Say why it is cancelled.")
	}
	n, err := s.Cancel(c, c.Args[0], reason, c.Values.On("rest"))
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: regional.Plural(n, "meeting cancelled.", "meetings cancelled.")}, nil
}

// summary is who is invited, country by country.
func (s *Service) summary(c *desk.Call, id string) ([]*desk.Item, int, error) {
	type line struct {
		Country                                     string
		Districts, Schools, Teachers, Others, Total int
		Reach, Local                                int
	}
	list, err := desk.Rows[line](c, `SELECT k.name, count(DISTINCT NULLIF(p.district_id, ''))::int, count(DISTINCT p.school_id)::int, (count(*) FILTER (WHERE p.kind = 'teacher'))::int, (count(*) FILTER (WHERE p.kind <> 'teacher'))::int, count(*)::int,
  (count(*) FILTER (WHERE p.email <> '' OR p.phone <> '' AND $2 OR p.user_id IS NOT NULL))::int, 0 FROM org_structure.meeting_person p JOIN country_registry.country k ON k.id = p.country_id WHERE p.session_id = $1::uuid AND p.removed_at IS NULL GROUP BY k.name ORDER BY k.name`, id, s.SMS)
	if err != nil {
		return nil, 0, err
	}
	pairs, total, reach := []string{}, 0, 0
	for _, x := range list {
		pairs = append(pairs, x.Country, fmt.Sprintf("%s in %s and %s: %s, %s", regional.Plural(x.Total, "person", "people"), regional.Plural(x.Schools, "school", "schools"), regional.Plural(x.Districts, "district", "districts"), regional.Plural(x.Teachers, "teacher", "teachers"), regional.Plural(x.Others, "other", "others")))
		total, reach = total+x.Total, reach+x.Reach
	}
	if len(list) > 1 {
		pairs = append(pairs, "Total", regional.Plural(total, "person", "people"))
	}
	out := []*desk.Item{desk.Facts(pairs...)}
	if missing := total - reach; missing > 0 {
		out = append(out, desk.Note(regional.Plural(missing, "person has", "people have")+" no address a message can go to. Share their link with them yourself.", "warning"))
	}
	if !s.Email && total > 0 {
		out = append(out, desk.Note("No email provider is set up here yet. Emails wait until one is; share the links meanwhile.", "warning"))
	}
	return out, total, nil
}

func (s *Service) sendForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	out, n, err := s.summary(c, m.ID)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return desk.Informs("Send invitations", m.Title, desk.Note("Nobody is on the list yet. Add people first.", "warning")), nil
	}
	if m.Mode != Physical && m.Link == "" {
		return desk.Informs("Send invitations", m.Title, desk.Note("Add the meeting link first, so that people can join.", "warning"), desk.Link("Edit the meeting", Root+"/"+m.ID+"/edit")), nil
	}
	if m.Series != "" {
		out = append(out, desk.Tick("rest", "Also send those of the later ones in the series", false, "People get one message for each."))
	}
	return desk.Form("Send invitations", m.Title, "Send invitations", out...), nil
}

func (s *Service) saveSend(c *desk.Call) (desk.Answer, error) {
	n, err := s.Send(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Values.On("rest") {
		rest, err := desk.Column[string](c, `SELECT b.id::text FROM org_structure.online_session a JOIN org_structure.online_session b ON b.series_id = a.series_id AND b.starts_at > a.starts_at WHERE a.id = $1::uuid AND b.status = 'planned' ORDER BY b.starts_at`, c.Args[0])
		if err != nil {
			return desk.Answer{}, err
		}
		for _, id := range rest {
			more, err := s.Send(c, id)
			if err != nil {
				return desk.Answer{}, err
			}
			n += more
		}
	}
	return desk.Answer{Message: regional.Plural(n, "invitation is", "invitations are") + " on the way."}, nil
}

func (s *Service) remindForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Send a reminder", m.Title, "Send reminder", desk.Select("who", "To", "", false, desk.Choices{{"silent", "Only people who have not answered"}}.Options("Everybody who did not say no")), desk.Note("The planned reminders still go on their own. One reminder a day can be sent by hand.", "info")), nil
}

func (s *Service) saveRemind(c *desk.Call) (desk.Answer, error) {
	m, _, err := s.Open(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := m.planned(); err != nil {
		return desk.Answer{}, err
	}
	if m.Sent == nil || !m.Starts.After(c.Now) {
		return desk.Answer{}, desk.Refuse("Send the invitations first; reminders go before the meeting begins.")
	}
	who := "p.answer <> 'no'"
	if c.Values.Text("who") == "silent" {
		who = "p.answer = ''"
	}
	n, err := s.queue(c, m.ID, "remind:"+c.Today().Format("20060102"), who, c.Now, &m.Starts)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("Nobody to remind: they had today's reminder, or have no address.")
	}
	return desk.Answer{Message: regional.Plural(int(n), "reminder is", "reminders are") + " on the way."}, c.Audit("meeting.reminded", "Meeting", m.ID, map[string]any{"people": n})
}

func (s *Service) peopleForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, in, err := s.Host(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, err
	}
	coaching, err := coaches(c, m)
	if err != nil {
		return nil, err
	}
	out, err := s.audience(c, a, in, "", coaching)
	if err != nil {
		return nil, err
	}
	if learns(a) {
		about, err := s.learning(c, m.Course, m.Cohort, "Teachers of")
		if err != nil {
			return nil, err
		}
		out = append([]*desk.Item{desk.Area("find", "Teachers by email, phone or teacher number", "", false, 8000, "One on each line")}, out...)
		out = append(out, about...)
	}
	if m.Sent != nil {
		out = append(out, desk.Note("The invitations were sent, so people added now are invited at once.", "info"))
	}
	return desk.Form("Add people", m.Title, "Add people", out...), nil
}

// known are the teachers a list of emails, phones and numbers names, and what
// named none.
func (s *Service) known(c *desk.Call, in []orgstructure.Country, text string) (ids, unknown []string, err error) {
	type found struct{ ID, Number, Email, Phone string }
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		phone, _ := Phone(line, homecountry.Current().DialCode)
		list, err := desk.Rows[found](c, `SELECT id::text, number, email, phone FROM teacher_learning.teacher WHERE country_id::text = ANY($1) AND merged_into IS NULL AND (upper(number) = upper($2) OR email = lower($2) OR phone <> '' AND phone = $3) LIMIT 2`, orgstructure.IDs(in), line, phone)
		if err != nil {
			return nil, nil, err
		}
		if len(list) != 1 {
			unknown = append(unknown, line)
			continue
		}
		ids = append(ids, list[0].ID)
	}
	return ids, unknown, nil
}

func (s *Service) savePeople(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	m, in, err := s.Host(c, c.Args[0], true)
	if err != nil {
		return none, err
	}
	if err := m.planned(); err != nil {
		return none, err
	}
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return none, err
	}
	if err := staffOnly(a, c.Values); err != nil {
		return none, err
	}
	before, err := s.invitedNow(c, m.ID)
	if err != nil {
		return none, err
	}
	teachers, unknown, err := s.known(c, in, c.Values.Text("find"))
	if err != nil {
		return none, err
	}
	if len(unknown) > 0 {
		return none, desk.Refuse("No single teacher in the directory has: %s. Correct or remove these.", cut(strings.Join(unknown, ", "), 200))
	}
	picked := in
	if ids := c.Values.List("countries"); len(ids) > 0 {
		if picked, err = chosen(ids, in); err != nil {
			return none, err
		}
	}
	rule, guests, err := s.readAudience(c, a, orgstructure.IDs(picked))
	if err != nil {
		return none, err
	}
	if coaching, err := coaches(c, m); err != nil {
		return none, err
	} else if coaching {
		if err := coachesLeads(c, rule.Groups, nil, picked); err != nil {
			return none, err
		}
	}
	if rule.Empty() && len(teachers) == 0 && len(guests) == 0 {
		return none, desk.Refuse("Say whom to add.")
	}
	if err := s.fill(c, m.ID, rule, orgstructure.IDs(s.here(picked)), false); err != nil {
		return none, err
	}
	asked, err := s.askOthers(c, m, rule, picked)
	if err != nil {
		return none, err
	}
	if len(guests) > 0 {
		if err := s.AddGuests(c, m.ID, s.near(picked)[0].ID, "guest", guests, false); err != nil {
			return none, err
		}
	}
	if len(teachers) > 0 {
		if _, err := s.AddTeachers(c, m.ID, orgstructure.IDs(in), teachers, false); err != nil {
			return none, err
		}
	}
	after, err := s.invitedNow(c, m.ID)
	if err != nil {
		return none, err
	}
	if after == before && !asked {
		return none, desk.Refuse("Nobody new matches: they are on the list already, or none is in the records.")
	}
	if m.Sent != nil && m.Starts.After(c.Now) {
		if _, err := s.invite(c, m, "invite"); err != nil {
			return none, err
		}
	}
	message := regional.Plural(after-before, "person added.", "people added.")
	if asked {
		message += " The other countries add their own people when it reaches them."
	}
	return desk.Answer{Message: message}, c.Audit("meeting.people_added", "Meeting", m.ID, map[string]any{"added": after - before})
}

func (s *Service) invitedNow(c *desk.Call, id string) (n int, err error) {
	_, err = c.One(`SELECT count(*) FROM org_structure.meeting_person WHERE session_id = $1::uuid AND removed_at IS NULL`, []any{id}, &n)
	return n, err
}

func (s *Service) cameForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, in, err := s.Host(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return nil, err
	}
	if !learns(a) {
		return desk.Form("Add people who came", m.Title, "Mark as present", desk.Area("guests", "Who came", "", true, 4000, "One on each line: name, email or phone"), desk.Select("country", "Their country", in[0].ID, true, countryChoices(in).Options(""))), nil
	}
	return desk.Form("Add people who came", m.Title, "Mark as present", desk.Area("find", "Teachers by email, phone or teacher number", "", false, 8000, "One on each line"), desk.Area("guests", "Others", "", false, 4000, "One on each line: name, email or phone"),
		desk.Select("country", "Country of the others", in[0].ID, true, countryChoices(in).Options("")), desk.Link("Upload an attendance report", "/teacher-learning/uploads/new?kind=attendance&meeting="+m.ID), desk.Link("Register a teacher who is not in the directory", "/teacher-learning/teachers/add?meeting="+m.ID),
		desk.Note("Coming to a meeting enrols nobody on a course.", "info")), nil
}

func (s *Service) saveCame(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	m, in, err := s.Host(c, c.Args[0], true)
	if err != nil {
		return none, err
	}
	if m.Status == Cancelled || m.Started == nil && m.Starts.After(c.Now) {
		return none, desk.Refuse("This meeting has not started yet, or was cancelled.")
	}
	a, err := orgstructure.Resolve(c, c.Q, c.Person, c.Today())
	if err != nil {
		return none, err
	}
	if err := staffOnly(a, c.Values); err != nil {
		return none, err
	}
	teachers, unknown, err := s.known(c, in, c.Values.Text("find"))
	if err != nil {
		return none, err
	}
	if len(unknown) > 0 {
		return none, desk.Refuse("No single teacher in the directory has: %s. Register them, or add them as others.", cut(strings.Join(unknown, ", "), 200))
	}
	guests, err := ReadGuests(c.Values.Text("guests"))
	if err != nil {
		return none, err
	}
	if len(teachers)+len(guests) == 0 {
		return none, desk.Refuse("Say who came.")
	}
	where, err := chosen([]string{c.Values.Text("country")}, in)
	if err != nil {
		return none, err
	}
	if err := s.AddGuests(c, m.ID, where[0].ID, "guest", guests, true); err != nil {
		return none, err
	}
	if err := s.Came(c, m.ID, in, teachers); err != nil {
		return none, err
	}
	reach := []string{}
	for _, g := range guests {
		reach = append(reach, firstOf(g.Email, g.Phone))
	}
	if _, err := c.Exec(`UPDATE org_structure.meeting_person SET attendance = 'present', outcome = CASE WHEN $5 AND outcome IN ('', 'again') THEN 'done' ELSE outcome END, recorded_by = $3, recorded_at = $4 WHERE session_id = $1::uuid AND guest_key = ANY($2)`, m.ID, reach, c.Person.UserID, c.Now, m.Kind == "orientation"); err != nil {
		return none, err
	}
	return desk.Answer{Message: regional.Plural(len(teachers)+len(guests), "person marked present.", "people marked present.")}, c.Audit("meeting.unexpected", "Meeting", m.ID, map[string]any{"people": len(teachers) + len(guests)})
}

// Came marks teachers present, adding whoever was not invited.
func (s *Service) Came(c *desk.Call, id string, in []orgstructure.Country, teachers []string) error {
	if len(teachers) == 0 {
		return nil
	}
	if _, err := c.Exec(`INSERT INTO org_structure.meeting_person (session_id, country_id, kind, teacher_id, name, email, phone, school_id, school_name, district_id, added_by, added_at, added_late)
 SELECT $1::uuid, t.country_id, 'teacher', t.id, t.name, t.email, t.phone, s.id, COALESCE(s.name, p.name, ''), COALESCE(s.district_id, NULLIF(p.district_id, ''), t.district_id), $4, $5, true
 FROM teacher_learning.teacher t LEFT JOIN teacher_learning.teacher_school w ON w.teacher_id = t.id AND w.ends_on IS NULL LEFT JOIN school s ON s.id = w.school_id LEFT JOIN teacher_learning.prospect p ON p.id = w.prospect_id
 WHERE t.id::text = ANY($3) AND t.country_id::text = ANY($2) ON CONFLICT (session_id, teacher_id) WHERE teacher_id IS NOT NULL DO UPDATE SET removed_at = NULL`, id, orgstructure.IDs(in), teachers, c.Person.UserID, c.Now); err != nil {
		return err
	}
	_, err := c.Exec(`UPDATE org_structure.meeting_person p SET attendance = 'present', outcome = CASE WHEN s.kind = 'orientation' AND p.outcome IN ('', 'again') THEN 'done' ELSE p.outcome END, recorded_by = $3, recorded_at = $4 FROM org_structure.online_session s WHERE s.id = p.session_id AND p.session_id = $1::uuid AND p.teacher_id::text = ANY($2)`, id, teachers, c.Person.UserID, c.Now)
	return err
}

func (s *Service) picked(c *desk.Call) []string {
	return teachersIn(firstOf(c.Values.Text("ids"), c.Query.Get("ids")))
}

func (s *Service) removeForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Host(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	ids := s.picked(c)
	if len(ids) == 0 {
		return desk.Informs("Take off the list", m.Title, desk.Note("Tick people in the list first.", "warning")), nil
	}
	return desk.Form("Take off the list", m.Title, "Take off the list", hidden("ids", strings.Join(ids, ",")), desk.Line(regional.Plural(len(ids), "person is", "people are")+" taken off. They are not added again by their group.")), nil
}

func (s *Service) saveRemove(c *desk.Call) (desk.Answer, error) {
	m, in, err := s.Host(c, c.Args[0], true)
	if err != nil {
		return desk.Answer{}, err
	}
	if err := m.planned(); err != nil {
		return desk.Answer{}, err
	}
	n, err := c.Exec(`UPDATE org_structure.meeting_person SET removed_at = $3 WHERE session_id = $1::uuid AND id::text = ANY($2) AND removed_at IS NULL AND attendance = '' AND country_id::text = ANY($4)`, m.ID, s.picked(c), c.Now, orgstructure.IDs(in))
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("Nobody to take off: tick people whose attendance is not marked.")
	}
	if _, err := c.Exec(`UPDATE org_structure.meeting_message x SET state = 'dropped', settled_at = $3, problem = 'Taken off the list.' FROM org_structure.meeting_person p WHERE p.id = x.person_id AND p.session_id = $1::uuid AND p.id::text = ANY($2) AND x.state = 'waiting'`, m.ID, s.picked(c), c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: regional.Plural(int(n), "person taken off.", "people taken off.")}, c.Audit("meeting.people_removed", "Meeting", m.ID, map[string]any{"removed": n})
}

func (s *Service) startForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	return desk.Form("Start", m.Title, "Start", desk.Line("The activity shows as in progress in your plan. Mark who comes, then complete it.")), nil
}

func (s *Service) saveStart(c *desk.Call) (desk.Answer, error) {
	return desk.Answer{Message: "Started. Mark who comes.", Redirect: Root + "/" + c.Args[0]}, s.Start(c, c.Args[0])
}

func (s *Service) attendForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, _, err := s.Host(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	state := c.Query.Get("state")
	words, ok := attended[state]
	if !ok || state == "" {
		return nil, desk.Refuse("Choose present, part of it, or absent.")
	}
	ids := s.picked(c)
	who := "Everybody not marked yet is marked " + strings.ToLower(words[0]) + "."
	if len(ids) > 0 {
		who = regional.Plural(len(ids), "person is", "people are") + " marked " + strings.ToLower(words[0]) + "."
	}
	return desk.Form("Attendance", m.Title, "Save attendance", hidden("ids", strings.Join(ids, ",")), hidden("state", state), desk.Line(who)), nil
}

func (s *Service) saveAttend(c *desk.Call) (desk.Answer, error) {
	n, err := s.Attend(c, c.Args[0], s.picked(c), c.Values.Text("state"))
	return desk.Answer{Message: "Attendance saved for " + regional.Plural(int(n), "person.", "people.")}, err
}

type person struct {
	ID, Country, Name, School, Kind, Attendance, Trouble, Outcome, Token string
	Support                                                              bool
}

func (s *Service) person(c *desk.Call) (Meeting, person, error) {
	m, in, err := s.Host(c, c.Args[0], false)
	if err != nil {
		return m, person{}, err
	}
	var p person
	found, err := c.One(`SELECT id::text, country_id::text, name, school_name, kind, attendance, trouble, outcome, needs_support FROM org_structure.meeting_person WHERE id = $1::uuid AND session_id = $2::uuid AND country_id::text = ANY($3) AND removed_at IS NULL`, []any{c.Args[1], m.ID, orgstructure.IDs(in)}, &p.ID, &p.Country, &p.Name, &p.School, &p.Kind, &p.Attendance, &p.Trouble, &p.Outcome, &p.Support)
	if err == nil && !found {
		err = desk.Refuse("This person is not on the list.")
	}
	return m, p, err
}

func (s *Service) personForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, p, err := s.person(c)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{desk.Select("attendance", "Attendance", p.Attendance, true, desk.Choices{{"present", "Present"}, {"partial", "Part of it"}, {"absent", "Absent"}}.Options("Choose")), desk.Area("trouble", "Technical trouble", p.Trouble, false, 1000, ""), desk.Tick("support", "Needs individual support", p.Support, "")}
	if m.Kind == "orientation" {
		out = append(out, desk.Select("outcome", "Outcome of the orientation", p.Outcome, false, outcomes.Options("As the attendance says")))
	}
	return desk.Form("Record "+p.Name, m.Title, "Save", out...), nil
}

func (s *Service) savePerson(c *desk.Call) (desk.Answer, error) {
	_, p, err := s.person(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := s.Attend(c, c.Args[0], []string{p.ID}, c.Values.Text("attendance")); err != nil {
		return desk.Answer{}, err
	}
	outcome := c.Values.Text("outcome")
	if outcome != "" && !outcomes.Has(outcome) {
		return desk.Answer{}, desk.Refuse("Choose an outcome from the list.")
	}
	_, err = c.Exec(`UPDATE org_structure.meeting_person SET trouble = $2, needs_support = $3, outcome = COALESCE(NULLIF($4, ''), outcome) WHERE id = $1::uuid`, p.ID, cut(c.Values.Text("trouble"), 1000), c.Values.On("support"), outcome)
	return desk.Answer{Message: "Saved."}, err
}

func (s *Service) shareForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, p, err := s.person(c)
	if err != nil {
		return nil, err
	}
	x, err := s.Invited(c, c.Q, s.Token(p.ID))
	if err != nil {
		return nil, err
	}
	text, whatsapp := s.Share(x)
	link := desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Their own link", Value: s.Link(p.ID), ReadOnly: true, Help: "It is theirs alone: it opens this meeting, lets them answer, and has the calendar file."})
	out := []*desk.Item{link, desk.Field(&desk.F{Kind: "textarea", Name: "text", Label: "Message to copy", Value: text, ReadOnly: true})}
	if x.Phone != "" {
		out = append(out, desk.Link("Open WhatsApp with this message", whatsapp))
	}
	return desk.Informs("Share the invitation", p.Name+", "+m.Title, out...), nil
}

// Components are what an orientation can cover.
var Components = desk.Choices{{"edify", "Introduction to Edify"}, {"expectations", "Course expectations"}, {"access", "TalentLMS access guidance"}, {"activation", "Account activation"}, {"navigation", "Course navigation"}, {"assignments", "Assignment submission"}, {"assessment", "Assessment requirements"},
	{"certificate", "Certificate requirements"}, {"safety", "Digital safety"}, {"support", "Technical support channels"}, {"learning", "Professional learning expectations"}}

func (s *Service) completeForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, in, err := s.Open(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	at, err := time.LoadLocation(m.Zone)
	if err != nil {
		at = homecountry.Zone()
	}
	n, err := s.count(c, m.ID)
	if err != nil {
		return nil, err
	}
	from := m.Starts
	if m.Started != nil {
		from = *m.Started
	}
	day := desk.Day("day", "Day it was held", from.In(at).Format(time.DateOnly), true, "")
	day.GetField().MaxDate = c.Today().Format(time.DateOnly)
	staff, err := s.Assignees(c, in)
	if err != nil {
		return nil, err
	}
	out := []*desk.Item{}
	if m.Kind != "visit" || n.Invited > 0 {
		out = append(out, desk.Facts("Invited", strconv.Itoa(n.Invited), "Came", strconv.Itoa(n.Came()), "Schools", strconv.Itoa(n.Schools), "Districts", strconv.Itoa(n.Districts), "Countries", strconv.Itoa(len(m.Countries))))
	}
	if n.Waiting > 0 {
		out = append(out, desk.Note(regional.Plural(n.Waiting, "person is", "people are")+" not marked yet, and will be recorded as absent.", "warning"))
	}
	out = append(out, day, clock("from", "Began", m.Starts.In(at).Format("15:04"), true, m.Zone+" time."), clock("to", "Ended", m.Starts.Add(time.Duration(m.Minutes)*time.Minute).In(at).Format("15:04"), true, ""))
	if m.Kind == "orientation" {
		out = append(out, desk.Checks("covered", "What was covered", nil, Components.Options("")))
	}
	for i, k := range noted(m.Kind) {
		out = append(out, desk.Area(k[0], k[1], "", i < 2, 4000, ""))
	}
	out = append(out, desk.Field(&desk.F{Kind: "file", Name: "file", Label: "Supporting evidence", FilePurpose: "document"}), desk.Field(&desk.F{Kind: "text", Name: "recording", Label: "Recording, when people agreed to it", Placeholder: "https://"}),
		desk.Heading("First follow-up"), desk.Area("what", "What is to be done", "", false, 500, ""), desk.Select("to_whom", "By", "", false, staff.Options("Choose a person")), desk.Day("due", "Due", "", false, ""), desk.Note("More follow-ups can be assigned from the meeting's page.", "info"))
	return desk.Form("Complete", m.Title, "Complete", out...), nil
}

func (s *Service) keep(c *desk.Call, name string) (stored, original string, err error) {
	sent := c.Values.Text(name)
	if sent == "" {
		return "", "", nil
	}
	if s.Files == nil {
		return "", "", desk.Refuse("Files cannot be kept here yet. Save without one.")
	}
	err = c.InTx(func() error {
		file, err := evidence.Take(c, c.Tx(), sent, c.Person.UserID, c.Now)
		var gone *evidence.Refusal
		if errors.As(err, &gone) {
			return desk.Refuse("%s", gone.Message)
		}
		if err != nil {
			return err
		}
		stored, original = file.Stored, cut(file.Name, 255)
		return desk.KeepFile(c, s.Files, evidence.Namespace, FileNamespace, file.Stored, file.MIME)
	})
	return stored, original, err
}

func (s *Service) saveComplete(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	v := c.Values
	day, ok := desk.ISODay(v.Text("day"))
	if !ok {
		return none, desk.Refuse("Choose the day it was held.")
	}
	h := Held{Day: day, From: v.Text("from"), To: v.Text("to"), Topics: cut(v.Text("topics"), 4000), Achieved: cut(v.Text("achieved"), 4000), Challenges: cut(v.Text("challenges"), 4000), Technical: cut(v.Text("technical"), 4000), Questions: cut(v.Text("questions"), 4000), Actions: cut(v.Text("actions"), 4000),
		Gaps: cut(v.Text("gaps"), 4000), GoodPractices: cut(v.Text("practices"), 4000), Covered: v.List("covered"), Recording: v.Text("recording")}
	kind := ""
	if _, err := c.One(`SELECT kind FROM org_structure.online_session WHERE id = $1::uuid`, []any{c.Args[0]}, &kind); err != nil {
		return none, err
	}
	switch {
	case kind == "visit" && (h.Topics == "" || h.Actions == ""):
		return none, desk.Refuse("Say what you saw and what was agreed.")
	case kind != "visit" && (h.Topics == "" || h.Achieved == ""):
		return none, desk.Refuse("Say what was covered and what was achieved.")
	}
	for _, k := range h.Covered {
		if !Components.Has(k) {
			return none, desk.Refuse("Choose what was covered from the list.")
		}
	}
	// A phone sends a completion again when the answer to it was lost.
	var closed time.Time
	if again, err := c.One(`SELECT closed_at FROM org_structure.online_session WHERE id = $1::uuid AND status = 'completed' AND closed_by = $2 AND notes::jsonb->>'topics' = $3 AND notes::jsonb->>'achieved' = $4`, []any{c.Args[0], c.Person.UserID, h.Topics, h.Achieved}, &closed); err != nil || again {
		return desk.Answer{Message: "Completed, and handed in from your plan."}, err
	}
	var next *Action
	if v.Text("what") != "" {
		due, ok := desk.ISODay(v.Text("due"))
		if !ok || due.Before(c.Today()) || v.Text("to_whom") == "" {
			return none, desk.Refuse("Say who does the follow-up, and by which coming day.")
		}
		next = &Action{What: v.Text("what"), AssignedTo: v.Text("to_whom"), Due: due}
	}
	var err error
	if h.EvidenceStored, h.EvidenceName, err = s.keep(c, "file"); err != nil {
		return none, err
	}
	if err := s.Complete(c, c.Args[0], h); err != nil {
		return none, err
	}
	if next != nil {
		if err := c.InTx(func() error { _, err := s.Assign(c, c.Args[0], *next); return err }); err != nil {
			if words, said := desk.Said(err); said {
				return desk.Answer{Message: "Completed. The follow-up was not saved: " + words}, nil
			}
			return none, err
		}
	}
	return desk.Answer{Message: "Completed, and handed in from your plan."}, nil
}

func (s *Service) followForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	m, in, err := s.Host(c, c.Args[0], false)
	if err != nil {
		return nil, err
	}
	staff, err := s.Assignees(c, in)
	if err != nil {
		return nil, err
	}
	d := desk.Day("due", "Due", "", true, "")
	d.GetField().MinDate = c.Today().Format(time.DateOnly)
	return desk.Form("Assign a follow-up", m.Title, "Assign", desk.Area("what", "What is to be done", "", true, 500, ""), desk.Select("to_whom", "By", "", true, staff.Options("Choose a person")), d, desk.Select("country", "Country", "", false, countryChoices(in).Options("All of them"))), nil
}

// helpForm asks somebody to help one person who was at a meeting, or who
// asked for help to come to it.
func (s *Service) helpForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, p, err := s.person(c)
	if err != nil {
		return nil, err
	}
	form, err := s.followForm(c)
	if err != nil {
		return nil, err
	}
	form.Title = "Arrange support for " + p.Name
	return form, nil
}

func (s *Service) saveHelp(c *desk.Call) (desk.Answer, error) {
	_, p, err := s.person(c)
	if err != nil {
		return desk.Answer{}, err
	}
	due, ok := desk.ISODay(c.Values.Text("due"))
	if !ok {
		return desk.Answer{}, desk.Refuse("Choose the day it is due.")
	}
	if _, err := s.Assign(c, c.Args[0], Action{Kind: "support", Person: p.ID, What: firstOf(c.Values.Text("what"), "Help "+p.Name), AssignedTo: c.Values.Text("to_whom"), Country: p.Country, Due: due}); err != nil {
		return desk.Answer{}, err
	}
	_, err = c.Exec(`UPDATE org_structure.meeting_person SET needs_support = true WHERE id = $1::uuid`, p.ID)
	return desk.Answer{Message: "Assigned. It is on their To-Do list."}, err
}

func (s *Service) saveFollow(c *desk.Call) (desk.Answer, error) {
	due, ok := desk.ISODay(c.Values.Text("due"))
	if !ok {
		return desk.Answer{}, desk.Refuse("Choose the day it is due.")
	}
	_, err := s.Assign(c, c.Args[0], Action{What: c.Values.Text("what"), AssignedTo: c.Values.Text("to_whom"), Country: c.Values.Text("country"), Due: due})
	return desk.Answer{Message: "Assigned. It is on their To-Do list."}, err
}

func (s *Service) doneForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	var what, title string
	found, err := c.One(`SELECT x.what, s.title FROM org_structure.meeting_action x JOIN org_structure.online_session s ON s.id = x.session_id WHERE x.id = $1::uuid AND x.done_at IS NULL AND (x.assigned_to = $2 OR s.owner_user_id = $2)`, []any{c.Args[0], c.Person.UserID}, &what, &title)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, desk.Refuse("This follow-up is done already, or is not yours.")
	}
	return desk.Form("Mark done", title, "Mark done", desk.Line(what), desk.Area("note", "What was done", "", true, 1000, "")), nil
}

func (s *Service) saveDone(c *desk.Call) (desk.Answer, error) {
	return desk.Answer{Message: "Marked done."}, s.Done(c, c.Args[0], cut(c.Values.Text("note"), 1000))
}

// Store reads kept files.
type Store interface {
	Get(ctx context.Context, namespace, name string) ([]byte, error)
}

// Download answers a meeting's evidence file.
func (s *Pages) Download(store Store) func(string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
	path := regexp.MustCompile("^" + Root + "/files/" + part + "/?$")
	return func(target string) (func(context.Context, auth.Principal, url.Values) (string, []byte, bool, error), bool) {
		m := path.FindStringSubmatch(target)
		if m == nil || store == nil {
			return nil, false
		}
		return func(ctx context.Context, p auth.Principal, _ url.Values) (string, []byte, bool, error) {
			access, err := orgstructure.Resolve(ctx, s.DB, p, s.Now())
			if err != nil {
				return "", nil, true, err
			}
			list, err := read(ctx, s.DB, `s.id::text = $1 AND s.evidence_stored <> '' AND `+mineOf(access, access.Regions(orgstructure.Meetings)), m[1])
			if err != nil {
				return "", nil, true, err
			}
			if len(list) == 0 || !slices.ContainsFunc(access.Countries(list[0].Region, orgstructure.Meetings), func(k orgstructure.Country) bool { return slices.Contains(list[0].Countries, k.ID) }) {
				return "", nil, true, pagegate.ErrNotAvailable
			}
			body, err := store.Get(ctx, FileNamespace, list[0].EvidenceStored)
			if err != nil {
				return "", nil, true, fmt.Errorf("meetings: reading a meeting's file: %w", err)
			}
			return list[0].EvidenceName, body, true, nil
		}, true
	}
}
