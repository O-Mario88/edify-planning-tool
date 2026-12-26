// Package plandesk is what a person changes about one planned activity from
// My Plan, saved through Go: its Edit drawer and the schools a cluster
// session invites (apps.activities.editing, apps.activities.invite_school).
package plandesk

import (
	"errors"
	"regexp"
	"slices"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clustermembership"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/myplan"
)

const planGate = "/my-plan"

const (
	lockedReason = "Already carried out, so it can no longer be edited."
	notYours     = "This activity is not yours to edit, or it is no longer a scheduled plan."
	dayReason    = "Give the reason the date is changing."
	editPrefix   = activities.EditErrorTitle
)

// Service makes the saves.
type Service struct {
	Plans *activities.Service
	Joins *clustermembership.Service
}

// Routes are the plan paths.
func (s *Service) Routes() []desk.Route {
	const id = `/my-plan/([A-Za-z0-9]{1,30})`
	return []desk.Route{
		{Path: id + "/(?:edit-drawer|edit)", Gate: planGate, Drawer: s.editDrawer, Save: s.edit, Own: true},
		{Path: id + "/invite-school", Gate: planGate, Drawer: s.inviteDrawer, Save: s.invite},
	}
}

// plan is the activity as the Edit drawer reads it.
type plan struct {
	ID, Kind, Status, Name, Where, Cluster, ClusterName, Holder string
	Delivery, Purpose, Outcome, Facilitator, Pair               string
	Day, End                                                    *time.Time
	Session                                                     bool
}

var (
	editable = []string{"planned", "scheduled", "rescheduled", "in_progress", "completion_started"}
	executed = []string{"evidence_uploaded", "evidence_accepted", "salesforce_id_required", "submitted_to_pl", "awaiting_ia_verification",
		"ia_verified", "accountant_confirmed", "completed", "closed"}
)

// read is edit_state: the plan when the reader may edit it, else why not.
func (s *Service) read(c *desk.Call, id string) (*plan, error) {
	var a plan
	found, err := c.One(`SELECT a.id, a.activity_type, COALESCE(a.status, ''), COALESCE(NULLIF(a.activity_name_snapshot, ''), ''), COALESCE(s.name, k.name, ''),
  COALESCE(a.cluster_id, ''), COALESCE(k.name, ''), COALESCE(k.responsible_staff_id, ''), COALESCE(a.delivery_type, ''),
  COALESCE(a.activity_purpose_text, ''), COALESCE(a.expected_outcome, ''), COALESCE(a.facilitating_partner_id, ''),
  COALESCE(a.paired_school_visit_id, (SELECT o.id FROM activity o WHERE o.paired_school_visit_id = a.id AND o.deleted_at IS NULL LIMIT 1), ''),
  COALESCE(a.planned_date, (a.scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date), a.end_date, a.cluster_id IS NOT NULL AND a.school_id IS NULL
 FROM activity a LEFT JOIN school s ON s.id = a.school_id LEFT JOIN cluster k ON k.id = a.cluster_id
 WHERE a.id = $1 AND a.deleted_at IS NULL`, []any{id}, &a.ID, &a.Kind, &a.Status, &a.Name, &a.Where, &a.Cluster, &a.ClusterName, &a.Holder,
		&a.Delivery, &a.Purpose, &a.Outcome, &a.Facilitator, &a.Pair, &a.Day, &a.End, &a.Session)
	switch {
	case err != nil:
		return nil, err
	case !found:
		return nil, desk.Refuse(desk.NoPage)
	}
	if a.Name == "" {
		a.Name = myplan.TypeLabel(a.Kind)
	}
	if a.Delivery == "partner" || !slices.Contains(editable, a.Status) && !slices.Contains(executed, a.Status) {
		return nil, desk.Refuse(notYours)
	}
	var no *activities.Refusal
	switch err := s.Plans.MayChangePlan(c, c.Person, id); {
	case errors.As(err, &no), errors.Is(err, activities.ErrHandOn):
		return nil, desk.Refuse(notYours)
	case err != nil:
		return nil, err
	}
	if slices.Contains(executed, a.Status) {
		return nil, desk.Refuse(lockedReason)
	}
	return &a, nil
}

type member struct {
	ID, Name, Code string
	Invited        bool
}

