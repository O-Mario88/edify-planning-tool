package schooldesk

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

const (
	firstCohortYear, mostCohort = 2000, 99
	similarEnough               = 0.62

	notYours = "You can only edit a school in your own portfolio. This one belongs to another staff member — ask its owner, or a country role, to act."
	adding   = "You do not have permission to add a school."
)

var typeChangers = []string{"Admin", "CountryDirector", "ImpactAssessment"}

const noTypeChange = "You do not have permission to change school type."

func (s *Service) changeType(c *desk.Call) (desk.Answer, error) {
	if !c.Is(typeChangers...) {
		return desk.Answer{}, desk.Refuse(noTypeChange)
	}
	sc, _, err := open(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	kind := c.Values.Text("school_type")
	if !types.Has(kind) {
		return desk.Answer{}, desk.Refuse("Error: Invalid school type '%s'.", kind)
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, false, $3)`, sc.ID, map[string]any{"school_type": kind}, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if kind == "core" {
		healCore(c)
	}
	return desk.Answer{Message: say("Current partner type changed to %s successfully.", types.Label(kind))}, nil
}

// healCore gives a Core school its year's package once the save is done, as
// the Core Schools page does when it opens.
func healCore(c *desk.Call) {
	by, name, day := c.Person.UserID, c.Person.Name, c.Now
	c.AfterCommit(func(ctx context.Context) {
		if err := desk.Write(ctx, c.Pool, HealCore, schooldirectory.OperationalFY(day), by, name, day); err != nil {
			c.Logger().WarnContext(ctx, "the Core schools' packages were not made", "error", err.Error())
		}
	})
}

// HealCore makes the year's missing Core packages: the year, who opened the
// page or saved, their name, and now.
const HealCore = `SELECT gateway_desk.heal_core_packages($1, $2, $3, $4)`

func cohortLabel(sc *school) string {
	if sc.CohortYear == nil || sc.CohortNumber == nil {
		return ""
	}
	return say("Cohort %d · %d", *sc.CohortNumber, *sc.CohortYear)
}

func (s *Service) editDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	sc, _, err := open(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	places, err := districts(c)
	if err != nil {
		return nil, err
	}
	list, err := owners(c)
	if err != nil {
		return nil, err
	}
	subs, err := c.Pairs(`SELECT id, name FROM sub_county WHERE district_id = $1 ORDER BY name`, sc.District)
	if err != nil {
		return nil, err
	}
	type parish struct{ ID, Name, Sub string }
	under, err := desk.Rows[parish](c, `SELECT p.id, p.name || ' — ' || s.name, s.id FROM parish p JOIN sub_county s ON s.id = p.sub_county_id WHERE s.district_id = $1 ORDER BY s.name, p.name`, sc.District)
	if err != nil {
		return nil, err
	}
	parishes := []*screensv1.DrawerOption{{Label: "Not specified"}}
	for _, p := range under {
		parishes = append(parishes, &screensv1.DrawerOption{Value: p.ID, Label: p.Name, Group: p.Sub})
	}
	helped := func(i *desk.Item, help string) *desk.Item { i.GetField().Help = help; return i }
	figure := func(v *int64) string {
		if v == nil {
			return ""
		}
		return strconv.FormatInt(*v, 10)
	}
	number := func(name, label, value string, low, high float64) *desk.Item {
		i := desk.Input("number", name, label, value, false)
		i.GetField().Min, i.GetField().Max = &low, &high
		return i
	}
	most := int32(64)
	code := helped(desk.Input("text", "school_id", "School ID", sc.Code, true), "The official ID used for uploads and SSA matching.")
	code.GetField().MaxLength = &most
	items := []*desk.Item{code, desk.Input("text", "name", "School name", sc.Name, true),
		helped(desk.Select("school_type", "Current partner type", sc.Type, false, types.Options("")),
			"Changing this moves the school to that partner category across the app.")}
	held := cohortLabel(sc)
	if held != "" && !c.Is("Admin", "ImpactAssessment") {
		items = append(items, desk.Facts("Core cohort", held), desk.Line("Set once and locked. Ask an Admin to correct it."))
	} else {
		n := number("core_cohort_number", "Cohort number", figure(sc.CohortNumber), 1, mostCohort)
		y := number("core_cohort_year", "Cohort year", figure(sc.CohortYear), firstCohortYear, float64(c.Today().Year()+1))
		y.GetField().Help = "Set once: after saving, only an Admin can change it."
		if held != "" {
			y.GetField().Help = "Locked as " + held + ". As Admin you can correct it; the change is logged."
		} else {
			when := []*screensv1.DrawerCondition{{Field: "school_type", Values: []string{"core"}}}
			n.GetField().ShowWhen, y.GetField().ShowWhen = when, when
		}
		items = append(items, n, y)
	}
	on := ""
	if sc.EnrolledOn != nil {
		on = sc.EnrolledOn.Format(time.DateOnly)
	}
	point := func(v *float64) string {
		if v == nil {
			return ""
		}
		return strconv.FormatFloat(*v, 'f', -1, 64)
	}
	district := desk.Select("district_id", "District", sc.District, true, places.Options("Select a district"))
	district.GetField().ReloadsPath, district.GetField().ReloadsTarget = "/schools/sub-counties", "sub_county_id"
	sub := helped(desk.Select("sub_county_id", "Sub-county", sc.SubCounty, false, subs.Options("Not specified")),
		"The school's active cluster is resolved automatically from this sub-county. If none covers it, use Add to Cluster after saving.")
	sub.GetField().ReloadsPath, sub.GetField().ReloadsTarget = "/schools/parishes", "parish_id"
	par := helped(desk.Select("parish_id", "Parish", sc.Parish, false, parishes), "Filtered by the selected sub-county.")
	par.GetField().GroupBy = "sub_county_id"
	lat, long := number("latitude", "Latitude", point(sc.Latitude), -90, 90), number("longitude", "Longitude", point(sc.Longitude), -180, 180)
	lat.GetField().Placeholder, long.GetField().Placeholder = "e.g. 0.347596", "e.g. 32.582520"
	items = append(items, desk.Input("tel", "school_phone", "School phone", sc.Phone, false),
		desk.Input("text", "primary_contact_name", "Primary contact", sc.Contact, false),
		desk.Input("tel", "primary_contact_phone", "Primary contact phone", sc.ContactPhone, false),
		desk.Input("text", "director_name", "Director name", sc.Director, false),
		desk.Input("text", "headteacher_name", "Headteacher name", sc.Head, false),
		helped(number("enrollment", "Pupil enrolment", figure(sc.Enrollment), 1, math.MaxInt32), "Current pupil count. Leave blank only when it is not yet known."),
		desk.Day("last_enrollment_date", "Enrolment recorded on", on, false, ""), district, sub, par, lat,
		helped(long, "Decimal degrees. Enter both coordinates or leave both blank."),
		desk.Area("shipping_address", "Physical address", sc.Address, false, 0, ""),
		helped(desk.Select("account_owner_id", "Staff name", sc.Owner, true, append([]*screensv1.DrawerOption{{Label: "Select a CCEO or Program Lead"}}, options(list, " (")...)),
			"Owns the school portfolio and its assigned priorities."))
	return desk.Form("Edit "+sc.Name, "", "Save school", items...), nil
}

// cohort is apps.schools.cohort.read: what this edit leaves, nil for none.
func cohort(c *desk.Call, sc *school, kind string) ([]int64, error) {
	year, number := c.Values.Text("core_cohort_year"), c.Values.Text("core_cohort_number")
	held, asked := cohortLabel(sc), year != "" || number != ""
	if held != "" && !(asked && c.Is("Admin", "ImpactAssessment")) {
		if asked && (year != strconv.FormatInt(*sc.CohortYear, 10) || number != strconv.FormatInt(*sc.CohortNumber, 10)) {
			return nil, desk.Refuse("This school's cohort is set (%s) and locked. Ask an Admin to correct it.", held)
		}
		return []int64{*sc.CohortYear, *sc.CohortNumber}, nil
	}
	if kind != "core" && held == "" {
		return nil, nil
	}
	if year == "" || number == "" {
		return nil, desk.Refuse("A Core school needs its cohort: enter the cohort year and the cohort number.")
	}
	out := []int64{}
	for _, x := range []struct {
		raw, what string
		low, high int64
	}{{year, "Cohort year", firstCohortYear, int64(c.Today().Year() + 1)}, {number, "Cohort number", 1, mostCohort}} {
		v, err := strconv.ParseInt(x.raw, 10, 64)
		if err != nil {
			return nil, desk.Refuse("%s must be a whole number.", x.what)
		}
		if v < x.low || v > x.high {
			return nil, desk.Refuse("%s must be between %d and %d.", x.what, x.low, x.high)
		}
		out = append(out, v)
	}
	return out, nil
}

// edits is the edit form once it has been judged.
type edits struct {
	region, district, sub, parish string
	enrolled                      *int64
	on                            *time.Time
	latitude, longitude           *float64
	owner                         *member
	cohort                        []int64
}

func coordinate(raw, label string, low, high float64) (*float64, error) {
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, desk.Refuse("%s must be a valid number.", label)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < low || v > high {
		return nil, desk.Refuse("%s must be between %.0f and %.0f.", label, low, high)
	}
	return &v, nil
}

func (s *Service) judge(c *desk.Call, sc *school) (e edits, err error) {
	v := c.Values
	code := v.Text("school_id")
	switch {
	case code == "":
		return e, desk.Refuse("School ID is required.")
	case utf8.RuneCountInString(code) > 64:
		return e, desk.Refuse("School ID must be 64 characters or fewer.")
	}
	var used bool
	if _, err = c.One(`SELECT EXISTS (SELECT 1 FROM school WHERE school_id = $1 AND id <> $2)`, []any{code, sc.ID}, &used); err != nil {
		return e, err
	}
	switch {
	case used:
		return e, desk.Refuse("That School ID is already in use. Enter a unique School ID.")
	case v.Text("name") == "":
		return e, desk.Refuse("School name is required.")
	case !types.Has(v.Text("school_type")):
		return e, desk.Refuse("Select a valid current partner type.")
	}
	if e.cohort, err = cohort(c, sc, v.Text("school_type")); err != nil {
		return e, err
	}
	if found, err := c.One(`SELECT id, COALESCE(region_id, '') FROM district WHERE id = $1`, []any{v.Text("district_id")}, &e.district, &e.region); err != nil {
		return e, err
	} else if !found {
		return e, desk.Refuse("District is required. Select a valid district.")
	}
	if raw := v.Text("enrollment"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		switch {
		case errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(raw, "-"), err == nil && n > math.MaxInt32:
			return e, desk.Refuse("Enrolment is too large.")
		case err != nil:
			return e, desk.Refuse("Enrolment must be a whole number.")
		case n <= 0:
			return e, desk.Refuse("Enrolment must be greater than zero.")
		}
		e.enrolled = &n
	}
	if raw := v.Text("last_enrollment_date"); raw != "" {
		day, ok := desk.ISODay(raw)
		if !ok {
			return e, desk.Refuse("Last enrolment date must use the YYYY-MM-DD format.")
		}
		e.on = &day
	}
	if e.latitude, err = coordinate(v.Text("latitude"), "Latitude", -90, 90); err != nil {
		return e, err
	}
	if e.longitude, err = coordinate(v.Text("longitude"), "Longitude", -180, 180); err != nil {
		return e, err
	}
	if (e.latitude == nil) != (e.longitude == nil) {
		return e, desk.Refuse("Enter both latitude and longitude, or leave both blank.")
	}
	if raw := v.Text("sub_county_id"); raw != "" {
		if found, err := c.One(`SELECT id FROM sub_county WHERE id = $1 AND district_id = $2`, []any{raw, e.district}, &e.sub); err != nil {
			return e, err
		} else if !found {
			return e, desk.Refuse("Select a sub-county within the district.")
		}
	}
	if raw := v.Text("parish_id"); raw != "" {
		if e.sub == "" {
			return e, desk.Refuse("Select a sub-county before selecting a parish.")
		}
		if found, err := c.One(`SELECT id FROM parish WHERE id = $1 AND sub_county_id = $2`, []any{raw, e.sub}, &e.parish); err != nil {
			return e, err
		} else if !found {
			return e, desk.Refuse("Select a parish within the selected sub-county.")
		}
	}
	list, err := owners(c)
	if err != nil {
		return e, err
	}
	if e.owner = find(list, v.Text("account_owner_id")); e.owner == nil {
		return e, desk.Refuse("Staff Name is required. Select an active CCEO or Program Lead.")
	}
	return e, nil
}

func (s *Service) edit(c *desk.Call) (desk.Answer, error) {
	sc, scope, err := open(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	if !c.Is("Admin", "CountryDirector") && !slices.Contains(scope.OwnSchoolIDs, sc.ID) {
		// A school nobody holds has no owner to ask (data_gaps.open_to).
		held := scope
		held.CountryScope, held.SchoolIDs = false, nil
		free, err := schooldirectory.RecordVisible(c, c.Pool, c.Person, held, sc.ID, schoolprofile.MayTakeSchools(c.Person.ActiveRole))
		if err != nil {
			return desk.Answer{}, err
		}
		if !free {
			return desk.Answer{}, desk.Refuse(notYours)
		}
	}
	e, err := s.judge(c, sc)
	if err != nil {
		return desk.Answer{}, err
	}
	cluster, err := covering(c, e.district, e.sub)
	if err != nil {
		return desk.Answer{}, err
	}
	variants := []string{e.owner.ID, e.owner.User}
	applies := cluster == nil || cluster.Owner == "" || slices.Contains(variants, cluster.Owner)

	v := c.Values
	enrolledOn := sc.EnrolledOn
	switch {
	case e.on != nil:
		enrolledOn = e.on
	case e.enrolled == nil:
		enrolledOn = nil
	case sc.Enrollment == nil || *sc.Enrollment != *e.enrolled:
		today := c.Today()
		enrolledOn = &today
	}
	day := func(t *time.Time) any {
		if t == nil {
			return nil
		}
		return t.Format(time.DateOnly)
	}
	fields := []struct {
		name        string
		before, now any
	}{{"school_id", sc.Code, v.Text("school_id")}, {"name", sc.Name, v.Text("name")}, {"school_type", sc.Type, v.Text("school_type")},
		{"enrollment", number(sc.Enrollment), number(e.enrolled)}, {"last_enrollment_date", day(sc.EnrolledOn), day(enrolledOn)},
		{"school_phone", orNull(sc.Phone), orNull(v.Text("school_phone"))},
		{"primary_contact_name", orNull(sc.Contact), orNull(v.Text("primary_contact_name"))},
		{"primary_contact_phone", orNull(sc.ContactPhone), orNull(v.Text("primary_contact_phone"))},
		{"director_name", orNull(sc.Director), orNull(v.Text("director_name"))}, {"headteacher_name", orNull(sc.Head), orNull(v.Text("headteacher_name"))},
		{"shipping_address", orNull(sc.Address), orNull(v.Text("shipping_address"))}, {"district_id", orNull(sc.District), e.district},
		{"region_id", orNull(sc.Region), orNull(e.region)}, {"sub_county_id", orNull(sc.SubCounty), orNull(e.sub)}, {"parish_id", orNull(sc.Parish), orNull(e.parish)},
		{"latitude", point(sc.Latitude), point(e.latitude)}, {"longitude", point(sc.Longitude), point(e.longitude)},
		{"account_owner_id", orNull(sc.Owner), e.owner.ID}}
	changes, changed := map[string]any{"account_owner_name_raw": e.owner.Name, "account_owner_status": "matched"}, []string{}
	for _, f := range fields {
		changes[f.name] = f.now
		if f.before != f.now {
			changed = append(changed, f.name)
		}
	}
	var before any
	if held := cohortLabel(sc); held != "" {
		before = map[string]any{"year": *sc.CohortYear, "number": *sc.CohortNumber}
	}
	newCohort := e.cohort != nil && (before == nil || *sc.CohortYear != e.cohort[0] || *sc.CohortNumber != e.cohort[1])
	if newCohort {
		changes["core_cohort_year"], changes["core_cohort_number"] = e.cohort[0], e.cohort[1]
		changes["core_cohort_set_at"], changes["core_cohort_set_by_id"] = c.Now, c.Person.UserID
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, true, $3)`, sc.ID, changes, c.Now); err != nil {
		return desk.Answer{}, err
	}
	derived := sc.Cluster
	if sc.District != e.district || sc.SubCounty != e.sub {
		if derived, err = s.ground(c, sc, e.district, e.sub, cluster); err != nil {
			return desk.Answer{}, err
		}
	}
	if newCohort {
		action := "school.cohort_set"
		if before != nil {
			action = "school.cohort_corrected"
		}
		if err := c.Audit(action, "school", sc.ID, map[string]any{"school_id": v.Text("school_id"), "previous": before,
			"cohort": map[string]any{"year": e.cohort[0], "number": e.cohort[1]}}); err != nil {
			return desk.Answer{}, err
		}
	}
	if err := hold(c, e.owner.ID, sc.ID); err != nil {
		return desk.Answer{}, err
	}
	renamed := member{ID: sc.ID, Name: v.Text("name")}
	switch {
	case applies:
		err = s.setCluster(c, renamed, e.owner, e.district, derived, cluster, "", "")
	case derived != sc.Cluster:
		var kept *place
		if kept, err = mayKeep(c, sc.Cluster, variants); err != nil {
			break
		}
		err = s.setCluster(c, renamed, e.owner, e.district, derived, kept, "",
			"The sub-county's cluster belongs to another staff member, so the school did not join it.")
	}
	if err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("school.profile_updated", "school", sc.ID, map[string]any{"changed_fields": changed}); err != nil {
		return desk.Answer{}, err
	}
	if v.Text("school_type") == "core" {
		healCore(c)
	}
	said := desk.Answer{Message: say("School '%s' updated. Data quality was recalculated.", v.Text("name"))}
	if !applies {
		said.Message += say(" It was not added to %s: that cluster belongs to another staff member.", cluster.Name)
	}
	if sc.Code != v.Text("school_id") {
		said.Redirect = "/schools/" + v.Text("school_id")
	}
	if sc.Owner != e.owner.ID {
		// The holder may have given away a school that was theirs to open.
		after, err := schooldirectory.ResolveScope(c, c.Q, c.Person, c.Now)
		if err != nil {
			return desk.Answer{}, err
		}
		still, err := schooldirectory.RecordVisible(c, c.Q, c.Person, after, sc.ID, schoolprofile.MayTakeSchools(c.Person.ActiveRole))
		if err != nil {
			return desk.Answer{}, err
		}
		if !still {
			said = desk.Answer{Message: say("%s now belongs to %s and has left your School Directory.", v.Text("name"), e.owner.Name), Redirect: "/schools"}
		}
	}
	return said, nil
}

