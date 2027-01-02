package regionaldesk

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/orgstructure"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/peopledirectory"
)

const structurePage = root + "/structure"

var admins = []string{"Admin"}

func structureRoutes() []desk.Route {
	position := `(` + strings.Join(positionKeys(), "|") + `)`
	return []desk.Route{
		{Path: structurePage + "/region", Roles: admins, Drawer: regionForm, Save: saveRegion},
		{Path: structurePage + "/countries", Roles: admins, Drawer: countriesForm, Save: saveCountries},
		{Path: structurePage + "/appoint", Roles: admins, Drawer: appointForm, Save: saveAppointment},
		{Path: structurePage + "/delegate", Roles: admins, Drawer: delegateForm, Save: saveDelegation},
		{Path: structurePage + "/" + position + "/position", Roles: admins, Drawer: positionForm, Save: savePosition},
		{Path: structurePage + "/" + position + "/weight", Roles: admins, Drawer: weightForm, Save: saveWeight},
		{Path: structurePage + "/" + id + "/permissions", Roles: admins, Drawer: holderForm, Save: saveHolder},
		{Path: structurePage + "/" + id + "/end", Roles: admins, Drawer: endForm, Save: saveEnd},
		{Path: structurePage + "/" + id + "/revoke", Roles: admins, Drawer: revokeForm, Save: saveRevoke},
	}
}

func positionKeys() []string {
	out := []string{}
	for _, p := range orgstructure.Positions {
		out = append(out, p.Key)
	}
	return out
}

// Regions.

func regionForm(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("Add region", "Its countries come next.", "Add region", desk.Input("text", "name", "Name", "", true),
		desk.Field(&desk.F{Kind: "text", Name: "code", Label: "Code", Required: true, Help: "Short, in capitals: EA, WA-1."})), nil
}

