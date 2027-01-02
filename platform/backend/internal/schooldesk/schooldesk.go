// Package schooldesk is what people change about a school, saved through Go:
// closing and reopening it, its details, its type, who holds it, and a new
// school (apps.schools and the school views).
package schooldesk

import (
	"fmt"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
)

// Pages that gate the school views.
const (
	profileGate   = "/schools/x"
	directoryGate = "/schools"
)

// noAccess is get_scoped_object_or_404's refusal.
const noAccess = "Access Denied: Your active role or assigned portfolio scope does not permit accessing this record."

var types = desk.Choices{{"champion", "Champion"}, {"client", "Client"}, {"core", "Core"}, {"core_graduate", "Core Graduate"},
	{"core_trained", "Core Trained"}}

// Service makes the saves.
type Service struct {
	visits   *activities.Service
	partners *partneroversight.Service
	notices  *notificationcenter.Writer
	staff    StaffOf
	joins    Joins
}

// New makes the service: visits stops a closing school's work, partners
// takes its hand-overs back.
func New(visits *activities.Service, partners *partneroversight.Service, notices *notificationcenter.Writer, staff StaffOf, joins Joins) *Service {
	return &Service{visits: visits, partners: partners, notices: notices, staff: staff, joins: joins}
}

// Routes are the school paths.
func (s *Service) Routes() []desk.Route {
	const id = `/schools/([^/]+)`
	return append(append(append(setupRoutes(), duplicateRoutes()...), s.championRoutes()...), []desk.Route{
		{Path: "/schools/create-drawer", Gate: directoryGate, Drawer: s.addDrawer, Save: s.add},
		{Path: "/schools/bulk-match-staff", Gate: directoryGate, Drawer: s.matchDrawer, Save: s.matchStaff},
		{Path: "/schools/bulk-transfer-owner", Gate: directoryGate, Drawer: s.bulkTransferDrawer, Save: s.bulkTransfer},
		{Path: "/ownership-transfers", Form: "transfer_district", Save: s.transferDistrict},
		{Path: "/ownership-transfers", Form: "resolve_targets", Save: s.resolveTargets},
		{Path: "/ownership-transfers/transfer-district", Gate: "/ownership-transfers", Drawer: s.districtDrawer, Save: s.transferDistrict},
		{Path: "/ownership-transfers/([^/]+)/reconcile", Gate: "/ownership-transfers", Drawer: s.targetsDrawer, Save: s.resolveTargets},
		{Path: id + "/close-drawer", Gate: profileGate, Drawer: s.closeDrawer, Save: s.close},
		{Path: id + "/close", Gate: profileGate, Drawer: s.closeDrawer, Save: s.close},
		{Path: id + "/reopen", Gate: profileGate, Drawer: s.reopenDrawer, Save: s.reopen},
		{Path: id + "/delete", Gate: profileGate, Roles: []string{"Admin"}, Denied: "Only an Admin can delete schools.", Drawer: s.removeSchoolDrawer, Save: s.removeSchool},
		{Path: id + "/change-type", Gate: directoryGate, Drawer: s.typeDrawer, Save: s.changeType},
		{Path: id + "/edit-drawer", Gate: directoryGate, Drawer: s.editDrawer, Save: s.edit},
		{Path: "/clusters/([^/]+)/schools/([^/]+)/remove", Gate: planningGate, Drawer: s.removeDrawer, Save: s.remove},
		{Path: "/clusters/([^/]+)/(?:edit-drawer|edit)", Gate: planningGate, Drawer: s.clusterDrawer, Save: s.editCluster},
		{Path: "/clusters/([^/]+)/delete", Gate: planningGate, Drawer: s.deleteDrawer, Save: s.deleteCluster},
		{Path: "/clusters/([^/]+)/catchment-drawer", Gate: clusterGate, Drawer: s.serveDrawer, Save: s.serve},
		{Path: "/clusters/([^/]+)/catchment/([^/]+)/end", Gate: clusterGate, Drawer: s.endDrawer, Save: s.endServing},
		{Path: undoPath, Gate: planningGate, Drawer: s.undoDrawer, Save: s.undo},
		{Path: "/planning/undo", Gate: planningGate, Save: s.undo},
		{Path: scoringPath, Gate: scoringPath, Drawer: s.scoreDrawer, Save: s.saveScores},
		{Path: "/clusters/schedule-(?:training|meeting)-drawer", Gate: planningGate, Drawer: s.sessionDrawer, Save: s.scheduleSession, Own: true},
		{Path: "/planning/schedule-modal", Gate: planningGate, Drawer: s.sessionDrawer, Save: s.scheduleSession, Own: true},
		{Path: id + "/add-to-cluster", Gate: directoryGate, Drawer: s.joinDrawer, Save: s.join, Own: true},
		{Path: id + "/take", Gate: directoryGate, Drawer: s.takeDrawer},
		{Path: id + "/transfer-owner", Gate: directoryGate, Drawer: s.transferDrawer, Save: s.transfer},
	}...)
}

