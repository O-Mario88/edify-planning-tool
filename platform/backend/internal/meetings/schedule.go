package meetings

import (
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
)

// shortForm is what the short form sends, so that a save fills in what it
// did not ask.
const shortForm = "short"

// What the short form calls the people of a coaching session.
const coachedGroup, coachedPeople = "coached_group", "coached_people"

// usualReminders are the reminders a meeting has unless somebody chooses.
var usualReminders = []string{"10080", "4320", "1440", "60", "15"}

// oversightGroups are the people an overseer meets, in the order they are
// usually met.
var oversightGroups = desk.Choices{{"directors", "Country Directors"}, {"leads", "Program Leads"}, {"officers", "CCEOs"}, {"assessors", "Impact Assessment"}, {"coordinators", "Project Coordinators"}, {groupPartners, "Training partners"}}

// directorMeetings are what the Regional Vice President plans: meetings with
// the people who report to them, never field work.
var directorMeetings = []string{"REGIONAL_CD_MEETING", "REGIONAL_STRATEGY_MEETING", "REGIONAL_COUNTRY_REVIEW", "REGIONAL_QUARTERLY_REVIEW"}

// form is what differs in the one Schedule form of the positions that have
// it: whom they meet, and the usual activity of a kind of work.
type form struct {
	groups desk.Choices
	usual  map[string]string
}

var forms = map[string]form{
	orgstructure.RPL: {oversightGroups, map[string]string{"visit": "REGIONAL_JOINT_FIELD_VISIT", "meeting": "REGIONAL_CD_MEETING", "training": "REGIONAL_PL_TRAINING"}},
	orgstructure.RVP: {oversightGroups, map[string]string{"visit": "REGIONAL_JOINT_FIELD_VISIT", "meeting": "REGIONAL_CD_MEETING", "training": "REGIONAL_PL_TRAINING"}},
	orgstructure.RETL: {desk.Choices{{"coordinators", "Project Coordinators"}, {"directors", "Country Directors"}, {"leads", "Program Leads"}, {"assessors", "Impact Assessment"}, {groupPartners, "Training partners"}},
		map[string]string{"visit": "REGIONAL_COUNTRY_SUPPORT", "meeting": "REGIONAL_PLANNING_MEETING", "training": "REGIONAL_TRAINING_OF_TRAINERS", "workshop": "REGIONAL_MULTI_COUNTRY_WORKSHOP"}},
}

