package orgstructure

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/country"
)

// Querier reads the structure: the pool, or a save's transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Country is a registered country.
type Country struct{ ID, Code, Name string }

// Region is a region and the countries in it today.
type Region struct {
	ID, Name, Code string
	Countries      []Country
}

// An appointment's kind.
const (
	Substantive = "substantive"
	Acting      = "acting"
	Temporary   = "temporary"
)

// Appointment is one person in one position today.
type Appointment struct {
	// ID is empty for a Country Director who leads their country by their
	// existing account and has no appointment of their own.
	ID                           string
	Position                     Position
	UserID, StaffID, Name, Email string
	RegionID, Kind, Department   string
	Countries                    []Country
	// SupervisorID is the direct supervisor: the one set, or the region's
	// RVP. FunctionalID is the functional supervisor, "" for none.
	SupervisorID, FunctionalID string
	StartsOn                   time.Time
	EndsOn                     *time.Time
	// Working is whether the account can sign in and holds the position's
	// role: a holder who lost the role keeps the seat and none of its access.
	Working bool
	extras  map[string]bool
	// Elsewhere are the other regions an administrator lets this person read.
	Elsewhere []string
}

// Scope says where the position applies.
func (a Appointment) Scope() string {
	if a.Position.Scope == ScopeRegion {
		return "Regional"
	}
	s := ""
	for i, c := range a.Countries {
		if i > 0 {
			s += ", "
		}
		s += c.Name
	}
	if s == "" {
		return "No country"
	}
	return s
}

// Structure is the whole organization on a day.
type Structure struct {
	Regions      []Region
	Appointments []Appointment
	Delegations  []Delegation
	grants       map[string]map[string]bool
	weights      map[string]float64
}

// Delegation is authority lent in a region.
type Delegation struct {
	ID, RegionID, From, To string
	Permissions            []string
	StartsOn, EndsOn       time.Time
}

// inForce is an effective-dated row in force on the day $1.
const inForce = `%[1]s.starts_on <= $1 AND (%[1]s.ends_on IS NULL OR %[1]s.ends_on >= $1)`

// Load reads the organization as it stands on a day.
func Load(ctx context.Context, q Querier, day time.Time) (*Structure, error) {
	s := &Structure{grants: map[string]map[string]bool{}, weights: map[string]float64{}}
	failed := func(what string, err error) (*Structure, error) {
		return nil, fmt.Errorf("orgstructure: reading %s: %w", what, err)
	}
	var region, regionName, regionCode string
	var id, code, name *string
	rows, err := q.Query(ctx, `SELECT r.id::text, r.name, r.code, c.id::text, c.code, c.name FROM org_structure.region r
  LEFT JOIN org_structure.region_country rc ON rc.region_id = r.id AND rc.starts_on <= $1 AND (rc.ends_on IS NULL OR rc.ends_on > $1)
  LEFT JOIN country_registry.country c ON c.id = rc.country_id AND c.state <> 'archived'
 WHERE r.active ORDER BY r.name, r.id, c.name`, day)
	if err != nil {
		return failed("the regions", err)
	}
	if _, err := pgx.ForEachRow(rows, []any{&region, &regionName, &regionCode, &id, &code, &name}, func() error {
		if n := len(s.Regions); n == 0 || s.Regions[n-1].ID != region {
			s.Regions = append(s.Regions, Region{ID: region, Name: regionName, Code: regionCode})
		}
		if id != nil {
			r := &s.Regions[len(s.Regions)-1]
			r.Countries = append(r.Countries, Country{*id, *code, *name})
		}
		return nil
	}); err != nil {
		return failed("the regions", err)
	}
	if err := s.readAppointments(ctx, q, day); err != nil {
		return nil, err
	}
	if err := s.readDirectors(ctx, q); err != nil {
		return nil, err
	}
	var key, permission string
	var granted bool
	rows, err = q.Query(ctx, `SELECT position_key, permission, granted FROM org_structure.position_permission`)
	if err != nil {
		return failed("the positions' permissions", err)
	}
	if _, err := pgx.ForEachRow(rows, []any{&key, &permission, &granted}, func() error {
		if s.grants[key] == nil {
			s.grants[key] = map[string]bool{}
		}
		s.grants[key][permission] = granted
		return nil
	}); err != nil {
		return failed("the positions' permissions", err)
	}
	var weight float64
	rows, err = q.Query(ctx, `SELECT region_id::text, position_key, weight::float8 FROM org_structure.position_weight`)
	if err != nil {
		return failed("the performance weights", err)
	}
	if _, err := pgx.ForEachRow(rows, []any{&region, &key, &weight}, func() error {
		s.weights[region+"/"+key] = weight
		return nil
	}); err != nil {
		return failed("the performance weights", err)
	}
	rows, err = q.Query(ctx, `SELECT d.id::text, d.region_id::text, d.from_user_id, d.to_user_id, d.permissions, d.starts_on, d.ends_on
 FROM org_structure.delegation d WHERE d.revoked_at IS NULL AND d.starts_on <= $1 AND d.ends_on >= $1 ORDER BY d.starts_on, d.id`, day)
	if err != nil {
		return failed("lent authority", err)
	}
	s.Delegations, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Delegation])
	if err != nil {
		return failed("lent authority", err)
	}
	return s, nil
}

