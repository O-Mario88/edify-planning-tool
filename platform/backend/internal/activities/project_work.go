package activities

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/auth"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schoolprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/visitgate"
)

// Work scheduled under a Special Project: what `_create` does differently
// when it is given a projectId, and the coordinator's bulk Schedule
// (planning_views.special_projects_bulk_schedule_view).

const (
	projectPlanLink = "/projects/my-plan"
	projectOutcome  = "Complete the planned project support and record evidence."
	projectClosed   = "'%s' is %s — no new schools or activities can be assigned to it. Ask the RVP to reactivate it first."
	projectUnknown  = "Unknown project."
)

// projectWork is the project a plan is filed under; nil for ordinary work.
type projectWork struct {
	id, name string
	// measured is Project.measured_by_ssa; primary and supporting are
	// intervention_plan().
	measured   bool
	primary    string
	supporting []string
}

// outside is work no SSA intervention measures (Alumni): it uses none of the
// school's allowance and is never refused over it.
func (w *projectWork) outside() bool { return w != nil && !w.measured }

// aim is the intervention the project gives a plan that names none, and the
// project's others beside it.
func (w *projectWork) aim(focus, source string) (string, string, []string) {
	if w == nil {
		return focus, source, nil
	}
	if focus == "" && w.primary != "" {
		return w.primary, "project", w.supporting
	}
	if focus == w.primary {
		return focus, source, w.supporting
	}
	return focus, source, nil
}

// modes is what the SSA judges the plan by: work outside the SSA is judged
// as administrative work is, not at all.
func (w *projectWork) modes(modes []string) []string {
	if w.outside() {
		return []string{rules.Pair.AdministrativeMode}
	}
	return modes
}

// file puts the plan's row under the project.
func (w *projectWork) file(r *activityRow, secondary []string) {
	if w == nil {
		return
	}
	r.projectID, r.planningSource, r.contextType = w.id, "project_planning", "project"
	if r.goal == "" {
		r.goal = w.name
	}
	if len(r.secondary) == 0 {
		r.secondary = secondary
	}
	if r.source != nil {
		r.source["projectId"] = w.id
	}
}

