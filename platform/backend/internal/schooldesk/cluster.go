package schooldesk

import (
	"context"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusteroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	planningGate  = "/planning"
	clusterGate   = "/clusters/x"
	scoringPath   = "/cluster-oversight/scoring"
	mayServe      = "cluster.catchmentManage"
	notServing    = "Only a Country Director or Admin approves the districts a cluster serves."
	notEnding     = "Only a Country Director or Admin changes the districts a cluster serves."
	othersCluster = "That cluster belongs to another staff member. Ask them, or transfer it through the cluster-transfer workflow."
	noCluster     = "Cluster not found"
	oversightOnly = "You have read-only supervisory oversight of this record. Operational planning must be completed by the responsible CCEO."
	updateRefused = "Failed to update cluster: "
)

var defaultCountry = homecountry.Name

var clusterTypes = desk.Choices{{"mixed", "Mixed (default)"}, {"primary", "Primary only"}, {"secondary", "Secondary only"}}

// StaffOf offers a district's staff by user id (clustercreate.Service).
type StaffOf func(ctx context.Context, district string) (desk.Choices, error)

// cluster is the row the saves read.
type cluster struct {
	ID, Name, Type, Leader, Phone, Owner, District, DistrictName, Region, Country, Status string
}

func readCluster(c *desk.Call, id string) (*cluster, error) {
	rows, err := desk.Rows[cluster](c, `SELECT c.id, c.name, c.cluster_type, COALESCE(c.cluster_leader_name, ''), COALESCE(c.cluster_leader_phone, ''),
  TRIM(COALESCE(c.responsible_staff_id, '')), c.district_id, d.name, c.region_id, TRIM(COALESCE(NULLIF(r.country, ''), $2)), c.status
 FROM cluster c JOIN district d ON d.id = c.district_id LEFT JOIN region r ON r.id = d.region_id
 WHERE c.id = $1 AND c.deleted_at IS NULL`, id, defaultCountry)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// holds is whether a cluster is in this person's clusters: their own
// (direct), or any they may see.
func holds(c *desk.Call, scope schooldirectory.Scope, id string, direct bool) (bool, error) {
	args := []any{id}
	where, err := clusterpage.ScopedClusters(c, c.Pool, scope, direct, func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	})
	if err != nil {
		return false, err
	}
	var yes bool
	_, err = c.One(`SELECT EXISTS (SELECT 1 FROM cluster c WHERE c.id = $1 AND c.deleted_at IS NULL AND (`+where+`))`, args, &yes)
	return yes, err
}

// ownCluster is may_edit_cluster_profile: its owner, a country role, or, for
// a cluster nobody owns, someone whose own portfolio it is in. A regional role
// reads its region's clusters and holds none of them.
func ownCluster(c *desk.Call, scope schooldirectory.Scope, k *cluster) (bool, error) {
	if scope.CountryScope {
		return true, nil
	}
	if k.Owner == "" {
		if scope.SummaryOnly || scope.RegionScope {
			return false, nil
		}
		return holds(c, scope, k.ID, true)
	}
	return ownsID(c, k.Owner)
}

// ownsID is whether an owner id, a user's or a staff profile's, is this
// person's (cluster_owner_ids, direct).
func ownsID(c *desk.Call, owner string) (bool, error) {
	if owner == c.Person.UserID || owner == c.Person.StaffProfileID {
		return owner != "", nil
	}
	var yes bool
	_, err := c.One(`SELECT EXISTS (SELECT 1 FROM staff_profile WHERE (user_id = $1 OR id = $2) AND $3 IN (id, user_id))`,
		[]any{c.Person.UserID, c.Person.StaffProfileID, owner}, &yes)
	return yes, err
}

// memberOf is a school that is a live member of the cluster.
type memberOf struct{ ID, Code, Name, Owner, District string }

const membersOfSQL = `SELECT s.id, s.school_id, s.name, COALESCE(s.account_owner_id, ''), COALESCE(s.district_id, '') FROM school s
 WHERE s.cluster_id = $1 AND s.cluster_status = 'clustered' AND s.deleted_at IS NULL
   AND s.operational_status IN ('active', 'reopened') AND s.school_type <> 'champion' ORDER BY s.name, s.id`

