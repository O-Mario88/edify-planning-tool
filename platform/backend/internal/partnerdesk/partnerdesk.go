// Package partnerdesk saves the partner actions that belong to no partner's
// own profile: an organisation added, an unscheduled hand-over the partner
// gives back, and what staff decide about it (apps.partners.services.onboard,
// return_assignment and resolve_returned_assignment).
package partnerdesk

import (
	"errors"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/notificationcenter"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partneroversight"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectmonitoring"
	"slices"
	"unicode/utf8"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerassigned"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/partnerprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/rbac"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/stafflogs"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

const (
	createPath    = "/partners/create"
	usersPath     = "/admin-panel/users"
	createRefusal = "Only an Admin, Country Director or Impact Assessment can add partner organisations."
	createGrant   = "partnerOrganisation.create"

	returned      = "returned_to_staff"
	reasonAtLeast = 10
	reasonAtMost  = 300
)

// waiting are the hand-overs no day has been given to (UNSCHEDULED_STATUSES).
var waiting = []string{"assigned", "pending_scheduling"}

// reasons is PartnerReturnReason.
var reasons = desk.Choices{{"schedule_conflict", "Schedule conflict"}, {"distance", "Distance or travel constraint"},
	{"school_unavailable", "School unavailable"}, {"capacity", "Insufficient capacity"},
	{"out_of_scope", "Assignment outside agreed scope"}, {"duplicate", "Duplicate assignment"},
	{"incorrect_details", "Incorrect school or activity"}, {"safety", "Safety or access concern"},
	{"other", "Other"}}

// Service saves them.
type Service struct {
	Work     *partneroversight.Service
	Plans    *activities.Service
	Notices  *notificationcenter.Writer
	Projects *projectcapacity.Service
}

// Routes are its actions.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		// The organisation's form is the page drawer Go already draws.
		{Path: createPath, Gate: "/partners", Save: s.create},
		{Path: "/partner/assignments/([^/]+)/return-drawer", Gate: partnerassigned.PortalActivitiesPath, Drawer: s.returnDrawer, Save: s.giveBack},
		{Path: partneroversight.ResolvePath, Gate: partneroversight.Path, Drawer: s.resolveDrawer(s.inScope), Save: s.resolve(s.inScope)},
		{Path: projectmonitoring.ResolvePath, Gate: projectmonitoring.Path, Drawer: s.resolveDrawer(s.coordinated), Save: s.resolve(s.coordinated)},
		{Path: projectmonitoring.WithdrawPath, Gate: projectmonitoring.Path, Drawer: s.withdrawDrawer, Save: s.withdraw, Own: true},
	}
}

func (s *Service) create(c *desk.Call) (desk.Answer, error) {
	if !c.May(createGrant) {
		return desk.Answer{}, desk.Refuse(createRefusal)
	}
	made, err := partnerprofile.Onboard(c, c.Tx(), c.Q, c.Person, c.Values, c.Now)
	var refused *partnerprofile.Refused
	if errors.As(err, &refused) {
		return desk.Answer{}, desk.Refuse("%s", refused.Message)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	regions := make([]any, len(made.Regions))
	for i, r := range made.Regions {
		regions[i] = r
	}
	var region any
	if made.Region != "" {
		region = made.Region
	}
	if err := c.Audit("partner.created", "partner", made.ID, map[string]any{"previous": nil, "new": map[string]any{
		"name": made.Name, "email": made.Email, "region": region, "regions": regions, "userSetupStatus": "pending"}}); err != nil {
		return desk.Answer{}, err
	}
	said := "Partner organisation '" + made.Name + "' added. "
	manages := c.May(rbac.PartnerUserManage) && c.May(rbac.UserManage)
	if !manages {
		admins, err := desk.Column[string](c, `SELECT id FROM "user" WHERE roles @> ARRAY['Admin']::varchar[] AND is_active AND deleted_at IS NULL ORDER BY id`)
		if err != nil {
			return desk.Answer{}, err
		}
		if err := c.Trigger(desk.Notice{Event: "partner_user_setup_required", Category: "partner", Priority: "high",
			Title: "Configure Partner Users", Kind: "partner", ID: made.ID,
			Body: c.Person.Name + " added the partner organisation " + made.Name + ". Its sign-in accounts have not been set up."}, admins...); err != nil {
			return desk.Answer{}, err
		}
	}
	if manages && c.Opens(usersPath) {
		return desk.Answer{Message: said + "Activate it when it is ready for work, and set up its login.", Redirect: usersPath}, nil
	}
	return desk.Answer{Message: said + "A user administrator has been asked to set up its logins.", Redirect: "/partners/" + made.ID}, nil
}

// handOver is one of the partner's own hand-overs.
type handOver struct {
	ID, Status, Partner                         string
	School, SchoolName, Cluster, ClusterName    *string
	Course, Item, Focus, Assigner, ScheduledFor *string
}

// ours reads the hand-over when it is the reader's organisation's.
func ours(c *desk.Call, lock string) (*handOver, error) {
	partners, err := partnerassigned.PartnerIDs(c, c.Q, c.Person)
	if err != nil {
		return nil, err
	}
	if len(partners) == 0 {
		return nil, desk.Refuse("Only a partner user may return an assignment.")
	}
	rows, err := desk.Rows[handOver](c, `SELECT a.id, a.status, a.partner_id, a.school_id, s.name, a.cluster_id, k.name, t.display_name, i.display_name,
  a.focus_intervention, a.assigning_staff_id, a.scheduled_activity_id
FROM partner_assignment a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster k ON k.id = a.cluster_id
LEFT JOIN activity_catalogue_item t ON t.id = a.training_course_id LEFT JOIN activity_catalogue_item i ON i.id = a.catalogue_item_id
WHERE a.id = $1 AND a.partner_id = ANY($2)`+lock, c.Args[0], partners)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, desk.Refuse("Assignment not found.")
	}
	return &rows[0], nil
}