// projectOf reads the project a plan names, or refuses it.
func (s *Service) projectOf(ctx context.Context, id string) (*projectWork, error) {
	if id = strings.TrimSpace(id); id == "" {
		return nil, nil
	}
	var r ProjectAssignRow
	var status string
	err := s.db.QueryRow(ctx, `SELECT id, name, status, COALESCE(intervention, ''), COALESCE(target_interventions, '[]'::jsonb)
  FROM project WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&r.ProjectID, &r.ProjectName, &status, &r.intervention, &r.targets)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse(projectUnknown)
	}
	if err != nil {
		return nil, fmt.Errorf("activities: reading the project: %w", err)
	}
	if status == "paused" || status == "closed" {
		return nil, refuse(projectClosed, r.ProjectName, status)
	}
	w := &projectWork{id: r.ProjectID, name: r.ProjectName, measured: r.measured(), primary: r.primary()}
	for _, t := range r.projectTargets() {
		if canonicalNamed(t) && t != w.primary && !slices.Contains(w.supporting, t) {
			w.supporting = append(w.supporting, t)
		}
	}
	return w, nil
}

// planEntitlement is _assert_schedule_entitlement for a plan that may be a
// project's: none for work outside the SSA, none for a project's training
// but the Champion rule, and a Core package's staff half for its visits.
func planEntitlement(ctx context.Context, q Querier, w *projectWork, sc school, activityType, purpose, fy string, now time.Time) error {
	if w.outside() {
		return nil
	}
	if w != nil && activityType == rules.Pair.TrainingKind {
		return requestEntitlement(sc, activityType)
	}
	if err := entitlement(ctx, q, sc, activityType, purpose, fy, now); err != nil || w == nil {
		return err
	}
	if !in(rules.Gate.CoreRuleTypes, sc.Type) || coreRouteFor(purpose) == coreOutsidePackage && purpose != rules.Gate.CompanionPurpose {
		return nil
	}
	split, err := visitgate.SplitOf(ctx, q, schoolprofile.GateRules(),
		visitgate.School{ID: sc.ID, Code: sc.Code, Name: sc.Name, Type: sc.Type}, fy, schooldirectory.OperationalFY(now))
	if err != nil {
		return fmt.Errorf("activities: reading the package's split: %w", err)
	}
	if split.HasPackage && split.StaffVisits >= coreSideCap {
		return refuse("%s", coreStaffSideRefusal(sc.Name, split.StaffVisits))
	}
	return nil
}

// routeProjectVisit is the package a project's visit at a Core school is
// credited to once it is saved as itself; nil when it is outside one.
func (s *Service) routeProjectVisit(ctx context.Context, w *projectWork, sc school, purpose string, day time.Time) (*coreBooking, error) {
	if w.outside() || !in(rules.Gate.CoreRuleTypes, sc.Type) || coreRouteFor(purpose) == coreOutsidePackage {
		return nil, nil
	}
	planID, err := s.corePlanFor(ctx, sc.Code, schooldirectory.FYOfDay(day), s.now())
	if err != nil || planID == "" {
		return nil, err
	}
	return &coreBooking{planID: planID, route: coreCreditedVisit}, nil
}

// ProjectScheduleRequest is the coordinator's bulk Schedule: the ticked
// project schools and the one plan for all of them.
type ProjectScheduleRequest struct {
	Assignments, Purpose, Course, Date string
}

// BulkScheduleProject schedules the plan at every ticked project school,
// each its own costed activity on the planner's plan; a school the rules
// refuse is named and left out.
func (s *Service) BulkScheduleProject(ctx context.Context, p auth.Principal, req ProjectScheduleRequest, origin Origin) (Answer, error) {
	if refusal := ScheduleRefusal(p.ActiveRole); refusal != "" {
		return Answer{}, &Refusal{Message: refusal, Forbidden: true}
	}
	sel, err := s.ProjectAssignSelectionFor(ctx, p, req.Assignments)
	if err != nil {
		return Answer{}, err
	}
	if len(sel.Rows) == 0 {
		return Answer{}, refuse(projectAssignNoneSelected)
	}
	date := strings.TrimSpace(req.Date)
	if date == "" {
		return Answer{}, refuse(bulkNoDate)
	}
	if err := openPosted(ctx, s.db, date); err != nil {
		return Answer{}, err
	}
	plan, err := s.bulkPlanOf(ctx, p, BulkScheduleRequest{Purpose: req.Purpose, Course: req.Course})
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return Answer{}, refuse("%s%s", bulkRefusedTitle, refusal.Message)
	}
	if err != nil {
		return Answer{}, err
	}
	requests := make([]bulkRequest, len(sel.Rows))
	for i, r := range sel.Rows {
		requests[i] = bulkRequest{school: r.SchoolName, req: Request{SchoolID: r.SchoolID, Purpose: plan.raw, Date: date,
			Goal: projectAssignPurpose + r.ProjectName, Outcome: projectOutcome, CatalogueItemID: plan.itemID, RecReason: plan.reason,
			ProjectID: r.ProjectID, Own: true, Focus: r.projectFocus("", plan.purpose)}}
	}
	scheduled, notice, refused, err := s.scheduleEach(ctx, p, requests, origin)
	if err != nil {
		return Answer{}, err
	}
	message := fmt.Sprintf("Scheduled %d project %s.", scheduled, plural(scheduled, "school", "schools"))
	if len(refused) > 0 {
		message += " Not scheduled: " + strings.Join(refused, "; ")
	}
	if scheduled == 0 {
		return Answer{}, refuse("%s%s", bulkRefusedTitle, message)
	}
	return Answer{Message: message, Notice: notice, PlanURL: projectPlanLink, PlanLinkLabel: myPlanLabel}, nil
}

// Training is one course a bulk Schedule offers.
type Training struct {
	ID, Label string
	// Own is one of the selected projects' approved activities.
	Own bool
}

// StaffTrainings are the courses staff may deliver in school today, the
// projects' own first.
func (s *Service) StaffTrainings(ctx context.Context, projects []string) ([]Training, error) {
	return s.trainings(ctx, projects, "i.staff_delivery_allowed")
}

// PartnerTrainings are the courses a partner may be handed, the projects'
// own first.
func (s *Service) PartnerTrainings(ctx context.Context, projects []string) ([]Training, error) {
	return s.trainings(ctx, projects, "i.partner_delivery_allowed")
}

func (s *Service) trainings(ctx context.Context, projects []string, by string) ([]Training, error) {
	rows, err := s.db.Query(ctx, `SELECT i.id, i.display_name, EXISTS (SELECT 1 FROM activity_project_mapping m
   WHERE m.catalogue_item_id = i.id AND m.active AND m.project_id = ANY($2))
FROM activity_catalogue_item i WHERE `+effective+` AND i.is_training_course AND `+by+`
ORDER BY 3 DESC, lower(i.display_name)`, dateOnly(s.now().In(s.kampala)).Format(time.DateOnly), projects)
	if err != nil {
		return nil, fmt.Errorf("activities: reading the trainings: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Training])
}