// ownerOf is who holds a school, or nil.
func ownerOf(c *desk.Call, id string) (*member, error) {
	if id == "" {
		return nil, nil
	}
	rows, err := desk.Rows[member](c, `SELECT sp.id, COALESCE(u.id, ''), COALESCE(u.name, ''), COALESCE(u.active_role, '') FROM staff_profile sp
 LEFT JOIN "user" u ON u.id = sp.user_id WHERE sp.id = $1`, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// release takes a school out of its cluster.
func (s *Service) release(c *desk.Call, k *cluster, m memberOf) error {
	owner, err := ownerOf(c, m.Owner)
	if err != nil {
		return err
	}
	return s.setCluster(c, member{ID: m.ID, Name: m.Name}, owner, m.District, k.ID, nil, "", "")
}

// leaving is remove_school_from_cluster's checks.
func (s *Service) leaving(c *desk.Call, clusterID, schoolKey string) (*cluster, *memberOf, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, nil, err
	}
	args := []any{schoolKey}
	where := schooldirectory.DirectPortfolio(scope, func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	})
	rows, err := desk.Rows[struct {
		memberOf
		Cluster string
	}](c, `SELECT s.id, s.school_id, s.name, COALESCE(s.account_owner_id, ''), COALESCE(s.district_id, ''), COALESCE(s.cluster_id, '') FROM school s
 WHERE s.deleted_at IS NULL AND (s.id = $1 OR s.school_id = $1) AND (`+where+`) LIMIT 1`, args...)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) == 0 {
		return nil, nil, desk.Refuse("School not found or outside your scope.")
	}
	k, err := readCluster(c, clusterID)
	if err != nil {
		return nil, nil, err
	}
	if k == nil {
		return nil, nil, desk.Refuse(noCluster + ".")
	}
	seen, err := holds(c, scope, k.ID, false)
	if err != nil {
		return nil, nil, err
	}
	direct, err := holds(c, scope, k.ID, true)
	switch {
	case err != nil:
		return nil, nil, err
	case !direct && !seen:
		return nil, nil, desk.Refuse(noCluster + ".")
	case !direct:
		return nil, nil, desk.Refuse(oversightOnly)
	case rows[0].Cluster != k.ID:
		return nil, nil, desk.Refuse("%s", rows[0].Name+" is not in "+k.Name+".")
	}
	return k, &rows[0].memberOf, nil
}

func (s *Service) removeDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	k, m, err := s.leaving(c, c.Args[0], c.Args[1])
	if err != nil {
		return nil, err
	}
	return desk.Confirm("Remove from cluster", m.Name, say("Remove %s from %s? It goes back to unclustered and can join another cluster.", m.Name, k.Name), "Remove school")(c)
}

func (s *Service) remove(c *desk.Call) (desk.Answer, error) {
	k, m, err := s.leaving(c, c.Args[0], c.Args[1])
	if err != nil {
		return desk.Answer{}, err
	}
	if err := s.release(c, k, *m); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: say("Removed %s from the cluster; it is unclustered again.", m.Code), Redirect: "/clusters/" + k.ID}, nil
}

// editable is the cluster, when this person may change it.
func (s *Service) editable(c *desk.Call, refusal string) (*cluster, schooldirectory.Scope, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, scope, err
	}
	k, err := readCluster(c, c.Args[0])
	if err != nil {
		return nil, scope, err
	}
	if k == nil {
		return nil, scope, desk.Refuse(noCluster)
	}
	mine, err := ownCluster(c, scope, k)
	if err != nil {
		return nil, scope, err
	}
	if !mine {
		return nil, scope, desk.Refuse("%s", refusal)
	}
	return k, scope, nil
}