var regionCode = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{0,11}$`)

func saveRegion(c *desk.Call) (desk.Answer, error) {
	name, err := must(c, "name", "Name the region.", 120)
	if err != nil {
		return desk.Answer{}, err
	}
	code := strings.ToUpper(c.Values.Text("code"))
	if !regionCode.MatchString(code) {
		return desk.Answer{}, desk.Refuse("Give a code of up to 12 capitals, digits or dashes.")
	}
	var made string
	found, err := c.One(`INSERT INTO org_structure.region (name, code, created_at, created_by, updated_at) VALUES ($1, $2, $3, $4, $3) ON CONFLICT (code) DO NOTHING RETURNING id::text`,
		[]any{name, code, c.Now, c.Person.UserID}, &made)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("Another region has the code %s.", code)
	}
	return desk.Answer{Message: "Region added.", Redirect: structurePage + "?region=" + made}, c.Audit("org.region_created", "OrgRegion", made, map[string]any{"name": name, "code": code})
}

type registered struct {
	orgstructure.Country
	Region, RegionName string
}

func registry(c *desk.Call) ([]registered, error) {
	type line struct{ ID, Code, Name, Region, RegionName string }
	list, err := desk.Rows[line](c, `SELECT k.id::text, k.code, k.name, COALESCE(rc.region_id::text, ''), COALESCE(r.name, '') FROM country_registry.country k
 LEFT JOIN org_structure.region_country rc ON rc.country_id = k.id AND rc.ends_on IS NULL LEFT JOIN org_structure.region r ON r.id = rc.region_id WHERE k.state <> 'archived' ORDER BY k.name`)
	out := []registered{}
	for _, x := range list {
		out = append(out, registered{orgstructure.Country{ID: x.ID, Code: x.Code, Name: x.Name}, x.Region, x.RegionName})
	}
	return out, err
}

func countriesForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return nil, err
	}
	list, err := registry(c)
	if err != nil {
		return nil, err
	}
	offered, elsewhere := desk.Choices{}, []*desk.Item{}
	for _, x := range list {
		if x.Region != "" && x.Region != r.ID {
			elsewhere = append(elsewhere, desk.Line(x.Name+" is in "+x.RegionName+"."))
			continue
		}
		offered = append(offered, [2]string{x.ID, x.Name})
	}
	items := append([]*desk.Item{desk.Checks("countries", "Countries", orgstructure.IDs(r.Countries), offered.Options(""))}, elsewhere...)
	items = append(items, desk.Note("A country taken out leaves every holder's scope today. A country added reaches the regional positions today.", "warning"))
	return desk.Form("Set countries", r.Name, "Save countries", items...), nil
}

func saveCountries(c *desk.Call) (desk.Answer, error) {
	_, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return desk.Answer{}, err
	}
	// One change to the structure at a time.
	if err := lock(c); err != nil {
		return desk.Answer{}, err
	}
	list, err := registry(c)
	if err != nil {
		return desk.Answer{}, err
	}
	free := []orgstructure.Country{}
	for _, x := range list {
		if x.Region == "" || x.Region == r.ID {
			free = append(free, x.Country)
		}
	}
	want, err := chosen(c, "countries", free)
	if err != nil {
		return desk.Answer{}, err
	}
	added, removed := []string{}, []string{}
	for _, x := range list {
		in, wanted := x.Region == r.ID, slices.Contains(want, x.Country)
		switch {
		case in && !wanted:
			if _, err := c.Exec(`UPDATE org_structure.region_country SET ends_on = GREATEST(starts_on, $3::date), removed_by = $4 WHERE region_id = $1::uuid AND country_id = $2::uuid AND ends_on IS NULL`,
				r.ID, x.ID, c.Today(), c.Person.UserID); err != nil {
				return desk.Answer{}, err
			}
			removed = append(removed, x.Name)
		case !in && wanted:
			if _, err := c.Exec(`INSERT INTO org_structure.region_country (region_id, country_id, starts_on, added_by, added_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5)`,
				r.ID, x.ID, c.Today(), c.Person.UserID, c.Now); err != nil {
				return desk.Answer{}, err
			}
			added = append(added, x.Name)
		}
	}
	if len(added)+len(removed) == 0 {
		return desk.Answer{Message: "Nothing changed."}, nil
	}
	if err := ReportingLines(c, c.Q, c.Today(), c.Now, func(row Line) error { return lineChanged(c, row) }); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Countries saved."}, c.Audit("org.region_countries_set", "OrgRegion", r.ID, map[string]any{"added": added, "removed": removed})
}

func lock(c *desk.Call) error {
	_, err := c.Exec(`SELECT pg_advisory_xact_lock(7425042)`)
	return err
}

// Appointments.

var appointmentKinds = desk.Choices{{orgstructure.Substantive, "Substantive"}, {orgstructure.Acting, "Acting"}, {orgstructure.Temporary, "Temporary"}}

type person struct{ ID, Name, Role string }

// candidates are the active accounts that hold a role one of the positions
// needs: the form never gives anyone a role.
func candidates(c *desk.Call) ([]person, error) {
	roles := []string{}
	for _, p := range orgstructure.Positions {
		roles = append(roles, p.Role)
	}
	return desk.Rows[person](c, `SELECT u.id, u.name, COALESCE(u.active_role, '') FROM "user" u WHERE u.is_active AND u.deleted_at IS NULL AND u.roles::text[] && $1::text[] ORDER BY u.name, u.id`, roles)
}

func personChoices(list []person) desk.Choices {
	out := desk.Choices{}
	for _, p := range list {
		out = append(out, [2]string{p.ID, p.Name + " (" + peopledirectory.RoleLabel(p.Role) + ")"})
	}
	return out
}

func appointForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	_, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return nil, err
	}
	people, err := candidates(c)
	if err != nil {
		return nil, err
	}
	positions := desk.Choices{}
	for _, p := range orgstructure.Positions {
		positions = append(positions, [2]string{p.Key, p.Title})
	}
	who := personChoices(people)
	return desk.Form("Appoint", r.Name, "Appoint", desk.Select("position", "Position", c.Query.Get("position"), true, positions.Options("Choose a position")),
		desk.Field(&desk.F{Kind: "select", Name: "person", Label: "Person", Required: true, Options: who.Options("Choose a person"), Help: "Only accounts that already hold a role for these positions. Give the role in Users first."}),
		desk.Select("kind", "Kind", orgstructure.Substantive, true, appointmentKinds.Options("")),
		desk.Day("starts_on", "Effective from", c.Today().Format(time.DateOnly), true, ""),
		desk.Day("ends_on", "Until", "", false, "Needed for an acting or temporary appointment."),
		desk.Checks("countries", "Countries", nil, countryChoices(r.Countries).Options("")),
		desk.Line("Tick countries only for an Associate Country Director or a Country Director. The other positions cover the whole region."),
		desk.Input("text", "department", "Department", "", false),
		desk.Field(&desk.F{Kind: "select", Name: "supervisor", Label: "Direct supervisor", Options: who.Options("The region's Regional Vice President")}),
		desk.Field(&desk.F{Kind: "select", Name: "functional", Label: "Functional supervisor", Options: who.Options("None")}),
		desk.Area("reason", "Reason", "", false, 500, "")), nil
}

func saveAppointment(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return none, err
	}
	if err := lock(c); err != nil {
		return none, err
	}
	p, ok := orgstructure.PositionOf(c.Values.Text("position"))
	if !ok {
		return none, desk.Refuse("Choose a position.")
	}
	var who person
	var roles []string
	found, err := c.One(`SELECT id, name, COALESCE(active_role, ''), roles::text[] FROM "user" WHERE id = $1 AND is_active AND deleted_at IS NULL FOR UPDATE`, []any{c.Values.Text("person")}, &who.ID, &who.Name, &who.Role, &roles)
	if err != nil {
		return none, err
	}
	if !found {
		return none, desk.Refuse("Choose an active person.")
	}
	if !slices.Contains(roles, p.Role) {
		return none, desk.Refuse("%s's account does not hold the %s role. Add it in Users first; an appointment never changes an account's roles.", who.Name, peopledirectory.RoleLabel(p.Role))
	}
	kind := c.Values.Text("kind")
	if !appointmentKinds.Has(kind) {
		return none, desk.Refuse("Choose the kind of appointment.")
	}
	starts, err := day(c, "starts_on", "Set the day it takes effect.")
	if err != nil {
		return none, err
	}
	var ends *time.Time
	if c.Values.Text("ends_on") != "" {
		d, err := day(c, "ends_on", "Set the last day.")
		if err != nil {
			return none, err
		}
		if d.Before(starts) {
			return none, desk.Refuse("The last day is before the first.")
		}
		ends = &d
	}
	if kind != orgstructure.Substantive && ends == nil {
		return none, desk.Refuse("An acting or temporary appointment needs a last day.")
	}
	if ends != nil && ends.Before(c.Today()) {
		return none, desk.Refuse("The last day has already passed.")
	}
	countries, err := chosen(c, "countries", r.Countries)
	if err != nil {
		return none, err
	}
	switch {
	case p.Scope == orgstructure.ScopeRegion && len(countries) > 0:
		return none, desk.Refuse("The %s covers the whole region. Leave the countries empty.", p.Title)
	case p.Scope == orgstructure.ScopeCountry && len(countries) != 1:
		return none, desk.Refuse("Tick the one country this Country Director leads.")
	case p.Scope == orgstructure.ScopeCountries && len(countries) == 0:
		return none, desk.Refuse("Tick at least one country.")
	}
	supervisor, functional := c.Values.Text("supervisor"), c.Values.Text("functional")
	if p.Key == orgstructure.RVP && supervisor != "" {
		return none, desk.Refuse("The Regional Vice President's own supervisor is kept in the staff record, not here.")
	}
	for _, x := range []string{supervisor, functional} {
		if x == "" {
			continue
		}
		if x == who.ID {
			return none, desk.Refuse("Nobody can supervise themselves.")
		}
		if active, err := c.One(`SELECT true FROM "user" WHERE id = $1 AND is_active AND deleted_at IS NULL`, []any{x}, new(bool)); err != nil {
			return none, err
		} else if !active {
			return none, desk.Refuse("Choose an active supervisor.")
		}
	}
	if err := clash(c, r, p, who, kind, starts, ends, countries); err != nil {
		return none, err
	}
	above := supervisor
	if above == "" && p.Key != orgstructure.RVP {
		if v, ok := a.Structure.VicePresident(r.ID); ok {
			above = v.UserID
		}
	}
	if above == who.ID {
		return none, desk.Refuse("%s leads this region and cannot also report to themselves.", who.Name)
	}
	if p.Key != orgstructure.RVP {
		if err := circular(c, a.Structure, who, above); err != nil {
			return none, err
		}
	} else if slices.ContainsFunc(a.Structure.Reports(r.ID), func(x orgstructure.Appointment) bool { return x.UserID == who.ID }) {
		return none, desk.Refuse("%s is one of this region's direct reports. End that appointment first.", who.Name)
	}
	if len(c.Values.Text("department")) > 80 {
		return none, desk.Refuse("Keep the department under 80 characters.")
	}
	var made string
	if _, err := c.One(`INSERT INTO org_structure.appointment (position_key, user_id, region_id, kind, department, supervisor_user_id, functional_supervisor_user_id, starts_on, ends_on, reason, created_by, created_at)
 VALUES ($1, $2, $3::uuid, $4, $5, NULLIF($6, ''), NULLIF($7, ''), $8, $9, $10, $11, $12) RETURNING id::text`,
		[]any{p.Key, who.ID, r.ID, kind, c.Values.Text("department"), supervisor, functional, starts, ends, c.Values.Text("reason"), c.Person.UserID, c.Now}, &made); err != nil {
		return none, err
	}
	for _, x := range countries {
		if _, err := c.Exec(`INSERT INTO org_structure.appointment_country (appointment_id, country_id) VALUES ($1::uuid, $2::uuid)`, made, x.ID); err != nil {
			return none, err
		}
	}
	if err := ReportingLines(c, c.Q, c.Today(), c.Now, func(row Line) error { return lineChanged(c, row) }); err != nil {
		return none, err
	}
	scope := names(countries, r.Name)
	c.Tells(desk.Notice{Event: "regional.appointed", Category: "admin", Priority: "normal", Title: "You are appointed " + p.Title,
		Body: scope + ", from " + dayWords(starts) + ". Your workspace opens on that day.", Kind: "OrgAppointment", ID: orgstructure.ShortID(made)}, who.ID)
	return desk.Answer{Message: who.Name + " is appointed.", Redirect: structurePage + "?region=" + r.ID}, c.Audit("org.appointed", "OrgAppointment", made, map[string]any{"position": p.Key, "user_id": who.ID, "region": r.Name,
		"countries": orgstructure.IDs(countries), "kind": kind, "starts_on": starts.Format(time.DateOnly), "ends_on": isoText(ends), "supervisor": supervisor, "functional_supervisor": functional})
}

// clash refuses a second holder of one seat, and the same person twice in
// one position, over days that overlap.
func clash(c *desk.Call, r orgstructure.Region, p orgstructure.Position, who person, kind string, starts time.Time, ends *time.Time, countries []orgstructure.Country) error {
	type line struct {
		User, Name, Kind string
		Countries        []string
	}
	list, err := desk.Rows[line](c, `SELECT a.user_id, COALESCE(u.name, ''), a.kind, ARRAY(SELECT x.country_id::text FROM org_structure.appointment_country x WHERE x.appointment_id = a.id)
 FROM org_structure.appointment a LEFT JOIN "user" u ON u.id = a.user_id WHERE a.region_id = $1::uuid AND a.position_key = $2 AND a.ended_at IS NULL
   AND a.starts_on <= COALESCE($4::date, 'infinity'::date) AND COALESCE(a.ends_on, 'infinity'::date) >= $3::date`, r.ID, p.Key, starts, ends)
	if err != nil {
		return err
	}
	for _, x := range list {
		same := p.Scope == orgstructure.ScopeRegion || slices.ContainsFunc(countries, func(o orgstructure.Country) bool { return slices.Contains(x.Countries, o.ID) })
		if x.User == who.ID && same {
			return desk.Refuse("%s already holds this position over those days.", who.Name)
		}
		if same && x.Kind == orgstructure.Substantive && kind == orgstructure.Substantive && (p.Seats == 1 || p.Scope == orgstructure.ScopeCountry) {
			return desk.Refuse("%s holds this position over those days. End that appointment first, or make this one acting.", x.Name)
		}
	}
	return nil
}

// circular refuses a supervisor who, up their own line, reports to the
// person: by the region's appointments, else by the staff record.
func circular(c *desk.Call, s *orgstructure.Structure, who person, above string) error {
	at := above
	for range 25 {
		if at == "" {
			return nil
		}
		if at == who.ID {
			return desk.Refuse("That would make %s report to themselves through their own team. Choose another supervisor.", who.Name)
		}
		next := ""
		if i := slices.IndexFunc(s.Appointments, func(x orgstructure.Appointment) bool { return x.UserID == at }); i >= 0 {
			next = s.SupervisorOf(s.Appointments[i])
		}
		if next == "" {
			if _, err := c.One(`SELECT sup.user_id FROM staff_supervisor_assignment l JOIN staff_profile me ON me.id = l.supervisee_id JOIN staff_profile sup ON sup.id = l.supervisor_id
 WHERE me.user_id = $1 AND sup.user_id <> $1 ORDER BY l.created_at DESC, l.id LIMIT 1`, []any{at}, &next); err != nil {
				return err
			}
		}
		at = next
	}
	return desk.Refuse("The reporting line above this supervisor already goes in a circle. Correct it in Users first.")
}

// Line is a direct report whose existing staff record names another
// supervisor than the region does.
type Line struct{ Staff, User, Supervisor, SupervisorUser, Before string }

// ReportingLines keeps the existing staff record's supervisor in step with
// the region's: the performance conversation, leave and professional
// development all read it. Only a substantive holder with a staff record
// moves, and only while their appointment is in force.
func ReportingLines(ctx context.Context, q desk.Querier, today, now time.Time, changed func(Line) error) error {
	s, err := orgstructure.Load(ctx, q, today)
	if err != nil {
		return err
	}
	for _, a := range s.Appointments {
		if a.Position.Key == orgstructure.RVP || a.Kind != orgstructure.Substantive || a.StaffID == "" || !a.Working {
			continue
		}
		boss := s.SupervisorOf(a)
		if boss == "" || boss == a.UserID {
			continue
		}
		var to, before string
		if err := q.QueryRow(ctx, `SELECT COALESCE((SELECT id FROM staff_profile WHERE user_id = $1 AND deleted_at IS NULL ORDER BY id LIMIT 1), ''),
  COALESCE((SELECT string_agg(supervisor_id, ',' ORDER BY supervisor_id) FROM staff_supervisor_assignment WHERE supervisee_id = $2), '')`, boss, a.StaffID).Scan(&to, &before); err != nil {
			return fmt.Errorf("regionaldesk: reading a reporting line: %w", err)
		}
		if to == "" || to == before {
			continue
		}
		if _, err := q.Exec(ctx, `DELETE FROM staff_supervisor_assignment WHERE supervisee_id = $1`, a.StaffID); err != nil {
			return fmt.Errorf("regionaldesk: moving a reporting line: %w", err)
		}
		if _, err := q.Exec(ctx, `INSERT INTO staff_supervisor_assignment (id, supervisee_id, supervisor_id, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`, cuid.New(), a.StaffID, to, now); err != nil {
			return fmt.Errorf("regionaldesk: moving a reporting line: %w", err)
		}
		if err := changed(Line{Staff: a.StaffID, User: a.UserID, Supervisor: to, SupervisorUser: boss, Before: before}); err != nil {
			return err
		}
	}
	return nil
}

func lineChanged(c *desk.Call, l Line) error {
	return c.Audit("org.supervisor_set", "StaffProfile", l.Staff, map[string]any{"supervisor_id": l.Supervisor, "previous_supervisor_id": l.Before, "source": "regional structure"})
}

type held struct{ ID, Region, RegionName, Position, User, Name string }

func appointment(c *desk.Call) (held, error) {
	var h held
	found, err := c.One(`SELECT a.id::text, a.region_id::text, r.name, a.position_key, a.user_id, COALESCE(u.name, '') FROM org_structure.appointment a JOIN org_structure.region r ON r.id = a.region_id
 LEFT JOIN "user" u ON u.id = a.user_id WHERE a.id::text = $1 AND a.ended_at IS NULL`, []any{c.Args[0]}, &h.ID, &h.Region, &h.RegionName, &h.Position, &h.User, &h.Name)
	if err != nil {
		return h, err
	}
	if !found {
		return h, desk.Refuse("This appointment has already ended.")
	}
	return h, nil
}

func endForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	h, err := appointment(c)
	if err != nil {
		return nil, err
	}
	p, _ := orgstructure.PositionOf(h.Position)
	return desk.Form("End appointment", h.Name+", "+p.Title, "End appointment", desk.Area("reason", "Reason", "", true, 500, ""),
		desk.Note("The person loses this position's regional access now. The appointment stays in the reporting history, and tasks and priorities stay on record.", "warning")), nil
}

func saveEnd(c *desk.Call) (desk.Answer, error) {
	h, err := appointment(c)
	if err != nil {
		return desk.Answer{}, err
	}
	reason, err := must(c, "reason", "Say why it ends.", 500)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE org_structure.appointment SET ended_at = $2, ended_by = $3, end_reason = $4, ends_on = GREATEST(starts_on, LEAST(COALESCE(ends_on, $5::date), $5::date)) WHERE id = $1::uuid AND ended_at IS NULL`,
		h.ID, c.Now, c.Person.UserID, reason, c.Today()); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Appointment ended.", Redirect: structurePage + "?region=" + h.Region}, c.Audit("org.appointment_ended", "OrgAppointment", h.ID, map[string]any{"position": h.Position, "user_id": h.User, "reason": reason})
}