// scheduleForm is a regional lead's one form for every kind of work: what, when, which countries and who. A field shows only when the
// activity chosen needs it, and the rest waits under More choices.
func (s *Service) scheduleForm(c *desk.Call, in []orgstructure.Country, position string, f form) (*screensv1.PageDrawer, error) {
	q := c.Query
	type line struct{ ID, Name, Code, Category string }
	list, err := desk.Rows[line](c, `SELECT i.id, i.display_name, i.stable_code, i.programme_category FROM activity_catalogue_item i WHERE i.status = 'active' AND i.workflow_kind = 'field_event' AND i.non_school_allowed AND i.stable_code LIKE 'REGIONAL%' AND i.stable_code <> ALL($1) ORDER BY i.display_name, i.id`, orgstructure.ClosedActivities(position))
	if err != nil {
		return nil, err
	}
	activities, item, title := desk.Choices{}, q.Get("item"), "Schedule"
	of, coach, others := map[string][]string{}, []string{"-"}, []string{""}
	if position == orgstructure.RVP {
		list = slices.DeleteFunc(list, func(x line) bool { return !slices.Contains(directorMeetings, x.Code) })
	}
	for _, x := range list {
		kind := KindOf(x.Code, x.Category)
		of[kind] = append(of[kind], x.ID)
		activities = append(activities, [2]string{x.ID, x.Name})
		if x.Code == orgstructure.LeadershipCoaching {
			coach = append(coach, x.ID)
		} else {
			others = append(others, x.ID)
		}
		if q.Get("activity") == x.Code {
			item, title = x.ID, "Schedule "+x.Name
		}
	}
	// A link may name a kind of work: its usual activity is chosen, and can
	// be changed.
	usual := f.usual[q.Get("kind")]
	for _, x := range list {
		if item == "" && x.Code == usual {
			item = x.ID
		}
	}
	coaching := q.Get("activity") == orgstructure.LeadershipCoaching && item != ""
	if coaching {
		activities = slices.DeleteFunc(activities, func(x [2]string) bool { return x[0] != item })
	}
	ids, ticked := orgstructure.IDs(in), []string{}
	if at := q.Get("country"); slices.Contains(ids, at) {
		ticked = []string{at}
	} else if len(in) == 1 {
		ticked = ids
	}
	groups := []string{}
	if g := q.Get("group"); f.groups.Has(g) && q.Get("person") == "" {
		groups = []string{g}
	} else if q.Get("country") != "" && q.Get("person") == "" {
		groups = []string{f.groups[0][0]}
	}
	staff, err := s.Assignees(c, in)
	if err != nil {
		return nil, err
	}
	leads, err := programLeads(c, in)
	if err != nil {
		return nil, err
	}
	staff = slices.DeleteFunc(staff, func(x [2]string) bool { return x[0] == c.Person.UserID })
	picked := func(from desk.Choices) []string {
		if from.Has(q.Get("person")) {
			return []string{q.Get("person")}
		}
		return []string{}
	}
	everyLead := []string{}
	if slices.Contains(groups, "leads") {
		everyLead = groups
	}
	zones, err := s.zones(c, in)
	if err != nil {
		return nil, err
	}
	mode := Online
	if slices.Contains(of["visit"], item) {
		mode = Physical
	}
	day := desk.Day("day", "Day", q.Get("date"), true, "")
	day.GetField().MinDate = c.Today().Format(time.DateOnly)
	last := desk.Day("ends_on", "Last day", "", false, "Only for work over several days.")
	last.GetField().MinDate = c.Today().Format(time.DateOnly)
	more := func(i *desk.Item) *desk.Item { return when(i, "more", "on") }
	schools := desk.Area("schools", "School", q.Get("schools"), false, 8000, "School ID, one on each line")
	out := []*desk.Item{hidden(shortForm, "1"),
		desk.Select("item", "What", item, true, activities.Options("Choose the activity")),
		desk.Checks("countries", "Countries", ticked, countryChoices(in).Options("")),
		day, clock("time", "Start time", "", true, "24 hours."), number("minutes", "Length in minutes", "60", 10, 720, true, ""),
		when(help(desk.Checks("groups", "Who", groups, f.groups.Options("")), "Everybody in that post, in the countries ticked."), "item", others...),
		when(desk.Checks("required", "Or name people", picked(staff), staff.Options("")), "item", others...),
		// Coaching is for Program Leads alone, so it offers nobody else.
		when(help(desk.Checks(coachedGroup, "Who", everyLead, desk.Choices{{"leads", "Program Leads"}}.Options("")), "Every Program Lead of the countries ticked."), "item", coach...),
		when(desk.Checks(coachedPeople, "Or name Program Leads", picked(leads), leads.Options("")), "item", coach...),
		desk.Select("mode", "How", mode, true, Modes.Options("")),
		when(desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Meeting link", Placeholder: "https://", Help: "It can be added later, before the invitations go."}), "mode", Online, Hybrid),
		when(desk.Input("text", "venue", "Where", "", false), "mode", Physical, Hybrid),
		when(help(schools, "Only when you go to a school. Its SSA and earlier support are shown on the visit."), "item", append([]string{"-"}, of["visit"]...)...),
		when(number("expect", "People expected", "", 0, 100000, false, "Used to work out the cost."), "item", append([]string{"-"}, of["training"]...)...),
		desk.Area("purpose", "What it is for", q.Get("purpose"), false, 1000, ""), desk.Area("agenda", "Agenda", q.Get("agenda"), false, 4000, ""),
		desk.Field(&desk.F{Kind: "checkbox", Name: "more", Label: "More choices: title, repeats, reminders, guests, travel"}),
		more(help(desk.Input("text", "title", "Title", "", false), "Left empty, it is the activity and its countries.")), more(last),
		more(desk.Select("repeats", "Repeats", "", false, Repeats.Options("Does not repeat"))), when(number("every", "Days between two", "", 1, 366, false, ""), "repeats", "custom"), when(number("times", "How many in all", "4", 2, mostTimes, false, "Each one can be moved or cancelled on its own."), "repeats", codes(Repeats)...),
		more(desk.Select("zone", "Time zone", homecountry.ZoneName, true, zones.Options(""))), more(desk.Checks("reminders", "Remind people", usualReminders, Reminders.Options(""))),
		more(desk.Area("travel", "Travel arrangements", "", false, 1000, "")), more(desk.Area("guests", "Guests and outside facilitators", "", false, 4000, "One on each line: name, email or phone")), more(desk.Area("materials", "Materials", "", false, 2000, "")),
		desk.Note("Nobody is written to when you save. Check the people first, then send the invitations.", "info")}
	if coaching {
		out = slices.DeleteFunc(out, func(i *desk.Item) bool {
			return slices.Contains([]string{"groups", "required"}, i.GetField().GetName())
		})
	}
	if x := q.Get("title"); x != "" {
		out = append(out, hidden("called", x))
	}
	return desk.Form(title, "", "Schedule", out...), nil
}

// fillShort gives a short form's save what the form did not ask.
func fillShort(c *desk.Call, in []orgstructure.Country) error {
	v := c.Values
	if v.Text(shortForm) == "" {
		return nil
	}
	set := func(name, value string) {
		if v.Text(name) == "" {
			v[name] = value
		}
	}
	for from, to := range map[string]string{coachedGroup: "groups", coachedPeople: "required"} {
		set(to, v[from])
	}
	if v.Text("title") == "" {
		name := v.Text("called")
		if name == "" {
			if _, err := c.One(`SELECT display_name FROM activity_catalogue_item WHERE id = $1`, []any{v.Text("item")}, &name); err != nil {
				return err
			}
			where := []string{}
			for _, k := range in {
				if slices.Contains(v.List("countries"), k.ID) {
					where = append(where, k.Name)
				}
			}
			if len(where) > 0 {
				name += ", " + strings.Join(where, " and ")
			}
		}
		set("title", cut(name, 200))
	}
	set("purpose", v.Text("title"))
	if code, _, _ := strings.Cut(v.Text("schools"), "\n"); code != "" && v.Text("venue") == "" {
		// A visit is where its school is.
		name := ""
		if _, err := c.One(`SELECT name FROM school WHERE school_id = $1 AND deleted_at IS NULL`, []any{strings.TrimSpace(code)}, &name); err != nil {
			return err
		}
		set("venue", cut(name, 200))
	}
	set("zone", homecountry.ZoneName)
	set("facilitator", c.Person.Name)
	set("contact", c.Person.Email)
	if v.Text("more") == "" {
		set("reminders", strings.Join(usualReminders, ","))
	}
	return nil
}

// lenderForm plans a meeting with a lender. What it is about and who comes is
// known from their loans, so it asks for the day and how to meet.
func (s *Service) lenderForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, r, err := regionOf(c)
	if err != nil {
		return nil, err
	}
	in, q := a.Countries(r.ID, orgstructure.Meetings), c.Query
	ticked := []string{}
	if len(in) == 1 {
		ticked = orgstructure.IDs(in)
	}
	day := desk.Day("day", "Day", "", true, "")
	day.GetField().MinDate = c.Today().Format(time.DateOnly)
	out := []*desk.Item{hidden(shortForm, "1"), hidden("kind", "meeting"), hidden("item", q.Get("item")), hidden("title", q.Get("title")), hidden("purpose", q.Get("purpose"))}
	countries := desk.Checks("countries", "Countries", ticked, countryChoices(in).Options(""))
	if len(in) == 1 {
		countries = hidden("countries", ticked[0])
	}
	out = append(out, countries, day, clock("time", "Start time", "", true, "24 hours."), number("minutes", "Length in minutes", "60", 10, 720, true, ""),
		desk.Select("mode", "How", Online, true, Modes.Options("")),
		when(desk.Field(&desk.F{Kind: "text", Name: "link", Label: "Meeting link", Placeholder: "https://", Help: "It can be added later, before the invitations go."}), "mode", Online, Hybrid),
		when(desk.Input("text", "venue", "Where", "", false), "mode", Physical, Hybrid),
		desk.Area("agenda", "Agenda", q.Get("agenda"), false, 4000, "Made from their loans as they stand today. Change it as you like."),
		desk.Area("guests", "People from the lender", q.Get("guests"), false, 4000, "One on each line: name, email or phone"),
		desk.Note("Nobody is written to when you save. Send the invitations from the meeting's page.", "info"))
	return desk.Form(q.Get("title"), "", "Schedule", out...), nil
}
