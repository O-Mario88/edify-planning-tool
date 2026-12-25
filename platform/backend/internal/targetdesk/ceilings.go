package targetdesk

import (
	"net/url"
	"slices"
	"strconv"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/trainingsummary"
)

// Training ceilings (apps.planning.training_ceilings): a Programme Lead's for
// themselves and each officer they supervise, and the country's, which Admin
// and Impact Assessment set.

const (
	ceilingsGate = "/team-planning-oversight/"
	notYourTeam  = "A Programme Lead sets their own training ceiling and those of the officers they supervise."
	notYours     = "That ceiling is not yours or an officer’s you supervise, or it no longer exists."
	countryOnly  = "Admin and Impact Assessment set the Country Ceiling."
	noCountryRow = "That Country Ceiling no longer exists, or it is not yours to change."
	mostSchools  = 5000
	mostCountry  = 100000
)

func ceilingRoutes() []desk.Route {
	return []desk.Route{
		{Path: "/training-ceilings/set", Gate: ceilingsGate, Drawer: setDrawer, Save: setCeiling},
		{Path: "/training-ceilings/([^/]+)/(edit|remove)", Gate: ceilingsGate, Drawer: changeDrawer, Save: changeCeiling},
		{Path: "/training-ceilings/country/set", Gate: ceilingsGate, Drawer: countryDrawer, Save: setCountry},
		{Path: "/training-ceilings/country/([^/]+)/(edit|remove)", Gate: ceilingsGate, Drawer: changeCountryDrawer, Save: changeCountry},
	}
}

func summaryURL(fy string) string {
	return "/team-planning-oversight/?view=trainings&" + url.Values{"fy": {fy}}.Encode()
}

type person struct{ ID, User, Name string }

// team is ceiling_staff_options: the lead, then the officers they supervise.
func team(c *desk.Call) ([]person, error) {
	if !c.Is(lead) {
		return nil, nil
	}
	out, err := desk.Rows[person](c, `SELECT sp.id, COALESCE(sp.user_id, ''), COALESCE(u.name, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.id = $1`, c.Person.StaffProfileID)
	if err != nil {
		return nil, err
	}
	members, err := trainingsummary.TeamMembers(c, c.Q, c.Person.StaffProfileID, c.Now)
	for _, m := range members {
		out = append(out, person{m.StaffID, m.UserID, m.Name})
	}
	return out, err
}

func among(people []person, id string) *person {
	for i := range people {
		if people[i].ID == id {
			return &people[i]
		}
	}
	return nil
}

// trainings is training_options.
func trainings(c *desk.Call) (desk.Choices, error) {
	projects, err := trainingsummary.ProjectTrainings(c, c.Q)
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[struct{ ID, Name, Domain string }](c, `SELECT i.id, i.display_name, COALESCE((SELECT m.intervention FROM activity_intervention_mapping m
   WHERE m.catalogue_item_id = i.id AND m.active AND m.mapping_mode = 'fixed' AND COALESCE(m.intervention, '') <> ''
   ORDER BY m.is_primary DESC, m.priority, m.id LIMIT 1), '') FROM activity_catalogue_item i
 WHERE i.status = 'active' AND i.is_training_course AND (i.effective_from IS NULL OR i.effective_from <= $1) AND (i.effective_to IS NULL OR i.effective_to >= $1)
   AND i.id <> ALL($2) ORDER BY i.display_name, i.stable_code`, c.Today(), projects)
	out := make(desk.Choices, 0, len(rows))
	for _, r := range rows {
		if r.Domain != "" {
			r.Name += " · " + interventions.Label(r.Domain)
		}
		out = append(out, [2]string{r.ID, r.Name})
	}
	return out, err
}

// training is the active course a ceiling is set for, by name.
func training(c *desk.Call, id string) (string, error) {
	var name string
	ok, err := c.One(`SELECT display_name FROM activity_catalogue_item WHERE id = $1 AND status = 'active' AND is_training_course
   AND (effective_from IS NULL OR effective_from <= $2) AND (effective_to IS NULL OR effective_to >= $2)`, []any{id, c.Today()}, &name)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", desk.Refuse("Choose an active training from the Training Catalogue.")
	}
	project, err := trainingsummary.ProjectOf(c, c.Q, id)
	if err != nil {
		return "", err
	}
	if project != "" {
		return "", desk.Refuse("%s is delivered under the %s project. Its schools are the schools added to that project, against the "+
			"capacity its coordinator set, so it takes no training ceiling.", name, project)
	}
	return name, nil
}

