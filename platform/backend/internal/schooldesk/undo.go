package schooldesk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/recentchanges"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// Undoing a planning change made by mistake (apps.planning.undo and the
// Planning page's Recent changes): a hand-over to a partner, a school added
// to a project, a cluster move, each by whoever made it, within a week and
// only while nothing is built on it.

const (
	undoPath   = "/planning/recent-changes"
	undoReason = "Undo:"
	undoMost   = 100
)

// chosen names one change on the form.
func chosen(kind, id string) string { return strings.ToLower(kind) + ":" + id }

func (s *Service) undoDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	recent := recentchanges.New(c.Q, func() time.Time { return c.Now })
	changes, err := recent.Recent(c, c.Person)
	if err != nil {
		return nil, err
	}
	subtitle := fmt.Sprintf("Your partner, project and cluster changes from the last %d days. Undo one made by mistake.", recentchanges.Window)
	var open []*screensv1.DrawerOption
	var shut []*desk.Item
	for _, x := range changes {
		if x.Blocked == "" {
			open = append(open, &screensv1.DrawerOption{Value: chosen(x.Kind, x.ID), Label: x.Summary + " · " + recent.Age(x) + ". " + x.Effect})
			continue
		}
		shut = append(shut, desk.Line(x.Summary+" · "+recent.Age(x)), desk.Note(x.Blocked, "warning"))
	}
	if len(changes) == 0 {
		return desk.Informs("Recent changes", subtitle,
			desk.Note("Nothing to undo. Schools you assign to a partner, add to a project or put in a cluster show here for a week.", "info")), nil
	}
	if len(shut) > 0 {
		shut = append([]*desk.Item{desk.Heading("Can no longer be undone")}, shut...)
	}
	if len(open) == 0 {
		return desk.Informs("Recent changes", subtitle, shut...), nil
	}
	return desk.Form("Recent changes", subtitle, "Undo", append([]*desk.Item{desk.Checks("changes", "Changes to undo", nil, open)}, shut...)...), nil
}

// undo is undo_change_view: each change is its own decision, so one that
// can no longer be undone is named and the rest still go.
func (s *Service) undo(c *desk.Call) (desk.Answer, error) {
	picked := c.Values.List("changes")
	if len(picked) == 0 {
		for _, id := range c.Values.List("ids") {
			picked = append(picked, c.Values.Text("kind")+":"+id)
		}
	}
	if len(picked) == 0 {
		return desk.Answer{}, desk.Refuse("Choose a change to undo.")
	}
	var done, refused []string
	seen := map[string]bool{}
	for _, one := range picked[:min(len(picked), undoMost)] {
		if seen[one] {
			continue
		}
		seen[one] = true
		kind, id, _ := strings.Cut(one, ":")
		message := ""
		err := c.Try(func() (err error) {
			message, err = s.undoOne(c, kind, id)
			return err
		})
		if why, said := desk.Said(err); said {
			refused = append(refused, why)
			continue
		}
		if err != nil {
			return desk.Answer{}, err
		}
		done = append(done, message)
	}
	message := undoMessage(done, refused)
	if len(done) == 0 {
		return desk.Answer{}, desk.Refuse("%s", message)
	}
	return desk.Answer{Message: message}, nil
}

func undoMessage(done, refused []string) string {
	if len(done) == 1 && len(refused) == 0 {
		return done[0]
	}
	var parts []string
	if n := len(done); n > 0 {
		plural := "s"
		if n == 1 {
			plural = ""
		}
		parts = append(parts, fmt.Sprintf("Undone: %d change%s.", n, plural))
	}
	if n := len(refused); n > 0 {
		more := ""
		if n > 2 {
			more = fmt.Sprintf(" (%d more)", n-2)
		}
		if len(done) > 0 || n > 1 {
			parts = append(parts, fmt.Sprintf("%d could not be undone: %s%s", n, strings.Join(refused[:min(n, 2)], " "), more))
		} else {
			parts = append(parts, refused[0])
		}
	}
	return strings.Join(parts, " ")
}