func (s *Service) clusterDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	k, _, err := s.editable(c, "Only the cluster owner can edit this profile.")
	if err != nil {
		return nil, err
	}
	places, err := c.Pairs(`SELECT id, name FROM district ORDER BY name`)
	if err != nil {
		return nil, err
	}
	people, err := s.staff(c, k.District)
	if err != nil {
		return nil, err
	}
	owner := k.Owner
	if owner != "" {
		var id, name, role string
		found, err := c.One(`SELECT u.id, COALESCE(u.name, ''), COALESCE(u.active_role, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE $1 IN (sp.id, sp.user_id) LIMIT 1`, []any{owner}, &id, &name, &role)
		if err != nil {
			return nil, err
		}
		if found {
			owner = id
			if !people.Has(id) {
				people = append(people, [2]string{id, name + " (" + role + ")"})
			}
		}
	}
	subs, err := subCounties(c, k.ID)
	if err != nil {
		return nil, err
	}
	covered, err := desk.Column[string](c, `SELECT sub_county_id FROM cluster_sub_county WHERE cluster_id = $1`, k.ID)
	if err != nil {
		return nil, err
	}
	schools, err := desk.Rows[memberOf](c, membersOfSQL, k.ID)
	if err != nil {
		return nil, err
	}
	district := desk.Select("district_id", "District", k.District, true, places.Options(""))
	district.GetField().ReloadsPath, district.GetField().ReloadsTarget = "/clusters/eligible-staff", "responsible_staff_id"
	covers := desk.Checks("sub_county_ids", "Sub-counties covered", covered, subs)
	covers.GetField().GroupBy = "district_id"
	items := []*desk.Item{
		desk.Input("text", "name", "Cluster name", k.Name, true),
		desk.Select("cluster_type", "Cluster type", k.Type, false, clusterTypes.Options("")),
		district,
		covers,
		desk.Select("responsible_staff_id", "Responsible staff", owner, false, people.Options("-- No Assigned Staff --")),
		desk.Input("text", "cluster_leader_name", "Cluster leader", k.Leader, false),
		desk.Input("tel", "cluster_leader_phone", "Cluster leader phone", k.Phone, false),
	}
	if len(schools) > 0 {
		list, ticked := desk.Choices{}, []string{}
		for _, m := range schools {
			list, ticked = append(list, [2]string{m.ID, m.Name + " · " + m.Code}), append(ticked, m.ID)
		}
		held := desk.Checks("member_school_ids", "Schools in this cluster", ticked, list.Options(""))
		held.GetField().Help = "Untick a school to take it out of the cluster."
		items = append(items, held, desk.Tick("manage_members", "Take out the schools left unticked", true, ""))
	}
	return desk.Form("Edit cluster", k.Name, "Save changes", items...), nil
}

// subCounties are every district's, each with the other cluster that covers
// it (covered_sub_counties).
func subCounties(c *desk.Call, except string) ([]*screensv1.DrawerOption, error) {
	rows, err := desk.Rows[struct{ ID, Name, District, Cluster string }](c, `SELECT sc.id, sc.name, sc.district_id, COALESCE((SELECT MIN(k.name) FROM cluster k
   WHERE k.deleted_at IS NULL AND k.id <> $1 AND k.status IN ('active', 'needs_review') AND (k.sub_county_id = sc.id
    OR EXISTS (SELECT 1 FROM cluster_sub_county x WHERE x.cluster_id = k.id AND x.sub_county_id = sc.id))), '')
 FROM sub_county sc ORDER BY sc.name`, except)
	if err != nil {
		return nil, err
	}
	out := make([]*screensv1.DrawerOption, 0, len(rows))
	for _, r := range rows {
		o := &screensv1.DrawerOption{Value: r.ID, Label: r.Name, Group: r.District}
		if r.Cluster != "" {
			o.Detail = "Also in " + r.Cluster
		}
		out = append(out, o)
	}
	return out, nil
}