// Permissions.

// offered are the permissions a position or a person can be given here:
// managing the structure stays with administrators.
func offered() desk.Choices {
	out := desk.Choices{}
	for _, p := range orgstructure.Permissions {
		if p.Key != orgstructure.StructureManage {
			out = append(out, [2]string{p.Key, p.Label + ": " + p.Help})
		}
	}
	return out
}

func ticked(c *desk.Call) (map[string]bool, error) {
	list, out := offered(), map[string]bool{}
	for _, x := range c.Values.List("permissions") {
		if !list.Has(x) {
			return nil, desk.Refuse("Choose permissions from the list.")
		}
		out[x] = true
	}
	return out, nil
}

func positionForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := access(c)
	if err != nil {
		return nil, err
	}
	p, _ := orgstructure.PositionOf(c.Args[0])
	on := []string{}
	for _, x := range offered() {
		if a.Structure.Grants(p.Key, x[0]) {
			on = append(on, x[0])
		}
	}
	return desk.Form("Change permissions", p.Title+", in every region", "Save permissions", desk.Checks("permissions", "May see and do", on, offered().Options("")),
		desk.Note("This applies to everyone in the position, over their own countries only.", "info")), nil
}

func savePosition(c *desk.Call) (desk.Answer, error) {
	a, err := access(c)
	if err != nil {
		return desk.Answer{}, err
	}
	want, err := ticked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	key := c.Args[0]
	given, taken := []string{}, []string{}
	for _, x := range offered() {
		if a.Structure.Grants(key, x[0]) == want[x[0]] {
			continue
		}
		if _, err := c.Exec(`INSERT INTO org_structure.position_permission (position_key, permission, granted, set_by, set_at) VALUES ($1, $2, $3, $4, $5)
 ON CONFLICT (position_key, permission) DO UPDATE SET granted = $3, set_by = $4, set_at = $5`, key, x[0], want[x[0]], c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		if want[x[0]] {
			given = append(given, x[0])
		} else {
			taken = append(taken, x[0])
		}
	}
	if len(given)+len(taken) == 0 {
		return desk.Answer{Message: "Nothing changed."}, nil
	}
	return desk.Answer{Message: "Permissions saved."}, c.Audit("org.position_permissions_set", "OrgPosition", key, map[string]any{"given": given, "taken": taken})
}

func (h held) in(s *orgstructure.Structure) (orgstructure.Appointment, bool) {
	i := slices.IndexFunc(s.Appointments, func(x orgstructure.Appointment) bool { return x.ID == h.ID })
	if i < 0 {
		return orgstructure.Appointment{}, false
	}
	return s.Appointments[i], true
}

func holderForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	h, err := appointment(c)
	if err != nil {
		return nil, err
	}
	a, err := access(c)
	if err != nil {
		return nil, err
	}
	x, ok := h.in(a.Structure)
	if !ok || !x.Working {
		return nil, desk.Refuse("Set permissions once the appointment is in force and the account holds the role.")
	}
	on := []string{}
	for _, o := range offered() {
		if a.Structure.May(x, o[0]) {
			on = append(on, o[0])
		}
	}
	items := []*desk.Item{desk.Checks("permissions", "May see and do", on, offered().Options(""))}
	if x := others(a.Structure, x); x != nil {
		items = append(items, x)
	}
	return desk.Form("Permissions", h.Name+", "+x.Position.Title, "Save permissions", append(items,
		desk.Note("This is for this person only. What you leave as the position has it keeps following the position. A region added here can be read, not managed.", "info"))...), nil
}