// undoKinds are the changes that can be taken back: the row that is locked
// and dated, what to say when it is not theirs, and once it is too old.
var undoKinds = map[string]struct{ made, unknown, old string }{
	"partner": {`SELECT created_at FROM partner_assignment WHERE id = $1 AND assigning_staff_id = ANY($2)`,
		"That assignment is not one you made.", "withdraw it from Partner Monitoring instead"},
	"project": {`SELECT created_at FROM project_school_assignment WHERE id = $1 AND assigned_by = ANY($2)`,
		"That project school is not one you added.", "ask the Project Coordinator to remove the school"},
	"cluster": {`SELECT started_at FROM school_cluster_membership WHERE id = $1 AND started_by = ANY($2) AND ended_at IS NULL AND start_reason NOT LIKE 'Undo:%'`,
		"That cluster change is not one you made, or the school has moved since.", "change the cluster from the school instead"},
}

func (s *Service) undoOne(c *desk.Call, kind, id string) (string, error) {
	k, known := undoKinds[kind]
	if !known || id == "" {
		return "", desk.Refuse("Choose a change to undo.")
	}
	if _, err := c.Exec(`SELECT gateway_desk.hold_change($1, $2)`, kind, id); err != nil {
		return "", err
	}
	var made time.Time
	found, err := c.One(k.made, []any{id, recentchanges.ActorIDs(c.Person)}, &made)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", desk.Refuse("%s", k.unknown)
	case made.Before(c.Now.AddDate(0, 0, -recentchanges.Window)):
		return "", desk.Refuse("Changes can be undone for %d days. This one is older — %s.", recentchanges.Window, k.old)
	}
	changes, err := recentchanges.New(c.Q, func() time.Time { return c.Now }).Recent(c, c.Person)
	if err != nil {
		return "", err
	}
	at := slices.IndexFunc(changes, func(x recentchanges.Change) bool { return chosen(x.Kind, x.ID) == chosen(kind, id) })
	if at < 0 {
		return "", desk.Refuse("%s", k.unknown)
	}
	x := changes[at]
	if x.Blocked != "" {
		return "", desk.Refuse("%s", x.Blocked)
	}
	switch kind {
	case "partner":
		return "Undone: " + x.Summary + ".", s.undoHandOver(c, id)
	case "project":
		return "Undone: " + x.Summary + ".", undoEnrolment(c, id)
	}
	where, err := s.undoMove(c, id, x.Summary)
	return "Undone: " + x.Summary + ". The school is " + where + ".", err
}

// releaseHeldSlot is release_assignment_slot for a hand-over the partner
// has not dated: its Core package slot is open to be scheduled again.
func releaseHeldSlot(c *desk.Call, handOver string) error {
	held, err := visitgate.HeldSlots(c, c.Q, schoolprofile.GateRules(), []string{handOver})
	if err != nil {
		return err
	}
	if slot, ok := held[handOver]; ok {
		_, err = c.Exec(`SELECT gateway_desk.release_held_slot($1, $2, $3, $4)`, handOver, slot.Kind, slot.Sequence, c.Now)
	}
	return err
}

