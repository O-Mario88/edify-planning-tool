package admindesk

import (
	"cmp"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/adminpanel"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
)

// Geographical Location Setup: a district added or classified for daily
// visit costing, and the Secondary District Groups
// (admin_region_district_setup_view, geography.services).

const (
	secondary   = "secondary"
	approved    = "approved"
	longestName = 255

	noDistrict = "District not found."
	noGroup    = "Secondary district group not found."
)

func geographyRoutes() []desk.Route {
	const at, district, group = adminpanel.GeographyPath, adminpanel.GeographyPath + "/districts/([^/]+)", adminpanel.GeographyPath + "/groups/([^/]+)"
	of := func(path string, drawer func(*desk.Call) (*screensv1.PageDrawer, error), save func(*desk.Call) (desk.Answer, error)) desk.Route {
		return desk.Route{Path: path, Gate: at, Drawer: drawer, Save: save}
	}
	routes := []desk.Route{
		{Path: at, Form: adminpanel.NewDistrictForm, Gate: at, Save: addDistrict},
		{Path: at, Form: adminpanel.NewGroupForm, Gate: at, Save: addGroup},
		of(at+"/new-group", newGroupDrawer, addGroup),
		of(district+"/classify", classifyDrawer, classify),
		of(group+"/add", memberDrawer, addMember),
		of(group+"/remove", leaveDrawer, removeMember),
		of(group+"/approve", approveDrawer, approveGroup),
	}
	if !homecountry.IsUganda() {
		for _, l := range placeLevels {
			routes = append(routes, desk.Route{Path: at, Form: l.form, Gate: at, Save: l.add})
		}
	}
	return routes
}