// others are the regions a regional role may be let read beside their own;
// nil where there is no other, or for a position held in named countries.
func others(s *orgstructure.Structure, x orgstructure.Appointment) *desk.Item {
	list := otherRegions(s, x)
	if len(list) == 0 {
		return nil
	}
	return desk.Checks("elsewhere", "Other regions they may read", x.Elsewhere, list.Options(""))
}

func otherRegions(s *orgstructure.Structure, x orgstructure.Appointment) desk.Choices {
	out := desk.Choices{}
	for _, r := range s.Regions {
		if r.ID != x.RegionID && x.Position.Scope == orgstructure.ScopeRegion {
			out = append(out, [2]string{r.ID, r.Name})
		}
	}
	return out
}

func saveHolder(c *desk.Call) (desk.Answer, error) {
	h, err := appointment(c)
	if err != nil {
		return desk.Answer{}, err
	}
	a, err := access(c)
	if err != nil {
		return desk.Answer{}, err
	}
	x, ok := h.in(a.Structure)
	if !ok || !x.Working {
		return desk.Answer{}, desk.Refuse("Set permissions once the appointment is in force and the account holds the role.")
	}
	want, err := ticked(c)
	if err != nil {
		return desk.Answer{}, err
	}
	changed := map[string]any{}
	for _, o := range offered() {
		if a.Structure.May(x, o[0]) == want[o[0]] {
			continue
		}
		if _, err := c.Exec(`INSERT INTO org_structure.appointment_permission (appointment_id, permission, granted, set_by, set_at) VALUES ($1::uuid, $2, $3, $4, $5)
 ON CONFLICT (appointment_id, permission) DO UPDATE SET granted = $3, set_by = $4, set_at = $5`, h.ID, o[0], want[o[0]], c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		changed[o[0]] = want[o[0]]
	}
	asked, list := c.Values.List("elsewhere"), otherRegions(a.Structure, x)
	if slices.ContainsFunc(asked, func(id string) bool { return !list.Has(id) }) {
		return desk.Answer{}, desk.Refuse("Choose regions from the list.")
	}
	for _, o := range list {
		read := slices.Contains(asked, o[0])
		if slices.Contains(x.Elsewhere, o[0]) == read {
			continue
		}
		if _, err := c.Exec(`INSERT INTO org_structure.other_region (appointment_id, region_id, granted, set_by, set_at) VALUES ($1::uuid, $2::uuid, $3, $4, $5)
 ON CONFLICT (appointment_id, region_id) DO UPDATE SET granted = $3, set_by = $4, set_at = $5`, h.ID, o[0], read, c.Person.UserID, c.Now); err != nil {
			return desk.Answer{}, err
		}
		changed["reads "+o[1]] = read
	}
	if len(changed) == 0 {
		return desk.Answer{Message: "Nothing changed."}, nil
	}
	return desk.Answer{Message: "Permissions saved.", Redirect: structurePage + "?region=" + h.Region}, c.Audit("org.appointment_permissions_set", "OrgAppointment", h.ID, changed)
}

// Weights.

func weightForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return nil, err
	}
	p, _ := orgstructure.PositionOf(c.Args[0])
	least, most, step := 0.0, 100.0, 0.25
	return desk.Form("Change weight", p.Title+", "+r.Name, "Save weight", desk.Field(&desk.F{Kind: "number", Name: "weight", Label: "Weight in the regional performance", Required: true,
		Value: strconv.FormatFloat(a.Structure.Weight(r.ID, p.Key), 'f', -1, 64), Min: &least, Max: &most, Step: &step, Help: "Every position weighs 1 unless changed. 0 leaves the position out."})), nil
}