// Offer answers the school forms' dependent choices.
func (s *Service) Offer(d *desk.Desk) {
	d.Offer("/schools/sub-counties", directoryGate, func(c *desk.Call, district string) (desk.Choices, error) {
		return c.Pairs(`SELECT id, name FROM sub_county WHERE district_id = $1 ORDER BY name`, district)
	})
	d.Offer("/schools/parishes", directoryGate, func(c *desk.Call, sub string) (desk.Choices, error) {
		return c.Pairs(`SELECT id, name FROM parish WHERE sub_county_id = $1 ORDER BY name`, sub)
	})
	d.Offer("/schools/onboard-clusters", directoryGate, func(c *desk.Call, owner string) (desk.Choices, error) {
		if !mayAdd(c) {
			return nil, desk.Refuse(adding)
		}
		return s.clustersFor(c, owner)
	})
}

// school is the row the saves read.
type school struct {
	ID, Code, Name, Type, Phone, Contact, ContactPhone, Director, Head, Address string
	Region, District, DistrictName, SubCounty, Parish                           string
	Owner, OwnerName, Cluster, Status                                           string
	Enrollment                                                                  *int64
	EnrolledOn                                                                  *time.Time
	Latitude, Longitude                                                         *float64
	CohortYear, CohortNumber                                                    *int64
}

func (s school) closed() bool {
	return s.Status == "temporarily_closed" || s.Status == "permanently_closed"
}

const schoolSQL = `SELECT s.id, s.school_id, s.name, s.school_type, COALESCE(s.school_phone, ''), COALESCE(s.primary_contact_name, ''),
  COALESCE(s.primary_contact_phone, ''), COALESCE(s.director_name, ''), COALESCE(s.headteacher_name, ''), COALESCE(s.shipping_address, ''),
  COALESCE(s.region_id, ''), COALESCE(s.district_id, ''), COALESCE(d.name, ''), COALESCE(s.sub_county_id, ''), COALESCE(s.parish_id, ''),
  COALESCE(s.account_owner_id, ''), COALESCE(s.account_owner_name_raw, ''), COALESCE(s.cluster_id, ''), s.operational_status,
  s.enrollment, s.last_enrollment_date, s.latitude, s.longitude, s.core_cohort_year, s.core_cohort_number
 FROM school s LEFT JOIN district d ON d.id = s.district_id WHERE s.deleted_at IS NULL AND `

// read finds a school by either of its ids; nil when there is none.
func read(c *desk.Call, key string) (*school, error) {
	rows, err := desk.Rows[school](c, schoolSQL+`(s.id = $1 OR s.school_id = $1) ORDER BY (s.id = $1) DESC LIMIT 1`, key)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// open is get_scoped_object_or_404: the school, when this person may see it.
func open(c *desk.Call, key string) (*school, schooldirectory.Scope, error) {
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, scope, err
	}
	sc, err := read(c, key)
	if err != nil {
		return nil, scope, err
	}
	if sc == nil {
		return nil, scope, desk.Refuse("School not found.")
	}
	visible, err := schooldirectory.RecordVisible(c, c.Pool, c.Person, scope, sc.ID, schoolprofile.MayTakeSchools(c.Person.ActiveRole))
	if err != nil {
		return nil, scope, err
	}
	if !visible {
		return nil, scope, desk.Refuse(noAccess)
	}
	return sc, scope, nil
}

// member is a staff member who may hold schools.
type member struct{ ID, User, Name, Role string }

const membersSQL = `SELECT sp.id, u.id, COALESCE(u.name, ''), COALESCE(u.active_role, '') FROM staff_profile sp JOIN "user" u ON u.id = sp.user_id
 WHERE sp.deleted_at IS NULL AND u.roles && ARRAY['CCEO', 'Program Lead']::varchar[]`

// owners are the people a school may be filed under: on the staff, a
// pending invite included (_school_owner_queryset).
func owners(c *desk.Call) ([]member, error) {
	return desk.Rows[member](c, membersSQL+` AND u.deleted_at IS NULL AND u.status IN ('active', 'pending_invited') ORDER BY u.name`)
}

func find(list []member, id string) *member {
	for i := range list {
		if list[i].ID == id {
			return &list[i]
		}
	}
	return nil
}

func options(list []member, sep string) []*screensv1.DrawerOption {
	out := make([]*screensv1.DrawerOption, 0, len(list))
	for _, m := range list {
		label := m.Name + sep + m.Role
		if sep == " (" {
			label += ")"
		}
		out = append(out, &screensv1.DrawerOption{Value: m.ID, Label: label})
	}
	return out
}

func districts(c *desk.Call) (desk.Choices, error) {
	return c.Pairs(`SELECT d.id, d.name || ' (' || COALESCE(r.name, '') || ')' FROM district d LEFT JOIN region r ON r.id = d.region_id ORDER BY d.name`)
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func say(format string, args ...any) string { return fmt.Sprintf(format, args...) }

func orNull(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}
