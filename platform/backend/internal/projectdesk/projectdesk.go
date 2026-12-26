// Package projectdesk saves the Special Projects pages' actions that had no
// Go save: a new project, a staff member's allocation of schools, and the
// coordinator's bulk Schedule.
package projectdesk

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/activities"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/cuid"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectprofile"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

const (
	projectsPage   = "/projects"
	capacityPage   = "/projects/capacity"
	planningPage   = "/projects/planning"
	monitoringPage = "/projects/monitoring"
	bulkSchedule   = planningPage + "/bulk-schedule"
	bulkPartner    = planningPage + "/bulk-partner"

	configure   = "project.configurePriorities"
	coordinator = "ProjectCoordinator"

	codeTaken      = "23505"
	createdRefusal = "Only a Special Project Coordinator, Impact Assessment, the Country Director, or Admin may create Projects."
)

// Service makes the saves.
type Service struct {
	save   *activities.Service
	places *projectcapacity.Service
}

// New builds the project saves.
func New(save *activities.Service, places *projectcapacity.Service) *Service {
	return &Service{save: save, places: places}
}

// Routes are the actions the service saves.
func (s *Service) Routes() []desk.Route {
	return []desk.Route{
		{Path: `/projects/create`, Save: create},
		{Path: `/projects/capacity/set`, Gate: capacityPage, Save: s.setCapacity},
		{Path: `/projects/capacity/([^/]+)/edit`, Gate: capacityPage, Drawer: s.capacityDrawer, Save: s.changeCapacity},
		{Path: bulkSchedule, Drawer: s.bulkDrawer, Save: s.bulkSchedule, Own: true},
	}
}

// Draw puts the ticked schools' Schedule and Assign on the two pages whose
// tables have them.
func (s *Service) Draw(d *desk.Desk) {
	bar := func(c *desk.Call, page *screensv1.GetPageResponse) {
		picked := false
		desk.Tables(page, func(t *screensv1.PageTable) {
			for _, r := range t.GetRows() {
				picked = picked || r.GetPickId() != ""
			}
		})
		if !picked || page.GetSelection() != nil {
			return
		}
		page.Selection = &screensv1.PageSelection{Noun: "selected"}
		if activities.ScheduleRefusal(c.Person.ActiveRole) == "" {
			page.Selection.Actions = append(page.Selection.Actions,
				&screensv1.PageSelectionAction{Label: "Schedule", Href: bulkSchedule, Param: "assignments", Joined: true})
		}
		page.Selection.Actions = append(page.Selection.Actions,
			&screensv1.PageSelectionAction{Label: "Assign to partner", Href: bulkPartner, Param: "assignments", Joined: true})
	}
	d.Draw(monitoringPage, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		bar(c, page)
		return nil
	})
	d.Draw(planningPage, func(c *desk.Call, page *screensv1.GetPageResponse) error {
		desk.Tables(page, func(t *screensv1.PageTable) {
			for _, r := range t.GetRows() {
				r.PickId = assignmentOf(r)
			}
		})
		bar(c, page)
		return nil
	})
}

// assignmentOf is the project school a row's Assign is for.
func assignmentOf(r *screensv1.PageRow) string {
	for _, cell := range r.GetCells() {
		for _, a := range cell.GetActions() {
			u, err := url.Parse(a.GetHref())
			if err == nil && u.Path == bulkPartner {
				return u.Query().Get("assignments")
			}
		}
	}
	return ""
}

// ── A new project ───────────────────────────────────────────────────────────

