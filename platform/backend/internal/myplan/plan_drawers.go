package myplan

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/pagegate"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// My Plan's Reschedule and Cancel drawers (my_plan_views.reschedule_drawer_view
// and cancel_activity_drawer_view, as the feed reads partials/planning/
// schedule_drawer.html in its reschedule mode and partials/my_plan/
// cancel_drawer.html) for a reader who may change the work.

// TeamReadOnlyMessage is scoping.TEAM_READ_ONLY_MESSAGE.
const TeamReadOnlyMessage = "You can see this activity but not change it: a team member's scheduled work is edited, rescheduled or cancelled by the person responsible for it."

// changedWork is what the two drawers read of the activity.
type changedWork struct {
	id, kind, status, delivery, partnerID, datedBy, partnerName string
	planned, scheduled                                          *time.Time
	schoolName, clusterName                                     string
	hasSchool, hasCluster                                       bool
	meetingKind                                                 string
	paired                                                      bool
	// other is the pair's other half: its type and status.
	other, otherStatus string
}

func readChangedWork(ctx context.Context, db schooldirectory.Querier, id string) (*changedWork, error) {
	a := &changedWork{}
	err := db.QueryRow(ctx, `
SELECT a.id, a.activity_type, COALESCE(a.status, ''), COALESCE(a.delivery_type, ''), COALESCE(a.assigned_partner_id, ''),
  COALESCE(a.partner_date_set_by, ''), COALESCE(pa.name, ''), a.planned_date, a.scheduled_date,
  COALESCE(s.name, ''), COALESCE(c.name, ''), s.id IS NOT NULL, c.id IS NOT NULL, COALESCE(a.meeting_kind, ''),
  a.paired_school_visit_id IS NOT NULL
    OR EXISTS (SELECT 1 FROM activity o WHERE o.paired_school_visit_id = a.id AND o.deleted_at IS NULL),
  COALESCE(h.activity_type, ''), COALESCE(h.status, '')
FROM activity a
LEFT JOIN LATERAL (SELECT o.activity_type, o.status FROM activity o WHERE o.deleted_at IS NULL
  AND (o.id = a.paired_school_visit_id OR o.paired_school_visit_id = a.id) LIMIT 1) h ON true
LEFT JOIN partner pa ON pa.id = a.assigned_partner_id
LEFT JOIN school s ON s.id = a.school_id
LEFT JOIN cluster c ON c.id = a.cluster_id
WHERE a.id = $1 AND a.deleted_at IS NULL`, id).Scan(
		&a.id, &a.kind, &a.status, &a.delivery, &a.partnerID, &a.datedBy, &a.partnerName, &a.planned, &a.scheduled,
		&a.schoolName, &a.clusterName, &a.hasSchool, &a.hasCluster, &a.meetingKind, &a.paired, &a.other, &a.otherStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("myplan: reading the work to change: %w", err)
	}
	return a, nil
}

// PlanDrawer draws My Plan's Reschedule or Cancel drawer (kind
// "reschedule" or "cancel") for p, or ErrDetailHandOn.
func (s *Service) PlanDrawer(ctx context.Context, p auth.Principal, id, kind string) (*screensv1.PageDrawer, error) {
	access, err := ReadActivityAccess(ctx, s.db, p, id, s.now())
	if err != nil {
		return nil, err
	}
	if pagegate.DjangoAbsent(ctx) && access.Decided && !(access.Found && access.Visible) {
		return noteDrawer("Access denied", drawerDenied), nil
	}
	if !access.Decided || !access.Found || !access.Visible {
		return nil, handOn("a drawer the existing application refuses")
	}
	if !access.Runnable {
		return noteDrawer("Read only", TeamReadOnlyMessage), nil
	}
	a, err := readChangedWork(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, handOn("no such activity")
	}
	if kind == "cancel" {
		return s.cancelDrawer(ctx, a, false)
	}
	return s.rescheduleDrawer(ctx, a)
}