func number(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func point(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// place is a cluster a school may be put in.
type place struct{ ID, Name, Owner, District, SubCounty string }

const placeSQL = `SELECT c.id, c.name, TRIM(COALESCE(c.responsible_staff_id, '')), COALESCE(c.district_id, ''), COALESCE(c.sub_county_id, '')
 FROM cluster c WHERE c.deleted_at IS NULL AND c.status = 'active' AND `

func onePlace(c *desk.Call, where string, args ...any) (*place, error) {
	rows, err := desk.Rows[place](c, placeSQL+where+` ORDER BY c.name, c.id LIMIT 1`, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// covering is active_cluster_for_geography.
func covering(c *desk.Call, district, sub string) (*place, error) {
	if district == "" || sub == "" {
		return nil, nil
	}
	return onePlace(c, `c.district_id = $1 AND (c.sub_county_id = $2 OR EXISTS (SELECT 1 FROM cluster_sub_county x WHERE x.cluster_id = c.id AND x.sub_county_id = $2))`, district, sub)
}

// mayKeep is _cluster_the_holder_may_keep.
func mayKeep(c *desk.Call, id string, variants []string) (*place, error) {
	if id == "" {
		return nil, nil
	}
	return onePlace(c, `c.id = $1 AND (TRIM(COALESCE(c.responsible_staff_id, '')) = '' OR TRIM(c.responsible_staff_id) = ANY ($2))`, id, variants)
}

func threeIDs() []string { return []string{cuid.New(), cuid.New(), cuid.New()} }

// ground is School.save's own answer when a school's place changed: the
// cluster its new sub-county brings, else the one a person put it in.
func (s *Service) ground(c *desk.Call, sc *school, district, sub string, brings *place) (string, error) {
	covers := `(c.sub_county_id = $2 OR EXISTS (SELECT 1 FROM cluster_sub_county x WHERE x.cluster_id = c.id AND x.sub_county_id = $2))`
	var now, still, derived *place
	var err error
	if sc.Cluster != "" {
		if now, err = onePlace(c, `c.id = $1`, sc.Cluster); err != nil {
			return "", err
		}
	}
	if now != nil && sub != "" {
		if still, err = onePlace(c, `c.id = $1 AND `+covers, sc.Cluster, sub); err != nil {
			return "", err
		}
	}
	if now != nil && sc.SubCounty != "" {
		if derived, err = onePlace(c, `c.id = $1 AND `+covers, sc.Cluster, sc.SubCounty); err != nil {
			return "", err
		}
	}
	into, adopt := sc.Cluster, false
	switch {
	case still != nil:
	case brings != nil:
		into = brings.ID
	case now != nil && derived == nil:
		adopt = true
	case sub != "":
		into = ""
	}
	_, err = c.Exec(`SELECT gateway_desk.place_school($1, $2, $3, 'system_reassign', '', 'Cluster derived from the school''s district and sub-county.', $4, $5, $6, $7)`,
		sc.ID, into, adopt, threeIDs(), c.Origin.CorrelationID, c.Today(), c.Now)
	return into, err
}

// setCluster is set_school_cluster_membership in this save's transaction:
// the school into a cluster, or out of any. Was is where it stands now.
func (s *Service) setCluster(c *desk.Call, sc member, owner *member, district, was string, into *place, role, reason string) error {
	if into == nil {
		why := reason
		if why == "" {
			why = "Cluster membership removed."
		}
		if _, err := c.Exec(`SELECT gateway_desk.place_school($1, '', false, $2, $3, $4, $5, $6, $7, $8)`, sc.ID, c.Person.UserID, role, why, threeIDs(),
			c.Origin.CorrelationID, c.Today(), c.Now); err != nil {
			return err
		}
		if was == "" {
			return nil
		}
		return s.memberChanged(c, sc, owner, district, was, nil, nil, role, reason)
	}
	var answer string
	var old, rel, schoolDistrict, clusterDistrict *string
	ids := threeIDs()
	_, err := c.One(`SELECT answer, old_cluster, relationship, school_district, cluster_district
 FROM gateway_cluster_membership.join($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, []any{sc.ID, into.ID, c.Person.UserID, role, reason, c.Now,
		c.Today().Format(time.DateOnly), ids[0], ids[2], ids[1], c.Origin.CorrelationID}, &answer, &old, &rel, &schoolDistrict, &clusterDistrict)
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && strings.HasSuffix(pg.Message, "clustermembership: other_owner"):
		return desk.Refuse("That cluster belongs to another staff member. A school joins a cluster owned by the person responsible for the school; moving it across portfolios needs a transfer.")
	case err != nil:
		return err
	case answer == "inactive":
		return desk.Refuse("A school can only be assigned to an active cluster.")
	case answer == "country":
		return desk.Refuse("A school can only join a cluster in its own country.")
	case answer != "joined":
		return nil
	}
	return s.memberChanged(c, sc, owner, district, was, into, rel, role, reason)
}

// memberChanged is the audit row and the word to whoever holds the school.
func (s *Service) memberChanged(c *desk.Call, sc member, owner *member, district, was string, into *place, rel *string, role, reason string) error {
	var newID, clusterDistrict, relationship any
	name := "no cluster"
	if into != nil {
		newID, clusterDistrict, name = into.ID, orNull(into.District), into.Name
	}
	crosses := rel != nil && *rel == "neighbouring"
	if rel != nil {
		relationship = *rel
	}
	if err := c.AuditRow(desk.Row{Action: "cluster.membership_changed", Kind: "school", ID: sc.ID, Role: role, NoRole: role == "", Reason: reason, Payload: map[string]any{
		"oldClusterId": orNull(was), "newClusterId": newID, "previous": map[string]any{"clusterId": orNull(was)},
		"new": map[string]any{"clusterId": newID, "relationship": relationship, "crossDistrict": crosses, "schoolDistrictId": orNull(district),
			"clusterDistrictId": clusterDistrict}}}); err != nil {
		return err
	}
	if owner == nil {
		return nil
	}
	if owner.User != "" && owner.User != c.Person.UserID {
		c.Tells(desk.Notice{Event: "school_cluster_membership_changed", Category: "cluster", Priority: "normal", Title: "School cluster changed",
			Body: say("%s is now in %s.", sc.Name, name), Kind: "School", ID: sc.ID}, owner.User)
	}
	if crosses {
		leads, err := desk.Column[string](c, `SELECT sp.user_id FROM staff_supervisor_assignment a JOIN staff_profile sp ON sp.id = a.supervisor_id
 WHERE a.supervisee_id = $1 AND COALESCE(sp.user_id, '') NOT IN ('', $2)`, owner.ID, c.Person.UserID)
		if err != nil {
			return err
		}
		c.Tells(desk.Notice{Event: "school_cross_district_cluster", Category: "cluster", Priority: "normal", Title: "Cross-district cluster membership",
			Body: say("%s joined %s, which serves its district under an approved neighbouring-district catchment.", sc.Name, name), Kind: "School", ID: sc.ID}, leads...)
	}
	return nil
}

func mayAdd(c *desk.Call) bool { return c.May("school.createSingle") || c.May("school.upload") }

func (s *Service) addDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if !mayAdd(c) {
		return nil, desk.Refuse(adding)
	}
	places, err := districts(c)
	if err != nil {
		return nil, err
	}
	list, err := owners(c)
	if err != nil {
		return nil, err
	}
	own := ""
	for _, m := range list {
		if m.User == c.Person.UserID {
			own = m.ID
		}
	}
	clusters, err := s.clustersFor(c, own)
	if err != nil {
		return nil, err
	}
	field := func(kind, name, label string, required bool, most int32, placeholder, help string) *desk.Item {
		i := desk.Input(kind, name, label, "", required)
		f := i.GetField()
		f.Placeholder, f.Help = placeholder, help
		if most > 0 {
			f.MaxLength = &most
		}
		return i
	}
	district := desk.Select("district_id", "District", "", true, places.Options("Select a district"))
	district.GetField().ReloadsPath, district.GetField().ReloadsTarget = "/schools/sub-counties", "sub_county_id"
	owner := desk.Select("account_owner_id", "Staff name", own, true, append([]*screensv1.DrawerOption{{Label: "Select a CCEO or Program Lead"}}, options(list, " (")...))
	owner.GetField().Help = "Becomes the school’s account owner."
	owner.GetField().ReloadsPath, owner.GetField().ReloadsTarget = "/schools/onboard-clusters", "cluster_id"
	cluster := desk.Select("cluster_id", "Cluster (optional)", c.Query.Get("cluster_id"), false, clusters.Options("No cluster"))
	cluster.GetField().Help = "A school near a district border may join a cluster across it; it stays in its own district."
	pupils := field("number", "enrollment", "Enrolment", false, 0, "e.g. 250", "")
	none := 0.0
	pupils.GetField().Min = &none
	return desk.Form("Onboard new school", "", "Create school",
		field("text", "school_id", "Official school ID", true, 64, "e.g. 9999", "Exactly as assigned. No S- prefix is added."),
		field("text", "salesforce_account_id", "Salesforce school ID", true, 128, "e.g. 0011a00000ABCDEfgh", "Add the school in Salesforce first, then type its ID here."),
		field("text", "name", "School name", true, 255, homecountry.Example("e.g. Kampala Hope Academy", "e.g. Hope Academy"), ""), district,
		desk.Select("sub_county_id", "Sub-county", "", false, []*screensv1.DrawerOption{{Label: "Choose a district first"}}), owner,
		desk.Select("school_type", "Current partner type", "client", false, types.Options("")), pupils, cluster,
		desk.Tick("confirm_distinct", "It is a different school from any with a similar name in this district", false, "Tick this only when you are told a similar name is already there.")), nil
}

// clustersFor are the clusters a holder's school may join, within what the
// person adding it may write (eligible_clusters_for_school).
func (s *Service) clustersFor(c *desk.Call, owner string) (desk.Choices, error) {
	if owner == "" {
		return nil, nil
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	mine := []string{scope.UserID, scope.StaffID}
	return c.Pairs(`SELECT c.id, c.name || COALESCE(' · ' || d.name, '') FROM cluster c LEFT JOIN district d ON d.id = c.district_id
 WHERE c.deleted_at IS NULL AND c.status = 'active' AND (COALESCE(TRIM(c.responsible_staff_id), '') = '' OR c.responsible_staff_id IN
  (SELECT x FROM staff_profile sp, LATERAL unnest(ARRAY[sp.id, sp.user_id]) x WHERE sp.id = $1))
  AND ($2 OR c.id = ANY ($3) OR COALESCE(TRIM(c.responsible_staff_id), '') = '' OR c.responsible_staff_id = ANY ($4)) ORDER BY c.name`,
		owner, scope.CountryScope, scope.OwnClusterIDs, mine)
}

// salesforceID is normalize_salesforce_id.
func salesforceID(raw string) string {
	runes := []rune(raw)
	if len(runes) > 256 {
		runes = runes[:256]
	}
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToUpper(string(runes)))
}

func (s *Service) add(c *desk.Call) (desk.Answer, error) {
	if !mayAdd(c) {
		return desk.Answer{}, desk.Refuse(adding)
	}
	v := c.Values
	var district, region, sub string
	if found, err := c.One(`SELECT id, COALESCE(region_id, '') FROM district WHERE id = $1`, []any{v.Text("district_id")}, &district, &region); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("Select a valid district.")
	}
	if raw := v.Text("sub_county_id"); raw != "" {
		if found, err := c.One(`SELECT id FROM sub_county WHERE id = $1 AND district_id = $2`, []any{raw, district}, &sub); err != nil {
			return desk.Answer{}, err
		} else if !found {
			return desk.Answer{}, desk.Refuse("Select a valid sub-county within the district.")
		}
	}
	list, err := owners(c)
	if err != nil {
		return desk.Answer{}, err
	}
	owner := find(list, v.Text("account_owner_id"))
	if owner == nil {
		return desk.Answer{}, desk.Refuse("Select a valid CCEO or Program Lead as Staff Name.")
	}
	account := salesforceID(v["salesforce_account_id"])
	if account == "" {
		return desk.Answer{}, desk.Refuse("Enter the school's Salesforce ID. Add the school in Salesforce first, then record it here with that ID.")
	}
	var there [2]string
	if found, err := c.One(`SELECT name, school_id FROM school WHERE upper(salesforce_account_id) = upper($1) AND deleted_at IS NULL LIMIT 1`, []any{account}, &there[0], &there[1]); err != nil {
		return desk.Answer{}, err
	} else if found {
		return desk.Answer{}, desk.Refuse("That Salesforce ID already belongs to %s (%s). Use that school rather than adding it twice.", there[0], there[1])
	}
	name, code := v.Text("name"), v.Text("school_id")
	if !v.On("confirm_distinct") && utf8.RuneCountInString(name) >= 4 {
		like, err := c.Pairs(`SELECT name, school_id FROM school WHERE deleted_at IS NULL AND district_id = $2 AND duplicate_status <> 'merged'
 AND similarity(name, $1) >= $3 ORDER BY similarity(name, $1) DESC, name LIMIT 3`, name, district, similarEnough)
		if err != nil {
			return desk.Answer{}, err
		}
		if len(like) > 0 {
			names := []string{}
			for _, x := range like {
				names = append(names, x[0]+" ("+x[1]+")")
			}
			return desk.Answer{}, desk.Refuse("Is this school already in Edify? Similar names in this district: %s. Nothing has been saved. If it is a different school, tick the box at the end of the form and save again.", strings.Join(names, "; "))
		}
	}
	var chosen *place
	if raw := v.Text("cluster_id"); raw != "" {
		if chosen, err = onePlace(c, `c.id = $1`, raw); err != nil {
			return desk.Answer{}, err
		}
		if chosen == nil {
			return desk.Answer{}, desk.Refuse("Select an active cluster belonging to the staff member responsible for this school.")
		}
	}
	if code == "" {
		return desk.Answer{}, desk.Refuse("School ID is required. Use the official assigned ID.")
	}
	if name == "" {
		return desk.Answer{}, desk.Refuse("School name is required.")
	}
	var used bool
	if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM school WHERE school_id = $1)`, []any{code}, &used); err != nil {
		return desk.Answer{}, err
	}
	kind := v.Text("school_type")
	if kind == "" {
		kind = "client"
	}
	var enrolled any
	raw := v.Text("enrollment")
	n, bad := strconv.ParseInt(raw, 10, 32)
	if raw != "" {
		enrolled = n
	}
	switch {
	case used:
		return desk.Answer{}, desk.Refuse("School ID %s already exists. Open the existing directory record instead.", code)
	case !types.Has(kind):
		return desk.Answer{}, desk.Refuse("Select a valid current partner type.")
	case raw != "" && bad != nil:
		return desk.Answer{}, desk.Refuse("Enrollment must be a whole number.")
	case n < 0:
		return desk.Answer{}, desk.Refuse("Enrollment cannot be negative.")
	}
	id := cuid.New()
	if _, err := c.Exec(`SELECT gateway_desk.add_school($1, $2, $3)`, id, map[string]any{"school_id": code, "name": name, "region_id": orNull(region),
		"district_id": district, "sub_county_id": orNull(sub), "enrollment": enrolled, "school_type": kind, "account_owner_name_raw": owner.Name,
		"salesforce_account_id": account, "created_by_ia": c.Is("ImpactAssessment")}, c.Now); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return desk.Answer{}, desk.Refuse("School ID %s already exists. Open the existing directory record instead.", code)
		}
		return desk.Answer{}, err
	}
	if err := country.PlaceSchools(c, c.Tx(), []string{id}, "assignment", c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	brings, err := covering(c, district, sub)
	if err != nil {
		return desk.Answer{}, err
	}
	derived, err := s.ground(c, &school{ID: id}, district, sub, brings)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_school($1, $2, false, $3)`, id, map[string]any{"account_owner_id": owner.ID, "account_owner_name_raw": owner.Name,
		"account_owner_status": "matched"}, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := hold(c, owner.ID, id); err != nil {
		return desk.Answer{}, err
	}
	final := ""
	if chosen != nil || derived != "" {
		why := "Left unassigned when the school was added."
		if chosen != nil {
			why, final = "Chosen when the school was added.", chosen.ID
		}
		if err := s.setCluster(c, member{ID: id, Name: name}, owner, district, derived, chosen, c.Person.ActiveRole, why); err != nil {
			return desk.Answer{}, err
		}
	}
	if err := c.Audit("school.registered", "school", id, map[string]any{"school_id": code, "salesforce_account_id": account, "district_id": district,
		"cluster_id": orNull(final), "account_owner_id": owner.ID, "activity_id": orNull(v.Text("activity_id")),
		"confirmed_distinct_from_similar": v.On("confirm_distinct")}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: say("School '%s' (%s) was added to the directory.", name, code), Redirect: "/schools/" + code}, nil
}

// Placed puts a school whose district or sub-county an upload just changed
// into the cluster its new place brings; wasSub is the sub-county it left.
func (s *Service) Placed(c *desk.Call, id, wasSub string) error {
	sc, err := read(c, id)
	if err != nil {
		return err
	}
	if sc == nil {
		return errors.New("schooldesk: the school to place was not found")
	}
	brings, err := covering(c, sc.District, sc.SubCounty)
	if err != nil {
		return err
	}
	sub := sc.SubCounty
	sc.SubCounty = wasSub
	_, err = s.ground(c, sc, sc.District, sub, brings)
	return err
}
