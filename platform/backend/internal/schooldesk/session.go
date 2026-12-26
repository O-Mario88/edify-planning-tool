package schooldesk

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/clusterpage"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The cluster session drawers (planner_drawer_view and the schedule modal's
// cluster branch): a Group Training, in person or online, and a Cluster
// Meeting. The saves are the activities package's own.

const (
	noSession   = "This cluster session could not be scheduled as entered. Check the schools, the participants and the date, then save again."
	noClusters  = "You have no active cluster to plan a session for."
	trainingKey = "training"

	// Who facilitates a session, besides a partner's own id.
	clusterPartner = "cluster"
	staffRun       = "staff"
)

var meetingKinds = desk.Choices{{trainingKey, "Training"}, {"only_meeting", "Only Meeting"}, {"cluster_leaders", "Cluster Leaders Meeting"}}

// sessionKind is what a drawer's address plans: training, online or meeting.
func sessionKind(c *desk.Call) string {
	if strings.HasSuffix(c.Path, "/schedule-meeting-drawer") || c.Query.Get("activity_type") == "meeting" {
		return "meeting"
	}
	switch a := c.Query.Get("action"); a {
	case "meeting", "online":
		return a
	}
	return trainingKey
}

// invitee is one school a cluster session may invite.
type invitee struct{ ID, Code, Name, Cluster, Partner string }

func (s *Service) sessionDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if refusal := activities.SessionRefusal(c.Person.ActiveRole); refusal != "" {
		return nil, desk.Refuse("%s", refusal)
	}
	scope, err := schooldirectory.ResolveScope(c, c.Pool, c.Person, c.Now)
	if err != nil {
		return nil, err
	}
	args := []any{}
	where, err := clusterpage.ScopedClusters(c, c.Pool, scope, true, func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	})
	if err != nil {
		return nil, err
	}
	clusters, err := c.Pairs(`SELECT c.id, c.name FROM cluster c WHERE c.deleted_at IS NULL AND c.status = 'active' AND (`+where+`) ORDER BY c.name, c.id`, args...)
	if err != nil {
		return nil, err
	}
	if len(clusters) == 0 {
		return nil, desk.Refuse(noClusters)
	}
	chosen := c.Query.Get("cluster_id")
	if chosen == "" {
		chosen = c.Query.Get("cluster")
	}
	if chosen != "" && !clusters.Has(chosen) {
		return nil, desk.Refuse(oversightOnly)
	}
	if chosen == "" {
		chosen = clusters[0][0]
	}
	ids := []string{}
	for _, k := range clusters {
		ids = append(ids, k[0])
	}
	schools, err := invitees(c, ids)
	if err != nil {
		return nil, err
	}
	list, ticked := []*screensv1.DrawerOption{}, []string{}
	for _, m := range schools {
		o := &screensv1.DrawerOption{Value: m.ID, Label: m.Name, Detail: m.Code, Group: m.Cluster}
		if m.Partner != "" {
			o.Detail += " · Supported by " + m.Partner
		}
		list = append(list, o)
		if want := c.Query.Get("school_id"); m.Cluster == chosen && (m.Partner == "" || want == m.ID || want == m.Code) {
			ticked = append(ticked, m.ID)
		}
	}
	kind := sessionKind(c)
	partners, err := c.Pairs(`SELECT id, name FROM partner WHERE deleted_at IS NULL AND active_status ORDER BY name`)
	if err != nil {
		return nil, err
	}
	invited := desk.Checks("invited_school_ids", "Schools invited", ticked, list)
	invited.GetField().GroupBy = "cluster_id"
	items := []*desk.Item{desk.Select("cluster_id", "Cluster", chosen, true, clusters.Options("")), invited}
	courses, err := s.visits.ClusterTrainings(c)
	if err != nil {
		return nil, err
	}
	trainings := desk.Choices(courses)
	title, submit := "Schedule Group Training", "Schedule training"
	teachers, leaders := "2", "0"
	switch kind {
	case "meeting":
		title, submit, teachers, leaders = "Schedule Cluster Meeting", "Schedule meeting", "0", "2"
		course := desk.Select("training_course_id", "Training to deliver", "", false, trainings.Options("Select a training"))
		course.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "meeting_kind", Values: []string{trainingKey}}}
		focus := desk.Select("focus_intervention", "SSA intervention", "", false, desk.Choices(activities.Interventions()).Options("The schools' weakest"))
		focus.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "meeting_kind", Values: []string{"only_meeting", "cluster_leaders"}}}
		items = append(items, desk.Select("meeting_kind", "Meeting type", "only_meeting", true, meetingKinds.Options("")), course, focus)
	default:
		if kind == "online" {
			title = "Schedule Online Training"
		}
		items = append(items, desk.Select("catalogue_item_id", "Training", "", true, trainings.Options("Select a training")))
		open, err := s.visits.OpenTrainings(c)
		if err != nil {
			return nil, err
		}
		if len(open) > 0 {
			focus := desk.Select("focus_intervention", "SSA intervention", "", false, desk.Choices(activities.Interventions()).Options("No specific intervention"))
			focus.GetField().ShowWhen = []*screensv1.DrawerCondition{{Field: "catalogue_item_id", Values: open}}
			items = append(items, focus)
		}
	}
	day := c.Today().AddDate(0, 0, 1).Format(time.DateOnly)
	date := desk.Day("scheduled_date", "Date", day, true, "")
	date.GetField().MinDate = c.Today().Format(time.DateOnly)
	facilitators := append(desk.Choices{{clusterPartner, "The cluster's partner, if it has one"}, {staffRun, "Staff"}}, partners...)
	items = append(items, date, desk.Select("facilitating_partner_id", "Facilitated by", clusterPartner, false, facilitators.Options("")),
		count("teachers_per_school", "Teachers per school", teachers), count("leaders_per_school", "Leaders per school", leaders),
		count("other_per_school", "Others per school", "0"))
	if kind != "online" {
		items = append(items, count("printing_pages", "Pages to print", ""), count("photocopy_pages", "Pages to photocopy", ""),
			count("photocopy_copies", "Photocopies", ""))
	}
	items = append(items, desk.Area("activity_goal", "Goal", "", false, 0, ""), desk.Area("expected_outcome", "Expected outcome", "", false, 0, ""))
	return desk.Form(title, "", submit, items...), nil
}