// PartnerCancelDrawer is the Cancel drawer for the partner whose work it is
// (the caller has asked can_view_record for the partner login): it is not
// told the partner is notified.
func (s *Service) PartnerCancelDrawer(ctx context.Context, id string) (*screensv1.PageDrawer, error) {
	a, err := readChangedWork(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, handOn("no such activity")
	}
	return s.cancelDrawer(ctx, a, true)
}

// PartnerRescheduleDrawer is the Reschedule drawer for the partner whose
// dated work it is (the caller has asked can_view_record for the partner
// login): the staff form, with the officer who monitors the work named
// (reschedule_drawer_view's assigning_staff_name). Work begun and not handed
// in still moves; work with no date yet is dated from its assignment.
func (s *Service) PartnerRescheduleDrawer(ctx context.Context, id string) (*screensv1.PageDrawer, error) {
	a, err := readChangedWork(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if a == nil || a.delivery != "partner" {
		return nil, handOn("not a partner's work")
	}
	if in(rules.Detail.ExecutedStatuses, a.status) {
		return executedDrawer(), nil
	}
	if !mayTick(a.status) || a.status == "deferred" {
		return noteDrawer("Cannot reschedule", "This activity is no longer planned, so it has no day to move. Schedule it again instead."), nil
	}
	if a.planned == nil || !a.hasSchool && !a.hasCluster {
		return nil, handOn("work the partner has not dated, or at no place")
	}
	monitor, err := s.monitoringOfficer(ctx, id)
	if err != nil {
		return nil, err
	}
	place := a.schoolName
	if !a.hasSchool {
		place = a.clusterName
	}
	d := rescheduleForm(a, place)
	if monitor != "" {
		d.Items = append([]*screensv1.DrawerItem{drawerText("Monitored by " + monitor)}, d.Items...)
	}
	return d, nil
}

// monitoringOfficer is the view's assigning_staff_name: the officer
// monitoring the work, else the one who assigned it to the partner.
func (s *Service) monitoringOfficer(ctx context.Context, id string) (string, error) {
	var name string
	err := s.db.QueryRow(ctx, `
WITH w AS (SELECT a.monitored_by_staff_id, a.cluster_id, a.school_id, a.assigned_partner_id FROM activity a WHERE a.id = $1),
staff AS (
  SELECT COALESCE(NULLIF(w.monitored_by_staff_id, ''),
    (SELECT pa.assigning_staff_id FROM partner_assignment pa, w w2
      WHERE w2.cluster_id IS NOT NULL AND pa.cluster_id = w2.cluster_id AND pa.partner_id = w2.assigned_partner_id
      ORDER BY pa.id LIMIT 1),
    (SELECT pa.assigning_staff_id FROM partner_assignment pa, w w2
      WHERE w2.school_id IS NOT NULL AND pa.school_id = w2.school_id AND pa.partner_id = w2.assigned_partner_id
      ORDER BY pa.id LIMIT 1)) AS id FROM w)
SELECT COALESCE((SELECT u.name FROM "user" u, staff
  WHERE staff.id <> '' AND (u.id = staff.id OR u.id = (SELECT sp.user_id FROM staff_profile sp WHERE sp.id = staff.id))
  ORDER BY u.created_at DESC LIMIT 1), '')`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("myplan: reading who monitors the work: %w", err)
	}
	return name, nil
}

// noteDrawer is refusal_drawer: a title and one note, closed.
func noteDrawer(title, note string) *screensv1.PageDrawer {
	return &screensv1.PageDrawer{
		Title: title, HasRequired: true, CancelLabel: "Close",
		Items: []*screensv1.DrawerItem{{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: note, Tone: "info"}}}},
	}
}

func drawerNote(text, tone string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: text, Tone: tone}}}
}

func drawerText(text string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Text{Text: text}}
}

func drawerField(f *screensv1.DrawerField) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
}