// create is services.create_project: a proposed project, its approved
// activities and its partners.
func create(c *desk.Call) (desk.Answer, error) {
	if !c.May(configure) {
		return desk.Answer{}, desk.Refuse(createdRefusal)
	}
	v := c.Values
	categories, focuses, interventions := projectprofile.Vocabulary()
	has := func(list [][2]string, value string) bool {
		return slices.ContainsFunc(list, func(x [2]string) bool { return x[0] == value })
	}
	name, category := v.Text("name"), v.Text("category")
	if name == "" {
		return desk.Answer{}, desk.Refuse("A project name is required.")
	}
	if !has(categories, category) {
		names := []string{}
		for _, x := range categories {
			names = append(names, x[0])
		}
		slices.Sort(names)
		return desk.Answer{}, desk.Refuse("Category must be one of: %s.", strings.Join(names, ", "))
	}
	targets := unique(v.List("targetInterventions"))
	unknown := slices.DeleteFunc(slices.Clone(targets), func(t string) bool { return has(interventions, t) })
	switch {
	case len(unknown) > 0:
		return desk.Answer{}, desk.Refuse("Unknown target intervention(s): %s.", strings.Join(unknown, ", "))
	case len(targets) == 0:
		return desk.Answer{}, desk.Refuse("Choose at least one target intervention, or General when the project does not work on one SSA intervention.")
	}
	code := v.Text("code")
	if code != "" {
		var taken bool
		if _, err := c.One(`SELECT EXISTS (SELECT 1 FROM project WHERE code = $1)`, []any{code}, &taken); err != nil {
			return desk.Answer{}, err
		}
		if taken {
			return desk.Answer{}, desk.Refuse("Project code '%s' is already in use.", code)
		}
	}
	var ceiling *int64
	if raw := v.Text("budgetCeilingUgx"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return desk.Answer{}, desk.Refuse("Budget ceiling must be a whole number of %s.", homecountry.Currency)
		}
		if n < 0 {
			return desk.Answer{}, desk.Refuse("Budget ceiling cannot be negative.")
		}
		ceiling = &n
	}
	focus := v.Text("schoolFocus")
	if focus == "" {
		focus = "all"
	}
	if !has(focuses, focus) {
		return desk.Answer{}, desk.Refuse("School focus must be all, client, or core.")
	}
	manager := v.Text("managerStaffId")
	if c.Is(coordinator) {
		// The coordinator keeps the project they made in their own portfolio.
		if manager = c.Person.StaffProfileID; manager == "" {
			return desk.Answer{}, desk.Refuse("A Special Project Coordinator needs an active staff profile before creating Projects.")
		}
	}
	id := cuid.New()
	items, partners, err := createdLists(c, unique(v.List("catalogueItemIds")), unique(v.List("partnerIds")))
	if err != nil {
		return desk.Answer{}, err
	}
	stored, err := json.Marshal(targets)
	if err != nil {
		return desk.Answer{}, err
	}
	if _, err := c.Exec(`SELECT gateway_desk.create_project($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`, id, name, null(code),
		category, stored, null(v.Text("measurementStartFy")), null(v.Text("measurementEndFy")), null(manager), ceiling, focus,
		ids(len(items)), items, ids(len(partners)), partners, c.Now); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == codeTaken {
			return desk.Answer{}, desk.Refuse("Project code '%s' is already in use.", code)
		}
		return desk.Answer{}, err
	}
	var money any
	if ceiling != nil {
		money = *ceiling
	}
	if err := c.Audit("project_create", "Project", id, map[string]any{"name": name, "category": category, "targetInterventions": anys(targets),
		"budgetCeilingUgx": money, "catalogueItemIds": anys(items), "schoolFocus": focus}); err != nil {
		return desk.Answer{}, err
	}
	if len(partners) > 0 {
		if err := c.Audit("project.partners_changed", "Project", id, map[string]any{"added": anys(partners), "removed": []any{}}); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: name + " created as a proposed project.", Redirect: projectsPage + "/" + id}, nil
}

// createdLists checks the chosen activities and partners.
func createdLists(c *desk.Call, items, partners []string) ([]string, []string, error) {
	if len(items) == 0 {
		return nil, nil, desk.Refuse("Select at least one approved Activity Catalogue item for this Project.")
	}
	var open, known int
	if _, err := c.One(`SELECT (SELECT count(*) FROM activity_catalogue_item WHERE id = ANY($1) AND status = 'active' AND project_delivery_allowed),
  (SELECT count(*) FROM partner WHERE id = ANY($2) AND deleted_at IS NULL)`, []any{items, partners}, &open, &known); err != nil {
		return nil, nil, err
	}
	if open != len(items) {
		return nil, nil, desk.Refuse("One or more selected Catalogue Activities are inactive or not approved for Project delivery.")
	}
	if known != len(partners) {
		return nil, nil, desk.Refuse("One of the chosen partners no longer exists.")
	}
	slices.Sort(partners)
	return items, partners, nil
}

// ── Staff allocations ───────────────────────────────────────────────────────

type allocation struct {
	Project, ProjectName, Staff, StaffName string
	Maximum                                int
}

func (s *Service) allocation(c *desk.Call) (allocation, error) {
	var a allocation
	found, err := c.One(`SELECT c.project_id, p.name, c.staff_id, COALESCE(u.name, ''), c.max_schools FROM project_staff_capacity c
  JOIN project p ON p.id = c.project_id JOIN staff_profile sp ON sp.id = c.staff_id LEFT JOIN "user" u ON u.id = sp.user_id
 WHERE c.id = $1 AND p.deleted_at IS NULL`, []any{c.Args[0]}, &a.Project, &a.ProjectName, &a.Staff, &a.StaffName, &a.Maximum)
	if err != nil {
		return a, err
	}
	if found {
		if found, err = s.places.Directs(c, c.Person, a.Project); err != nil {
			return a, err
		}
	}
	if !found {
		return a, desk.Refuse("That allocation no longer exists, or it is not on a project you run.")
	}
	return a, nil
}