func count(name, label, value string) *desk.Item {
	item, low := desk.Input("number", name, label, value, false), 0.0
	item.GetField().Min = &low
	return item
}

var closedWork = []string{"cancelled", "rejected", "deferred", "closed"}

// openHandOver is active_assignment_q over the hand-over aliased a, $2 being
// closedWork.
const openHandOver = `a.status <> 'returned_to_staff' AND (a.scheduled_activity_id IS NULL OR EXISTS (SELECT 1 FROM activity w
   WHERE w.id = a.scheduled_activity_id AND w.deleted_at IS NULL AND NOT (w.status = ANY ($2))))`

// invitees are the clusters' operating schools, each with the partner that
// supports it (partner_supported_members): those are invited by name only.
func invitees(c *desk.Call, clusters []string) ([]invitee, error) {
	return desk.Rows[invitee](c, `SELECT s.id, s.school_id, s.name, s.cluster_id, COALESCE((SELECT CASE WHEN COUNT(DISTINCT p.name) > 1 THEN 'Multiple Partners' ELSE MIN(p.name) END
   FROM partner_assignment a JOIN partner p ON p.id = a.partner_id WHERE a.school_id = s.id AND `+openHandOver+`), '')
 FROM school s WHERE s.cluster_id = ANY ($1) AND s.cluster_status = 'clustered' AND s.deleted_at IS NULL
   AND s.operational_status IN ('active', 'reopened') AND s.school_type <> 'champion' ORDER BY s.name, s.id`, clusters, closedWork)
}

func (s *Service) scheduleSession(c *desk.Call) (desk.Answer, error) {
	if refusal := activities.SessionRefusal(c.Person.ActiveRole); refusal != "" {
		return desk.Answer{}, desk.Refuse("%s", refusal)
	}
	form := url.Values{}
	for name, value := range c.Values {
		if name != "invited_school_ids" {
			form.Set(name, value)
		}
	}
	form["invited_school_ids"] = c.Values.List("invited_school_ids")
	form.Set("invited_schools_shown", "1")
	form.Set("facilitating_partner_id", "")
	kind := sessionKind(c)
	if kind != "meeting" {
		form.Set("activity_type", "cluster_training")
		if kind == "online" {
			form.Set("delivery_mode", "online")
		}
		req, ok := activities.GroupTrainingRequestFromForm(form)
		if !ok {
			return desk.Answer{}, desk.Refuse(noSession)
		}
		saved, err := s.visits.ScheduleGroupTraining(c, c.Person, req, c.Origin)
		return s.facilitated(c, saved, err)
	}
	form.Set("activity_type", "cluster_meeting")
	form.Set("purpose_type", "operational_admin")
	if form.Get("meeting_kind") == trainingKey {
		form.Del("focus_intervention")
	} else {
		form.Del("training_course_id")
	}
	req, ok := activities.ClusterMeetingRequestFromForm(form)
	if !ok {
		return desk.Answer{}, desk.Refuse(noSession)
	}
	saved, err := s.visits.ScheduleClusterMeeting(c, c.Person, req, c.Origin)
	return s.facilitated(c, saved, err)
}

// facilitated answers a session's save, once the partner chosen to facilitate
// it is booked.
func (s *Service) facilitated(c *desk.Call, saved activities.Answer, err error) (desk.Answer, error) {
	if errors.Is(err, activities.ErrHandOn) {
		return desk.Answer{}, desk.Refuse(noSession)
	}
	if err != nil {
		return desk.Answer{}, refusalOf(err)
	}
	message := strings.TrimSpace(saved.Message + " " + saved.Notice)
	partner := c.Values.Text("facilitating_partner_id")
	if partner == clusterPartner {
		partner = ""
		if _, err := c.One(`SELECT p.id FROM cluster c JOIN partner p ON p.id = c.facilitating_partner_id AND p.deleted_at IS NULL AND p.active_status WHERE c.id = $1`,
			[]any{c.Values.Text("cluster_id")}, &partner); err != nil {
			return desk.Answer{}, err
		}
	}
	if partner == "" || partner == staffRun {
		return desk.Answer{Message: message}, nil
	}
	if _, err := s.visits.SetFacilitator(c, c.Person, saved.ActivityID, partner, c.Origin); err != nil {
		var no *activities.Refusal
		if !errors.As(err, &no) && !errors.Is(err, activities.ErrHandOn) {
			return desk.Answer{}, err
		}
		message += " The partner was not booked to facilitate it: set Facilitated by from My Plan."
	}
	return desk.Answer{Message: message}, nil
}