func (s *Service) editCluster(c *desk.Call) (desk.Answer, error) {
	v := c.Values
	name, district := v.Text("name"), v.Text("district_id")
	if name == "" || district == "" {
		return desk.Answer{}, desk.Refuse(updateRefused + "missing fields.")
	}
	k, scope, err := s.editable(c, updateRefused+othersCluster)
	if err != nil {
		return desk.Answer{}, err
	}
	var region string
	found, err := c.One(`SELECT region_id FROM district WHERE id = $1`, []any{district}, &region)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse(updateRefused + "Unknown district")
	}
	if district != k.District && !scope.CountryScope {
		var reached bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM school WHERE id = ANY ($1) AND district_id = $2 AND deleted_at IS NULL)`,
			[]any{scope.SchoolIDs, district}, &reached); err != nil {
			return desk.Answer{}, err
		}
		if !reached {
			return desk.Answer{}, desk.Refuse(updateRefused + "District outside your scope")
		}
	}
	subs := []string{}
	for _, id := range v.List("sub_county_ids") {
		if !desk.Among(id, subs...) {
			subs = append(subs, id)
		}
	}
	known, err := desk.Rows[struct{ ID, District string }](c, `SELECT id, district_id FROM sub_county WHERE id = ANY ($1)`, subs)
	if err != nil {
		return desk.Answer{}, err
	}
	kept, rowIDs := []string{}, []string{}
	for _, id := range subs {
		for _, x := range known {
			if x.ID != id {
				continue
			}
			if x.District != district {
				return desk.Answer{}, desk.Refuse(updateRefused + "sub-county does not belong to district")
			}
			kept, rowIDs = append(kept, id), append(rowIDs, cuid.New())
		}
	}
	kind := v.Text("cluster_type")
	if !clusterTypes.Has(kind) {
		kind = "mixed"
	}
	if _, err := c.Exec(`SELECT gateway_desk.save_cluster($1, $2, $3, $4, $5, $6, $7)`, k.ID, map[string]any{
		"name": name, "type": kind, "leader": orNull(v.Text("cluster_leader_name")), "phone": orNull(v.Text("cluster_leader_phone")),
		"owner": orNull(v.Text("responsible_staff_id")), "district": district, "region": region}, kept, rowIDs, cuid.New(), c.Today(), c.Now); err != nil {
		return desk.Answer{}, err
	}
	gone := []string{}
	if v.On("manage_members") {
		schools, err := desk.Rows[memberOf](c, membersOfSQL, k.ID)
		if err != nil {
			return desk.Answer{}, err
		}
		ticked := v.List("member_school_ids")
		for _, m := range schools {
			if desk.Among(m.ID, ticked...) {
				continue
			}
			if _, _, err := s.leaving(c, k.ID, m.ID); err != nil {
				return desk.Answer{}, desk.Refuse("%s", updateRefused+err.Error())
			}
			if err := s.release(c, k, m); err != nil {
				return desk.Answer{}, err
			}
			gone = append(gone, m.Name)
		}
	}
	message := say("Successfully updated cluster '%s'.", name)
	if n := int64(len(gone)); n > 0 {
		message += say(" Removed %d %s: %s.", n, plural(n, "school", "schools"), strings.Join(gone, ", "))
	}
	return desk.Answer{Message: message}, nil
}

// deleteBlock is cluster_delete_block: why the cluster must be kept.
func deleteBlock(c *desk.Call, k *cluster) (string, error) {
	var held, pending int64
	if _, err := c.One(`SELECT COUNT(*) FILTER (WHERE status NOT IN ('planned', 'scheduled', 'rescheduled', 'assigned_to_partner', 'partner_scheduled',
    'awaiting_owner_approval')), COUNT(*) FROM activity WHERE cluster_id = $1 AND deleted_at IS NULL
   AND status NOT IN ('cancelled', 'not_planned', 'deferred')`, []any{k.ID}, &held, &pending); err != nil {
		return "", err
	}
	switch {
	case held > 0:
		return say("%s has held %d %s or training. A cluster with a record of work is kept — move its schools to another cluster instead.",
			k.Name, held, plural(held, "meeting", "meetings")), nil
	case pending > 0:
		return say("%s has %d scheduled meeting or training. Cancel or move it before deleting the cluster.", k.Name, pending), nil
	}
	return "", nil
}

func (s *Service) deletable(c *desk.Call) (*cluster, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	k, err := readCluster(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	if k == nil {
		return nil, desk.Refuse(noCluster)
	}
	if k.Owner != "" && !scope.CountryScope {
		mine, err := ownsID(c, k.Owner)
		if err != nil {
			return nil, err
		}
		if !mine {
			return nil, desk.Refuse(othersCluster)
		}
	}
	block, err := deleteBlock(c, k)
	if err != nil {
		return nil, err
	}
	if block != "" {
		return nil, desk.Refuse("%s", block)
	}
	return k, nil
}

func (s *Service) deleteDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	k, err := s.deletable(c)
	if err != nil {
		return nil, err
	}
	return desk.Confirm("Delete cluster", k.Name, say("Delete %s? Its schools are released and can be added to a new cluster.", k.Name), "Delete cluster")(c)
}

func (s *Service) deleteCluster(c *desk.Call) (desk.Answer, error) {
	k, err := s.deletable(c)
	if err != nil {
		return desk.Answer{}, err
	}
	schools, err := desk.Rows[memberOf](c, membersOfSQL, k.ID)
	if err != nil {
		return desk.Answer{}, err
	}
	for _, m := range schools {
		if err := s.release(c, k, m); err != nil {
			return desk.Answer{}, err
		}
	}
	if _, err := c.Exec(`SELECT gateway_desk.retire_cluster($1, $2)`, k.ID, c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.Audit("cluster.deleted", "cluster", k.ID, map[string]any{"name": k.Name, "schoolsReleased": len(schools)}); err != nil {
		return desk.Answer{}, err
	}
	n := int64(len(schools))
	return desk.Answer{Message: say("Deleted cluster '%s'. %d %s released and ready for a new cluster.", k.Name, n, plural(n, "school", "schools")),
		Redirect: "/clusters"}, nil
}

// served is the cluster whose districts this person may set.
func (s *Service) served(c *desk.Call, refusal string) (*cluster, schooldirectory.Scope, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, scope, err
	}
	if !c.May(mayServe) {
		return nil, scope, desk.Refuse("%s", refusal)
	}
	k, err := readCluster(c, c.Args[0])
	if err != nil {
		return nil, scope, err
	}
	if k == nil {
		return nil, scope, desk.Refuse(noCluster + ".")
	}
	seen, err := holds(c, scope, k.ID, false)
	if err == nil && !seen {
		err = desk.Refuse(noAccess)
	}
	return k, scope, err
}

func (s *Service) serveDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	k, _, err := s.served(c, notServing)
	if err != nil {
		return nil, err
	}
	near, err := c.Pairs(`SELECT d.id, d.name || ' · ' || r.name FROM district d JOIN region r ON r.id = d.region_id
 WHERE r.country = $1 AND d.id <> $2 AND NOT EXISTS (SELECT 1 FROM cluster_service_district x WHERE x.cluster_id = $3 AND x.district_id = d.id AND x.active)
 ORDER BY d.name`, k.Country, k.District, k.ID)
	if err != nil {
		return nil, err
	}
	district := desk.Select("district_id", "Neighbouring district", "", true, near.Options("Select a district"))
	district.GetField().Help = "Districts in the same country the cluster does not already serve."
	return desk.Form("Approve neighbouring district for "+k.Name, "Serves "+k.DistrictName, "Approve district", district,
		desk.Area("reason", "Reason", "", true, 0, "Which border communities it serves, and why"),
		desk.Day("effective_from", "Effective from", c.Today().Format(time.DateOnly), true, ""),
		desk.Day("effective_to", "End date", "", false, "")), nil
}

func (s *Service) serve(c *desk.Call) (desk.Answer, error) {
	k, scope, err := s.served(c, notServing)
	if err != nil {
		return desk.Answer{}, err
	}
	var to *time.Time
	from := c.Today()
	for _, f := range []string{"effective_from", "effective_to"} {
		raw := c.Values.Text(f)
		if raw == "" {
			continue
		}
		day, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			return desk.Answer{}, desk.Refuse("Enter the dates as calendar dates.")
		}
		if f == "effective_from" {
			from = day
		} else {
			to = &day
		}
	}
	reason := c.Values.Text("reason")
	if len([]rune(reason)) < 10 {
		return desk.Answer{}, desk.Refuse("Give the reason this cluster serves the neighbouring district (at least 10 characters).")
	}
	var id, name, country string
	found, err := c.One(`SELECT d.id, d.name, TRIM(COALESCE(NULLIF(r.country, ''), $2)) FROM district d LEFT JOIN region r ON r.id = d.region_id WHERE d.id = $1`,
		[]any{c.Values.Text("district_id"), defaultCountry}, &id, &name, &country)
	switch {
	case err != nil:
		return desk.Answer{}, err
	case !found:
		return desk.Answer{}, desk.Refuse("Choose a district.")
	case id == k.District:
		return desk.Answer{}, desk.Refuse("%s", name+" is already "+k.Name+"'s own district.")
	case country != k.Country:
		return desk.Answer{}, desk.Refuse("%s", say("%s is in %s; %s serves %s. A cluster never serves another country.", name, country, k.Name, k.Country))
	case scope.CountryScope && scope.Country != "" && scope.Country != k.Country:
		return desk.Answer{}, desk.Refuse("That cluster is outside your country.")
	case to != nil && to.Before(from):
		return desk.Answer{}, desk.Refuse("The end date cannot be before the start date.")
	}
	ids := []string{cuid.New(), cuid.New()}
	var made bool
	if _, err := c.One(`SELECT gateway_desk.serve_district($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		[]any{k.ID, id, reason, from, to, ids, c.Person.UserID, c.Today(), c.Now}, &made); err != nil {
		return desk.Answer{}, err
	}
	if !made {
		return desk.Answer{}, desk.Refuse("%s", k.Name+" already serves "+name+".")
	}
	var until any
	if to != nil {
		until = to.Format(time.DateOnly)
	}
	if err := c.AuditRow(desk.Row{Action: "cluster.catchment_approved", Kind: "cluster", ID: k.ID, Reason: reason, Payload: map[string]any{"previous": nil,
		"new": map[string]any{"catchmentId": ids[1], "districtId": id, "districtName": name, "relationship": "neighbouring",
			"effectiveFrom": from.Format(time.DateOnly), "effectiveTo": until}}}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: say("%s now serves %s as a neighbouring district.", k.Name, name), Redirect: "/clusters/" + k.ID}, nil
}