func (s *Service) capacityDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	a, err := s.allocation(c)
	if err != nil {
		return nil, err
	}
	var held int
	if _, err := c.One(`SELECT count(*) FROM project_school_assignment WHERE project_id = $1 AND assigned_staff_id = $2`,
		[]any{a.Project, a.Staff}, &held); err != nil {
		return nil, err
	}
	low := max(held, 1)
	least, one := float64(low), 1.0
	return desk.Form("Edit capacity", a.ProjectName, "Save Capacity",
		desk.Facts("Staff member", a.StaffName, "Project", a.ProjectName, "Assigned", strconv.Itoa(held),
			"Remaining", strconv.Itoa(max(a.Maximum-held, 0))),
		desk.Field(&desk.F{Name: "max_schools", Label: "Maximum schools", Kind: "number", Required: true, Value: strconv.Itoa(a.Maximum),
			Min: &least, Step: &one, Help: fmt.Sprintf("Cannot go below the %d already assigned.", held)})), nil
}

func (s *Service) setCapacity(c *desk.Call) (desk.Answer, error) {
	return s.saveCapacity(c, c.Values.Text("project_id"), c.Values.Text("staff_id"), true)
}

func (s *Service) changeCapacity(c *desk.Call) (desk.Answer, error) {
	a, err := s.allocation(c)
	if err != nil {
		return desk.Answer{}, err
	}
	return s.saveCapacity(c, a.Project, a.Staff, false)
}

// saveCapacity is capacity.set_capacity.
func (s *Service) saveCapacity(c *desk.Call, projectID, staffID string, fresh bool) (desk.Answer, error) {
	most, err := strconv.Atoi(c.Values.Text("max_schools"))
	if err != nil {
		return desk.Answer{}, desk.Refuse("Maximum schools must be a whole number.")
	}
	if most <= 0 {
		return desk.Answer{}, desk.Refuse("Maximum schools must be a positive whole number.")
	}
	var project string
	found, err := c.One(`SELECT name FROM project WHERE id = $1 AND deleted_at IS NULL`, []any{projectID}, &project)
	if err != nil {
		return desk.Answer{}, err
	}
	if !found {
		return desk.Answer{}, desk.Refuse("Project not found.")
	}
	directs, err := s.places.Directs(c, c.Person, projectID)
	if err != nil {
		return desk.Answer{}, err
	}
	if !directs {
		return desk.Answer{}, desk.Refuse("Only %s's Project Coordinator can set staff school allocations.", project)
	}
	if program, err := s.places.IsProgram(c, projectID); err != nil {
		return desk.Answer{}, err
	} else if program {
		return desk.Answer{}, desk.Refuse("%s is an EdTech program. Set its yearly limits on the EdTech Programs page.", project)
	}
	eligible, err := s.places.Eligible(c, projectID)
	if err != nil {
		return desk.Answer{}, err
	}
	i := slices.IndexFunc(eligible, func(x projectcapacity.Choice) bool { return x.Value == staffID })
	if i < 0 {
		return desk.Answer{}, desk.Refuse("Choose a CCEO or Programme Lead working in this project's country.")
	}
	staff := eligible[i].Label
	var held int
	var before *int
	// The allocation's row is locked, so a school added meanwhile is counted.
	if _, err := c.One(`SELECT held, previous FROM gateway_desk.hold_capacity($1, $2)`, []any{projectID, staffID}, &held, &before); err != nil {
		return desk.Answer{}, err
	}
	switch {
	case fresh && before != nil:
		return desk.Answer{}, desk.Refuse("%s already has an allocation of %d schools on %s. Edit that allocation instead.", staff, *before, project)
	case !fresh && before == nil:
		return desk.Answer{}, desk.Refuse("That allocation no longer exists.")
	case most < held:
		return desk.Answer{}, desk.Refuse("Capacity cannot be reduced below the current number of assigned schools. Current assignment: %d.", held)
	}
	if _, err := c.Exec(`SELECT gateway_desk.set_capacity($1, $2, $3, $4, $5, $6, $7)`, cuid.New(), projectID, staffID, most,
		c.Person.UserID, c.Person.ActiveRole, c.Now); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == codeTaken {
			return desk.Answer{}, desk.Refuse("%s already has an allocation on %s. Edit that allocation instead.", staff, project)
		}
		return desk.Answer{}, err
	}
	if before == nil || *before != most {
		action, previous := "project.capacity_changed", any(nil)
		if before == nil {
			action = "project.capacity_created"
		} else {
			previous = *before
		}
		if err := c.Audit(action, "Project", projectID, map[string]any{"projectId": projectID, "project": project, "staffId": staffID,
			"staff": staff, "previous": map[string]any{"maxSchools": previous}, "new": map[string]any{"maxSchools": most}, "assigned": held}); err != nil {
			return desk.Answer{}, err
		}
	}
	return desk.Answer{Message: fmt.Sprintf("%s may add %d schools to %s.", staff, most, project),
		Redirect: capacityPage + "?project=" + projectID}, nil
}

