package projectprofile

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	screensv1 "github.com/O-Mario88/edify-planning-tool/platform/backend/gen/edify/screens/v1"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/desk"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/homecountry"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/projectcapacity"
	"github.com/O-Mario88/edify-planning-tool/platform/backend/internal/schooldirectory"
)

// The page's own two forms and its drawers' drawings.

func field(f *screensv1.DrawerField) *screensv1.PageFormItem {
	return &screensv1.PageFormItem{Kind: &screensv1.PageFormItem_Field{Field: f}}
}

func options(c choices) []*screensv1.DrawerOption {
	out := make([]*screensv1.DrawerOption, len(c))
	for i, x := range c {
		out[i] = &screensv1.DrawerOption{Value: x[0], Label: x[1]}
	}
	return out
}

// roleGroups are the complete roles a project can be assigned to.
var roleGroups = choices{{"CCEO", "All CCEOs"}, {"Program Lead", "All Program Leads"}}

func staffForm(staff []person, saves bool) *screensv1.PageBlock {
	people := make([]*screensv1.DrawerOption, len(staff))
	for i, x := range staff {
		people[i] = &screensv1.DrawerOption{Value: x.id, Label: x.name, Detail: x.role}
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{Key: formStaff, Title: "Assign as Staff Priority",
		Text: "Special Project Coordinators, IA, the Country Director, and Admin can assign this Project to individuals or complete CCEO/PL role groups.",
		Items: []*screensv1.PageFormItem{
			field(&screensv1.DrawerField{Name: "roleGroups", Label: "Assign complete role groups", Kind: "checklist", Options: options(roleGroups)}),
			field(&screensv1.DrawerField{Name: "staffIds", Label: "Or choose individual staff", Kind: "checklist", Options: people}),
			field(&screensv1.DrawerField{Name: "responsibility", Label: "Responsibility", Kind: "select", Value: "execute", Options: options(rules.Responsibilities)}),
			field(&screensv1.DrawerField{Name: "dueDate", Label: "Due date", Kind: "date"}),
		}, SubmitLabel: "Assign Project priority", CanSave: saves}}}
}

func schoolForm(own []projectcapacity.Offer, saves bool) *screensv1.PageBlock {
	list := []*screensv1.DrawerOption{{Label: "Choose a School…"}}
	for _, o := range own {
		list = append(list, &screensv1.DrawerOption{Value: o.Code, Label: fmt.Sprintf("%s · %s · %s · %d Project%s", o.Code, o.Name, o.Type,
			o.Projects, plural(o.Projects, "", "s"))})
	}
	return &screensv1.PageBlock{Kind: &screensv1.PageBlock_Form{Form: &screensv1.PageForm{Key: formSchool, Title: "Add Schools to This Priority",
		Text: "Schools join with or without an SSA. The project's school focus and your allocation are checked on save. " +
			"For a whole cohort at once, use Add Schools at the top of the page.",
		Items: []*screensv1.PageFormItem{
			field(&screensv1.DrawerField{Name: "schoolId", Label: "School", Kind: "select", Required: true, Options: list}),
			field(&screensv1.DrawerField{Name: "reason", Label: "Reason", Kind: "textarea", Help: "Optional. Kept on the school's enrolment."}),
		}, SubmitLabel: "Add School", CanSave: saves}}}
}

func item(f *screensv1.DrawerField) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Field{Field: f}}
}

func note(text, tone string) *screensv1.DrawerItem {
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Note{Note: &screensv1.DrawerNote{Text: text, Tone: tone}}}
}

func facts(pairs ...string) *screensv1.DrawerItem {
	f := &screensv1.PageFacts{}
	for i := 0; i+1 < len(pairs); i += 2 {
		f.Facts = append(f.Facts, &screensv1.PageFact{Label: pairs[i], Value: pairs[i+1]})
	}
	return &screensv1.DrawerItem{Kind: &screensv1.DrawerItem_Facts{Facts: f}}
}

const (
	interventionHelp = "Choose at least one. Choose General when the project does not work on one SSA intervention. A project on General alone " +
		"(Alumni, for example) is not measured by the SSA: its activities are offered at every school it enrols, and they do not use a school's " +
		"support visit or its Core package."
	partnerHelp = "The partners delivering this project. Handing its work to another partner asks for a reason. Leave empty to allow any partner."
)