func unique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func addDistrict(c *desk.Call) (desk.Answer, error) {
	name, id := c.Values.Text("district_name"), c.Values.Text("region_id")
	if name == "" || id == "" {
		return desk.Answer{}, desk.Refuse("Give the district a name and choose its region.")
	}
	if utf8.RuneCountInString(name) > longestName {
		return desk.Answer{}, desk.Refuse("Use a name of at most %d characters.", longestName)
	}
	var region string
	if found, err := c.One(`SELECT name FROM region WHERE id = $1`, []any{id}, &region); err != nil {
		return desk.Answer{}, err
	} else if !found {
		return desk.Answer{}, desk.Refuse("Choose a region from the list.")
	}
	if !homecountry.IsUganda() {
		if err := districtFree(c, name); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`INSERT INTO district (id, created_at, updated_at, name, region_id) VALUES ($1, $2, $2, $3, $4)`, cuid.New(), c.Now, name, id); err != nil {
		if unique(err) {
			return desk.Answer{}, desk.Refuse("%s already has a district named '%s'.", region, name)
		}
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Successfully created district '" + name + "' inside region '" + region + "'."}, nil
}

type district struct{ ID, Name, Kind string }

func districtOf(c *desk.Call, id string) (district, error) {
	rows, err := desk.Rows[district](c, `SELECT id, name, COALESCE(district_type, '') FROM district WHERE id = $1`, id)
	if err != nil {
		return district{}, err
	}
	if len(rows) == 0 {
		return district{}, desk.Refuse(noDistrict)
	}
	return rows[0], nil
}

var districtKinds = desk.Choices{{"primary", "Primary"}, {secondary, "Secondary"}}

func classifyDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	d, err := districtOf(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	return desk.Form("Classify "+d.Name, "", "Save",
		desk.Line("A day of school visits in a secondary district carries accommodation and an overnight dinner in its shared cost. Staff cannot schedule visits in a district that is not classified."),
		desk.Select("district_type", "District type", d.Kind, true, districtKinds.Options("Choose a type"))), nil
}

func classify(c *desk.Call) (desk.Answer, error) {
	d, err := districtOf(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	kind := c.Values.Text("district_type")
	if !districtKinds.Has(kind) {
		return desk.Answer{}, desk.Refuse("Choose Primary or Secondary.")
	}
	if _, err := c.Exec(`UPDATE district SET district_type = $2, updated_at = $3 WHERE id = $1`, d.ID, kind, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "'" + d.Name + "' classified as " + kind + "."}, nil
}

func newGroupDrawer(*desk.Call) (*screensv1.PageDrawer, error) {
	return desk.Form("New Secondary District Group", "", "Create Group", desk.Input("text", "group_name", "Group name", "", true)), nil
}

func addGroup(c *desk.Call) (desk.Answer, error) {
	name := c.Values.Text("group_name")
	if name == "" {
		return desk.Answer{}, desk.Refuse("Give the group a name.")
	}
	if utf8.RuneCountInString(name) > longestName {
		return desk.Answer{}, desk.Refuse("Use a name of at most %d characters.", longestName)
	}
	if _, err := c.Exec(`INSERT INTO secondary_district_group (id, created_at, updated_at, name, status) VALUES ($1, $2, $2, $3, 'draft')
 ON CONFLICT (name) DO NOTHING`, cuid.New(), c.Now, name); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Secondary District Group '" + name + "' created."}, nil
}

type group struct{ ID, Name, Status string }

func groupOf(c *desk.Call) (group, error) {
	lock := ""
	if c.Tx() != nil {
		lock = " FOR UPDATE"
	}
	rows, err := desk.Rows[group](c, `SELECT id, name, status FROM secondary_district_group WHERE id = $1`+lock, c.Args[0])
	if err != nil {
		return group{}, err
	}
	if len(rows) == 0 {
		return group{}, desk.Refuse(noGroup)
	}
	return rows[0], nil
}

func memberDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	g, err := groupOf(c)
	if err != nil {
		return nil, err
	}
	left, err := c.Pairs(`SELECT id, name FROM district d WHERE district_type = 'secondary'
  AND NOT EXISTS (SELECT 1 FROM secondary_district_group_member m WHERE m.group_id = $1 AND m.district_id = d.id) ORDER BY name, id`, g.ID)
	if err != nil {
		return nil, err
	}
	title := "Add a district to " + g.Name
	if len(left) == 0 {
		return desk.Informs(title, "", desk.Line("Every district classified as secondary is in this group already. Classify another district as secondary first.")), nil
	}
	return desk.Form(title, "", "Add", desk.Select("district_id", "Secondary district", "", true, left.Options("Add secondary district..."))), nil
}

func addMember(c *desk.Call) (desk.Answer, error) {
	g, err := groupOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	d, err := districtOf(c, c.Values.Text("district_id"))
	if err != nil {
		return desk.Answer{}, err
	}
	if d.Kind != secondary {
		return desk.Answer{}, desk.Refuse("'%s' is not classified as secondary. Classify it first.", d.Name)
	}
	if _, err := c.Exec(`INSERT INTO secondary_district_group_member (id, created_at, updated_at, district_id, group_id) VALUES ($1, $2, $2, $3, $4)
 ON CONFLICT (group_id, district_id) DO NOTHING`, cuid.New(), c.Now, d.ID, g.ID); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Added '" + d.Name + "' to '" + g.Name + "'."}, nil
}

func membersOf(c *desk.Call, id string) (desk.Choices, error) {
	return c.Pairs(`SELECT m.id, d.name FROM secondary_district_group_member m JOIN district d ON d.id = m.district_id WHERE m.group_id = $1 ORDER BY d.name, m.id`, id)
}

func leaveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	g, err := groupOf(c)
	if err != nil {
		return nil, err
	}
	in, err := membersOf(c, g.ID)
	if err != nil {
		return nil, err
	}
	title := "Remove a district from " + g.Name
	if len(in) == 0 {
		return desk.Informs(title, "", desk.Line("No districts added yet.")), nil
	}
	return desk.Form(title, "", "Remove", desk.Select("member_id", "District", "", true, in.Options("Choose a district"))), nil
}

func removeMember(c *desk.Call) (desk.Answer, error) {
	g, err := groupOf(c)
	if err != nil {
		return desk.Answer{}, err
	}
	in, err := membersOf(c, g.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	i := slices.IndexFunc(in, func(m [2]string) bool { return m[0] == c.Values.Text("member_id") })
	if i < 0 {
		return desk.Answer{}, desk.Refuse("Choose a district of this group.")
	}
	if _, err := c.Exec(`DELETE FROM secondary_district_group_member WHERE id = $1`, in[i][0]); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Removed '" + in[i][1] + "' from '" + g.Name + "'."}, nil
}

// approvable is the group and how many districts it has, while it may still
// be approved.
func approvable(c *desk.Call) (group, int, error) {
	g, err := groupOf(c)
	if err != nil {
		return g, 0, err
	}
	in, err := membersOf(c, g.ID)
	switch {
	case err != nil:
		return g, 0, err
	case g.Status == approved:
		return g, 0, desk.Refuse("This secondary district group is already approved.")
	case len(in) == 0:
		return g, 0, desk.Refuse("Add at least one secondary district before approval.")
	}
	return g, len(in), nil
}

func approveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	g, _, err := approvable(c)
	if err != nil {
		return nil, err
	}
	return desk.Form("Approve "+g.Name, "", "Approve", desk.Line("The group is approved as a name for this route. It never limits which districts share a day.")), nil
}

