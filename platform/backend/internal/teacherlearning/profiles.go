package teacherlearning

import (
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/learnerstate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/regional"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// notReady is whether a query failed because this copy's database has not
// the tables of teacher online learning yet, or not their grants. Pages that
// were there before stay as they were; System Health says what is missing.
func notReady(err error) bool {
	var refused *pgconn.PgError
	return errors.As(err, &refused) && slices.Contains([]string{"42P01", "3F000", "42501"}, refused.SQLState())
}

// portfolio is a set of schools an existing page is about, and how it is
// divided there. Its condition reads the school s and the district d, so a
// teacher whose school is not in Edify counts where the district decides.
type portfolio struct {
	where
	// By names the parts, key and name read each one's, and at is the page
	// of a part.
	By, key, name, at string
	// core keeps to Core schools.
	core bool
	// countries are whole countries it covers; nil where a place or a person
	// narrows it.
	countries []string
}

// Draw adds teacher online learning to the profiles and dashboards that
// speak of a school's, a place's or a person's work. Each reads the same
// records as the manager's own pages, so the figures always agree.
func (s *Service) Draw(d *desk.Desk) {
	schools := portfolio{By: "School", key: "s.id", name: "s.name", at: "/schools/"}
	districts := portfolio{By: "District", key: "d.id", name: "d.name", at: "/districts/"}
	whole := func(c *desk.Call, x *portfolio) error {
		r, err := open(c, c.Q, c.Person, c.Today())
		if err != nil {
			return err
		}
		list := ids(r.home)
		if len(list) == 0 {
			if list, err = desk.Column[string](c, `SELECT id::text FROM country_registry.country WHERE code = $1`, homecountry.Code); err != nil {
				return err
			}
		}
		x.countries = list
		return nil
	}
	id := func(column string) func(*desk.Call, *portfolio) error {
		return func(c *desk.Call, x *portfolio) error { x.and(column+" = %s", c.Args[0]); return nil }
	}
	d.Draw("/schools/([^/]+)", func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if c.Query.Get("tab") != "activities" {
			return nil
		}
		return s.schoolPanel(c, page)
	})
	d.Draw("/clusters/([^/]+)", s.shows(schools, firstTab, id("s.cluster_id")))
	d.Draw("/districts/([^/]+)", s.shows(portfolio{By: "Cluster", key: "s.cluster_id", name: "(SELECT cl.name FROM cluster cl WHERE cl.id = s.cluster_id)", at: "/clusters/"}, firstTab, id("d.id")))
	d.Draw("/sub-regions/([^/]+)", s.shows(districts, firstTab, id("d.sub_region_id")))
	d.Draw("/regions/([^/]+)", s.shows(districts, firstTab, id("d.region_id")))
	d.Draw("/country-profile", s.shows(portfolio{By: "Sub-region", key: "d.sub_region_id", name: "(SELECT sr.name FROM sub_region sr WHERE sr.id = d.sub_region_id)", at: "/sub-regions/"}, firstTab, whole))
	officers := portfolio{By: "Officer", key: `(SELECT o.user_id FROM staff_profile o WHERE o.id = s.account_owner_id)`, name: `(SELECT u.name FROM staff_profile o JOIN "user" u ON u.id = o.user_id WHERE o.id = s.account_owner_id)`, at: "/staff/"}
	d.Draw("/staff/([^/]+)", s.shows(officers, firstTab, func(c *desk.Call, x *portfolio) error {
		var user, role string
		if _, err := c.One(`SELECT u.id, COALESCE(u.active_role, '') FROM "user" u WHERE u.id = $1 OR u.id = (SELECT f.user_id FROM staff_profile f WHERE f.id = $1)`, []any{c.Args[0]}, &user, &role); err != nil {
			return err
		}
		if !slices.Contains(overSchools, role) {
			return errSkip
		}
		x.and(answersFor, user)
		return nil
	}))
	owned := func(c *desk.Call, x *portfolio) error {
		if slices.Contains(overSchools, c.Person.RoleKey()) {
			x.and(answersFor, c.Person.UserID)
			return nil
		}
		return whole(c, x)
	}
	core := officers
	core.core = true
	d.Draw("/core-schools-oversight", s.shows(core, firstTab, owned))
	d.Draw("/(?:country|team)-planning-oversight", s.shows(officers, func(c *desk.Call, page *screensv1.GetPageResponse) bool {
		view := c.Query.Get("view")
		return view == "trainings" && c.Query.Get("tab") == "" || view == "" && c.Query.Get("tab") == "" && c.Person.RoleKey() == "CountryDirector"
	}, owned))
	d.Draw("/dashboard", s.shows(portfolio{}, func(c *desk.Call, page *screensv1.GetPageResponse) bool {
		// The Vice President's Home is short; this is on its fuller view.
		view := c.Query.Get("view")
		return c.Person.RoleKey() == "ProjectCoordinator" && view == "" || c.Person.RoleKey() == "RegionalVicePresident" && view == "operations"
	}, s.byRole))
	d.Draw("/edtech/workspace", s.shows(portfolio{}, firstTab, s.byRole))
	d.Draw("/regional/edtech", s.shows(portfolio{}, func(c *desk.Call, _ *screensv1.GetPageResponse) bool { return c.Query.Get("part") == "training" }, s.byRole))
}