// editDrawer is edit_project_drawer.html.
func (s *Service) editDrawer(ctx context.Context, pr project) (*screensv1.PageDrawer, error) {
	offered, chosen, err := partners(ctx, s.db, pr.id)
	if err != nil {
		return nil, err
	}
	ceiling := ""
	if pr.ceiling != nil {
		ceiling = strconv.FormatInt(*pr.ceiling, 10)
	}
	partnerField := &screensv1.DrawerField{Name: "partnerIds", Label: "Project partners", Kind: "checklist", Help: partnerHelp,
		Value: strings.Join(chosen, ","), Options: options(offered)}
	if len(offered) == 0 {
		partnerField.Help = "No partner can take new work right now."
	}
	return &screensv1.PageDrawer{Title: "Edit " + pr.name, HasRequired: true, CanSubmit: true, SubmitLabel: "Save changes", CancelLabel: "Cancel",
		Items: []*screensv1.DrawerItem{
			note("Status stays with the RVP's strategic decision.", "info"),
			item(&screensv1.DrawerField{Name: "name", Label: "Project name", Kind: "text", Value: pr.name, Required: true, MaxLength: proto.Int32(255)}),
			item(&screensv1.DrawerField{Name: "code", Label: "Stable project code", Kind: "text", Value: pr.code, Placeholder: "SP-…", MaxLength: proto.Int32(64)}),
			item(&screensv1.DrawerField{Name: "category", Label: "Category", Kind: "select", Value: pr.category, Required: true, Options: options(rules.Categories)}),
			item(&screensv1.DrawerField{Name: "schoolFocus", Label: "School focus", Kind: "select", Value: pr.focus, Required: true, Options: options(rules.SchoolFocuses)}),
			item(&screensv1.DrawerField{Name: "budgetCeilingUgx", Label: "Budget ceiling (" + homecountry.Currency + ")", Kind: "number", Value: ceiling, Min: proto.Float64(0), Step: proto.Float64(1)}),
			item(&screensv1.DrawerField{Name: "measurementStartFy", Label: "Measurement start FY", Kind: "text", Value: pr.startFY, Placeholder: "2027"}),
			item(&screensv1.DrawerField{Name: "measurementEndFy", Label: "Measurement end FY", Kind: "text", Value: pr.endFY, Placeholder: "2028"}),
			item(&screensv1.DrawerField{Name: "targetInterventions", Label: "Target interventions", Kind: "checklist", Required: true,
				Value: strings.Join(pr.targets(), ","), Help: interventionHelp, Options: options(rules.Interventions)}),
			item(partnerField),
		}}, nil
}

// deleteDrawer is the confirmation the Delete Project button asks for.
func deleteDrawer(pr project, filed int) *screensv1.PageDrawer {
	d := &screensv1.PageDrawer{Title: "Delete " + pr.name, CancelLabel: "Close"}
	if filed > 0 {
		d.Items = []*screensv1.DrawerItem{note(deleteRefusal(pr.name, filed), "warning")}
		return d
	}
	d.CanSubmit, d.SubmitLabel, d.CancelLabel = true, "Delete Project", "Cancel"
	d.Items = []*screensv1.DrawerItem{
		note("Delete "+pr.name+"? Its schools return to their own portfolios. This cannot be undone.", "danger"),
		item(&screensv1.DrawerField{Name: "reason", Label: "Reason", Kind: "textarea", Help: "Optional. Kept on the audit record."}),
	}
	return d
}

func deleteRefusal(name string, filed int) string {
	return fmt.Sprintf("'%s' already has %d %s filed against it, so it cannot be deleted. Ask the RVP to close it instead — closing keeps "+
		"the record of the work.", name, filed, plural(filed, "activity", "activities"))
}