// approval is one district a cluster serves.
type approval struct {
	ID, District, Name, Kind string
	Active                   bool
}

func (s *Service) approved(c *desk.Call) (*cluster, *approval, error) {
	k, _, err := s.served(c, notEnding)
	if err != nil {
		return nil, nil, err
	}
	rows, err := desk.Rows[approval](c, `SELECT x.id, x.district_id, d.name, x.relationship_type, x.active FROM cluster_service_district x
 JOIN district d ON d.id = x.district_id WHERE x.id = $1 AND x.cluster_id = $2`, c.Args[1], k.ID)
	switch {
	case err != nil:
		return nil, nil, err
	case len(rows) == 0 || !rows[0].Active:
		return nil, nil, desk.Refuse("Approved district not found.")
	case rows[0].Kind == "primary":
		return nil, nil, desk.Refuse("A cluster always serves its own district.")
	}
	return k, &rows[0], nil
}

func (s *Service) endDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	k, a, err := s.approved(c)
	if err != nil {
		return nil, err
	}
	return desk.Form(say("End %s approval for %s", a.Name, k.Name), "", "End approval",
		desk.Note(say("No new school from %s can join %s once this ends. Schools already in the cluster stay and are listed for review.", a.Name, k.Name), "warning"),
		desk.Area("reason", "Reason", "", true, 0, "")), nil
}