func first(words ...*string) string {
	for _, w := range words {
		if w != nil && *w != "" {
			return *w
		}
	}
	return ""
}

func (s *Service) returnDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	h, err := ours(c, "")
	if err != nil {
		return nil, err
	}
	if !slices.Contains(waiting, h.Status) {
		return nil, desk.Refuse(alreadyDated)
	}
	place := first(h.SchoolName, h.ClusterName)
	if place == "" {
		place = "this assignment"
	}
	work := first(h.Course, h.Item)
	if work == "" {
		work = "Approved Activity choice"
	}
	if h.Focus != nil && *h.Focus != "" {
		work += " · " + stafflogs.StatusLabel(*h.Focus)
	}
	most := int32(reasonAtMost)
	return desk.Form("Return "+place, "", "Return to staff",
		desk.Line(work+" goes back to the staff member who assigned it. No activity or cost is created."),
		desk.Select("reason_category", "Reason", "", true, reasons.Options("Select a reason…")),
		desk.Field(&desk.F{Name: "reason", Label: "Brief explanation", Kind: "textarea", Required: true, MaxLength: &most,
			Placeholder: "For example: distance, schedule conflict or school unavailable.",
			Help:        "At least 10 characters."}),
	), nil
}

const alreadyDated = "This assignment has already been scheduled. Use Reschedule or request release instead of returning it."

func (s *Service) giveBack(c *desk.Call) (desk.Answer, error) {
	category, reason := c.Values.Text("reason_category"), c.Values.Text("reason")
	partners, err := partnerassigned.PartnerIDs(c, c.Q, c.Person)
	if err != nil {
		return desk.Answer{}, err
	}
	switch size := utf8.RuneCountInString(reason); {
	case len(partners) == 0:
		return desk.Answer{}, desk.Refuse("Only a partner user may return an assignment.")
	case !reasons.Has(category):
		return desk.Answer{}, desk.Refuse("Choose a reason category.")
	case size < reasonAtLeast:
		return desk.Answer{}, desk.Refuse("Explain briefly why you cannot take this assignment (at least %d characters).", reasonAtLeast)
	case size > reasonAtMost:
		return desk.Answer{}, desk.Refuse("Keep the explanation under %d characters.", reasonAtMost)
	}
	h, err := ours(c, " FOR UPDATE OF a")
	if err != nil {
		return desk.Answer{}, err
	}
	place := first(h.SchoolName, h.ClusterName)
	if place == "" {
		place = "an assignment"
	}
	done := desk.Answer{Message: "Returned to staff: " + place + ".", Redirect: partnerassigned.SchoolsPath}
	if h.Status == returned {
		return done, nil // a second tap on a slow connection
	}
	if !slices.Contains(waiting, h.Status) {
		return desk.Answer{}, desk.Refuse(alreadyDated)
	}
	held, err := visitgate.HeldSlots(c, c.Q, schoolprofile.GateRules(), []string{h.ID})
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`UPDATE partner_assignment SET status = $2, return_reason_category = $3, return_reason = $4, returned_at = $5, returned_by = $6,
  updated_at = $5 WHERE id = $1`, h.ID, returned, category, reason, c.Now, c.Person.UserID); err != nil {
		return desk.Answer{}, err
	}
	if slot, ok := held[h.ID]; ok && h.ScheduledFor == nil {
		if err := visitgate.ReleaseSlot(c, c.Tx(), h.ID, slot, "", c.Now); err != nil {
			return desk.Answer{}, err
		}
	}
	if err := c.Audit("partner.assignment_returned", "PartnerAssignment", h.ID, map[string]any{"partner_id": h.Partner, "school_id": h.School,
		"cluster_id": h.Cluster, "reason_category": category, "reason": reason}); err != nil {
		return desk.Answer{}, err
	}
	// The partner's own "new assignment" notice is answered by the return.
	if err := c.Settle("partner_scheduled_activity", "partner_assignment", h.ID); err != nil {
		return desk.Answer{}, err
	}
	// An EdTech program's hand-over comes from the Project Coordinator: the
	// school's own CCEO sees why it came back as well.
	officers, err := desk.Column[string](c, `SELECT o.user_id FROM partner_assignment a JOIN edtech.program g ON g.project_id = a.project_id JOIN school s ON s.id = a.school_id
 JOIN staff_profile o ON o.id = s.account_owner_id JOIN "user" u ON u.id = o.user_id AND u.is_active WHERE a.id = $1 AND o.user_id IS DISTINCT FROM $2`, h.ID, h.Assigner)
	if err != nil {
		return desk.Answer{}, err
	}
	if len(officers) > 0 {
		c.Tells(desk.Notice{Event: "edtech.programs", Category: "planning", Priority: "normal", Title: "A partner returned a school",
			Body: c.Person.Name + " returned " + place + ": " + reasons.Label(category) + ". " + reason, Kind: "edtech_programs", Sender: c.Person.UserID}, officers...)
	}
	if h.Assigner == nil || *h.Assigner == "" {
		return done, nil
	}
	return done, c.Trigger(desk.Notice{Event: "partner_assignment_returned", Category: "partner", Priority: "high", Title: "A partner returned an assignment",
		Body: c.Person.Name + " returned " + place + " — " + reasons.Label(category) + ". " + reason,
		Kind: "partner_assignment", ID: h.ID}, *h.Assigner)
}