// addDrawer is bulk_assign_drawer.html. The schools are one checklist, in
// the drawer's order: by sub-county, each named beside its school.
func addDrawer(f projectcapacity.AddForm) *screensv1.PageDrawer {
	d := &screensv1.PageDrawer{Title: "Add schools to " + f.Project, CancelLabel: "Close"}
	if f.Held {
		d.Items = append(d.Items, facts("Your allocation", fmt.Sprintf("%d schools", f.Maximum), "Currently assigned", count(f.Assigned),
			"Remaining", count(max(f.Maximum-f.Assigned, 0))))
	}
	switch {
	case f.Block != "":
		d.Items = append(d.Items, note("Project capacity reached. "+f.Block, "danger"))
		return d
	case f.Closed != "":
		d.Items = append(d.Items, note(f.Closed, "warning"))
		if f.Program {
			d.Items = append(d.Items, desk.Link("Add to EdTech Program", schooldirectory.ProgramFormPath))
		}
		return d
	case len(f.Schools) == 0:
		d.Items = append(d.Items, note("No schools left to add. Every school in your own portfolio is already in this cohort. A school held by "+
			"another CCEO or Programme Lead is added from their side, with Add to Project on the school.", "info"))
		return d
	}
	list := make([]*screensv1.DrawerOption, len(f.Schools))
	for i, o := range f.Schools {
		place := "Unassigned sub-county"
		if o.SubCounty != "" {
			place = o.SubCounty + " sub-county"
		}
		list[i] = &screensv1.DrawerOption{Value: o.ID, Label: o.Name,
			Detail: fmt.Sprintf("%s · %s · %s · %d project%s", o.Code, place, o.Type, o.Projects, plural(o.Projects, "", "s"))}
	}
	d.Items = append(d.Items,
		item(&screensv1.DrawerField{Name: "school_ids", Label: "Schools", Kind: "checklist", Required: true, Options: list}),
		item(&screensv1.DrawerField{Name: "reason", Label: "Reason", Kind: "textarea", Placeholder: "Why these schools join",
			Help: "Optional. Kept on each school's enrolment. Schools join with or without an SSA."}))
	d.HasRequired, d.CanSubmit, d.SubmitLabel, d.CancelLabel = true, true, "Add selected schools", "Cancel"
	return d
}

// withdrawDrawer is bulk_withdraw_drawer.html over the ticked schools.
func withdrawDrawer(pr project, ticked []school) *screensv1.PageDrawer {
	d := &screensv1.PageDrawer{Title: "Withdraw schools", Subtitle: pr.name, CancelLabel: "Close"}
	if len(ticked) == 0 {
		d.Items = []*screensv1.DrawerItem{note("None of the ticked schools are in this project.", "info")}
		return d
	}
	rows, can := []string{}, 0
	for _, sc := range ticked {
		state := "Not yours to withdraw"
		switch {
		case sc.leaving.Can():
			state = "Will be withdrawn"
			can++
		case sc.leaving.Mine:
			state = sc.leaving.Block.Title
		}
		rows = append(rows, strings.TrimSpace(sc.name+" "+sc.code), state)
	}
	d.Items = []*screensv1.DrawerItem{facts(rows...)}
	if can == 0 {
		return d
	}
	reasons := append(choices{{"", "Choose a reason"}}, projectcapacity.WithdrawalReasons()...)
	d.Items = append(d.Items,
		item(&screensv1.DrawerField{Name: "reason_code", Label: "Reason", Kind: "select", Required: true, Options: options(reasons),
			Help: "One reason for every school withdrawn. Each place returns to the allocation it used; the enrolment history is kept."}),
		item(&screensv1.DrawerField{Name: "reason_other", Label: "Say why", Kind: "textarea", Required: true, MaxLength: proto.Int32(500),
			ShowWhen: []*screensv1.DrawerCondition{{Field: "reason_code", Values: []string{"other"}}}}))
	d.HasRequired, d.CanSubmit, d.CancelLabel = true, true, "Cancel"
	d.SubmitLabel = fmt.Sprintf("Withdraw %d school%s", can, plural(can, "", "s"))
	return d
}

// ticked keeps the schools named, in the project's order.
func ticked(schools []school, ids []string) []school {
	return slices.DeleteFunc(slices.Clone(schools), func(sc school) bool { return !slices.Contains(ids, sc.SchoolID) })
}