func (s *Service) endServing(c *desk.Call) (desk.Answer, error) {
	k, a, err := s.approved(c)
	if err != nil {
		return desk.Answer{}, err
	}
	reason := c.Values.Text("reason")
	if reason == "" {
		return desk.Answer{}, desk.Refuse("Give the reason the approval ends.")
	}
	if _, err := c.Exec(`SELECT gateway_desk.end_district($1, $2, $3, $4, $5)`, a.ID, reason, c.Person.UserID, c.Today(), c.Now); err != nil {
		return desk.Answer{}, err
	}
	if err := c.AuditRow(desk.Row{Action: "cluster.catchment_ended", Kind: "cluster", ID: k.ID, Reason: reason,
		Payload: map[string]any{"previous": map[string]any{"catchmentId": a.ID, "districtId": a.District}, "new": nil}}); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: say("%s no longer serves %s. Schools already in the cluster from there are listed for review.", k.Name, a.Name),
		Redirect: "/clusters/" + k.ID}, nil
}

// weights are the scores in force: the newest row, else the defaults.
func weights(c *desk.Call) (map[string]map[string]float64, map[string]float64, error) {
	stored := map[string]map[string]float64{}
	var health, impact, teacher, leader, maturity map[string]float64
	if _, err := c.One(`SELECT health_weights, impact_weights, teacher_weights, leader_weights, maturity_rules FROM cluster_score_setting ORDER BY created_at DESC LIMIT 1`,
		nil, &health, &impact, &teacher, &leader, &maturity); err != nil {
		return nil, nil, err
	}
	for key, m := range map[string]map[string]float64{"health": health, "impact": impact, "teacher": teacher, "leader": leader} {
		stored[key] = m
	}
	return stored, maturity, nil
}