func wholeSchools(raw string, most int, noun string) (int, error) {
	digits := raw != ""
	for _, r := range raw {
		digits = digits && r >= '0' && r <= '9'
	}
	if !digits {
		return 0, desk.Refuse("The %s is a whole number of schools.", noun)
	}
	n, err := strconv.Atoi(raw)
	switch {
	case err == nil && n < 1:
		return 0, desk.Refuse("The %s is at least 1 school.", noun)
	case err != nil || n > most:
		return 0, desk.Refuse("That %s is implausibly large.", noun)
	}
	return n, nil
}

func years(c *desk.Call) desk.Choices {
	out := desk.Choices{}
	for _, y := range schooldirectory.FYOptions(c.Now) {
		out = append(out, [2]string{y, "FY " + y})
	}
	return out
}

func aCeilingYear(c *desk.Call, fy string) error {
	if !slices.Contains(schooldirectory.FYOptions(c.Now), fy) {
		return desk.Refuse("Choose the fiscal year this ceiling applies to.")
	}
	return nil
}

// covered are the words of the schools a ceiling already holds.
func covered(h trainingsummary.Held) string {
	n := func(v int) string { return desk.Thousands(int64(v)) }
	s := n(h.Covered) + " (" + n(h.InSchool) + " staff planned, " + n(h.Partner) + " assigned to a partner"
	if h.Awaiting() > 0 {
		s += ", " + n(h.Awaiting()) + " of them awaiting the partner's date"
	}
	return s + ", " + n(h.Group) + " group scheduled)"
}

func ceilingField(label, value, help string) *desk.Item {
	it := desk.Input("number", "ceiling", label, value, true)
	least, step := 1.0, 1.0
	f := it.GetField()
	f.Min, f.Step, f.Help = &least, &step, help
	return it
}

const (
	staffHelp   = "The most schools this staff member may schedule for this training in the year, group and in-school training together."
	countryHelp = "The most schools the country plans for this training in the year, group and in-school training together."
)

func setDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	people, err := team(c)
	if err != nil {
		return nil, err
	}
	const title = "Set training capacity"
	if len(people) == 0 {
		return desk.Informs(title, "", desk.Note("A Programme Lead sets their own training ceiling and those of the officers they supervise. No staff record is linked to your account yet.", "warning")), nil
	}
	courses, err := trainings(c)
	if err != nil {
		return nil, err
	}
	who := desk.Choices{}
	for _, p := range people {
		name := p.Name
		if p.ID == c.Person.StaffProfileID {
			name += " (you)"
		}
		who = append(who, [2]string{p.ID, name})
	}
	staff, course, fy := asked(c, "staff_id", "staff"), asked(c, "training_id", "training"), asked(c, "fy", "fy")
	if fy == "" {
		fy = schooldirectory.OperationalFY(c.Now)
	}
	value, items := "", []*desk.Item{}
	if p := among(people, staff); p != nil && course != "" {
		held, err := trainingsummary.HeldByStaff(c, c.Q, p.ID, p.User, course, fy, c.Now)
		if err != nil {
			return nil, err
		}
		now := "None set"
		var n int
		if ok, err := c.One(`SELECT ceiling FROM training_ceiling WHERE staff_id = $1 AND training_id = $2 AND fy = $3`, []any{p.ID, course, fy}, &n); err != nil {
			return nil, err
		} else if ok {
			value = strconv.Itoa(n)
			now = value
		}
		items = append(items, desk.Facts("Schools covered", covered(held), "Ceiling now", now))
	}
	person := desk.Select("staff_id", "Staff member", staff, true, who.Options("Choose a staff member"))
	person.GetField().Help = "You, and the officers you supervise."
	what := desk.Select("training_id", "Training", course, true, courses.Options("Choose a training"))
	what.GetField().Help = "From the Training Catalogue, with the SSA intervention each is linked to."
	items = append(items, person, what, desk.Select("fy", "Fiscal year", fy, true, years(c).Options("")), ceilingField("Training ceiling", value, staffHelp))
	return desk.Form(title, "", "Save ceiling", items...), nil
}