// members are the cluster's active schools, and whether the session invites
// each.
func members(c *desk.Call, a *plan) ([]member, error) {
	return desk.Rows[member](c, `SELECT s.id, s.name, s.school_id, EXISTS (SELECT 1 FROM cluster_activity_attendance x
   WHERE x.activity_id = $2 AND x.school_id = s.id AND x.invited) FROM school s
 WHERE s.cluster_id = $1 AND s.deleted_at IS NULL AND s.operational_status IN ('active', 'reopened') ORDER BY s.name, s.id`, a.Cluster, a.ID)
}

func isoOf(day *time.Time) string {
	if day == nil {
		return ""
	}
	return day.Format(time.DateOnly)
}

func (s *Service) editDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := s.read(c, c.Args[0])
	if err != nil {
		return nil, err
	}
	items := []*desk.Item{}
	if a.Pair != "" {
		items = append(items, desk.Note("This in-school training and its school visit are one mission: a new date moves both.", "info"))
	}
	items = append(items, desk.Day("scheduled_date", "Scheduled date", isoOf(a.Day), true, ""))
	if a.End != nil {
		items = append(items, desk.Line("It ends on "+desk.DayText(a.End)+". The activity keeps its length when the start moves."))
	}
	items = append(items, desk.Area("reason", "Reason for the new date", "", false, 0, "Needed only when the date changes"))
	if a.Session {
		schools, err := members(c, a)
		if err != nil {
			return nil, err
		}
		options, ticked := []*screensv1.DrawerOption{}, []string{}
		for _, m := range schools {
			options = append(options, &screensv1.DrawerOption{Value: m.ID, Label: m.Name, Detail: m.Code})
			if m.Invited {
				ticked = append(ticked, m.ID)
			}
		}
		items = append(items, desk.Checks("invited_school_ids", "Schools invited", ticked, options),
			desk.Line("The head count and the cost follow the schools invited. To add a school from outside this cluster, use Invite a school."))
	}
	if myplan.TakesFacilitator(a.Kind) {
		partners, err := c.Pairs(`SELECT id, name FROM partner WHERE deleted_at IS NULL AND (active_status OR id = $1) ORDER BY name`, a.Facilitator)
		if err != nil {
			return nil, err
		}
		items = append(items, desk.Select("facilitating_partner_id", "Facilitated by", a.Facilitator, false, partners.Options("Staff")))
	}
	items = append(items, desk.Area("activity_purpose_text", "Purpose", a.Purpose, false, 0, ""),
		desk.Area("expected_outcome", "Expected outcome", a.Outcome, false, 0, ""),
		desk.Line("To change the school, project, training or purpose, cancel this activity and schedule it again."))
	return desk.Form("Edit Activity", a.Name+" · "+a.Where, "Save changes", items...), nil
}