// cancelDrawer is cancel_drawer.html for work the reader may cancel.
func (s *Service) cancelDrawer(ctx context.Context, a *changedWork, byItsPartner bool) (*screensv1.PageDrawer, error) {
	d := rules.Detail
	var moneyMoved, keepsSchool bool
	if err := s.db.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM advance_request WHERE activity_id = $1 AND status = ANY($2)),
       EXISTS (SELECT 1 FROM partner_assignment WHERE scheduled_activity_id = $1 AND status = ANY($3))`,
		a.id, d.MoneyMovedAdvanceStatuses, d.PartnerScheduledAssignmentStatuses).Scan(&moneyMoved, &keepsSchool); err != nil {
		return nil, fmt.Errorf("myplan: reading the work's money and hand-over: %w", err)
	}
	title := "Cancel " + strings.ReplaceAll(a.kind, "_", " ")
	if a.hasSchool {
		title += " at " + a.schoolName
	}
	var items []*screensv1.DrawerItem
	if moneyMoved {
		items = append(items, drawerNote("An advance for this activity has already been disbursed. Cancelling does not remove that money — you still have to account for what was spent and return the rest.", "warning"))
	}
	if a.other != "" && mayTick(a.otherStatus) {
		items = append(items, drawerNote("The "+TypeLabel(a.other)+" on the same day is cancelled with it: the two are one piece of work.", "info"))
	}
	if a.delivery == "partner" && a.partnerHasDated() && keepsSchool {
		name := a.partnerName
		if name == "" {
			name = "the partner"
		}
		items = append(items, drawerNote("The school stays assigned to "+name+": only this date is cancelled, and the partner schedules the school again. To take the school back from the partner, withdraw it instead.", "info"))
	}
	words := "It stays on the record as Cancelled, leaves your plan and is no longer counted anywhere. Its cost and any undisbursed advance are withdrawn."
	if a.partnerID != "" && !byItsPartner {
		words += " The assigned partner is notified."
	}
	items = append(items, drawerText(words), drawerField(&screensv1.DrawerField{
		Name: "reason", Label: "Reason", Kind: "textarea", Required: true,
		Help: "Reviewers later see only this line.", Placeholder: "e.g. School closed for the term",
	}))
	return &screensv1.PageDrawer{
		Title: title, HasRequired: true, Items: items,
		SubmitLabel: "Cancel activity", CancelLabel: "Keep activity", CanSubmit: true,
	}, nil
}

// partnerHasDated is dating_policy.partner_has_dated.
func (a *changedWork) partnerHasDated() bool {
	if a.status == "assigned_to_partner" || a.datedBy == rules.Detail.DatedByStaff {
		return false
	}
	return a.planned != nil || a.scheduled != nil
}

// rescheduleDrawer is the schedule drawer's reschedule mode for work the
// reader may move.
// executedDrawer is the view's refusal for work already carried out.
func executedDrawer() *screensv1.PageDrawer {
	return noteDrawer("Cannot reschedule", "This activity has already been carried out, so it can no longer be rescheduled. Only an activity that is still scheduled can be.")
}

func (s *Service) rescheduleDrawer(ctx context.Context, a *changedWork) (*screensv1.PageDrawer, error) {
	if in(rules.Detail.ExecutedStatuses, a.status) {
		return executedDrawer(), nil
	}
	subject := "this activity"
	switch {
	case a.hasSchool:
		subject = a.schoolName
	case a.hasCluster:
		subject = a.clusterName
	}
	form := rescheduleForm(a, subject)
	var notes []*screensv1.DrawerItem
	if a.other != "" && mayTick(a.otherStatus) && !in(rules.Detail.ExecutedStatuses, a.otherStatus) {
		notes = append(notes, drawerNote("The "+TypeLabel(a.other)+" on the same day moves with it: the two are one piece of work.", "info"))
	}
	if a.delivery == "partner" {
		monitor, err := s.monitoringOfficer(ctx, a.id)
		if err != nil {
			return nil, err
		}
		if monitor != "" {
			notes = append(notes, drawerText("Monitored by "+monitor))
		}
	} else {
		weeks, err := s.sentWeeks(ctx, a.id)
		if err != nil {
			return nil, err
		}
		if weeks != "" {
			notes = append(notes, drawerNote("The fund request for "+weeks+" has already been sent. If this change moves the activity's date or its cost, that request comes back to you with the new figures, to send for approval again.", "warning"))
		}
	}
	form.Items = append(notes, form.Items...)
	return form, nil
}

const drawerDenied = "You do not have permission to access this activity drawer."

// notTickable is group_actions' finished and called-off statuses.
var notTickable = []string{"completed", "ia_verified", "accountant_confirmed", "closed", "cancelled", "rejected"}

func mayTick(status string) bool { return !in(notTickable, status) }

// AwaitingOwner is a visit asked for at another officer's school and not yet
// agreed: it is withdrawn, and neither moved nor completed.
const AwaitingOwner = "awaiting_owner_approval"

// Tickable is group_actions.may_tick: work still live, which its officer may
// yet move or call off.
func Tickable(status string) bool { return mayTick(status) }

// sentWeeks is _sent_fund_weeks: the weeks whose request has been sent and
// not paid, and comes back to its owner when the plan under it changes.
func (s *Service) sentWeeks(ctx context.Context, id string) (string, error) {
	rows, err := s.db.Query(ctx, `
