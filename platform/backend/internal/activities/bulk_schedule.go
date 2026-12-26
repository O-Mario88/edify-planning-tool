package activities

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The bulk Schedule on a list of ticked schools (planning_views.
// bulk_schedule_action_view and _staff_schedule_plan): the planner's one
// purpose and date, each school its own costed activity through the single
// Schedule's rules, a school those rules refuse named and left out.

const (
	// bulkScheduleMaxSchools is BULK_SCHEDULE_MAXIMUM_SCHOOLS.
	bulkScheduleMaxSchools = 50
	bulkNoSchools          = "No schools in your planning portfolio were selected."
	bulkNoDate             = "Choose a delivery date."
	bulkNoPurpose          = "Select the purpose of the visit before scheduling."
	bulkNoTraining         = "Select the Training to deliver."
	bulkFollowUpNamed      = "A Training Follow Up names the training it follows, which differs from school to school. Schedule it from each school's own Schedule."
	bulkOutcome            = "Complete the planned support and record evidence."
	bulkHandedOnSchool     = "This could not be scheduled here."
	bulkRefusedTitle       = "Could not schedule the selection: "
)

// BulkScheduleRequest is the drawer's post: the ticked schools (codes or
// keys, comma-joined or not) and the planner's one plan.
type BulkScheduleRequest struct {
	Codes                        []string
	Purpose, Course, Date, Focus string
}

// bulkPlan is _staff_schedule_plan: the purpose as chosen (raw) and as
// normalised, and the item that costs it or the course a pair delivers.
type bulkPlan struct {
	raw, purpose, activityType, label, reason, itemID string
}

func (p bulkPlan) pair() bool { return p.purpose == rules.Pair.TrainingPurpose }

// bulkPurposeOf is the plan's purpose: split_training_purpose, then
// normalise_visit_purpose(for_partner=False).
func bulkPurposeOf(raw, course string) (bulkPlan, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return bulkPlan{}, refuse(bulkNoPurpose)
	}
	purpose := raw
	if raw == rules.Pair.CollectsSSAPurpose {
		purpose = rules.Pair.TrainingPurpose
	}
	label := rules.Purposes.Labels[purpose]
	if label == "" {
		label = purpose
	}
	if in(rules.Purposes.Retired, purpose) {
		return bulkPlan{}, refuse("%s is no longer scheduled on its own. Choose In-school Training for this work.", label)
	}
	if !in(rules.Purposes.Staff, purpose) {
		return bulkPlan{}, refuse("%s cannot be assigned to a staff member.", label)
	}
	if purpose == rules.Pair.TrainingPurpose && strings.TrimSpace(course) == "" {
		return bulkPlan{}, refuse(bulkNoTraining)
	}
	return bulkPlan{raw: raw, purpose: purpose, activityType: rules.Purposes.ActivityTypes[purpose], label: label,
		reason: label + " selected by the planner."}, nil
}

// ScheduleRefusal is can_schedule_activity's refusal for the role
// (_no_scheduling_permission_message), or "" when the role schedules.
func ScheduleRefusal(role string) string {
	switch {
	case in(rules.Doors.Drawer, role):
		return ""
	case role == rules.Doors.AdminRole:
		return rules.Doors.AdminRefusal
	}
	return noPermission
}

// clusterRefused is visit_requests.CLUSTER_REFUSED.
const clusterRefused = "Cluster meetings and trainings are planned by the CCEO or Program Lead responsible for the cluster. Your role schedules school visits only."

// SessionRefusal is refuse_cluster's refusal for a role that plans school
// visits only, or "" when the role plans cluster sessions.
func SessionRefusal(role string) string {
	if in(rules.GroupTraining.VisitOnlyRoles, role) {
		return clusterRefused
	}
	return ScheduleRefusal(role)
}