// errSkip leaves a page as it is.
var errSkip = errors.New("teacher learning: nothing to add")

// firstTab is whether a page shows the first of its tabs.
func firstTab(_ *desk.Call, page *screensv1.GetPageResponse) bool {
	return len(page.GetTabs()) == 0 || page.GetTabs()[0].GetActive()
}

// byRole is what a role's own dashboard says: the Project Coordinator reads
// each course in their country, and a region's people, its education
// technology lead among them, each country.
func (s *Service) byRole(c *desk.Call, x *portfolio) error {
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return err
	}
	list := ids(r.region)
	for _, reg := range r.access.Regions(orgstructure.EdTech) {
		for _, k := range r.access.Countries(reg.ID, orgstructure.EdTech) {
			if !slices.Contains(list, k.ID) {
				list = append(list, k.ID)
			}
		}
	}
	x.By, x.key, x.name = "Country", "t.country_id::text", "(SELECT kc.name FROM country_registry.country kc WHERE kc.id = t.country_id)"
	if len(list) == 0 {
		list = ids(r.home)
		x.By, x.key, x.name, x.at = "Course", "k.id::text", "k.name", Root+"/courses/"
	}
	if len(list) == 0 {
		return errSkip
	}
	x.countries = list
	return nil
}

// shows adds a portfolio's teacher online learning where a page is about it.
func (s *Service) shows(kind portfolio, when func(*desk.Call, *screensv1.GetPageResponse) bool, narrow func(*desk.Call, *portfolio) error) func(*desk.Call, *screensv1.GetPageResponse) error {
	return func(c *desk.Call, page *screensv1.GetPageResponse) error {
		if page.GetRedirect() != "" || page.GetHeader() == nil || !when(c, page) {
			return nil
		}
		x := kind
		err := narrow(c, &x)
		if err == nil {
			var blocks []*screensv1.PageBlock
			if blocks, err = s.portfolio(c, x); err == nil {
				page.Blocks = append(page.Blocks, blocks...)
			}
		}
		if errors.Is(err, errSkip) || notReady(err) {
			return nil
		}
		return err
	}
}

// part is one row of a portfolio's table.
type part struct {
	Key, Name                                            string
	Registered, Onboarded, Completed, Seen, Good, Silent int
}

const seenIn = `(count(DISTINCT a.teacher_id) FILTER (WHERE EXISTS (SELECT 1 FROM teacher_learning.observation o WHERE o.application_id = a.id AND o.state = 'done'%s)))::int`