func (s *Service) scoreDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	stored, maturity, err := weights(c)
	if err != nil {
		return nil, err
	}
	number := func(name string, p clusteroversight.WeightedPart, at map[string]float64) *desk.Item {
		v, ok := at[p.Key]
		if !ok {
			v = p.Default
		}
		item := desk.Input("number", name, p.Label, strconv.FormatFloat(v, 'f', -1, 64), true)
		low, step, f := 0.0, 0.1, item.GetField()
		f.Min, f.Step, f.Help = &low, &step, "Default "+strconv.FormatFloat(p.Default, 'f', -1, 64)
		return item
	}
	items := []*desk.Item{}
	for _, score := range clusteroversight.WeightedScores() {
		items = append(items, desk.Heading(score.Title))
		for _, p := range score.Parts {
			items = append(items, number(score.Key+"__"+p.Key, p, stored[score.Key]))
		}
	}
	items = append(items, desk.Heading("Maturity Thresholds"))
	for _, p := range clusteroversight.MaturityRules() {
		items = append(items, number("maturity__"+p.Key, p, maturity))
	}
	items = append(items, desk.Input("text", "note", "Why they changed", "", false))
	return desk.Form("Change the weights", "A part's share is its weight over the total.", "Save weights", items...), nil
}

func (s *Service) saveScores(c *desk.Call) (desk.Answer, error) {
	set := map[string]map[string]float64{}
	for _, score := range clusteroversight.WeightedScores() {
		w, total := map[string]float64{}, 0.0
		for _, p := range score.Parts {
			w[p.Key] = p.Default
			if v, err := strconv.ParseFloat(c.Values.Text(score.Key+"__"+p.Key), 64); err == nil {
				w[p.Key] = max(0, v)
			}
			total += w[p.Key]
		}
		if total == 0 {
			return desk.Answer{}, desk.Refuse("%s", score.Title+" needs at least one part with a weight.")
		}
		set[score.Key] = w
	}
	maturity := map[string]float64{}
	for _, p := range clusteroversight.MaturityRules() {
		v, err := strconv.ParseFloat(c.Values.Text("maturity__"+p.Key), 64)
		if err != nil {
			return desk.Answer{}, desk.Refuse("%s", p.Label+" must be a number.")
		}
		maturity[p.Key] = max(0, v)
	}
	if _, err := c.Exec(`INSERT INTO cluster_score_setting (id, created_at, updated_at, health_weights, impact_weights, teacher_weights, leader_weights, maturity_rules, set_by, note)
 VALUES ($1, $2, $2, $3, $4, $5, $6, $7, $8, $9)`, cuid.New(), c.Now, set["health"], set["impact"], set["teacher"], set["leader"], maturity,
		c.Person.UserID, c.Values.Text("note")); err != nil {
		return desk.Answer{}, err
	}
	return desk.Answer{Message: "Weights saved. Every cluster's scores now use them.", Redirect: scoringPath}, nil
}