// storeCeiling is set_ceiling.
func storeCeiling(c *desk.Call, staff, course, fy, raw string) (who, what string, n int, err error) {
	ok, err := c.One(`SELECT u.name FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1 OR sp.user_id = $1 LIMIT 1`, []any{staff}, &who)
	if err != nil {
		return
	}
	if !ok {
		err = desk.Refuse("That staff member was not found.")
		return
	}
	people, err := team(c)
	if err != nil {
		return
	}
	if among(people, staff) == nil {
		err = desk.Refuse(notYourTeam)
		return
	}
	if what, err = training(c, course); err != nil {
		return
	}
	if err = aCeilingYear(c, fy); err != nil {
		return
	}
	if n, err = wholeSchools(raw, mostSchools, "training ceiling"); err != nil {
		return
	}
	var id string
	var before int
	found, err := c.One(`SELECT id, ceiling FROM training_ceiling WHERE staff_id = $1 AND training_id = $2 AND fy = $3 FOR UPDATE`, []any{staff, course, fy}, &id, &before)
	if err != nil {
		return
	}
	var previous any
	if found {
		previous = before
		_, err = c.Exec(`UPDATE training_ceiling SET ceiling = $2, set_by = $3, set_by_role = $4, note = '', updated_at = $5 WHERE id = $1`,
			id, n, setter(c), c.Person.ActiveRole, c.Now)
	} else {
		id = cuid.New()
		_, err = c.Exec(`INSERT INTO training_ceiling (created_at, updated_at, id, staff_id, training_id, fy, ceiling, set_by, set_by_role, note)
 VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, '')`, c.Now, id, staff, course, fy, n, setter(c), c.Person.ActiveRole)
	}
	if err != nil {
		return
	}
	err = c.Audit("training_ceiling.set", "TrainingCeiling", id, map[string]any{"staffId": staff, "staffName": who, "trainingId": course,
		"training": what, "fy": fy, "from": previous, "to": n, "note": ""})
	return
}

// setter is _actor.
func setter(c *desk.Call) string {
	if c.Person.StaffProfileID != "" {
		return c.Person.StaffProfileID
	}
	return c.Person.UserID
}

func chosenYear(c *desk.Call) string {
	if fy := asked(c, "fy", "fy"); fy != "" {
		return fy
	}
	return schooldirectory.OperationalFY(c.Now)
}

func setCeiling(c *desk.Call) (desk.Answer, error) {
	fy := chosenYear(c)
	who, what, n, err := storeCeiling(c, asked(c, "staff_id", "staff"), asked(c, "training_id", "training"), fy, c.Values.Text("ceiling"))
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: who + " may schedule " + plural(int64(n), "school") + " for " + what + " in FY " + fy + ".", Redirect: summaryURL(fy)}, nil
}

type staffCeiling struct {
	ID, Staff, User, Name, Course, Training, FY string
	Schools                                     int
}

// ownCeiling is _ceiling_row.
func ownCeiling(c *desk.Call, lock string) (*staffCeiling, error) {
	rows, err := desk.Rows[staffCeiling](c, `SELECT t.id, t.staff_id, COALESCE(sp.user_id, ''), COALESCE(u.name, ''), t.training_id, i.display_name, t.fy, t.ceiling
 FROM training_ceiling t JOIN staff_profile sp ON sp.id = t.staff_id JOIN "user" u ON u.id = sp.user_id JOIN activity_catalogue_item i ON i.id = t.training_id
 WHERE t.id = $1`+lock, c.Args[0])
	if err != nil {
		return nil, err
	}
	people, err := team(c)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || among(people, rows[0].Staff) == nil {
		return nil, desk.Refuse(notYours)
	}
	return &rows[0], nil
}

// change is the edit drawer's choice between a new figure and none.
func change(value, label, help, remove, warning string) []*desk.Item {
	act := desk.Select("action", "What to do", "save", true, desk.Choices{{"save", "Change the ceiling"}, {"remove", remove}}.Options(""))
	n := ceilingField(label, value, help)
	n.GetField().Required = false
	n.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "action", Values: []string{"save"}}}
	return []*desk.Item{act, n, desk.Line(warning)}
}

func changeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	row, err := ownCeiling(c, "")
	if err != nil {
		return nil, err
	}
	held, err := trainingsummary.HeldByStaff(c, c.Q, row.Staff, row.User, row.Course, row.FY, c.Now)
	if err != nil {
		return nil, err
	}
	facts := desk.Facts("Staff", row.Name, "Training", row.Training, "Fiscal year", "FY "+row.FY, "Ceiling", strconv.Itoa(row.Schools), "Schools covered", covered(held))
	without := "With no ceiling, " + row.Name + " schedules " + row.Training + " without a limit, as before one was set. The schools already covered stay as they are."
	if c.Args[1] == "remove" {
		return desk.Form("Remove training ceiling", "", "Remove ceiling", facts, desk.Note(without, "warning")), nil
	}
	return desk.Form("Edit training ceiling", "", "Save ceiling", append([]*desk.Item{facts},
		change(strconv.Itoa(row.Schools), "Training ceiling", staffHelp, "Remove the ceiling", without)...)...), nil
}