func (s *Service) undoHandOver(c *desk.Call, id string) error {
	type handOver struct {
		Partner, School, Cluster, Project, Item, Expected, Purpose, Day, Support, Visit, Training, Staff, Status *string
		Made                                                                                                     time.Time
	}
	rows, err := desk.Rows[handOver](c, `SELECT partner_id, school_id, cluster_id, project_id, catalogue_item_id, expected_activity_type, purpose_of_visit,
  to_char(scheduled_date, 'YYYY-MM-DD'), support_type, visit_number::text, training_number::text, assigning_staff_id, status, created_at
 FROM partner_assignment WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return errors.New("schooldesk: the hand-over being undone is gone")
	}
	h := rows[0]
	if err := releaseHeldSlot(c, id); err != nil {
		return err
	}
	if err := c.Settle("partner_scheduled_activity", "partner_assignment", id); err != nil {
		return err
	}
	if h.School != nil && h.Partner != nil {
		// The Core Schools notice names the school, not the hand-over: it is
		// answered once the partner's last live one there goes.
		if _, err := c.Exec(`SELECT gateway_notifications.resolve_condition_for('core_school_assigned', 'School', $1, p.user_id, $4)
  FROM partner p WHERE p.id = $2 AND COALESCE(p.user_id, '') <> '' AND NOT EXISTS (SELECT 1 FROM partner_assignment x
   WHERE x.school_id = $1 AND x.partner_id = $2 AND x.id <> $3 AND x.status <> 'returned_to_staff')`, *h.School, *h.Partner, id, c.Now); err != nil {
			return err
		}
	}
	if err := c.AuditRow(desk.Row{Action: "partner.assignment_undone", Kind: "PartnerAssignment", ID: id, Reason: "Undone by the person who assigned it.",
		Payload: map[string]any{"new": nil, "previous": map[string]any{"partnerId": h.Partner, "schoolId": h.School, "clusterId": h.Cluster,
			"projectId": h.Project, "catalogueItemId": h.Item, "expectedActivityType": h.Expected, "purposeOfVisit": h.Purpose, "scheduledDate": h.Day,
			"supportType": h.Support, "visitNumber": h.Visit, "trainingNumber": h.Training, "assigningStaffId": h.Staff, "status": h.Status,
			"createdAt": h.Made.UTC().Format("2006-01-02T15:04:05.999999-07:00")}}}); err != nil {
		return err
	}
	if _, err := c.Exec(`SELECT gateway_desk.drop_change('partner', $1)`, id); err != nil {
		return err
	}
	if h.School != nil {
		c.AfterCommit(func(ctx context.Context) { s.visits.SyncPartnerReview(ctx, *h.School) })
	}
	return nil
}

func undoEnrolment(c *desk.Call, id string) error {
	var school, project, why, matched string
	var baseline *float64
	var made time.Time
	if _, err := c.One(`SELECT school_id, project_id, COALESCE(assignment_reason, ''), COALESCE(matched_intervention, ''), baseline_score, created_at
 FROM project_school_assignment WHERE id = $1`, []any{id}, &school, &project, &why, &matched, &baseline, &made); err != nil {
		return err
	}
	var score any
	if baseline != nil {
		score = *baseline
	}
	if err := c.AuditRow(desk.Row{Action: "project.school_enrolment_undone", Kind: "School", ID: school, Reason: "Undone by the person who added it.",
		Payload: map[string]any{"previous": map[string]any{"projectId": project, "enrolled": true, "addedAt": made.UTC().Format("2006-01-02T15:04:05.999999-07:00"),
			"assignmentReason": why, "matchedIntervention": matched, "baselineScore": score},
			"new": map[string]any{"projectId": project, "enrolled": false}}}); err != nil {
		return err
	}
	_, err := c.Exec(`SELECT gateway_desk.drop_change('project', $1)`, id)
	return err
}

// undoMove puts the school back where the move found it: its previous
// cluster while that still stands, else in none.
func (s *Service) undoMove(c *desk.Call, id, summary string) (string, error) {
	var m memberOf
	var from, back string
	if _, err := c.One(`SELECT s.id, s.school_id, s.name, COALESCE(s.account_owner_id, ''), COALESCE(s.district_id, ''), m.cluster_id,
  COALESCE((SELECT p.cluster_id FROM school_cluster_membership p WHERE p.school_id = m.school_id AND p.ended_at = m.started_at ORDER BY p.id LIMIT 1), '')
 FROM school_cluster_membership m JOIN school s ON s.id = m.school_id WHERE m.id = $1`, []any{id},
		&m.ID, &m.Code, &m.Name, &m.Owner, &m.District, &from, &back); err != nil {
		return "", err
	}
	var into *place
	if back != "" {
		var err error
		if into, err = onePlace(c, `c.id = $1`, back); err != nil {
			return "", err
		}
	}
	owner, err := ownerOf(c, m.Owner)
	if err != nil {
		return "", err
	}
	if err := s.setCluster(c, member{ID: m.ID, Name: m.Name}, owner, m.District, from, into, c.Person.ActiveRole, undoReason+" "+summary+" by mistake."); err != nil {
		return "", err
	}
	if into == nil {
		return "unclustered again", nil
	}
	return "back in " + into.Name, nil
}