// StaffPurposes are STAFF_VISIT_PURPOSES in their order, value then label.
func StaffPurposes() [][2]string {
	out := make([][2]string, 0, len(rules.Purposes.Staff))
	for _, value := range rules.Purposes.Staff {
		out = append(out, [2]string{value, rules.Purposes.Labels[value]})
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// bulkScheduledMessage is the view's confirmation.
func bulkScheduledMessage(scheduled, outside int, refused []string) string {
	message := fmt.Sprintf("Scheduled %d %s.", scheduled, plural(scheduled, "school", "schools"))
	if outside > 0 {
		message += fmt.Sprintf(" %d selected %s %s outside your planning portfolio and left out.",
			outside, plural(outside, "school", "schools"), plural(outside, "is", "are"))
	}
	if len(refused) > 0 {
		message += " Not scheduled: " + strings.Join(refused, "; ")
	}
	return message
}

// tickedCodes is _ticked_schools' codes: each value split on commas, trimmed,
// the first of each kept, at most the maximum.
func tickedCodes(values []string) []string {
	var codes []string
	seen := map[string]bool{}
	for _, value := range values {
		for _, code := range strings.Split(value, ",") {
			code = strings.TrimSpace(code)
			if code == "" || seen[code] {
				continue
			}
			seen[code] = true
			codes = append(codes, code)
		}
	}
	if len(codes) > bulkScheduleMaxSchools {
		codes = codes[:bulkScheduleMaxSchools]
	}
	return codes
}

// TickedSchool is one school of the selection in the planner's portfolio.
type TickedSchool struct {
	ID, Code, Name, ClusterID string
	CreatedAt                 time.Time
}

// TickedSchools is _ticked_schools: the operating schools among the codes in
// the person's own portfolio, by name, and how many codes were posted.
func (s *Service) TickedSchools(ctx context.Context, p auth.Principal, values []string) ([]TickedSchool, int, error) {
	codes := tickedCodes(values)
	if len(codes) == 0 {
		return nil, 0, nil
	}
	scope, err := schooldirectory.ResolveScope(ctx, s.db, p, s.now())
	if err != nil {
		return nil, 0, handOn("no scope: " + err.Error())
	}
	rows, err := s.db.Query(ctx, `SELECT s.id, COALESCE(s.school_id, ''), s.name, COALESCE(s.cluster_id, ''), s.created_at
  FROM school s WHERE s.deleted_at IS NULL AND (s.school_id = ANY($1) OR s.id = ANY($1)) AND s.id = ANY($2)
 ORDER BY s.name, s.id`, codes, scope.OwnSchoolIDs)
	if err != nil {
		return nil, 0, fmt.Errorf("activities: reading the ticked schools: %w", err)
	}
	defer rows.Close()
	var schools []TickedSchool
	for rows.Next() {
		var t TickedSchool
		if err := rows.Scan(&t.ID, &t.Code, &t.Name, &t.ClusterID, &t.CreatedAt); err != nil {
			return nil, 0, fmt.Errorf("activities: reading a ticked school: %w", err)
		}
		schools = append(schools, t)
	}
	return schools, len(codes), rows.Err()
}

// BulkSchedule makes the bulk Schedule, or refuses it in the existing words,
// or hands it on (ErrHandOn) before anything is written.
func (s *Service) BulkSchedule(ctx context.Context, p auth.Principal, req BulkScheduleRequest, origin Origin) (Answer, error) {
	if refusal := ScheduleRefusal(p.ActiveRole); refusal != "" {
		return Answer{}, &Refusal{Message: refusal, Forbidden: true}
	}
	if in(rules.Doors.Requesters, p.ActiveRole) || p.InActingAppointment || p.StaffProfileID == "" {
		return Answer{}, handOn("not a planner scheduling their own portfolio in bulk")
	}
	schools, posted, err := s.TickedSchools(ctx, p, req.Codes)
	if err != nil {
		return Answer{}, err
	}
	if len(schools) == 0 {
		return Answer{}, refuse(bulkNoSchools)
	}
	date := strings.TrimSpace(req.Date)
	if date == "" {
		return Answer{}, refuse(bulkNoDate)
	}
	if err := openPosted(ctx, s.db, date); err != nil {
		return Answer{}, err
	}
	plan, err := s.bulkPlanOf(ctx, p, req)
	var refusal *Refusal
	if errors.As(err, &refusal) {
		// error_fragment(exc, action="Could not schedule the selection").
		return Answer{}, refuse("%s%s", bulkRefusedTitle, refusal.Message)
	}
	if err != nil {
		return Answer{}, err
	}
	dayFocus := ""
	if focus := strings.TrimSpace(req.Focus); focus != "" && canonicalNamed(focus) {
		dayFocus = focus
	}
	requests := make([]bulkRequest, len(schools))
	for i, school := range schools {
		focus, err := s.bulkFocus(ctx, plan, school, dayFocus)
		if err != nil {
			return Answer{}, err
		}
		requests[i] = bulkRequest{school: school.Name, req: Request{SchoolID: school.Code, Purpose: plan.raw, Date: date,
			Goal: plan.label + " at " + school.Name, Outcome: bulkOutcome, CatalogueItemID: plan.itemID, RecReason: plan.reason,
			Focus: focus, Own: true}}
	}
	scheduled, notice, refused, err := s.scheduleEach(ctx, p, requests, origin)
	if err != nil {
		return Answer{}, err
	}
	message := bulkScheduledMessage(scheduled, posted-len(schools), refused)
	if scheduled == 0 {
		return Answer{}, refuse("%s%s", bulkRefusedTitle, message)
	}
	return Answer{Message: message, Notice: notice}, nil
}

// bulkRequest is one school's turn of a bulk Schedule.
type bulkRequest struct {
	school string
	req    Request
}

// scheduleEach schedules every school's turn: how many were, the last one's
// notice, and each school the rules refused with why.
func (s *Service) scheduleEach(ctx context.Context, p auth.Principal, requests []bulkRequest, origin Origin) (int, string, []string, error) {
	scheduled, notice, refused := 0, "", []string{}
	for _, r := range requests {
		saved, err := s.Schedule(ctx, p, r.req, origin)
		var refusal *Refusal
		switch {
		case errors.As(err, &refusal):
			refused = append(refused, r.school+": "+refusal.Message)
		case errors.Is(err, ErrHandOn):
			s.logger.Warn("activities: a bulk school was handed on", "school", r.req.SchoolID, "err", err)
			refused = append(refused, r.school+": "+bulkHandedOnSchool)
		case err != nil:
			return 0, "", nil, err
		default:
			scheduled++
			notice = saved.Notice
		}
	}
	return scheduled, notice, refused, nil
}

// bulkPlanOf is _staff_schedule_plan: the purpose, the follow-up rule and
// the one item that costs the purpose, or the course of an In-school Training.
func (s *Service) bulkPlanOf(ctx context.Context, p auth.Principal, req BulkScheduleRequest) (bulkPlan, error) {
	plan, err := bulkPurposeOf(req.Purpose, req.Course)
	if err != nil {
		return bulkPlan{}, err
	}
	now := s.now()
	today := dateOnly(now.In(s.kampala))
	if plan.pair() {
		c, err := offeredCourse(ctx, s.db, strings.TrimSpace(req.Course), today)
		if err != nil {
			return bulkPlan{}, err
		}
		if c == nil {
			return bulkPlan{}, refuse(notOffered)
		}
		plan.itemID = c.ID
		return plan, nil
	}
	if plan.purpose == followUpPurpose {
		needs, err := followUpNeedsTraining(ctx, s.db, p.Country, schooldirectory.OperationalFY(now))
		if err != nil {
			return bulkPlan{}, err
		}
		if needs {
			return bulkPlan{}, refuse(bulkFollowUpNamed)
		}
	}
	it, err := resolveForKind(ctx, s.db, plan.activityType, today)
	if err != nil {
		return bulkPlan{}, err
	}
	if it == nil {
		return bulkPlan{}, refuse("No single approved Catalogue Activity costs “%s”. Ask the Country Director to define one costing for it before scheduling this purpose.", plan.label)
	}
	plan.itemID = it.ID
	return plan, nil
}

// bulkFocus is _bulk_schedule_focus: none for a purpose that moves no single
// intervention, the planner's one for the day, else the school's first need.
func (s *Service) bulkFocus(ctx context.Context, plan bulkPlan, school TickedSchool, dayFocus string) (string, error) {
	if in(rules.Purposes.InterventionFree, plan.purpose) {
		return "", nil
	}
	if dayFocus != "" {
		return dayFocus, nil
	}
	need, err := schoolNeedOf(ctx, pgNeed{s.db}, school.ID, school.ClusterID, s.now())
	if err != nil {
		return "", err
	}
	if len(need.Priorities) > 0 {
		return need.Priorities[0], nil
	}
	return "", nil
}