func changeCeiling(c *desk.Call) (desk.Answer, error) {
	row, err := ownCeiling(c, " FOR UPDATE OF t")
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Args[1] == "remove" || c.Values.Text("action") == "remove" {
		if _, err := c.Exec(`DELETE FROM training_ceiling WHERE id = $1`, row.ID); err != nil {
			return desk.Answer{}, err
		}
		if err := c.Audit("training_ceiling.removed", "TrainingCeiling", row.ID, map[string]any{"staffId": row.Staff, "staffName": row.Name,
			"trainingId": row.Course, "training": row.Training, "fy": row.FY, "from": row.Schools, "to": nil}); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: row.Name + " has no ceiling for " + row.Training + " in FY " + row.FY + ".", Redirect: summaryURL(row.FY)}, nil
	}
	raw := c.Values.Text("ceiling")
	if raw == "" {
		raw = strconv.Itoa(row.Schools)
	}
	_, _, n, err := storeCeiling(c, row.Staff, row.Course, row.FY, raw)
	if err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: row.Name + "'s ceiling for " + row.Training + " is " + plural(int64(n), "school") + ".", Redirect: summaryURL(row.FY)}, nil
}

// ── The country's ──

func mayCountry(c *desk.Call) error {
	if !c.Is(admin, ia) {
		return desk.Refuse(countryOnly)
	}
	return nil
}

func countryDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	const title = "Set Country Ceiling"
	if mayCountry(c) != nil {
		return desk.Informs(title, "", desk.Note("Admin and Impact Assessment set the Country Ceiling. A Programme Lead sets the ceiling of each officer they supervise.", "warning")), nil
	}
	country, err := trainingsummary.CountryOf(c, c.Q, c.Person.UserID)
	if err != nil {
		return nil, err
	}
	courses, err := trainings(c)
	if err != nil {
		return nil, err
	}
	course, fy, value := asked(c, "training_id", "training"), chosenYear(c), ""
	facts := []string{"Country", country}
	if course != "" {
		held, err := trainingsummary.HeldInCountry(c, c.Q, country, course, fy, c.Now)
		if err != nil {
			return nil, err
		}
		now := "Not set"
		var n int
		if ok, err := c.One(`SELECT ceiling FROM training_country_ceiling WHERE training_id = $1 AND fy = $2 AND country = $3`, []any{course, fy, country}, &n); err != nil {
			return nil, err
		} else if ok {
			value, now = strconv.Itoa(n), desk.Thousands(int64(n))
		}
		facts = append(facts, "Total covered", covered(held), "Country Ceiling now", now)
	}
	what := desk.Select("training_id", "Training", course, true, courses.Options("Choose a training"))
	what.GetField().Help = "From the Training Catalogue. The training joins the summary once a school is planned for it."
	return desk.Form(title, "", "Save Country Ceiling", desk.Facts(facts...), what, desk.Select("fy", "Fiscal year", fy, true, years(c).Options("")),
		ceilingField("Country Ceiling", value, countryHelp)), nil
}

// storeCountry is set_country_ceiling.
func storeCountry(c *desk.Call, course, fy, raw, country string) (string, int, error) {
	if err := mayCountry(c); err != nil {
		return "", 0, err
	}
	what, err := training(c, course)
	if err != nil {
		return "", 0, err
	}
	if err := aCeilingYear(c, fy); err != nil {
		return "", 0, err
	}
	n, err := wholeSchools(raw, mostCountry, "Country Ceiling")
	if err != nil {
		return "", 0, err
	}
	var id string
	var before int
	found, err := c.One(`SELECT id, ceiling FROM training_country_ceiling WHERE training_id = $1 AND fy = $2 AND country = $3 FOR UPDATE`, []any{course, fy, country}, &id, &before)
	if err != nil {
		return "", 0, err
	}
	var previous any
	if found {
		previous = before
		_, err = c.Exec(`UPDATE training_country_ceiling SET ceiling = $2, set_by = $3, set_by_role = $4, note = '', updated_at = $5 WHERE id = $1`,
			id, n, setter(c), c.Person.ActiveRole, c.Now)
	} else {
		id = cuid.New()
		_, err = c.Exec(`INSERT INTO training_country_ceiling (created_at, updated_at, id, training_id, fy, country, ceiling, set_by, set_by_role, note)
 VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, '')`, c.Now, id, course, fy, country, n, setter(c), c.Person.ActiveRole)
	}
	if err != nil {
		return "", 0, err
	}
	return what, n, c.Audit("training_country_ceiling.set", "TrainingCountryCeiling", id, map[string]any{"trainingId": course, "training": what,
		"country": country, "fy": fy, "from": previous, "to": n, "note": ""})
}