WITH a AS (SELECT id, COALESCE(planned_date, (scheduled_date AT TIME ZONE '`+homecountry.ZoneName+`')::date) AS day, responsible_staff_id
             FROM activity WHERE id = $1),
owners AS (SELECT c.responsible_user AS id FROM activity_schedule_cost_line c WHERE c.activity_id = $1
  UNION SELECT sp.user_id FROM staff_profile sp, a WHERE sp.id = a.responsible_staff_id OR sp.user_id = a.responsible_staff_id)
SELECT w.week_start_date, w.week_end_date FROM weekly_fund_request w
 WHERE w.status IN ('submitted_to_pl', 'submitted_to_cd', 'submitted_to_rvp', 'confirmed_for_advance')
   AND (w.id IN (SELECT l.weekly_fund_request_id FROM weekly_fund_request_line l
                   JOIN activity_schedule_cost_line c ON c.id = l.activity_budget_line_id WHERE c.activity_id = $1)
        OR (w.responsible_user IN (SELECT id FROM owners WHERE id <> '')
            AND w.week_start_date = (SELECT date_trunc('week', day)::date FROM a)))
 ORDER BY w.week_start_date`, id)
	if err != nil {
		return "", fmt.Errorf("myplan: reading the work's weekly requests: %w", err)
	}
	type week struct{ Start, End time.Time }
	weeks, err := pgx.CollectRows(rows, pgx.RowToStructByPos[week])
	if err != nil {
		return "", fmt.Errorf("myplan: reading the work's weekly requests: %w", err)
	}
	var words []string
	for _, w := range weeks {
		words = append(words, w.Start.Format("2 Jan")+" – "+w.End.Format("2 Jan"))
	}
	return strings.Join(words, " and "), nil
}

// rescheduleForm is schedule_drawer.html in its reschedule mode.
func rescheduleForm(a *changedWork, subject string) *screensv1.PageDrawer {
	day := ""
	if a.planned != nil {
		day = a.planned.Format(time.DateOnly)
	}
	return &screensv1.PageDrawer{
		Title: "Reschedule " + TypeLabel(a.kind) + " for " + subject, HasRequired: true,
		Items: []*screensv1.DrawerItem{
			drawerField(&screensv1.DrawerField{
				Name: "scheduled_date", Label: "Scheduled date", Kind: "date", Value: day,
				Required: true,
			}),
			drawerField(&screensv1.DrawerField{
				Name: "reason", Label: "Reason for changing the date", Kind: "textarea", Required: true,
				Placeholder: "Why the date is changing",
			}),
		},
		SubmitLabel: "Save new date", CancelLabel: "Cancel", CanSubmit: true,
	}
}