// portfolio reads one: the year's figures, then its parts.
func (s *Service) portfolio(c *desk.Call, x portfolio) ([]*screensv1.PageBlock, error) {
	v := &view{ctx: c, s: s, now: c.Now, fy: strings.TrimSpace(c.Query.Get("fy"))}
	if !slices.Contains(schooldirectory.FYOptions(c.Now), v.fy) {
		v.fy = schooldirectory.OperationalFY(c.Now)
	}
	title := "Teacher online learning, FY" + v.fy
	if x.core {
		x.and("s.school_type = 'core'")
		title = "Online learning at Core schools, FY" + v.fy
	}
	since, until := v.span()
	w := where{args: slices.Clone(x.args), list: slices.Clone(x.list)}
	if x.countries != nil {
		w.and("t.country_id::text = ANY(%s)", x.countries)
	}
	w.and("t.merged_into IS NULL")
	w.and("a.created_at >= %s", since)
	w.and("a.created_at < %s", until)
	t, err := v.totals(w)
	if err != nil {
		return nil, err
	}
	if t.Registered == 0 {
		// Nobody there learns online this year: one line of the page's own
		// would say nothing, so it is left as it was.
		return nil, nil
	}
	counts := strings.Join([]string{teachersIn("registered"), teachersIn("onboarded"), teachersIn("completed"), strings.Replace(seenIn, "%s", "", 1), strings.Replace(seenIn, "%s", " AND o.rating >= 3", 1), teachersIn("unknown")}, ", ")
	rows, err := desk.Rows[part](c, `SELECT COALESCE(`+x.key+`, ''), COALESCE(`+x.name+`, ''), `+counts+` FROM `+from+` WHERE `+w.sql()+` GROUP BY 1, 2 HAVING `+teachersIn("registered")+` > 0 ORDER BY 3 DESC, 2, 1`, w.args...)
	if err != nil {
		return nil, err
	}
	var all part
	table := []*screensv1.PageRow{}
	for _, p := range rows {
		all.Seen, all.Good = all.Seen+p.Seen, all.Good+p.Good
		name := regional.Cell(first(p.Name, "Not in Edify yet"))
		if p.Key != "" && x.at != "" {
			name = regional.Link(p.Name, x.at+p.Key)
		}
		table = append(table, regional.RowOf(name, regional.Cell(regional.Count(p.Registered)), regional.Cell(regional.Count(p.Onboarded)), regional.Cell(regional.Count(p.Completed)), regional.Cell(regional.Percent(regional.ShareOf(p.Completed, p.Onboarded))), regional.Cell(regional.Count(p.Seen)), regional.Cell(regional.Count(p.Good))))
	}
	schools := regional.Count(t.Schools)
	if n, err := s.schoolsIn(c, x); err != nil {
		return nil, err
	} else if n > 0 {
		schools = regional.Of(t.Schools, n)
	}
	link := func(page, at string) string {
		if pg := pages[page]; slices.Contains(pg.roles, c.Person.RoleKey()) {
			return Root + "/" + at
		}
		return ""
	}
	strip := regional.Strip(title, regional.MetricOf("Teachers registered", regional.Count(t.Registered), "", link("teachers", "teachers")), regional.MetricOf("Onboarded", regional.Of(t.Onboarded, t.Approved), "Of those approved", ""), regional.MetricOf("Completed", regional.Count(t.Completed), regional.Plural(t.Certified, "certificate", "certificates"), ""),
		regional.MetricOf("Schools taking part", schools, regional.Plural(t.Prospects, "school not in Edify yet", "schools not in Edify yet"), link("schools", "schools")), regional.MetricOf("Use it in class", regional.Of(all.Good, all.Seen), "Of those seen teaching", link("monitoring", "monitoring?tab=classroom")), regional.MetricOf("No recent learning data", regional.Count(t.Unknown), "", ""))
	return []*screensv1.PageBlock{strip, regional.Paged("Teacher online learning by "+strings.ToLower(x.By), "", cols(x.By, "#Registered", "#Onboarded", "#Completed", "#Completion", "#Seen in class", "#Use it regularly"), table, c.Query, "online_page")}, nil
}