// ── The coordinator's bulk Schedule ─────────────────────────────────────────

func (s *Service) bulkDrawer(c *desk.Call) (*screensv1.PageDrawer, error) {
	if refusal := activities.ScheduleRefusal(c.Person.ActiveRole); refusal != "" {
		return nil, desk.Refuse("%s", refusal)
	}
	sel, err := s.save.ProjectAssignSelectionFor(c, c.Person, c.Query.Get("assignments"))
	if err != nil {
		return nil, err
	}
	if len(sel.Rows) == 0 {
		return nil, desk.Refuse("No in-scope project schools were selected.")
	}
	named, err := activities.FollowUpNeedsTraining(c, c.Q, c.Person.Country, schooldirectory.OperationalFY(c.Now))
	if err != nil {
		return nil, err
	}
	projects := []string{}
	items := []*desk.Item{desk.Heading("Selected project schools")}
	for _, r := range sel.Rows {
		projects = append(projects, r.ProjectID)
		items = append(items, desk.Line(r.SchoolName+" · "+r.ProjectName))
	}
	trainings, err := s.save.StaffTrainings(c, projects)
	if err != nil {
		return nil, err
	}
	purposes := desk.Choices{}
	for _, x := range activities.StaffPurposes() {
		if x[0] != "training_follow_up" || !named {
			purposes = append(purposes, x)
		}
	}
	n := len(sel.Rows)
	noun := "schools"
	if n == 1 {
		noun = "school"
	}
	items = append(items, desk.Select("purpose_of_visit", "Purpose of visit", "", true, purposes.Options("Select purpose…")),
		TrainingField(trainings),
		desk.Day("scheduled_date", "Delivery date", "", true, "Sundays are blocked for scheduling."),
		desk.Note("Each school gets its own costed activity under its project, on your plan. A school the scheduling rules refuse is named and left out.", "warning"))
	return desk.Form(fmt.Sprintf("Schedule %d project %s", n, noun), "", fmt.Sprintf("Schedule %d %s", n, noun), items...), nil
}

// TrainingField is the training an In-school Training delivers, shown for
// that purpose.
func TrainingField(trainings []activities.Training) *desk.Item {
	f := &desk.F{Name: "training_course_id", Label: "Training", Kind: "select", Required: true,
		Options:  []*screensv1.DrawerOption{{Label: "Select a training…"}},
		ShowWhen: []*screensv1.DrawerCondition{{Field: "purpose_of_visit", Values: activities.PairPurposes()}}}
	for _, t := range trainings {
		label := t.Label
		if t.Own {
			label += " (this project's)"
		}
		f.Options = append(f.Options, &screensv1.DrawerOption{Value: t.ID, Label: label})
	}
	return desk.Field(f)
}

func (s *Service) bulkSchedule(c *desk.Call) (desk.Answer, error) {
	selected := c.Values.Text("assignments")
	if selected == "" {
		selected = c.Query.Get("assignments")
	}
	saved, err := s.save.BulkScheduleProject(c, c.Person, activities.ProjectScheduleRequest{Assignments: selected,
		Purpose: c.Values.Text("purpose_of_visit"), Course: c.Values.Text("training_course_id"), Date: c.Values.Text("scheduled_date")}, c.Origin)
	var no *activities.Refusal
	if errors.As(err, &no) {
		return desk.Answer{}, desk.Refuse("%s", no.Message)
	}
	if err != nil {
		return desk.Answer{}, err
	}
	message := saved.Message
	if saved.Notice != "" {
		message += " " + saved.Notice
	}
	return desk.Answer{Message: message}, nil
}

func unique(list []string) []string {
	out := []string{}
	for _, x := range list {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

func ids(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = cuid.New()
	}
	return out
}

func anys(list []string) []any {
	out := make([]any, len(list))
	for i, x := range list {
		out[i] = x
	}
	return out
}

func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}