func (s *Structure) readAppointments(ctx context.Context, q Querier, day time.Time) error {
	rows, err := q.Query(ctx, `SELECT a.id::text, a.position_key, a.user_id, COALESCE(sp.id, ''), COALESCE(u.name, ''), COALESCE(u.email, ''), a.region_id::text, a.kind,
  a.department, COALESCE(a.supervisor_user_id, ''), COALESCE(a.functional_supervisor_user_id, ''), a.starts_on, a.ends_on,
  COALESCE(u.is_active AND u.deleted_at IS NULL, false), COALESCE(u.roles, '{}')::text[],
  ARRAY(SELECT ac.country_id::text FROM org_structure.appointment_country ac WHERE ac.appointment_id = a.id),
  ARRAY(SELECT CASE WHEN ap.granted THEN '+' ELSE '-' END || ap.permission FROM org_structure.appointment_permission ap WHERE ap.appointment_id = a.id),
  ARRAY(SELECT ar.region_id::text FROM org_structure.other_region ar WHERE ar.appointment_id = a.id AND ar.granted)
 FROM org_structure.appointment a LEFT JOIN "user" u ON u.id = a.user_id LEFT JOIN staff_profile sp ON sp.user_id = a.user_id AND sp.deleted_at IS NULL
 WHERE a.ended_at IS NULL AND `+fmt.Sprintf(inForce, "a")+` ORDER BY a.starts_on, a.id`, day)
	if err != nil {
		return fmt.Errorf("orgstructure: reading the appointments: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a Appointment
		var key string
		var active bool
		var roles, countries, extras []string
		if err := rows.Scan(&a.ID, &key, &a.UserID, &a.StaffID, &a.Name, &a.Email, &a.RegionID, &a.Kind, &a.Department, &a.SupervisorID, &a.FunctionalID,
			&a.StartsOn, &a.EndsOn, &active, &roles, &countries, &extras, &a.Elsewhere); err != nil {
			return fmt.Errorf("orgstructure: reading an appointment: %w", err)
		}
		region, known := s.Region(a.RegionID)
		p, isPosition := PositionOf(key)
		if !known || !isPosition {
			continue // a closed region gives nobody anything
		}
		a.Position = p
		if a.Department == "" {
			a.Department = p.Department
		}
		// The countries are the region's today: one that left the region is
		// no longer the holder's, whatever the appointment says.
		for _, c := range region.Countries {
			if p.Scope == ScopeRegion || slices.Contains(countries, c.ID) {
				a.Countries = append(a.Countries, c)
			}
		}
		a.Working = active && slices.Contains(roles, p.Role)
		a.extras = map[string]bool{}
		for _, x := range extras {
			a.extras[x[1:]] = x[0] == '+'
		}
		s.Appointments = append(s.Appointments, a)
	}
	return rows.Err()
}

// readDirectors adds the Country Directors the region's countries already
// have: a Country Director leads their country by their existing account, so
// they report to the region's RVP without anyone re-entering them.
func (s *Structure) readDirectors(ctx context.Context, q Querier) error {
	held := map[string]bool{}
	for _, a := range s.Appointments {
		if a.Position.Key == CD {
			for _, c := range a.Countries {
				held[c.ID] = true
			}
		}
	}
	regionOf, ids := map[string]Region{}, []string{}
	for _, r := range s.Regions {
		for _, c := range r.Countries {
			if !held[c.ID] {
				regionOf[c.ID] = r
				ids = append(ids, c.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	cd, _ := PositionOf(CD)
	rows, err := q.Query(ctx, `SELECT c.id::text, u.id, COALESCE(sp.id, ''), COALESCE(u.name, ''), COALESCE(u.email, ''), COALESCE(sp.created_at, u.created_at)
 FROM country_registry.country c JOIN "user" u ON u.active_role = $2 AND u.is_active AND u.deleted_at IS NULL AND `+country.AccountIn("u.id", "c.id::text")+`
 LEFT JOIN staff_profile sp ON sp.user_id = u.id AND sp.deleted_at IS NULL WHERE c.id::text = ANY($1) ORDER BY c.name, u.name, u.id`, ids, cd.Role)
	if err != nil {
		return fmt.Errorf("orgstructure: reading the Country Directors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var in string
		a := Appointment{Position: cd, Department: cd.Department, Kind: Substantive, Working: true}
		if err := rows.Scan(&in, &a.UserID, &a.StaffID, &a.Name, &a.Email, &a.StartsOn); err != nil {
			return fmt.Errorf("orgstructure: reading a Country Director: %w", err)
		}
		r := regionOf[in]
		a.RegionID = r.ID
		for _, c := range r.Countries {
			if c.ID == in {
				a.Countries = []Country{c}
			}
		}
		s.Appointments = append(s.Appointments, a)
	}
	return rows.Err()
}

// Region is a region by id.
func (s *Structure) Region(id string) (Region, bool) {
	for _, r := range s.Regions {
		if r.ID == id {
			return r, true
		}
	}
	return Region{}, false
}

// VicePresident is who leads a region today: an acting holder before the
// substantive one they stand in for.
func (s *Structure) VicePresident(regionID string) (Appointment, bool) {
	var found Appointment
	ok := false
	for _, a := range s.Appointments {
		if a.RegionID == regionID && a.Position.Key == RVP && a.Working && (!ok || a.Kind != Substantive) {
			found, ok = a, true
		}
	}
	return found, ok
}

// Reports are a region's direct reports, in the positions' order.
func (s *Structure) Reports(regionID string) []Appointment {
	out := []Appointment{}
	for _, p := range ReportingPositions() {
		for _, a := range s.Appointments {
			if a.RegionID == regionID && a.Position.Key == p.Key {
				out = append(out, a)
			}
		}
	}
	return out
}

// SupervisorOf is a holder's direct supervisor: the one set for them, or the
// region's RVP. "" when the region has none.
func (s *Structure) SupervisorOf(a Appointment) string {
	if a.SupervisorID != "" {
		return a.SupervisorID
	}
	if a.Position.Key == RVP {
		return ""
	}
	if v, ok := s.VicePresident(a.RegionID); ok {
		return v.UserID
	}
	return ""
}

// Weight is a position's weight in its region's performance.
func (s *Structure) Weight(regionID, position string) float64 {
	if w, ok := s.weights[regionID+"/"+position]; ok {
		return w
	}
	return 1
}

// Grants is whether a position holds a permission, an administrator's
// change before the default.
func (s *Structure) Grants(position, permission string) bool {
	if g, ok := s.grants[position][permission]; ok {
		return g
	}
	p, _ := PositionOf(position)
	return slices.Contains(p.Grants, permission)
}

// May is whether a holder has a permission, their own exceptions first.
func (s *Structure) May(a Appointment, permission string) bool {
	if !a.Working {
		return false
	}
	if g, ok := a.extras[permission]; ok {
		return g
	}
	return s.Grants(a.Position.Key, permission)
}

// Access is what one signed-in person may see and do across the regions.
type Access struct {
	Person    auth.Principal
	Structure *Structure
	// Held are the positions the person works in now: theirs, and with the
	// position's role as their active one.
	Held []Appointment
	// Admin manages the organization and reads none of the regions' figures.
	Admin bool
	lent  []Delegation
}

// Resolve is a person's access on a day. It is the one place regional
// access is decided: the position's permission, over the position's
// countries, while the person works in the position's role.
func Resolve(ctx context.Context, q Querier, p auth.Principal, day time.Time) (*Access, error) {
	s, err := Load(ctx, q, day)
	if err != nil {
		return nil, err
	}
	return s.Access(p), nil
}

// Access is a person's access in this structure.
func (s *Structure) Access(p auth.Principal) *Access {
	a := &Access{Person: p, Structure: s, Admin: p.ActiveRole == "Admin"}
	if p.InActingAppointment {
		// The existing acting-in-role desk lends its own pages, not these.
		a.Admin = false
		return a
	}
	for _, x := range s.Appointments {
		if x.UserID == p.UserID && x.Working && x.Position.Role == p.ActiveRole {
			a.Held = append(a.Held, x)
		}
	}
	for _, d := range s.Delegations {
		if d.To == p.UserID {
			a.lent = append(a.lent, d)
		}
	}
	return a
}

// Countries are where the person holds a permission in a region: every
// position's own countries, every country of a region an administrator lets
// them read, and, for lent authority, those of the lender while the lender
// still holds it.
func (a *Access) Countries(regionID, permission string) []Country {
	region, ok := a.Structure.Region(regionID)
	if !ok {
		return nil
	}
	may := map[string]bool{}
	add := func(x Appointment) {
		if x.RegionID == regionID && a.Structure.May(x, permission) {
			for _, c := range x.Countries {
				may[c.ID] = true
			}
		}
	}
	for _, x := range a.Held {
		add(x)
		if slices.Contains(x.Elsewhere, regionID) && x.Position.Scope == ScopeRegion && slices.Contains(elsewhere, permission) && a.Structure.May(x, permission) {
			return slices.Clone(region.Countries)
		}
	}
	for _, d := range a.lent {
		if d.RegionID != regionID || !slices.Contains(d.Permissions, permission) {
			continue
		}
		for _, x := range a.Structure.Appointments {
			if x.UserID == d.From {
				add(x)
			}
		}
	}
	out := []Country{}
	for _, c := range region.Countries {
		if may[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

// May is whether the person holds a permission anywhere in a region. A
// region with no country yet still opens to its holders.
func (a *Access) May(regionID, permission string) bool {
	if (permission == StructureManage || permission == StructureView) && a.Admin {
		return true
	}
	for _, x := range a.Held {
		if x.RegionID == regionID && a.Structure.May(x, permission) {
			return true
		}
	}
	return len(a.Countries(regionID, permission)) > 0
}

// Regions are the regions where the person holds any of the permissions,
// those they are appointed to first.
func (a *Access) Regions(permissions ...string) []Region {
	out := []Region{}
	for _, r := range a.Structure.Regions {
		if slices.ContainsFunc(permissions, func(p string) bool { return a.May(r.ID, p) }) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(x, y Region) int {
		_, here := a.Position(x.ID)
		_, there := a.Position(y.ID)
		switch {
		case here == there:
			return 0
		case here:
			return -1
		}
		return 1
	})
	return out
}

// Position is the position the person works in in a region.
func (a *Access) Position(regionID string) (Appointment, bool) {
	for _, x := range a.Held {
		if x.RegionID == regionID {
			return x, true
		}
	}
	return Appointment{}, false
}

// Reaches is whether a country is in a region the person is appointed to or
// was granted. A country no region holds is nobody's.
func (a *Access) Reaches(code string) bool {
	for _, r := range a.Structure.Regions {
		if !slices.ContainsFunc(r.Countries, func(c Country) bool { return c.Code == code }) {
			continue
		}
		if slices.ContainsFunc(a.Held, func(x Appointment) bool { return x.RegionID == r.ID || slices.Contains(x.Elsewhere, r.ID) }) {
			return true
		}
	}
	return false
}

// Leads is whether the person is the region's RVP today.
func (a *Access) Leads(regionID string) bool {
	v, ok := a.Structure.VicePresident(regionID)
	return ok && v.UserID == a.Person.UserID && slices.ContainsFunc(a.Held, func(x Appointment) bool {
		return x.RegionID == regionID && x.Position.Key == RVP
	})
}

// IDs are countries' registry ids.
func IDs(list []Country) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = c.ID
	}
	return out
}