// edit is editing.edit for what the drawer offers. What may refuse is asked
// first; the new day, the facilitator, then the words and the invitations.
func (s *Service) edit(c *desk.Call) (desk.Answer, error) {
	a, err := s.read(c, c.Args[0])
	if err != nil {
		return desk.Answer{}, err
	}
	v := c.Values
	fields := []string{}
	posted := func(name, key string) bool {
		if _, ok := v[name]; !ok {
			return false
		}
		fields = append(fields, key)
		return true
	}
	fail := func(err error) (desk.Answer, error) {
		words := ""
		var no *activities.Refusal
		var said *desk.Refused
		switch {
		case errors.As(err, &no):
			words = no.Message
		case errors.As(err, &said):
			words = said.Message
		default:
			return desk.Answer{}, err
		}
		if err := c.AuditAlone(desk.Row{Action: "edit_activity", Kind: "Activity", ID: a.ID, Failed: true, Reason: words}); err != nil {
			return desk.Answer{}, err
		}
		return desk.Answer{}, desk.Refuse("%s", editPrefix+words)
	}
	reason, day := v.Text("reason"), v.Text("scheduled_date")
	moves := day != "" && day != isoOf(a.Day)
	if day != "" {
		fields = append(fields, "scheduledDate")
	}
	if moves && reason == "" {
		return fail(desk.Refuse(dayReason))
	}
	invites := a.Session && posted("invited_school_ids", "invitedSchoolIds")
	wanted := v.List("invited_school_ids")
	if invites {
		if len(wanted) == 0 {
			return fail(desk.Refuse(activities.NoOneInvited))
		}
		saved, err := desk.Column[string](c, `SELECT school_id FROM cluster_activity_attendance WHERE activity_id = $1 AND invited`, a.ID)
		if err != nil {
			return desk.Answer{}, err
		}
		slices.Sort(saved)
		list := slices.Compact(slices.Sorted(slices.Values(wanted)))
		invites = !slices.Equal(saved, list)
	}
	if moves {
		if _, err := s.Plans.Reschedule(c, c.Person, activities.MoveRequest{ActivityID: a.ID, Date: day, Reason: reason, Sessions: true, Edited: true}, c.Origin); err != nil {
			return fail(err)
		}
	}
	if partner := v.Text("facilitating_partner_id"); posted("facilitating_partner_id", "facilitatingPartnerId") &&
		myplan.TakesFacilitator(a.Kind) && partner != a.Facilitator {
		if _, err := s.Plans.SetFacilitator(c, c.Person, a.ID, partner, c.Origin); errors.Is(err, activities.ErrHandOn) {
			return fail(desk.Refuse("The facilitator could not be changed: this week's money has already been asked for."))
		} else if err != nil {
			return fail(err)
		}
	}
	purpose, outcome := a.Purpose, a.Outcome
	if posted("activity_purpose_text", "activityPurposeText") {
		purpose = v.Text("activity_purpose_text")
	}
	if posted("expected_outcome", "expectedOutcome") {
		outcome = v.Text("expected_outcome")
	}
	reprice := false
	err = c.InTx(func() error {
		if purpose != a.Purpose || outcome != a.Outcome {
			if _, err := c.Exec(`UPDATE activity SET activity_purpose_text = $2, expected_outcome = $3, updated_at = $4 WHERE id = $1`,
				a.ID, purpose, outcome, c.Now); err != nil {
				return err
			}
		}
		if invites {
			if reprice, err = s.Plans.SetInvited(c, c.Tx(), c.Person, a.ID, wanted, c.Now); err != nil {
				return err
			}
		}
		slices.Sort(fields)
		return c.Audit("edit_activity", "Activity", a.ID, map[string]any{"fields": fields, "reason": reason, "result_activity_id": a.ID})
	})
	if err != nil {
		return fail(err)
	}
	s.Plans.MarkCredited(c, a.ID)
	if reprice {
		s.Plans.RepriceSession(c, a.ID)
	}
	return desk.Answer{Message: "Saved."}, nil
}

// said passes another save's refusal on as this one's.
func said(err error) error {
	var no *activities.Refusal
	if errors.As(err, &no) {
		return desk.Refuse("%s", no.Message)
	}
	return err
}

var movable = regexp.MustCompile(`^/my-plan/([A-Za-z0-9]{1,30})/reschedule-drawer$`)

// Draw adds Edit, and a cluster session's Invite a school, wherever a page
// under My Plan offers a plan's Reschedule: the existing application keeps
// both behind the plan's own page.
func (s *Service) Draw(d *desk.Desk) {
	d.Draw(onePlan, s.drawOne)
	d.Draw(`/my-plan(?:/[a-z-]+)*`, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		cells, ids := map[string][]*screensv1.PageCell{}, []string{}
		desk.Tables(page, func(t *screensv1.PageTable) {
			for _, row := range t.GetRows() {
				for _, cell := range row.GetCells() {
					for _, act := range cell.GetActions() {
						if m := movable.FindStringSubmatch(act.GetHref()); m != nil {
							cells[m[1]], ids = append(cells[m[1]], cell), append(ids, m[1])
							break
						}
					}
				}
			}
		})
		if len(ids) == 0 {
			return nil
		}
		// A partner's work is moved and handed on, never edited, and work
		// carried out or called off is no longer a plan (read).
		own, err := desk.Column[string](c, `SELECT id FROM activity WHERE id = ANY ($1) AND COALESCE(delivery_type, '') <> 'partner' AND status = ANY ($2)`, ids, editable)
		if err != nil {
			return err
		}
		sessions, err := desk.Column[string](c, `SELECT id FROM activity WHERE id = ANY ($1) AND cluster_id IS NOT NULL AND school_id IS NULL`, own)
		if err != nil {
			return err
		}
		for id, drawn := range cells {
			if !slices.Contains(own, id) {
				continue
			}
			for _, cell := range drawn {
				cell.Actions = append(cell.Actions, desk.Menu("Edit Activity", "/my-plan/"+id+"/edit-drawer"))
				if slices.Contains(sessions, id) {
					cell.Actions = append(cell.Actions, desk.Menu("Invite a School", "/my-plan/"+id+"/invite-school"))
				}
			}
		}
		return nil
	})
}