func saveWeight(c *desk.Call) (desk.Answer, error) {
	a, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return desk.Answer{}, err
	}
	key := c.Args[0]
	if key == orgstructure.RVP {
		return desk.Answer{}, desk.Refuse("The Regional Vice President has no weight in the region's performance.")
	}
	w, err := number(c, "weight", "Give the weight as a number from 0 to 100.")
	if err != nil {
		return desk.Answer{}, err
	}
	if w < 0 || w > 100 {
		return desk.Answer{}, desk.Refuse("Give the weight as a number from 0 to 100.")
	}
	before := a.Structure.Weight(r.ID, key)
	if _, err := c.Exec(`INSERT INTO org_structure.position_weight (region_id, position_key, weight, set_by, set_at) VALUES ($1::uuid, $2, $3, $4, $5)
 ON CONFLICT (region_id, position_key) DO UPDATE SET weight = $3, set_by = $4, set_at = $5`, r.ID, key, w, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Weight saved."}, c.Audit("org.position_weight_set", "OrgPosition", key, map[string]any{"region": r.Name, "from": fmt.Sprint(before), "to": fmt.Sprint(w)})
}

// Authority lent for a while.

func delegateForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return nil, err
	}
	from := desk.Choices{}
	for _, x := range a.Structure.Appointments {
		if x.RegionID == r.ID && x.Working && !from.Has(x.UserID) {
			from = append(from, [2]string{x.UserID, x.Name + " (" + x.Position.Title + ")"})
		}
	}
	people, err := desk.Rows[person](c, `SELECT u.id, u.name, COALESCE(u.active_role, '') FROM "user" u JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL WHERE u.is_active AND u.deleted_at IS NULL ORDER BY u.name, u.id`)
	if err != nil {
		return nil, err
	}
	today := c.Today().Format(time.DateOnly)
	return desk.Form("Lend authority", r.Name, "Lend authority", desk.Select("from", "From", "", true, from.Options("Choose who lends it")), desk.Select("to", "To", "", true, personChoices(people).Options("Choose who receives it")),
		desk.Checks("permissions", "What is lent", nil, lendable().Options("")), desk.Day("starts_on", "From", today, true, ""), desk.Day("ends_on", "Until", "", true, "It stops by itself after this day."),
		desk.Area("reason", "Reason", "", true, 500, ""), desk.Note("The person sees these pages over the lender's own countries, and only what the lender still holds.", "info")), nil
}