func approveGroup(c *desk.Call) (desk.Answer, error) {
	g, members, err := approvable(c)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE secondary_district_group SET status = 'approved', approved_by = $2, approved_at = $3, updated_at = $3 WHERE id = $1`, g.ID, c.Person.UserID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "'" + g.Name + "' approved."},
		c.Audit("geography.secondary_group_approved", "SecondaryDistrictGroup", g.ID, map[string]any{"name": g.Name, "memberCount": members})
}

// drawGeography puts the controls on the page: every district with its type,
// and every group with its own menu, in place of the lists that only read.
func drawGeography(d *desk.Desk) {
	d.Draw(adminpanel.GeographyPath, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		type row struct{ ID, Region, Name, Kind, Subs string }
		districts, err := desk.Rows[row](c, `SELECT d.id, r.name, d.name, COALESCE(d.district_type, ''),
  COALESCE((SELECT string_agg(s.name, ', ' ORDER BY s.name) FROM sub_county s WHERE $1 AND s.district_id = d.id), '')
FROM district d JOIN region r ON r.id = d.region_id ORDER BY r.name, r.id, d.name, d.id`, !homecountry.IsUganda())
		if err != nil {
			return err
		}
		type line struct{ ID, Name, Status, Members string }
		groups, err := desk.Rows[line](c, `SELECT g.id, g.name, g.status, COALESCE(string_agg(d.name, ', ' ORDER BY d.name), '') FROM secondary_district_group g
  LEFT JOIN secondary_district_group_member m ON m.group_id = g.id LEFT JOIN district d ON d.id = m.district_id GROUP BY g.id, g.name, g.status ORDER BY g.name, g.id`)
		if err != nil {
			return err
		}
		byRegion := &screensv1.PageTable{Title: adminpanel.DistrictsTitle, Columns: columns("Region", "District", "Type", "Actions")}
		for _, x := range districts {
			kind := "Unclassified"
			if i := slices.IndexFunc(districtKinds, func(k [2]string) bool { return k[0] == x.Kind }); i >= 0 {
				kind = districtKinds[i][1]
			}
			cells := []string{x.Region, x.Name, kind}
			if !homecountry.IsUganda() {
				cells = []string{x.Region, x.Name, cmp.Or(x.Subs, "None yet"), kind}
			}
			byRegion.Rows = append(byRegion.Rows, tableRow([]*screensv1.PageAction{desk.Menu("Classify", adminpanel.GeographyPath+"/districts/"+x.ID+"/classify")}, cells...))
		}
		if !homecountry.IsUganda() {
			if err := inCountrysWords(c, byRegion); err != nil {
				return err
			}
		}
		named := &screensv1.PageTable{Title: "Secondary District Groups", Columns: columns("Group", "Status", "Districts", "Actions")}
		for _, g := range groups {
			at, state := adminpanel.GeographyPath+"/groups/"+g.ID, "Draft"
			menu := []*screensv1.PageAction{desk.Menu("Add a district", at+"/add")}
			if g.Members != "" {
				menu = append(menu, desk.Menu("Remove a district", at+"/remove"))
			}
			if g.Status == approved {
				state = "Approved"
			} else if g.Members != "" {
				menu = append(menu, desk.Menu("Approve", at+"/approve"))
			}
			if g.Members == "" {
				g.Members = "No districts added yet."
			}
			named.Rows = append(named.Rows, tableRow(menu, g.Name, state, g.Members))
		}
		for i, b := range page.GetBlocks() {
			switch title := b.GetPanel().GetTitle(); {
			case title == adminpanel.DistrictsTitle && len(byRegion.Rows) > 0:
				page.Blocks[i] = &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: byRegion}}
			case title == named.Title && len(named.Rows) > 0:
				page.Blocks[i] = &screensv1.PageBlock{Kind: &screensv1.PageBlock_Table{Table: named}}
				page.Header.Actions = append(page.Header.Actions, desk.Button("Create Group", adminpanel.GeographyPath+"/new-group", false))
			}
		}
		return nil
	})
}

func columns(names ...string) []*screensv1.PageColumn {
	var out []*screensv1.PageColumn
	for i, n := range names {
		out = append(out, &screensv1.PageColumn{Label: n, Numeric: i == len(names)-1})
	}
	return out
}

func tableRow(menu []*screensv1.PageAction, cells ...string) *screensv1.PageRow {
	r := &screensv1.PageRow{}
	for _, c := range cells {
		r.Cells = append(r.Cells, &screensv1.PageCell{Text: c})
	}
	r.Cells = append(r.Cells, &screensv1.PageCell{Actions: menu})
	return r
}