// schoolsIn counts the open schools of a portfolio.
func (s *Service) schoolsIn(c *desk.Call, x portfolio) (int, error) {
	w := where{args: slices.Clone(x.args), list: slices.Clone(x.list)}
	if x.countries != nil {
		w.and(country.SchoolIn("s", "%[1]s::text[]"), x.countries)
	}
	n := 0
	_, err := c.One(`SELECT count(*)::int FROM school s LEFT JOIN district d ON d.id = s.district_id WHERE s.deleted_at IS NULL AND s.closed_at IS NULL AND `+w.sql(), w.args, &n)
	return n, err
}

// schoolPanel is a school's teachers who learn online, for its profile.
func (s *Service) schoolPanel(c *desk.Call, page *screensv1.GetPageResponse) error {
	list, err := desk.Rows[struct {
		Country, Teacher, Name, Course, Onboarding, State, Rating string
		Percent                                                   *int
	}](c, `SELECT a.country_id::text, t.id::text, t.name, k.name, a.onboarding, CASE WHEN a.completed_on IS NOT NULL THEN 'completed' WHEN `+learnerstate.Of("active")+` THEN 'active' WHEN `+learnerstate.Of("inactive")+` THEN 'inactive' WHEN `+learnerstate.Of("onboarded")+` THEN 'unknown' ELSE a.status END,
 COALESCE((SELECT o.rating::text FROM teacher_learning.observation o WHERE o.application_id = a.id AND o.state = 'done'), ''), a.percent FROM `+from+` WHERE (s.id = $1 OR s.school_id = $1) AND t.merged_into IS NULL AND `+learnerstate.Of("registered")+` ORDER BY lower(t.name), k.name, a.id`, c.Args[0])
	if notReady(err) {
		return nil
	}
	if err != nil || len(list) == 0 {
		return err
	}
	r, err := open(c, c.Q, c.Person, c.Today())
	if err != nil {
		return err
	}
	// A teacher's name is for whoever may open their profile.
	named := in(r.region, list[0].Country) || in(r.home, list[0].Country) && slices.Contains(overCountry, r.role)
	if !named && slices.Contains(overSchools, r.role) && !c.Person.InActingAppointment {
		w := where{}
		w.and("%[1]s IN (s.id, s.school_id)", c.Args[0])
		w.and(answersFor, c.Person.UserID)
		if named, err = c.One(`SELECT true FROM school s WHERE `+w.sql(), w.args, new(bool)); err != nil {
			return err
		}
	}
	rows, teachers, done, seen, good := []*screensv1.PageRow{}, map[string]bool{}, map[string]bool{}, 0, 0
	for _, x := range list {
		teachers[x.Teacher] = true
		if x.State == "completed" {
			done[x.Teacher] = true
		}
		if x.Rating != "" {
			seen++
			if x.Rating >= "3" {
				good++
			}
		}
		if !named {
			continue
		}
		rating := regional.Cell(regional.None)
		if x.Rating != "" {
			rating = regional.Badge(Ratings.Label(x.Rating), ratingTones[x.Rating])
		}
		progress := regional.None
		if x.Percent != nil {
			progress = regional.Count(*x.Percent) + "%"
		}
		rows = append(rows, regional.RowOf(regional.Link(x.Name, Root+"/teachers/"+x.Teacher), regional.Cell(x.Course), regional.Cell(first(stateWords[x.State], statuses.Label(x.State))), regional.Cell(progress), rating))
	}
	page.Blocks = append(page.Blocks, regional.Strip("Teachers who learn online", regional.MetricOf("Teachers", regional.Count(len(teachers)), "", ""), regional.MetricOf("Completed a course", regional.Count(len(done)), "", ""), regional.MetricOf("Use it in class", regional.Of(good, seen), "Of the courses seen in class", "")))
	if named {
		page.Blocks = append(page.Blocks, regional.Paged("Online teachers and courses", "", cols("Teacher", "Course", "Learning", "#Progress", "Uses it in class"), rows, c.Query, "online_page"))
	}
	return nil
}

var stateWords = map[string]string{"completed": "Completed", "active": "Active", "inactive": "Inactive", "unknown": "No recent data"}