// lendable leaves out what is never lent: confidential HR records.
func lendable() desk.Choices {
	return slices.DeleteFunc(offered(), func(x [2]string) bool { return x[0] == orgstructure.HRSensitive })
}

func saveDelegation(c *desk.Call) (desk.Answer, error) {
	none := desk.Answer{}
	a, r, err := region(c, orgstructure.StructureManage)
	if err != nil {
		return none, err
	}
	from, to := c.Values.Text("from"), c.Values.Text("to")
	if from == to {
		return none, desk.Refuse("Choose two different people.")
	}
	want, err := ticked(c)
	if err != nil {
		return none, err
	}
	if len(want) == 0 {
		return none, desk.Refuse("Tick what is lent.")
	}
	lender := slices.DeleteFunc(slices.Clone(a.Structure.Appointments), func(x orgstructure.Appointment) bool { return x.RegionID != r.ID || x.UserID != from })
	if len(lender) == 0 {
		return none, desk.Refuse("Choose someone who holds a position in this region.")
	}
	keys := []string{}
	for _, x := range offered() {
		if !want[x[0]] {
			continue
		}
		if !lendable().Has(x[0]) {
			return none, desk.Refuse("Confidential HR records are never lent.")
		}
		if !slices.ContainsFunc(lender, func(h orgstructure.Appointment) bool { return a.Structure.May(h, x[0]) }) {
			return none, desk.Refuse("%s does not hold “%s” and cannot lend it.", lender[0].Name, strings.SplitN(x[1], ":", 2)[0])
		}
		keys = append(keys, x[0])
	}
	starts, err := day(c, "starts_on", "Set the first day.")
	if err != nil {
		return none, err
	}
	ends, err := day(c, "ends_on", "Set the last day.")
	if err != nil {
		return none, err
	}
	if ends.Before(starts) || ends.Before(c.Today()) {
		return none, desk.Refuse("Set a last day after the first, and not in the past.")
	}
	reason, err := must(c, "reason", "Say why it is lent.", 500)
	if err != nil {
		return none, err
	}
	if active, err := c.One(`SELECT true FROM "user" WHERE id = $1 AND is_active AND deleted_at IS NULL`, []any{to}, new(bool)); err != nil {
		return none, err
	} else if !active {
		return none, desk.Refuse("Choose an active person.")
	}
	var made string
	if _, err := c.One(`INSERT INTO org_structure.delegation (region_id, from_user_id, to_user_id, permissions, starts_on, ends_on, reason, created_by, created_at)
 VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`, []any{r.ID, from, to, keys, starts, ends, reason, c.Person.UserID, c.Now}, &made); err != nil {
		return none, err
	}
	c.Tells(desk.Notice{Event: "regional.authority_lent", Category: "admin", Priority: "normal", Title: "Regional access lent to you",
		Body: "From " + dayWords(starts) + " to " + dayWords(ends) + ": " + reason, Kind: "OrgDelegation", ID: orgstructure.ShortID(made)}, to)
	return desk.Answer{Message: "Authority lent.", Redirect: structurePage + "?region=" + r.ID}, c.Audit("org.authority_lent", "OrgDelegation", made, map[string]any{"from": from, "to": to, "permissions": keys,
		"starts_on": starts.Format(time.DateOnly), "ends_on": ends.Format(time.DateOnly), "reason": reason})
}

func revokeForm(c *desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("End this now", "The person loses the lent access at once.", "End now"), nil
}

func saveRevoke(c *desk.Call) (desk.Answer, error) {
	n, err := c.Exec(`UPDATE org_structure.delegation SET revoked_at = $2, revoked_by = $3 WHERE id::text = $1 AND revoked_at IS NULL`, c.Args[0], c.Now, c.Person.UserID)
	if err != nil {
		return desk.Answer{}, err
	}
	if n == 0 {
		return desk.Answer{}, desk.Refuse("This has already ended.")
	}
	return desk.Answer{Message: "Ended."}, c.Audit("org.authority_ended", "OrgDelegation", c.Args[0], nil)
}