func countryAnswer(what, fy string, n int) desk.Answer {
	return desk.Answer{Message: "The Country Ceiling for " + what + " in FY " + fy + " is " + plural(int64(n), "school") + ".", Redirect: summaryURL(fy)}
}

func setCountry(c *desk.Call) (desk.Answer, error) {
	country, err := trainingsummary.CountryOf(c, c.Q, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	fy := chosenYear(c)
	what, n, err := storeCountry(c, asked(c, "training_id", "training"), fy, c.Values.Text("ceiling"), country)
	if err != nil {
		return desk.Answer{}, err
	}
	return countryAnswer(what, fy, n), nil
}

type countryCeiling struct {
	ID, Course, Training, FY, Country string
	Schools                           int
}

func countryRow(c *desk.Call, lock string) (*countryCeiling, error) {
	if !c.Is(admin, ia) {
		return nil, desk.Refuse(noCountryRow)
	}
	country, err := trainingsummary.CountryOf(c, c.Q, c.Person.UserID)
	if err != nil {
		return nil, err
	}
	rows, err := desk.Rows[countryCeiling](c, `SELECT t.id, t.training_id, i.display_name, t.fy, t.country, t.ceiling FROM training_country_ceiling t
 JOIN activity_catalogue_item i ON i.id = t.training_id WHERE t.id = $1 AND t.country = $2`+lock, c.Args[0], country)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse(noCountryRow)
	}
	return &rows[0], nil
}

func changeCountryDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	row, err := countryRow(c, "")
	if err != nil {
		return nil, err
	}
	held, err := trainingsummary.HeldInCountry(c, c.Q, row.Country, row.Course, row.FY, c.Now)
	if err != nil {
		return nil, err
	}
	left := desk.Thousands(int64(max(row.Schools-held.Covered, 0)))
	if over := held.Covered - row.Schools; over > 0 {
		left += " · " + desk.Thousands(int64(over)) + " above the ceiling"
	}
	facts := desk.Facts("Training", row.Training, "Country", row.Country, "Fiscal year", "FY "+row.FY, "Country Ceiling", desk.Thousands(int64(row.Schools)),
		"Total covered", covered(held), "Remaining", left)
	without := "With no Country Ceiling, " + row.Training + " reads “Not set” on the summary and has no Remaining. The schools already planned stay as they are, and each officer’s own ceiling is unchanged."
	if c.Args[1] == "remove" {
		return desk.Form("Remove Country Ceiling", "", "Remove Country Ceiling", facts, desk.Note(without, "warning")), nil
	}
	return desk.Form("Edit Country Ceiling", "", "Save Country Ceiling", append([]*desk.Item{facts},
		change(strconv.Itoa(row.Schools), "Country Ceiling", countryHelp, "Remove the Country Ceiling", without)...)...), nil
}

func changeCountry(c *desk.Call) (desk.Answer, error) {
	row, err := countryRow(c, " FOR UPDATE OF t")
	if err != nil {
		return desk.Answer{}, err
	}
	if c.Args[1] == "remove" || c.Values.Text("action") == "remove" {
		if _, err := c.Exec(`DELETE FROM training_country_ceiling WHERE id = $1`, row.ID); err != nil {
			return desk.Answer{}, err
		}
		if err := c.Audit("training_country_ceiling.removed", "TrainingCountryCeiling", row.ID, map[string]any{"trainingId": row.Course,
			"training": row.Training, "country": row.Country, "fy": row.FY, "from": row.Schools, "to": nil}); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{Message: row.Training + " has no Country Ceiling in FY " + row.FY + ".", Redirect: summaryURL(row.FY)}, nil
	}
	raw := c.Values.Text("ceiling")
	if raw == "" {
		raw = strconv.Itoa(row.Schools)
	}
	what, n, err := storeCountry(c, row.Course, row.FY, raw, row.Country)
	if err != nil {
		return desk.Answer{}, err
	}
	return countryAnswer(what, row.FY, n), nil
}
